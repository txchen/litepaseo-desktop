//go:build linux

package browser

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

var linuxAppBrowsers = []string{
	"google-chrome-stable",
	"google-chrome",
	"chromium",
	"chromium-browser",
	"brave-browser",
	"microsoft-edge-stable",
	"microsoft-edge",
}

var linuxStaticBrowserPaths = []string{
	"/usr/bin/google-chrome-stable",
	"/usr/bin/google-chrome",
	"/opt/google/chrome/google-chrome",
	"/usr/bin/chromium",
	"/usr/bin/chromium-browser",
	"/usr/bin/brave-browser",
	"/usr/bin/microsoft-edge-stable",
	"/usr/bin/microsoft-edge",
}

var linuxFlatpakBrowserIDs = []string{
	"com.google.Chrome",
	"org.chromium.Chromium",
	"com.brave.Browser",
	"com.microsoft.Edge",
	"io.github.ungoogled_software.ungoogled_chromium",
}

func launchPlatformAppBrowser(customPath, loginPATH, _ string, targetURL string) (string, error) {
	bin, prefixArgs := discoverPlatformAppBrowser(customPath, loginPATH)
	if bin == "" {
		return "", errors.New("no Chromium-based browser found")
	}
	args := append(append([]string{}, prefixArgs...), "--app="+targetURL)
	cmd := exec.Command(bin, args...)
	cmd.Env = os.Environ()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go func() { _ = cmd.Wait() }()
	name := filepath.Base(bin)
	if len(prefixArgs) > 0 {
		name = prefixArgs[len(prefixArgs)-1]
	}
	return name, nil
}

func discoverPlatformAppBrowser(customPath, loginPATH string) (string, []string) {
	if customPath != "" && filepath.IsAbs(customPath) && isExecutableFile(customPath) {
		return customPath, nil
	}

	// 1. Native Chromium-family binaries on login PATH.
	if bin := findExecutableInPATH(linuxAppBrowsers, loginPATH); bin != "" {
		return bin, nil
	}

	// 2. Common native installation paths (even if missing from GUI PATH).
	for _, p := range linuxStaticBrowserPaths {
		if isExecutableFile(p) {
			return p, nil
		}
	}

	// 3. Flatpak exports (very common on Fedora Workstation, including user-space --user Flatpaks).
	var flatpakExportDirs []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		flatpakExportDirs = append(flatpakExportDirs, filepath.Join(home, ".local", "share", "flatpak", "exports", "bin"))
	}
	flatpakExportDirs = append(flatpakExportDirs, "/var/lib/flatpak/exports/bin")

	for _, id := range linuxFlatpakBrowserIDs {
		for _, dir := range flatpakExportDirs {
			candidate := filepath.Join(dir, id)
			if isExecutableFile(candidate) {
				return candidate, nil
			}
		}
	}

	// 4. Flatpak CLI fallback (in case exports bin is not populated).
	if flatpakBin, err := exec.LookPath("flatpak"); err == nil {
		for _, id := range linuxFlatpakBrowserIDs {
			if exec.Command(flatpakBin, "info", id).Run() == nil {
				return flatpakBin, []string{"run", id}
			}
		}
	}

	return "", nil
}

func isExecutableFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

func openDefaultURLPlatform(targetURL string) error {
	cmd := exec.Command("xdg-open", targetURL)
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
