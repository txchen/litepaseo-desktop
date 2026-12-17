package browser

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Launcher opens LitePaseo in a standalone Chromium-based --app window using the user's
// existing browser profile, falling back to the system default browser.
type Launcher struct {
	mu           sync.Mutex
	lastOpenTime time.Time
	customPath   string
	loginPATH    string
	fallbackOpen func(string) error
}

func NewLauncher(customPath, loginPATH string, fallbackOpen func(string) error) *Launcher {
	return &Launcher{
		customPath:   strings.TrimSpace(customPath),
		loginPATH:    loginPATH,
		fallbackOpen: fallbackOpen,
	}
}

// OpenAppWindow opens targetURL in a standalone --app browser window (or falls back to default browser).
// Returns the mode used ("app" or "default") and browser name.
func (l *Launcher) OpenAppWindow(targetURL string) (mode string, browserName string, err error) {
	l.mu.Lock()
	if time.Since(l.lastOpenTime) < 600*time.Millisecond {
		l.mu.Unlock()
		return "coalesced", "", nil
	}
	l.lastOpenTime = time.Now()
	l.mu.Unlock()

	if bin := l.discoverAppBrowser(); bin != "" {
		cmd := exec.Command(bin, "--app="+targetURL)
		cmd.Env = os.Environ()
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return "app", filepath.Base(bin), nil
		}
	}

	if err := l.OpenDefaultBrowser(targetURL); err != nil {
		return "default", "", err
	}
	return "default", "default browser", nil
}

// OpenDefaultBrowser opens targetURL using the desktop environment's default browser.
func (l *Launcher) OpenDefaultBrowser(targetURL string) error {
	if l.fallbackOpen != nil {
		return l.fallbackOpen(targetURL)
	}
	return openDefaultURLPlatform(targetURL)
}

func (l *Launcher) discoverAppBrowser() string {
	if l.customPath != "" && filepath.IsAbs(l.customPath) {
		if info, err := os.Stat(l.customPath); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return l.customPath
		}
	}
	return discoverPlatformAppBrowser(l.loginPATH)
}

func findExecutableInPATH(names []string, pathEnv string) string {
	dirs := filepath.SplitList(pathEnv)
	for _, name := range names {
		for _, dir := range dirs {
			if dir == "" || !filepath.IsAbs(dir) {
				continue
			}
			full := filepath.Join(dir, name)
			if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return full
			}
		}
	}
	return ""
}

func FormatLaunchURL(baseURL, ticket string) string {
	if ticket == "" {
		return baseURL
	}
	return fmt.Sprintf("%s/#local-ticket=%s", strings.TrimRight(baseURL, "/"), ticket)
}
