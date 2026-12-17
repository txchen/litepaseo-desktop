package platform

import (
	"fmt"
	"os"
	"path/filepath"
)

// Paths holds all absolute user-space paths managed or inspected by LitePaseo Desktop.
type Paths struct {
	Home                string
	DataDir             string
	StateDir            string
	ConfigDir           string
	CacheDir            string
	RuntimeDir          string
	BinDir              string
	PaseoHome           string
	LitePaseoHome       string
	LegacyLitePaseoHome string
}

func (p Paths) NodeDir() string            { return filepath.Join(p.DataDir, "node") }
func (p Paths) ReleasesDir() string        { return filepath.Join(p.DataDir, "releases") }
func (p Paths) CurrentLink() string        { return filepath.Join(p.DataDir, "current") }
func (p Paths) PreviousLink() string       { return filepath.Join(p.DataDir, "previous") }
func (p Paths) InstanceLockPath() string   { return filepath.Join(p.StateDir, "instance.lock") }
func (p Paths) TransactionPath() string    { return filepath.Join(p.StateDir, "transaction.json") }
func (p Paths) QuarantinePath() string     { return filepath.Join(p.StateDir, "quarantine.json") }
func (p Paths) EventsLogPath() string      { return filepath.Join(p.StateDir, "events.log") }
func (p Paths) SettingsPath() string       { return filepath.Join(p.ConfigDir, "settings.json") }
func (p Paths) DownloadsDir() string       { return filepath.Join(p.CacheDir, "downloads") }
func (p Paths) NPMCacheDir() string        { return filepath.Join(p.CacheDir, "npm") }
func (p Paths) ActivateSocketPath() string { return filepath.Join(p.RuntimeDir, "activate.sock") }

func (p Paths) LitePaseoControlSock() string {
	return filepath.Join(p.LitePaseoHome, "control.sock")
}

func (p Paths) LitePaseoServiceLog() string {
	return filepath.Join(p.LitePaseoHome, "service.log")
}

func (p Paths) EnsureBaseDirs() error {
	dirs := []string{
		p.DataDir,
		p.NodeDir(),
		p.ReleasesDir(),
		p.StateDir,
		p.ConfigDir,
		p.CacheDir,
		p.DownloadsDir(),
		p.NPMCacheDir(),
		p.RuntimeDir,
	}
	for _, d := range dirs {
		if err := EnsurePrivateDir(d); err != nil {
			return fmt.Errorf("ensure dir %s: %w", d, err)
		}
	}
	return nil
}

func userHomeDir() (string, error) {
	if h := os.Getenv("HOME"); h != "" && filepath.IsAbs(h) {
		return filepath.Clean(h), nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Clean(h), nil
}
