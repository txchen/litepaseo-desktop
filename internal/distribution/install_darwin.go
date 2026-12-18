//go:build darwin

package distribution

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/txchen/litepaseo-desktop/internal/platform"
)

const macAppBundleName = "LitePaseo Desktop.app"

// InstallUserSpace installs LitePaseo Desktop into ~/Applications/LitePaseo Desktop.app (zero sudo).
func InstallUserSpace(paths platform.Paths, srcBinary, version string) error {
	if os.Geteuid() == 0 {
		return errors.New("refusing to install as root; run as your regular macOS user")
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

	appsDir := filepath.Join(paths.Home, "Applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		return err
	}

	bundleDir := filepath.Join(appsDir, macAppBundleName)
	macosDir := filepath.Join(bundleDir, "Contents", "MacOS")
	resDir := filepath.Join(bundleDir, "Contents", "Resources")
	if err := os.MkdirAll(macosDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		return err
	}

	destBin := filepath.Join(macosDir, "litepaseo-desktop")
	if srcAbs != destBin {
		if err := copyFileAtomic(srcAbs, destBin, 0o755); err != nil {
			return fmt.Errorf("install binary to %s: %w", destBin, err)
		}
	}

	icnsBytes, err := RenderAppIconICNS()
	if err != nil {
		return err
	}
	if err := platform.WriteFileAtomic(filepath.Join(resDir, "AppIcon.icns"), icnsBytes, 0o644); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(resDir, "AppIcon.png"))

	if version == "" {
		version = "0.1.5"
	}
	plist := FormatMacInfoPlist(version)
	if err := platform.WriteFileAtomic(filepath.Join(bundleDir, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		return err
	}

	// Best-effort clear quarantine and apply a free local ad-hoc signature for Apple Silicon.
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", bundleDir).Run()
	_ = exec.Command("codesign", "--force", "--deep", "--sign", "-", bundleDir).Run()
	return nil
}

// UninstallUserSpace removes ~/Applications/LitePaseo Desktop.app, preserving user data.
func UninstallUserSpace(paths platform.Paths) error {
	if os.Geteuid() == 0 {
		return errors.New("refusing to uninstall as root")
	}
	return os.RemoveAll(filepath.Join(paths.Home, "Applications", macAppBundleName))
}

func FormatMacInfoPlist(version string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleDisplayName</key>
	<string>LitePaseo Desktop</string>
	<key>CFBundleExecutable</key>
	<string>litepaseo-desktop</string>
	<key>CFBundleIconFile</key>
	<string>AppIcon</string>
	<key>CFBundleIdentifier</key>
	<string>dev.litepaseo.desktop</string>
	<key>CFBundleName</key>
	<string>LitePaseo Desktop</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>%s</string>
	<key>CFBundleVersion</key>
	<string>%s</string>
	<key>LSMinimumSystemVersion</key>
	<string>13.0</string>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
`, version, version)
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
