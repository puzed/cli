// Package kubeconfig merges an issued kubeconfig into the user's: entries with the
// issued names are replaced, every other entry and top-level field is kept.
package kubeconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"sigs.k8s.io/yaml"
)

// DefaultPath is the first file of KUBECONFIG, else ~/.kube/config.
func DefaultPath(getenv func(string) string) (string, error) {
	if list := getenv("KUBECONFIG"); list != "" {
		for _, path := range filepath.SplitList(list) {
			if path != "" {
				return path, nil
			}
		}
	}
	home := getenv("HOME")
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return "", fmt.Errorf("cannot find the home directory; set KUBECONFIG: %w", err)
		}
	}
	return filepath.Join(home, ".kube", "config"), nil
}

// Result says what a merge did.
type Result struct {
	Context        string
	CurrentContext string
	Created        bool
}

var sections = []string{"clusters", "users", "contexts"}

// Merge returns existing with issued's clusters, users and contexts added, replacing entries of
// the same name. current-context becomes the issued one when existing has none or useContext is
// set.
func Merge(existing []byte, issued []byte, useContext bool) ([]byte, Result, error) {
	var in map[string]any
	if err := yaml.Unmarshal(issued, &in); err != nil {
		return nil, Result{}, fmt.Errorf("the issued kubeconfig is not valid YAML: %w", err)
	}
	out := map[string]any{}
	if len(strings.TrimSpace(string(existing))) > 0 {
		if err := yaml.Unmarshal(existing, &out); err != nil {
			return nil, Result{}, fmt.Errorf("the existing kubeconfig is not valid YAML; nothing was changed: %w", err)
		}
		if out == nil {
			out = map[string]any{}
		}
	}
	if _, ok := out["apiVersion"]; !ok {
		out["apiVersion"] = "v1"
	}
	if _, ok := out["kind"]; !ok {
		out["kind"] = "Config"
	}
	for _, section := range sections {
		entries, err := namedList(out[section], section)
		if err != nil {
			return nil, Result{}, fmt.Errorf("the existing kubeconfig: %w", err)
		}
		add, err := namedList(in[section], section)
		if err != nil {
			return nil, Result{}, fmt.Errorf("the issued kubeconfig: %w", err)
		}
		for _, entry := range add {
			name := entry["name"].(string)
			replaced := false
			for i := range entries {
				if entries[i]["name"] == name {
					entries[i], replaced = entry, true
					break
				}
			}
			if !replaced {
				entries = append(entries, entry)
			}
		}
		list := make([]any, len(entries))
		for i, entry := range entries {
			list[i] = entry
		}
		out[section] = list
	}
	result := Result{}
	if context, _ := in["current-context"].(string); context != "" {
		result.Context = context
		current, _ := out["current-context"].(string)
		if current == "" || useContext {
			out["current-context"] = context
		}
	}
	result.CurrentContext, _ = out["current-context"].(string)
	raw, err := yaml.Marshal(out)
	if err != nil {
		return nil, Result{}, err
	}
	return raw, result, nil
}

func namedList(value any, section string) ([]map[string]any, error) {
	if value == nil {
		return nil, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s is not a list", section)
	}
	out := make([]map[string]any, 0, len(list))
	for i, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s[%d] is not a map", section, i)
		}
		if name, _ := entry["name"].(string); name == "" {
			return nil, fmt.Errorf("%s[%d] has no name", section, i)
		}
		out = append(out, entry)
	}
	return out, nil
}

// MergeFile merges issued into the file at path. A new file (and its directory) is created owner
// only; an existing file keeps its permissions and is replaced atomically.
func MergeFile(path string, issued []byte, useContext bool) (Result, error) {
	mode := fs.FileMode(0o600)
	existing, err := os.ReadFile(path)
	created := false
	switch {
	case errors.Is(err, fs.ErrNotExist):
		created = true
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return Result{}, err
		}
	case err != nil:
		return Result{}, err
	default:
		info, err := os.Stat(path)
		if err != nil {
			return Result{}, err
		}
		mode = info.Mode().Perm()
	}
	merged, result, err := Merge(existing, issued, useContext)
	if err != nil {
		return Result{}, err
	}
	result.Created = created
	target := path
	// Write through a symlink to the file it points at, as kubectl does.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".kubeconfig-*")
	if err != nil {
		return Result{}, err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return Result{}, err
	}
	if _, err := tmp.Write(merged); err != nil {
		_ = tmp.Close()
		return Result{}, err
	}
	if err := tmp.Close(); err != nil {
		return Result{}, err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return Result{}, err
	}
	return result, nil
}
