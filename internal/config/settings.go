package config

import (
	"errors"
	"fmt"
	"os"

	"github.com/txchen/litepaseo-desktop/internal/platform"
)

const DefaultLitePaseoPort = 8787

// Settings holds user-configurable desktop preferences stored in C/settings.json.
type Settings struct {
	Port                   int    `json:"port"`
	BrowserPath            string `json:"browserPath,omitempty"`
	PinnedLitePaseoVersion string `json:"pinnedLitePaseoVersion,omitempty"`
	AutoCheckUpdates       bool   `json:"autoCheckUpdates"`
	HideToTrayOnClose      bool   `json:"hideToTrayOnClose"`
}

func Default() Settings {
	return Settings{
		Port:             DefaultLitePaseoPort,
		AutoCheckUpdates: true,
	}
}

func Load(path string) (Settings, error) {
	s := Default()
	if err := platform.ReadJSON(path, &s); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return Default(), fmt.Errorf("read settings: %w", err)
	}
	if s.Port < 1 || s.Port > 65535 {
		s.Port = DefaultLitePaseoPort
	}
	return s, nil
}

func Save(path string, s Settings) error {
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("invalid port %d (must be 1-65535)", s.Port)
	}
	return platform.WriteJSONAtomic(path, s)
}
