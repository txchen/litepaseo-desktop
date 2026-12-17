//go:build darwin

package browser

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var macAppBundles = []string{
	"/Applications/Google Chrome.app",
	"/Applications/Chromium.app",
	"/Applications/Brave Browser.app",
	"/Applications/Microsoft Edge.app",
}

// launchPlatformAppBrowser opens a standalone Chromium --app window on macOS.
// On macOS, invoking Chrome's inner binary directly while Chrome is already running silently drops --app=.
// Using `open -na <App.app> --args --user-data-dir=<profileDir> --app=<url>` launches a dedicated
// chromeless app window reliably alongside an existing Chrome session.
func launchPlatformAppBrowser(customPath, loginPATH, profileDir, targetURL string) (string, error) {
	bundle := discoverMacAppBundle(customPath)
	if bundle != "" {
		args := []string{"-na", bundle, "--args"}
		if profileDir != "" {
			_ = os.MkdirAll(profileDir, 0o700)
			args = append(args, "--user-data-dir="+profileDir)
		}
		args = append(args,
			"--no-first-run",
			"--no-default-browser-check",
			"--app="+targetURL,
		)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "open", args...)
		cmd.Env = os.Environ()
		if err := cmd.Run(); err != nil {
			return "", err
		}
		return strings.TrimSuffix(filepath.Base(bundle), ".app"), nil
	}

	// Custom binary or CLI binary fallback
	bin := ""
	if customPath != "" && filepath.IsAbs(customPath) {
		if info, err := os.Stat(customPath); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			bin = customPath
		}
	}
	if bin == "" {
		bin = findExecutableInPATH([]string{"google-chrome", "chromium", "brave", "msedge"}, loginPATH)
	}
	if bin == "" {
		return "", errors.New("no Chromium-based browser found on macOS")
	}

	var args []string
	if profileDir != "" {
		_ = os.MkdirAll(profileDir, 0o700)
		args = append(args, "--user-data-dir="+profileDir)
	}
	args = append(args, "--no-first-run", "--no-default-browser-check", "--app="+targetURL)
	cmd := exec.Command(bin, args...)
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return "", err
	}
	go func() { _ = cmd.Wait() }()
	return filepath.Base(bin), nil
}

func discoverMacAppBundle(customPath string) string {
	if customPath != "" && strings.HasSuffix(customPath, ".app") {
		if info, err := os.Stat(customPath); err == nil && info.IsDir() {
			return customPath
		}
	}
	home, _ := os.UserHomeDir()
	var candidates []string
	if home != "" {
		for _, p := range macAppBundles {
			candidates = append(candidates, filepath.Join(home, p[1:]))
		}
	}
	candidates = append(candidates, macAppBundles...)
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	return ""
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
