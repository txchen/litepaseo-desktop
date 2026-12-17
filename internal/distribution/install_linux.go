//go:build linux

package distribution

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/txchen/litepaseo-desktop/internal/platform"
)

const (
	desktopAppID    = "dev.litepaseo.desktop"
	desktopFileName = desktopAppID + ".desktop"
)

// InstallUserSpace installs the current binary into ~/.local/bin/litepaseo-desktop,
// writes the desktop entry and hicolor PNG icons strictly in user space (zero sudo).
func InstallUserSpace(paths platform.Paths, srcBinary, _ string) error {
	if os.Geteuid() == 0 {
		return errors.New("refusing to install as root; run as your regular user account (no sudo required)")
	}
	if srcBinary == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		srcBinary = exe
	}
	srcAbs, err := filepath.Abs(srcBinary)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(paths.BinDir, 0o755); err != nil {
		return err
	}
	destBin := filepath.Join(paths.BinDir, "litepaseo-desktop")

	// Copy to sibling temp and atomically rename over ~/.local/bin/litepaseo-desktop (even if upgrading).
	if srcAbs != destBin {
		if err := copyFileAtomic(srcAbs, destBin, 0o755); err != nil {
			return fmt.Errorf("install binary to %s: %w", destBin, err)
		}
	}

	dataHome := filepath.Dir(paths.DataDir)
	appsDir := filepath.Join(dataHome, "applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		return err
	}

	// Write hicolor PNG icons (48, 128, 256 px) and capture the absolute 256px icon path so GNOME
	// renders the icon immediately even when ~/.local/share/icons/hicolor lacks an index.theme cache.
	var icon256Path string
	for _, sz := range []int{48, 128, 256} {
		pngBytes, err := RenderAppIconPNG(sz)
		if err != nil {
			return err
		}
		iconDir := filepath.Join(dataHome, "icons", "hicolor", fmt.Sprintf("%dx%d", sz, sz), "apps")
		if err := os.MkdirAll(iconDir, 0o755); err != nil {
			return err
		}
		iconPath := filepath.Join(iconDir, desktopAppID+".png")
		if err := platform.WriteFileAtomic(iconPath, pngBytes, 0o644); err != nil {
			return err
		}
		if sz == 256 {
			icon256Path = iconPath
		}
	}

	// Remove older desktop filename from v0.1.0/v0.1.1 so the application menu has a single clean entry.
	_ = os.Remove(filepath.Join(appsDir, "litepaseo-desktop.desktop"))

	desktopContent := FormatDesktopEntry(destBin, icon256Path)
	desktopPath := filepath.Join(appsDir, desktopFileName)
	if err := platform.WriteFileAtomic(desktopPath, []byte(desktopContent), 0o644); err != nil {
		return err
	}

	// Best-effort refresh desktop/icon caches if tools exist on the machine.
	_ = exec.Command("update-desktop-database", appsDir).Run()
	_ = exec.Command("gtk-update-icon-cache", "-f", "-t", filepath.Join(dataHome, "icons", "hicolor")).Run()
	return nil
}

// UninstallUserSpace removes only the installed shell binary, desktop entry, and icons.
// User data (~/.paseo, ~/.litepaseo) and releases are preserved by default.
func UninstallUserSpace(paths platform.Paths) error {
	if os.Geteuid() == 0 {
		return errors.New("refusing to uninstall as root")
	}
	dataHome := filepath.Dir(paths.DataDir)
	_ = os.Remove(filepath.Join(paths.BinDir, "litepaseo-desktop"))
	_ = os.Remove(filepath.Join(dataHome, "applications", desktopFileName))
	_ = os.Remove(filepath.Join(dataHome, "applications", "litepaseo-desktop.desktop"))
	for _, sz := range []int{48, 128, 256} {
		iconDir := filepath.Join(dataHome, "icons", "hicolor", fmt.Sprintf("%dx%d", sz, sz), "apps")
		_ = os.Remove(filepath.Join(iconDir, desktopAppID+".png"))
		_ = os.Remove(filepath.Join(iconDir, "litepaseo-desktop.png"))
	}
	_ = exec.Command("update-desktop-database", filepath.Join(dataHome, "applications")).Run()
	return nil
}

// FormatDesktopEntry returns a Freedesktop-compliant .desktop file for destBin.
func FormatDesktopEntry(destBin, iconPath string) string {
	escapedExec := escapeDesktopExecArg(destBin)
	if iconPath == "" {
		iconPath = desktopAppID
	}
	return strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Version=1.0",
		"Name=LitePaseo Desktop",
		"Comment=Lightweight local desktop console for Paseo and LitePaseo",
		"Exec=" + escapedExec,
		"TryExec=" + destBin,
		"Icon=" + iconPath,
		"Terminal=false",
		"Categories=Development;",
		"StartupNotify=true",
		"StartupWMClass=" + desktopAppID,
		"",
	}, "\n")
}

func escapeDesktopExecArg(p string) string {
	if !strings.ContainsAny(p, " \t\n\"'\\$`<>~|&;*?#()") {
		return p
	}
	repl := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")
	return `"` + repl.Replace(p) + `"`
}

func copyFileAtomic(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".install-*")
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

	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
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
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	_ = platform.SyncDir(filepath.Dir(dst))
	return nil
}
