package runtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
func StageRelease(ctx context.Context, paths platform.Paths, node NodeRuntime, pair PairSpec, registryURL string, onProgress func(string)) (*Release, error) {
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
			"npm_config_cache":         paths.NPMCacheDir(),
			"npm_config_registry":      registryURL,
			"npm_config_audit":         "false",
			"npm_config_fund":          "false",
			"npm_config_update_notifier": "false",
		},
	)

	if onProgress != nil {
		onProgress(fmt.Sprintf("Resolving lockfile for LitePaseo %s + Paseo %s...", pair.LitePaseoVersion, pair.PaseoCLIVersion))
	}
	if err := runNPM(ctx, stageDir, node.NPMPath, npmEnv, "install", "--package-lock-only", "--ignore-scripts", "--no-audit", "--no-fund"); err != nil {
		return nil, fmt.Errorf("npm lockfile resolution failed: %w", err)
	}

	lockBytes, err := os.ReadFile(filepath.Join(stageDir, "package-lock.json"))
	if err != nil {
		return nil, fmt.Errorf("read package-lock.json: %w", err)
	}
	lockHashBytes := sha256.Sum256(lockBytes)
	lockHash := hex.EncodeToString(lockHashBytes[:])

	if onProgress != nil {
		onProgress(fmt.Sprintf("Installing LitePaseo %s + Paseo %s...", pair.LitePaseoVersion, pair.PaseoCLIVersion))
	}
	if err := runNPM(ctx, stageDir, node.NPMPath, npmEnv, "ci", "--no-audit", "--no-fund"); err != nil {
		return nil, fmt.Errorf("npm ci failed: %w", err)
	}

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
	if onProgress != nil {
		onProgress("Verifying staged binaries...")
	}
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

	return &Release{Dir: finalDir, Manifest: manifest}, nil
}

func runNPM(ctx context.Context, dir, npmPath string, env []string, args ...string) error {
	cmd := exec.CommandContext(ctx, npmPath, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("%w: %s", err, msg)
	}
	return nil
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
