// Package config stores the CLI's profiles: an API URL and API key per profile, in a
// file only its owner can read.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

const (
	// DefaultProfile is used when nothing else names one.
	DefaultProfile = "default"
	fileMode       = 0o600
	dirMode        = 0o700
)

// Profile is one stored installation and key.
type Profile struct {
	URL    string `json:"url"`
	APIKey string `json:"api_key"`
}

// File is the config file's content.
type File struct {
	CurrentProfile string             `json:"current_profile,omitempty"`
	Profiles       map[string]Profile `json:"profiles"`
}

// Getenv reads an environment variable.
type Getenv func(string) string

// Path is PUZED_CONFIG, else $XDG_CONFIG_HOME/puzed/config.json, else
// ~/.config/puzed/config.json.
func Path(getenv Getenv) (string, error) {
	if path := getenv("PUZED_CONFIG"); path != "" {
		return path, nil
	}
	if base := getenv("XDG_CONFIG_HOME"); base != "" {
		return filepath.Join(base, "puzed", "config.json"), nil
	}
	home := getenv("HOME")
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return "", fmt.Errorf("cannot find the home directory for the config file; set PUZED_CONFIG: %w", err)
		}
	}
	return filepath.Join(home, ".config", "puzed", "config.json"), nil
}

// Load reads the file at path. A missing file is an empty config. The returned warning is set
// when the file can be read by anyone but its owner.
func Load(path string) (*File, string, error) {
	file := &File{Profiles: map[string]Profile{}}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return file, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	warning := ""
	if info.Mode().Perm()&0o077 != 0 {
		warning = fmt.Sprintf("%s is readable by others (mode %04o); it holds API keys, run `chmod 600 %s`", path, info.Mode().Perm(), path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	if err := json.Unmarshal(raw, file); err != nil {
		return nil, "", fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if file.Profiles == nil {
		file.Profiles = map[string]Profile{}
	}
	return file, warning, nil
}

// Save writes the file owner-only (0600 in a 0700 directory it creates) through a temporary file
// and a rename, so the keys are never readable by anyone else, even briefly.
func Save(path string, file *File) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	// CreateTemp already makes the file 0600; Chmod makes that explicit whatever the umask.
	if err := tmp.Chmod(fileMode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// SelectProfile is the profile in use: the flag, then PUZED_PROFILE, then the file's current
// profile, then "default".
func SelectProfile(flag string, getenv Getenv, file *File) string {
	switch {
	case flag != "":
		return flag
	case getenv("PUZED_PROFILE") != "":
		return getenv("PUZED_PROFILE")
	case file != nil && file.CurrentProfile != "":
		return file.CurrentProfile
	}
	return DefaultProfile
}

// Names lists the stored profiles in order.
func (f *File) Names() []string {
	names := make([]string, 0, len(f.Profiles))
	for name := range f.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
