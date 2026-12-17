//go:build linux

package browser

import (
	"os"
	"os/exec"
)

var linuxAppBrowsers = []string{
	"chromium",
	"chromium-browser",
	"google-chrome-stable",
	"google-chrome",
	"brave-browser",
	"microsoft-edge-stable",
	"microsoft-edge",
}

func discoverPlatformAppBrowser(loginPATH string) string {
	return findExecutableInPATH(linuxAppBrowsers, loginPATH)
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
