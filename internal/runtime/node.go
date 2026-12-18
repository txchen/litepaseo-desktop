package runtime

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/txchen/litepaseo-desktop/internal/platform"
)

const (
	PinnedNodeVersion = "24.24.0"
	MinNodeMajor      = 24
	MinNodeMinor      = 11
	MinNodePatch      = 0
)

type nodeArchiveSpec struct {
	PlatformTag string
	Filename    string
	SHA256      string
	IsTarXZ     bool
}

var pinnedNodeSpecs = map[string]nodeArchiveSpec{
	"linux/amd64": {
		PlatformTag: "linux-x64",
		Filename:    "node-v24.24.0-linux-x64.tar.xz",
		SHA256:      "e18f625c59096773a08eabc889e41a9b44a265478ca3ad36441b66f8216dde17",
		IsTarXZ:     true,
	},
	"linux/arm64": {
		PlatformTag: "linux-arm64",
		Filename:    "node-v24.24.0-linux-arm64.tar.xz",
		SHA256:      "1d72b6c0f94bed300f455af7a57c373b1b899cf6768c51176b336a200db5de31",
		IsTarXZ:     true,
	},
	"darwin/arm64": {
		PlatformTag: "darwin-arm64",
		Filename:    "node-v24.24.0-darwin-arm64.tar.gz",
		SHA256:      "a729e07b7a04780eaf657544ab0a6d6c25a64a06f835cbc4caf50d9fe4126e14",
		IsTarXZ:     false,
	},
	"darwin/amd64": {
		PlatformTag: "darwin-x64",
		Filename:    "node-v24.24.0-darwin-x64.tar.gz",
		SHA256:      "584e8ea7a28ae61bd74d550c23883026b6febf7c0def35588a0ff62128875272",
		IsTarXZ:     false,
	},
}

// NodeRuntime describes a verified Node.js + npm runtime.
type NodeRuntime struct {
	Version  string `json:"version"`
	NodePath string `json:"nodePath"`
	NPMPath  string `json:"npmPath"`
	BinDir   string `json:"binDir"`
	Managed  bool   `json:"managed"`
}

// EnsureNode locates a compatible host Node >=24.11.0 or bootstraps the pinned private Node 24 LTS.
func EnsureNode(ctx context.Context, paths platform.Paths, loginPATH string, onProgress func(ProgressEvent)) (NodeRuntime, error) {
	// 1. Reuse already-installed private Node if present and healthy (works offline).
	spec, hasSpec := pinnedNodeSpecs[runtime.GOOS+"/"+runtime.GOARCH]
	if hasSpec {
		managedDir := filepath.Join(paths.NodeDir(), "v"+PinnedNodeVersion+"-"+spec.PlatformTag)
		if rt, err := probeNodeBinDir(ctx, filepath.Join(managedDir, "bin"), true); err == nil {
			return rt, nil
		}
	}

	// 2. Probe host loginPATH for a real Node >=24.11.0 + working npm.
	if rt, err := probeHostNode(ctx, loginPATH); err == nil {
		return rt, nil
	}

	// 3. Bootstrap pinned private Node into D/node/.
	if !hasSpec {
		return NodeRuntime{}, fmt.Errorf("no private Node archive pinned for %s/%s and no compatible host Node (>=%d.%d.%d) found",
			runtime.GOOS, runtime.GOARCH, MinNodeMajor, MinNodeMinor, MinNodePatch)
	}
	return bootstrapPrivateNode(ctx, paths, spec, onProgress)
}

func probeHostNode(ctx context.Context, loginPATH string) (NodeRuntime, error) {
	for _, dir := range filepath.SplitList(loginPATH) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		nodeCandidate := filepath.Join(dir, "node")
		if info, err := os.Stat(nodeCandidate); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		resolvedNode, err := filepath.EvalSymlinks(nodeCandidate)
		if err != nil {
			resolvedNode = nodeCandidate
		}
		rt, err := probeNodeBinDir(ctx, filepath.Dir(resolvedNode), false)
		if err == nil {
			return rt, nil
		}
		// Some tool managers place npm in the shim dir alongside node; try original dir too.
		rt, err = probeNodeBinDir(ctx, dir, false)
		if err == nil {
			return rt, nil
		}
	}
	return NodeRuntime{}, fmt.Errorf("no compatible Node >= %d.%d.%d found on PATH", MinNodeMajor, MinNodeMinor, MinNodePatch)
}

func probeNodeBinDir(ctx context.Context, binDir string, managed bool) (NodeRuntime, error) {
	nodeBin := filepath.Join(binDir, "node")
	npmBin := filepath.Join(binDir, "npm")
	if _, err := os.Stat(nodeBin); err != nil {
		return NodeRuntime{}, err
	}
	if _, err := os.Stat(npmBin); err != nil {
		return NodeRuntime{}, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, nodeBin, "--version")
	out, err := cmd.Output()
	if err != nil {
		return NodeRuntime{}, fmt.Errorf("probe node --version: %w", err)
	}
	ver := strings.TrimSpace(string(out))
	if !SatisfiesMinNodeVersion(ver) {
		return NodeRuntime{}, fmt.Errorf("node %s is below minimum v%d.%d.%d", ver, MinNodeMajor, MinNodeMinor, MinNodePatch)
	}

	// Verify npm runs cleanly with this node's binDir prepended.
	npmCmd := exec.CommandContext(probeCtx, npmBin, "--version")
	npmCmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := npmCmd.Output(); err != nil {
		return NodeRuntime{}, fmt.Errorf("probe npm --version: %w", err)
	}

	return NodeRuntime{
		Version:  strings.TrimPrefix(ver, "v"),
		NodePath: nodeBin,
		NPMPath:  npmBin,
		BinDir:   binDir,
		Managed:  managed,
	}, nil
}

// SatisfiesMinNodeVersion checks whether a Node version string (e.g. "v24.11.0") is >= 24.11.0.
func SatisfiesMinNodeVersion(raw string) bool {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 3 {
		return false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	if maj != MinNodeMajor {
		return maj > MinNodeMajor
	}
	if min != MinNodeMinor {
		return min > MinNodeMinor
	}
	return pat >= MinNodePatch
}

func bootstrapPrivateNode(ctx context.Context, paths platform.Paths, spec nodeArchiveSpec, onProgress func(ProgressEvent)) (NodeRuntime, error) {
	if err := paths.EnsureBaseDirs(); err != nil {
		return NodeRuntime{}, err
	}
	destDir := filepath.Join(paths.NodeDir(), "v"+PinnedNodeVersion+"-"+spec.PlatformTag)
	archivePath := filepath.Join(paths.DownloadsDir(), spec.Filename)
	rawURL := fmt.Sprintf("https://nodejs.org/dist/v%s/%s", PinnedNodeVersion, spec.Filename)

	opStart := time.Now()
	var completed []string
	emit := func(step int, label, detail string, pct float32, indeterminate bool) {
		if onProgress == nil {
			return
		}
		onProgress(ProgressEvent{
			StepIndex:     step,
			StepTotal:     3,
			StepLabel:     label,
			Detail:        detail,
			Percent:       pct,
			Indeterminate: indeterminate,
			Elapsed:       time.Since(opStart),
			Completed:     append([]string(nil), completed...),
		})
	}

	needDownload := true
	if verifyFileSHA256(archivePath, spec.SHA256) == nil {
		needDownload = false
		completed = append(completed, fmt.Sprintf("Reused cached Node.js v%s archive", PinnedNodeVersion))
	}
	if needDownload {
		stepStart := time.Now()
		emit(1, fmt.Sprintf("Downloading Node.js v%s", PinnedNodeVersion), fmt.Sprintf("Connecting to nodejs.org (%s)...", spec.PlatformTag), 0, true)
		var lastReport time.Time
		if err := downloadFileVerified(ctx, rawURL, archivePath, spec.SHA256, func(readBytes, totalBytes int64) {
			now := time.Now()
			if !lastReport.IsZero() && now.Sub(lastReport) < 120*time.Millisecond && (totalBytes <= 0 || readBytes < totalBytes) {
				return
			}
			lastReport = now
			elapsedSec := now.Sub(stepStart).Seconds()
			speed := ""
			if elapsedSec > 0.2 {
				speed = fmt.Sprintf(" · %s/s", FormatBytes(int64(float64(readBytes)/elapsedSec)))
			}
			if totalBytes > 0 {
				frac := float64(readBytes) / float64(totalBytes)
				if frac > 1 {
					frac = 1
				}
				pct := float32(frac * 70.0)
				detail := fmt.Sprintf("%s / %s (%.0f%%)%s", FormatBytes(readBytes), FormatBytes(totalBytes), frac*100, speed)
				emit(1, fmt.Sprintf("Downloading Node.js v%s", PinnedNodeVersion), detail, pct, false)
			} else {
				detail := fmt.Sprintf("%s downloaded%s", FormatBytes(readBytes), speed)
				emit(1, fmt.Sprintf("Downloading Node.js v%s", PinnedNodeVersion), detail, 35, true)
			}
		}); err != nil {
			return NodeRuntime{}, fmt.Errorf("download Node.js v%s: %w", PinnedNodeVersion, err)
		}
		completed = append(completed, fmt.Sprintf("Downloaded & verified Node.js v%s (%s)", PinnedNodeVersion, FormatDuration(time.Since(stepStart))))
	}

	extractStart := time.Now()
	emit(2, fmt.Sprintf("Extracting Node.js v%s", PinnedNodeVersion), fmt.Sprintf("Unpacking %s...", spec.Filename), 75, false)

	stageDir, err := os.MkdirTemp(paths.NodeDir(), ".stage-node-*")
	if err != nil {
		return NodeRuntime{}, err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	if spec.IsTarXZ {
		if err := extractTarXZValidated(ctx, archivePath, stageDir); err != nil {
			return NodeRuntime{}, err
		}
	} else {
		if err := extractTarGZValidated(archivePath, stageDir); err != nil {
			return NodeRuntime{}, err
		}
	}
	completed = append(completed, fmt.Sprintf("Extracted Node.js v%s (%s)", PinnedNodeVersion, FormatDuration(time.Since(extractStart))))

	// Official Node archives unpack a single top-level directory: node-v<V>-<platform>
	topDir := filepath.Join(stageDir, strings.TrimSuffix(strings.TrimSuffix(spec.Filename, ".tar.xz"), ".tar.gz"))
	if _, err := os.Stat(filepath.Join(topDir, "bin", "node")); err != nil {
		return NodeRuntime{}, fmt.Errorf("unexpected Node archive layout: missing bin/node")
	}

	emit(3, fmt.Sprintf("Verifying Node.js v%s", PinnedNodeVersion), "Checking node and npm binaries...", 94, false)

	// Probe extracted Node before promoting.
	if _, err := probeNodeBinDir(ctx, filepath.Join(topDir, "bin"), true); err != nil {
		return NodeRuntime{}, fmt.Errorf("extracted Node failed verification: %w", err)
	}

	_ = os.RemoveAll(destDir)
	if err := os.Rename(topDir, destDir); err != nil {
		return NodeRuntime{}, fmt.Errorf("promote Node runtime: %w", err)
	}
	_ = platform.SyncDir(paths.NodeDir())
	_ = os.RemoveAll(stageDir)
	cleanupStage = false

	return probeNodeBinDir(ctx, filepath.Join(destDir, "bin"), true)
}

type progressReader struct {
	r        io.Reader
	total    int64
	read     int64
	onUpdate func(readBytes, totalBytes int64)
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.r.Read(p)
	if n > 0 {
		pr.read += int64(n)
		if pr.onUpdate != nil {
			pr.onUpdate(pr.read, pr.total)
		}
	}
	return n, err
}

func downloadFileVerified(ctx context.Context, url, destPath, expectedSHA256 string, onBytes func(readBytes, totalBytes int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	tmp, err := os.CreateTemp(filepath.Dir(destPath), ".dl-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	// Cap archive size at 128 MiB as safety limit.
	const maxBytes = 128 << 20
	var src io.Reader = io.LimitReader(resp.Body, maxBytes+1)
	if onBytes != nil {
		src = &progressReader{r: src, total: resp.ContentLength, onUpdate: onBytes}
	}
	if _, err := io.Copy(io.MultiWriter(tmp, h), src); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expectedSHA256) {
		return fmt.Errorf("SHA-256 mismatch: got %s, want %s", got, expectedSHA256)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func verifyFileSHA256(path, expected string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("checksum mismatch")
	}
	return nil
}

func extractTarGZValidated(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	cleanDest := filepath.Clean(destDir)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		target, err := safeJoin(cleanDest, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)&0o755|0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := validateSymlinkTarget(cleanDest, target, hdr.Linkname); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}
		case tar.TypeXHeader, tar.TypeXGlobalHeader:
			continue
		default:
			return fmt.Errorf("disallowed tar entry type %v for %s", hdr.Typeflag, hdr.Name)
		}
	}
	return nil
}

func extractTarXZValidated(ctx context.Context, archivePath, destDir string) error {
	// List archive entries first and reject any escaping paths before extracting.
	listCmd := exec.CommandContext(ctx, "tar", "-tJf", archivePath)
	out, err := listCmd.Output()
	if err != nil {
		return fmt.Errorf("inspect tar.xz archive: %w", err)
	}
	cleanDest := filepath.Clean(destDir)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, err := safeJoin(cleanDest, line); err != nil {
			return err
		}
	}
	extractCmd := exec.CommandContext(ctx, "tar", "-xJf", archivePath, "-C", destDir, "--no-same-owner")
	if b, err := extractCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("extract tar.xz archive: %w (%s)", err, strings.TrimSpace(string(b)))
	}
	return nil
}

func safeJoin(base, rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("archive contains absolute path %q", rel)
	}
	target := filepath.Clean(filepath.Join(base, rel))
	if target != base && !strings.HasPrefix(target, base+string(os.PathSeparator)) {
		return "", fmt.Errorf("archive path escapes destination: %q", rel)
	}
	return target, nil
}

func validateSymlinkTarget(base, linkPath, linkTarget string) error {
	if filepath.IsAbs(linkTarget) {
		return fmt.Errorf("archive contains absolute symlink %q -> %q", linkPath, linkTarget)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), linkTarget))
	if resolved != base && !strings.HasPrefix(resolved, base+string(os.PathSeparator)) {
		return fmt.Errorf("archive symlink escapes destination: %q -> %q", linkPath, linkTarget)
	}
	return nil
}
