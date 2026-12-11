// Package platform isolates OS-specific locations and facts.
package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Paths are the files Forge owns. Forge writes nowhere else.
type Paths struct {
	ConfigFile string `json:"config_file"`
	DataDir    string `json:"data_dir"`
	Database   string `json:"database"`
	LogDir     string `json:"log_dir"` // output of processes Forge starts
}

// EnvHome overrides every Forge location. Used by tests and demos so they
// never touch the user's real configuration or database.
const EnvHome = "FORGE_HOME"

// ResolvePaths returns Forge's file locations.
//
// Default: config in ~/.config/forge/config.yaml, data in
// ~/Library/Application Support/Forge, logs in ~/Library/Logs/Forge. With
// FORGE_HOME set, all of them live under it.
func ResolvePaths() (Paths, error) {
	if h := os.Getenv(EnvHome); h != "" {
		abs, err := filepath.Abs(h)
		if err != nil {
			return Paths{}, err
		}
		return Paths{
			ConfigFile: filepath.Join(abs, "config.yaml"),
			DataDir:    filepath.Join(abs, "data"),
			Database:   filepath.Join(abs, "data", "forge.db"),
			LogDir:     filepath.Join(abs, "logs"),
		}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	data := filepath.Join(home, "Library", "Application Support", "Forge")
	return Paths{
		ConfigFile: filepath.Join(home, ".config", "forge", "config.yaml"),
		DataDir:    data,
		Database:   filepath.Join(data, "forge.db"),
		LogDir:     filepath.Join(home, "Library", "Logs", "Forge"),
	}, nil
}

// ExpandHome replaces a leading "~" or "~/" with the user's home directory.
func ExpandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if home == "" {
		return "", errors.New("home directory is empty")
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
}

// RedactHome replaces the user's home directory prefix with "~" for display.
func RedactHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}
