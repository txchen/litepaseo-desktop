//go:build linux

package platform

import (
	"fmt"
	"os"
	"path/filepath"
)

const appSlug = "litepaseo-desktop"

// ResolvePaths computes XDG-compliant absolute user-space paths on Linux.
func ResolvePaths() (Paths, error) {
	home, err := userHomeDir()
	if err != nil {
		return Paths{}, err
	}

	xdgOr := func(envKey string, fallbackParts ...string) string {
		if v := os.Getenv(envKey); v != "" && filepath.IsAbs(v) {
			return filepath.Clean(v)
		}
		return filepath.Join(append([]string{home}, fallbackParts...)...)
	}

	dataHome := xdgOr("XDG_DATA_HOME", ".local", "share")
	stateHome := xdgOr("XDG_STATE_HOME", ".local", "state")
	configHome := xdgOr("XDG_CONFIG_HOME", ".config")
	cacheHome := xdgOr("XDG_CACHE_HOME", ".cache")

	var runtimeDir string
	if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" && filepath.IsAbs(rt) {
		runtimeDir = filepath.Join(filepath.Clean(rt), appSlug)
	} else {
		runtimeDir = filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", appSlug, os.Getuid()))
	}

	return Paths{
		Home:                home,
		DataDir:             filepath.Join(dataHome, appSlug),
		StateDir:            filepath.Join(stateHome, appSlug),
		ConfigDir:           filepath.Join(configHome, appSlug),
		CacheDir:            filepath.Join(cacheHome, appSlug),
		RuntimeDir:          runtimeDir,
		BinDir:              filepath.Join(home, ".local", "bin"),
		PaseoHome:           filepath.Join(home, ".paseo"),
		LitePaseoHome:       filepath.Join(home, ".litepaseo"),
		LegacyLitePaseoHome: filepath.Join(dataHome, "litepaseo"),
	}, nil
}
