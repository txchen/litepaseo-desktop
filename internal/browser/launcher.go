package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Launcher opens LitePaseo in a standalone Chromium-based --app window,
// falling back to the system default browser.
type Launcher struct {
	mu           sync.Mutex
	lastOpenTime time.Time
	customPath   string
	loginPATH    string
	profileDir   string
	fallbackOpen func(string) error
}

func NewLauncher(customPath, loginPATH, profileDir string, fallbackOpen func(string) error) *Launcher {
	return &Launcher{
		customPath:   strings.TrimSpace(customPath),
		loginPATH:    loginPATH,
		profileDir:   strings.TrimSpace(profileDir),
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

	if name, err := launchPlatformAppBrowser(l.customPath, l.loginPATH, l.profileDir, targetURL); err == nil && name != "" {
		return "app", name, nil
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
