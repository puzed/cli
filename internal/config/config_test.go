package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(values map[string]string) Getenv {
	return func(key string) string { return values[key] }
}

func TestPathPrecedence(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"PUZED_CONFIG": "/x/c.json", "XDG_CONFIG_HOME": "/xdg", "HOME": "/h"}, "/x/c.json"},
		{map[string]string{"XDG_CONFIG_HOME": "/xdg", "HOME": "/h"}, "/xdg/puzed/config.json"},
		{map[string]string{"HOME": "/h"}, "/h/.config/puzed/config.json"},
	} {
		got, err := Path(env(tc.env))
		if err != nil || got != tc.want {
			t.Fatalf("Path(%v) = %q, %v; want %q", tc.env, got, err, tc.want)
		}
	}
}

func TestSaveIsOwnerOnlyAndNarrowsAWiderFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "puzed", "config.json")
	file := &File{CurrentProfile: "default", Profiles: map[string]Profile{"default": {URL: "https://puzed.example", APIKey: "vms_secret"}}}
	if err := Save(path, file); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %04o", info.Mode().Perm())
	}
	if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %04o", info.Mode().Perm())
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, warning, err := Load(path)
	if err != nil || !strings.Contains(warning, "readable by others") || loaded.Profiles["default"].APIKey != "vms_secret" {
		t.Fatalf("Load = %+v, %q, %v", loaded, warning, err)
	}
	if err := Save(path, loaded); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode after save = %04o", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestLoadMissingAndInvalidFiles(t *testing.T) {
	dir := t.TempDir()
	file, warning, err := Load(filepath.Join(dir, "none.json"))
	if err != nil || warning != "" || len(file.Profiles) != 0 {
		t.Fatalf("missing file: %+v %q %v", file, warning, err)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(bad); err == nil {
		t.Fatal("invalid JSON loaded")
	}
}

func TestSelectProfile(t *testing.T) {
	file := &File{CurrentProfile: "last"}
	cases := []struct {
		flag string
		env  map[string]string
		file *File
		want string
	}{
		{"flag", map[string]string{"PUZED_PROFILE": "env"}, file, "flag"},
		{"", map[string]string{"PUZED_PROFILE": "env"}, file, "env"},
		{"", nil, file, "last"},
		{"", nil, &File{}, DefaultProfile},
	}
	for _, tc := range cases {
		if got := SelectProfile(tc.flag, env(tc.env), tc.file); got != tc.want {
			t.Fatalf("SelectProfile(%q, %v) = %q, want %q", tc.flag, tc.env, got, tc.want)
		}
	}
	if names := (&File{Profiles: map[string]Profile{"b": {}, "a": {}}}).Names(); strings.Join(names, ",") != "a,b" {
		t.Fatalf("Names = %v", names)
	}
}
