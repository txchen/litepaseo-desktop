//go:build darwin

package browser

import (
	"os"
	"os/exec"
	"path/filepath"
)

var macAppBrowserPaths = []string{
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	"/Applications/Chromium.app/Contents/MacOS/Chromium",
	"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
	"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
}

func discoverPlatformAppBrowser(loginPATH string) (string, []string) {
	home, _ := os.UserHomeDir()
	var candidates []string
	if home != "" {
		for _, p := range macAppBrowserPaths {
			candidates = append(candidates, filepath.Join(home, p[1:]))
		}
	}
	candidates = append(candidates, macAppBrowserPaths...)
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	if bin := findExecutableInPATH([]string{"chromium", "google-chrome", "brave", "msedge"}, loginPATH); bin != "" {
		return bin, nil
	}
	return "", nil
}

func openDefaultURLPlatform(targetURL string) error {
	cmd := exec.Command("open", targetURL)
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
