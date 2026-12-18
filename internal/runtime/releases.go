package runtime

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/txchen/litepaseo-desktop/internal/platform"
)

// ReleaseManifest is written last when staging a release under D/releases/<id>/manifest.json.
type ReleaseManifest struct {
	ID              string    `json:"id"`
	Pair            PairSpec  `json:"pair"`
	Platform        string    `json:"platform"`
	NodePath        string    `json:"nodePath"`
	NodeVersion     string    `json:"nodeVersion"`
	LitePaseoEntry  string    `json:"litepaseoEntry"`
	PaseoCLIEntry   string    `json:"paseoCliEntry"`
	LockfileSHA256  string    `json:"lockfileSha256"`
	CreatedAt       time.Time `json:"createdAt"`
}

// Release represents an installed, verified release on disk resolved to its real path.
type Release struct {
	Dir      string
	Manifest ReleaseManifest
}

// TransactionPhase tracks atomic activation/rollback progress in S/transaction.json.
type TransactionPhase string

const (
	TxPhaseIdle       TransactionPhase = ""
	TxPhaseSwitching  TransactionPhase = "switching"
	TxPhaseVerifying  TransactionPhase = "verifying"
	TxPhaseCommitted  TransactionPhase = "committed"
	TxPhaseRecovering TransactionPhase = "recovering"
	TxPhaseNeedsHelp  TransactionPhase = "needs_attention"
)

type Transaction struct {
	OldID     string           `json:"oldId,omitempty"`
	NewID     string           `json:"newId"`
	Phase     TransactionPhase `json:"phase"`
	UpdatedAt time.Time        `json:"updatedAt"`
	LastError string           `json:"lastError,omitempty"`
}

// QuarantineList tracks failed release pairs to avoid repeated auto-upgrade loops.
type QuarantineList struct {
	FailedPairs map[string]string `json:"failedPairs"`
}

func PairKey(p PairSpec) string {
	return p.LitePaseoVersion + "+" + p.PaseoCLIVersion
}

func IsQuarantined(paths platform.Paths, pair PairSpec) (bool, string) {
	var q QuarantineList
	if err := platform.ReadJSON(paths.QuarantinePath(), &q); err != nil {
		return false, ""
	}
	reason, ok := q.FailedPairs[PairKey(pair)]
	return ok, reason
}

func MarkQuarantined(paths platform.Paths, pair PairSpec, reason string) {
	var q QuarantineList
	_ = platform.ReadJSON(paths.QuarantinePath(), &q)
	if q.FailedPairs == nil {
		q.FailedPairs = map[string]string{}
	}
	q.FailedPairs[PairKey(pair)] = reason
	_ = platform.WriteJSONAtomic(paths.QuarantinePath(), q)
}

func ClearQuarantine(paths platform.Paths, pair PairSpec) {
	var q QuarantineList
	if err := platform.ReadJSON(paths.QuarantinePath(), &q); err != nil {
		return
	}
	delete(q.FailedPairs, PairKey(pair))
	_ = platform.WriteJSONAtomic(paths.QuarantinePath(), q)
}

// ResolvePointer reads D/current or D/previous safely, ensuring it resolves inside D/releases/.
func ResolvePointer(paths platform.Paths, linkPath string) (*Release, error) {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return nil, err
	}
	abs := target
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(filepath.Dir(linkPath), target)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	releasesRoot, err := filepath.EvalSymlinks(paths.ReleasesDir())
	if err != nil {
		releasesRoot = filepath.Clean(paths.ReleasesDir())
	}
	if !strings.HasPrefix(resolved, releasesRoot+string(os.PathSeparator)) {
		return nil, fmt.Errorf("release symlink %s escapes %s", linkPath, releasesRoot)
	}
	return LoadReleaseDir(resolved)
}

func LoadReleaseDir(dir string) (*Release, error) {
	var m ReleaseManifest
	if err := platform.ReadJSON(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return nil, fmt.Errorf("read manifest in %s: %w", dir, err)
	}
	if m.ID == "" || m.LitePaseoEntry == "" || m.PaseoCLIEntry == "" {
		return nil, fmt.Errorf("incomplete manifest in %s", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, m.LitePaseoEntry)); err != nil {
		return nil, fmt.Errorf("missing litepaseo entry in %s: %w", dir, err)
	}
	if _, err := os.Stat(filepath.Join(dir, m.PaseoCLIEntry)); err != nil {
		return nil, fmt.Errorf("missing paseo entry in %s: %w", dir, err)
	}
	return &Release{Dir: dir, Manifest: m}, nil
}

// FindStagedRelease looks for a verified release matching pair under D/releases/.
func FindStagedRelease(paths platform.Paths, pair PairSpec) (*Release, error) {
	entries, err := os.ReadDir(paths.ReleasesDir())
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		rel, err := LoadReleaseDir(filepath.Join(paths.ReleasesDir(), e.Name()))
		if err != nil {
			continue
		}
		if rel.Manifest.Pair.Equal(pair) {
			return rel, nil
		}
	}
	return nil, os.ErrNotExist
}

// StageRelease installs the exact (litepaseo, @getpaseo/cli) pair into a fresh private directory
// under D/releases/<id>/ without touching live services or user data.
func StageRelease(ctx context.Context, paths platform.Paths, node NodeRuntime, pair PairSpec, registryURL string, onProgress func(ProgressEvent)) (*Release, error) {
	if err := paths.EnsureBaseDirs(); err != nil {
		return nil, err
	}
	if registryURL == "" {
		registryURL = DefaultRegistryURL
	}

	// Reuse an already verified staged release for this exact pair if present.
	if existing, err := FindStagedRelease(paths, pair); err == nil {
		return existing, nil
	}

	id := randomReleaseID()
	stageDir, err := os.MkdirTemp(paths.ReleasesDir(), ".stage-*")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(stageDir)
		}
	}()

	pkgJSON := map[string]any{
		"name":    "litepaseo-desktop-release",
		"private": true,
		"dependencies": map[string]string{
			"litepaseo":     pair.LitePaseoVersion,
			"@getpaseo/cli": pair.PaseoCLIVersion,
		},
	}
	if err := platform.WriteJSONAtomic(filepath.Join(stageDir, "package.json"), pkgJSON); err != nil {
		return nil, err
	}

	npmEnv := platform.SanitizedServiceEnv(
		os.Environ(),
		platform.PrependPATH(os.Getenv("PATH"), node.BinDir),
		map[string]string{
			"npm_config_cache":           paths.NPMCacheDir(),
			"npm_config_registry":        registryURL,
			"npm_config_audit":           "false",
			"npm_config_fund":            "false",
			"npm_config_update_notifier": "false",
		},
	)

	opStart := time.Now()
	var completed []string
	var lastEmit time.Time
	emit := func(force bool, step int, label, detail string, pct float32, indeterminate bool) {
		if onProgress == nil {
			return
		}
		now := time.Now()
		if !force && !lastEmit.IsZero() && now.Sub(lastEmit) < 100*time.Millisecond {
			return
		}
		lastEmit = now
		onProgress(ProgressEvent{
			StepIndex:     step,
			StepTotal:     4,
			StepLabel:     label,
			Detail:        detail,
			Percent:       pct,
			Indeterminate: indeterminate,
			Elapsed:       now.Sub(opStart),
			Completed:     append([]string(nil), completed...),
		})
	}

	// Step 1/4: Resolve lockfile
	step1Start := time.Now()
	var resolvedCount int
	var lastResolvedPkg string
	emitLockfile := func(force bool) {
		pct := float32(2.0 + 18.0*(1.0-math.Exp(-float64(resolvedCount)/180.0)))
		detail := fmt.Sprintf("Querying npm metadata for LitePaseo %s + Paseo %s...", pair.LitePaseoVersion, pair.PaseoCLIVersion)
		if resolvedCount > 0 {
			if lastResolvedPkg != "" {
				detail = fmt.Sprintf("%d packages checked · %s", resolvedCount, lastResolvedPkg)
			} else {
				detail = fmt.Sprintf("%d packages checked", resolvedCount)
			}
		}
		emit(force, 1, "Resolving dependencies", detail, pct, false)
	}
	emitLockfile(true)

	if err := runNPMStreaming(
		ctx,
		stageDir,
		node.NPMPath,
		npmEnv,
		[]string{"install", "--package-lock-only", "--ignore-scripts", "--no-audit", "--no-fund", "--loglevel=http"},
		func(line string) {
			if pkg, ok := parseLockfileProgressLine(line); ok {
				resolvedCount++
				if pkg != "" {
					lastResolvedPkg = pkg
				}
				emitLockfile(false)
			}
		},
		func() {
			emitLockfile(true)
		},
	); err != nil {
		return nil, fmt.Errorf("npm lockfile resolution failed: %w", err)
	}

	lockBytes, err := os.ReadFile(filepath.Join(stageDir, "package-lock.json"))
	if err != nil {
		return nil, fmt.Errorf("read package-lock.json: %w", err)
	}
	lockHashBytes := sha256.Sum256(lockBytes)
	lockHash := hex.EncodeToString(lockHashBytes[:])
	expectedPkgs := countLockfilePackages(lockBytes, runtime.GOOS, runtime.GOARCH)
	step1Dur := time.Since(step1Start)
	if expectedPkgs > 0 {
		completed = append(completed, fmt.Sprintf("Resolved lockfile (%d packages · %s)", expectedPkgs, FormatDuration(step1Dur)))
	} else {
		completed = append(completed, fmt.Sprintf("Resolved lockfile (%s)", FormatDuration(step1Dur)))
	}

	// Step 2/4 & 3/4: Download/unpack packages and run install scripts via npm ci --prefer-offline
	step2Start := time.Now()
	var step3Start time.Time
	var fetchedCount, cachedCount int
	var lastPkg string
	inScripts := false
	activeScripts := map[string]string{}
	var doneScripts int
	var lastScript string

	emitCI := func(force bool) {
		if inScripts {
			pct := float32(82.0 + math.Min(10.0, float64(doneScripts)*2.5))
			activeLabel := lastScript
			if len(activeScripts) > 0 {
				// Pick a deterministic running script label to display.
				keys := make([]string, 0, len(activeScripts))
				for k := range activeScripts {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				activeLabel = activeScripts[keys[0]]
			}
			var detail string
			switch {
			case activeLabel != "" && len(activeScripts) > 1:
				detail = fmt.Sprintf("%s (+%d more) · %d finished", activeLabel, len(activeScripts)-1, doneScripts)
			case activeLabel != "":
				detail = fmt.Sprintf("%s · %d finished", activeLabel, doneScripts)
			default:
				detail = fmt.Sprintf("Finalizing install scripts (%d finished)...", doneScripts)
			}
			emit(force, 3, "Running native install scripts", detail, pct, false)
			return
		}

		donePkgs := fetchedCount + cachedCount
		var pct float32 = 22
		if expectedPkgs > 0 {
			frac := float64(donePkgs) / float64(expectedPkgs)
			if frac > 1 {
				frac = 1
			}
			pct = float32(22.0 + frac*58.0)
		} else if donePkgs > 0 {
			pct = float32(22.0 + 55.0*(1.0-math.Exp(-float64(donePkgs)/250.0)))
		}

		var detail string
		if donePkgs == 0 {
			if expectedPkgs > 0 {
				detail = fmt.Sprintf("Preparing %d packages...", expectedPkgs)
			} else {
				detail = fmt.Sprintf("Installing LitePaseo %s + Paseo %s...", pair.LitePaseoVersion, pair.PaseoCLIVersion)
			}
		} else {
			countPart := fmt.Sprintf("%d packages", donePkgs)
			if expectedPkgs > 0 {
				shown := min(donePkgs, expectedPkgs)
				countPart = fmt.Sprintf("%d / %d packages", shown, expectedPkgs)
			}
			sourcePart := fmt.Sprintf("%d downloaded, %d cached", fetchedCount, cachedCount)
			if lastPkg != "" {
				detail = fmt.Sprintf("%s (%s) · %s", countPart, sourcePart, lastPkg)
			} else {
				detail = fmt.Sprintf("%s (%s)", countPart, sourcePart)
			}
		}
		emit(force, 2, "Downloading & unpacking packages", detail, pct, false)
	}
	emitCI(true)

	if err := runNPMStreaming(
		ctx,
		stageDir,
		node.NPMPath,
		npmEnv,
		[]string{"ci", "--prefer-offline", "--no-audit", "--no-fund", "--loglevel=info"},
		func(line string) {
			ev := parseCIProgressLine(line)
			switch ev.Kind {
			case ciLineCacheHit:
				cachedCount++
				if ev.Package != "" {
					lastPkg = ev.Package
				}
				emitCI(false)
			case ciLineFetch:
				fetchedCount++
				if ev.Package != "" {
					lastPkg = ev.Package
				}
				emitCI(false)
			case ciLineScriptStart:
				if !inScripts {
					inScripts = true
					step3Start = time.Now()
					donePkgs := max(fetchedCount+cachedCount, expectedPkgs)
					completed = append(completed, fmt.Sprintf("Unpacked %d packages (%d downloaded, %d cached · %s)",
						donePkgs, fetchedCount, cachedCount, FormatDuration(step3Start.Sub(step2Start))))
				}
				activeScripts[ev.ScriptKey] = ev.ScriptLabel
				lastScript = ev.ScriptLabel
				emitCI(true)
			case ciLineScriptDone:
				delete(activeScripts, ev.ScriptKey)
				doneScripts++
				emitCI(true)
			}
		},
		func() {
			emitCI(true)
		},
	); err != nil {
		return nil, fmt.Errorf("npm ci failed: %w", err)
	}

	if !inScripts {
		donePkgs := max(fetchedCount+cachedCount, expectedPkgs)
		completed = append(completed, fmt.Sprintf("Installed %d packages (%d downloaded, %d cached · %s)",
			donePkgs, fetchedCount, cachedCount, FormatDuration(time.Since(step2Start))))
	} else {
		completed = append(completed, fmt.Sprintf("Ran %d install scripts (%s)", doneScripts, FormatDuration(time.Since(step3Start))))
	}

	// Step 4/4: Verify installed versions and binaries
	step4Start := time.Now()
	emit(true, 4, "Verifying staged binaries", fmt.Sprintf("Checking litepaseo %s & paseo %s...", pair.LitePaseoVersion, pair.PaseoCLIVersion), 95, false)

	// Verify installed package versions and resolve entry JS paths.
	lpEntry, lpVer, err := resolvePackageBin(stageDir, "litepaseo", "litepaseo")
	if err != nil {
		return nil, err
	}
	if lpVer != pair.LitePaseoVersion {
		return nil, fmt.Errorf("installed litepaseo version %q != expected %q", lpVer, pair.LitePaseoVersion)
	}

	cliEntry, cliVer, err := resolvePackageBin(stageDir, "@getpaseo/cli", "paseo")
	if err != nil {
		return nil, err
	}
	if cliVer != pair.PaseoCLIVersion {
		return nil, fmt.Errorf("installed @getpaseo/cli version %q != expected %q", cliVer, pair.PaseoCLIVersion)
	}

	// Verify binaries respond to --version cleanly in an isolated temp home.
	if err := smokeTestStagedBinaries(ctx, stageDir, node, lpEntry, cliEntry); err != nil {
		return nil, err
	}

	finalDir := filepath.Join(paths.ReleasesDir(), id)
	manifest := ReleaseManifest{
		ID:             id,
		Pair:           pair,
		Platform:       runtime.GOOS + "/" + runtime.GOARCH,
		NodePath:       node.NodePath,
		NodeVersion:    node.Version,
		LitePaseoEntry: lpEntry,
		PaseoCLIEntry:  cliEntry,
		LockfileSHA256: lockHash,
		CreatedAt:      time.Now().UTC(),
	}
	if err := platform.WriteJSONAtomic(filepath.Join(stageDir, "manifest.json"), manifest); err != nil {
		return nil, err
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		return nil, fmt.Errorf("promote staged release: %w", err)
	}
	_ = platform.SyncDir(paths.ReleasesDir())
	cleanup = false

	completed = append(completed, fmt.Sprintf("Verified staged binaries (%s)", FormatDuration(time.Since(step4Start))))
	emit(true, 4, "Staged & verified", fmt.Sprintf("LitePaseo %s + Paseo %s ready (%s)", pair.LitePaseoVersion, pair.PaseoCLIVersion, FormatDuration(time.Since(opStart))), 100, false)

	return &Release{Dir: finalDir, Manifest: manifest}, nil
}

func runNPMStreaming(
	ctx context.Context,
	dir, npmPath string,
	env []string,
	args []string,
	onLine func(string),
	onTick func(),
) error {
	cmd := exec.CommandContext(ctx, npmPath, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = nil

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}

	var cbMu sync.Mutex
	var tail []string
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for scanner.Scan() {
			line := scanner.Text()
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			cbMu.Lock()
			if len(tail) >= 20 {
				tail = append(tail[1:], trimmed)
			} else {
				tail = append(tail, trimmed)
			}
			if onLine != nil {
				onLine(trimmed)
			}
			cbMu.Unlock()
		}
	}()

	stopTicker := make(chan struct{})
	tickerDone := make(chan struct{})
	go func() {
		defer close(tickerDone)
		if onTick == nil {
			return
		}
		tk := time.NewTicker(time.Second)
		defer tk.Stop()
		for {
			select {
			case <-stopTicker:
				return
			case <-tk.C:
				cbMu.Lock()
				onTick()
				cbMu.Unlock()
			}
		}
	}()

	waitErr := cmd.Wait()
	_ = pw.Close()
	<-scanDone
	_ = pr.Close()
	close(stopTicker)
	<-tickerDone

	if waitErr != nil {
		msg := strings.TrimSpace(strings.Join(tail, "\n"))
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("%w: %s", waitErr, msg)
	}
	return nil
}

func parseLockfileProgressLine(line string) (pkg string, ok bool) {
	if !strings.HasPrefix(line, "npm http ") {
		return "", false
	}
	for _, field := range strings.Fields(line) {
		if strings.HasPrefix(field, "https://") || strings.HasPrefix(field, "http://") {
			return extractPackageFromRegistryURL(field), true
		}
		if idx := strings.Index(field, "@https://"); idx > 0 {
			return field[:idx], true
		}
		if idx := strings.Index(field, "@http://"); idx > 0 {
			return field[:idx], true
		}
	}
	return "", true
}

type ciLineKind uint8

const (
	ciLineOther ciLineKind = iota
	ciLineCacheHit
	ciLineFetch
	ciLineScriptStart
	ciLineScriptDone
)

type ciProgressLine struct {
	Kind        ciLineKind
	Package     string
	ScriptKey   string
	ScriptLabel string
}

func parseCIProgressLine(line string) ciProgressLine {
	if rest, ok := strings.CutPrefix(line, "npm http cache "); ok {
		pkg := ""
		if idx := strings.Index(rest, "@http"); idx > 0 {
			pkg = rest[:idx]
		} else {
			for _, f := range strings.Fields(rest) {
				if strings.HasPrefix(f, "https://") || strings.HasPrefix(f, "http://") {
					pkg = extractPackageFromRegistryURL(f)
					break
				}
			}
		}
		return ciProgressLine{Kind: ciLineCacheHit, Package: pkg}
	}
	if strings.HasPrefix(line, "npm http fetch ") {
		pkg := ""
		for _, f := range strings.Fields(line) {
			if strings.HasPrefix(f, "https://") || strings.HasPrefix(f, "http://") {
				pkg = extractPackageFromRegistryURL(f)
				break
			}
		}
		return ciProgressLine{Kind: ciLineFetch, Package: pkg}
	}
	if rest, ok := strings.CutPrefix(line, "npm info run "); ok {
		fields := strings.Fields(rest)
		if len(fields) >= 2 {
			pkgVer := fields[0]
			script := fields[1]
			key := pkgVer + " " + script
			label := fmt.Sprintf("%s (%s)", pkgVer, script)
			if strings.Contains(rest, "{ code:") {
				return ciProgressLine{Kind: ciLineScriptDone, ScriptKey: key, ScriptLabel: label}
			}
			return ciProgressLine{Kind: ciLineScriptStart, ScriptKey: key, ScriptLabel: label}
		}
	}
	return ciProgressLine{Kind: ciLineOther}
}

// countLockfilePackages estimates the number of packages npm ci will install on
// the current OS/arch by filtering package-lock.json entries with os/cpu constraints.
func countLockfilePackages(lockBytes []byte, goos, goarch string) int {
	var raw struct {
		Packages map[string]struct {
			OS  []string `json:"os"`
			CPU []string `json:"cpu"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(lockBytes, &raw); err != nil || len(raw.Packages) == 0 {
		return 0
	}
	npmOS := goos
	if npmOS == "windows" {
		npmOS = "win32"
	}
	npmCPU := goarch
	if npmCPU == "amd64" {
		npmCPU = "x64"
	}
	count := 0
	for k, entry := range raw.Packages {
		if k == "" {
			continue
		}
		if !matchesNPMConstraint(entry.OS, npmOS) || !matchesNPMConstraint(entry.CPU, npmCPU) {
			continue
		}
		count++
	}
	return count
}

func matchesNPMConstraint(constraints []string, target string) bool {
	if len(constraints) == 0 {
		return true
	}
	hasPositive := false
	matchedPositive := false
	for _, c := range constraints {
		if strings.HasPrefix(c, "!") {
			if strings.TrimPrefix(c, "!") == target {
				return false
			}
			continue
		}
		hasPositive = true
		if c == target {
			matchedPositive = true
		}
	}
	if hasPositive {
		return matchedPositive
	}
	return true
}

func resolvePackageBin(releaseDir, pkgName, binKey string) (relPath string, version string, err error) {
	pkgDir := filepath.Join(releaseDir, "node_modules", filepath.FromSlash(pkgName))
	var raw struct {
		Version string          `json:"version"`
		Bin     json.RawMessage `json:"bin"`
	}
	if err := platform.ReadJSON(filepath.Join(pkgDir, "package.json"), &raw); err != nil {
		return "", "", fmt.Errorf("read %s package.json: %w", pkgName, err)
	}
	var binRel string
	var strBin string
	if err := json.Unmarshal(raw.Bin, &strBin); err == nil && strBin != "" {
		binRel = strBin
	} else {
		var mapBin map[string]string
		if err := json.Unmarshal(raw.Bin, &mapBin); err == nil {
			binRel = mapBin[binKey]
		}
	}
	if binRel == "" {
		return "", "", fmt.Errorf("package %s has no %q bin entry", pkgName, binKey)
	}
	full := filepath.Join(pkgDir, filepath.FromSlash(binRel))
	if _, err := os.Stat(full); err != nil {
		return "", "", fmt.Errorf("package %s bin missing at %s: %w", pkgName, full, err)
	}
	rel, err := filepath.Rel(releaseDir, full)
	if err != nil {
		return "", "", err
	}
	return rel, raw.Version, nil
}

func smokeTestStagedBinaries(ctx context.Context, releaseDir string, node NodeRuntime, lpEntry, cliEntry string) error {
	tmpHome, err := os.MkdirTemp("", "lp-smoke-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpHome)

	env := platform.SanitizedServiceEnv(
		os.Environ(),
		platform.PrependPATH(os.Getenv("PATH"), node.BinDir, filepath.Join(releaseDir, "node_modules", ".bin")),
		map[string]string{"HOME": tmpHome},
	)

	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	for _, entry := range []string{lpEntry, cliEntry} {
		cmd := exec.CommandContext(probeCtx, node.NodePath, filepath.Join(releaseDir, entry), "--version")
		cmd.Env = env
		cmd.Stdin = nil
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("smoke test %s --version failed: %w (%s)", entry, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// SwitchCurrentPointer atomically updates D/previous (if oldID != "") and D/current -> releases/<newID>.
func SwitchCurrentPointer(paths platform.Paths, oldID, newID string) error {
	if oldID != "" && oldID != newID {
		if err := platform.AtomicSymlink(filepath.Join("releases", oldID), paths.PreviousLink()); err != nil {
			return fmt.Errorf("update previous symlink: %w", err)
		}
	}
	if err := platform.AtomicSymlink(filepath.Join("releases", newID), paths.CurrentLink()); err != nil {
		return fmt.Errorf("update current symlink: %w", err)
	}
	return nil
}

func WriteTransaction(paths platform.Paths, tx Transaction) error {
	tx.UpdatedAt = time.Now().UTC()
	return platform.WriteJSONAtomic(paths.TransactionPath(), tx)
}

func ReadTransaction(paths platform.Paths) (*Transaction, error) {
	var tx Transaction
	if err := platform.ReadJSON(paths.TransactionPath(), &tx); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &tx, nil
}

func ClearTransaction(paths platform.Paths) {
	_ = os.Remove(paths.TransactionPath())
}

// CollectUnusedReleases removes unreferenced release directories (preserving current, previous, and any keepIDs).
func CollectUnusedReleases(paths platform.Paths, keepIDs ...string) {
	keep := map[string]bool{}
	for _, id := range keepIDs {
		if id != "" {
			keep[id] = true
		}
	}
	if cur, err := ResolvePointer(paths, paths.CurrentLink()); err == nil && cur != nil {
		keep[cur.Manifest.ID] = true
	}
	if prev, err := ResolvePointer(paths, paths.PreviousLink()); err == nil && prev != nil {
		keep[prev.Manifest.ID] = true
	}

	entries, err := os.ReadDir(paths.ReleasesDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if keep[name] {
			continue
		}
		_ = os.RemoveAll(filepath.Join(paths.ReleasesDir(), name))
	}
}

func randomReleaseID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("rel-%s-%s", time.Now().UTC().Format("20060102-150405"), hex.EncodeToString(b[:4]))
}
