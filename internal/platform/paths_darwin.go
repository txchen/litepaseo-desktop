//go:build darwin

package platform

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	macAppName = "LitePaseo Desktop"
	appSlug    = "litepaseo-desktop"
)

// ResolvePaths computes macOS standard user-space paths under ~/Library.
func ResolvePaths() (Paths, error) {
	home, err := userHomeDir()
	if err != nil {
		return Paths{}, err
	}

	appSupport := filepath.Join(home, "Library", "Application Support", macAppName)
	caches := filepath.Join(home, "Library", "Caches", macAppName)
	runtimeDir := filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", appSlug, os.Getuid()))

	return Paths{
		Home:                home,
		DataDir:             filepath.Join(appSupport, "data"),
		StateDir:            filepath.Join(appSupport, "state"),
		ConfigDir:           filepath.Join(appSupport, "config"),
		CacheDir:            caches,
		RuntimeDir:          runtimeDir,
		BinDir:              filepath.Join(home, ".local", "bin"),
		PaseoHome:           filepath.Join(home, ".paseo"),
		LitePaseoHome:       filepath.Join(home, ".litepaseo"),
		LegacyLitePaseoHome: "",
	}, nil
}
