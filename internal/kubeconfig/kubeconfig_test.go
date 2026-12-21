package kubeconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const issued = `apiVersion: v1
kind: Config
clusters:
- name: puzed-prod
  cluster:
    server: https://puzed.example/api/v1/kubernetes/clusters/c1/proxy
users:
- name: puzed-prod
  user:
    token: vms_kc_1
contexts:
- name: puzed-prod
  context:
    cluster: puzed-prod
    user: puzed-prod
current-context: puzed-prod
`

const existing = `apiVersion: v1
kind: Config
preferences: {}
extensions:
- name: keep-me
  extension: {}
clusters:
- name: home
  cluster:
    server: https://home:6443
    certificate-authority-data: AAAA
- name: puzed-prod
  cluster:
    server: https://old.example
users:
- name: home
  user:
    client-certificate-data: BBBB
contexts:
- name: home
  context:
    cluster: home
    user: home
current-context: home
`

func parse(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := yaml.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func names(doc map[string]any, section string) string {
	var out []string
	for _, item := range doc[section].([]any) {
		out = append(out, item.(map[string]any)["name"].(string))
	}
	return strings.Join(out, ",")
}

func TestMergeKeepsOtherEntriesAndReplacesItsOwn(t *testing.T) {
	merged, result, err := Merge([]byte(existing), []byte(issued), false)
	if err != nil {
		t.Fatal(err)
	}
	doc := parse(t, merged)
	if names(doc, "clusters") != "home,puzed-prod" || names(doc, "users") != "home,puzed-prod" || names(doc, "contexts") != "home,puzed-prod" {
		t.Fatalf("merged entries: %s", merged)
	}
	if doc["current-context"] != "home" || result.CurrentContext != "home" || result.Context != "puzed-prod" {
		t.Fatalf("current-context = %v, result %+v", doc["current-context"], result)
	}
	if doc["extensions"] == nil || doc["preferences"] == nil {
		t.Fatalf("top-level fields dropped: %s", merged)
	}
	if !strings.Contains(string(merged), "https://puzed.example/api/v1/kubernetes/clusters/c1/proxy") || strings.Contains(string(merged), "old.example") {
		t.Fatalf("puzed-prod cluster not replaced: %s", merged)
	}
	if !strings.Contains(string(merged), "certificate-authority-data: AAAA") {
		t.Fatalf("other cluster changed: %s", merged)
	}

	// Idempotent: merging the same kubeconfig again changes nothing.
	again, _, err := Merge(merged, []byte(issued), false)
	if err != nil || string(again) != string(merged) {
		t.Fatalf("second merge differs:\n%s\n---\n%s", merged, again)
	}

	switched, result, err := Merge(merged, []byte(issued), true)
	if err != nil || parse(t, switched)["current-context"] != "puzed-prod" || result.CurrentContext != "puzed-prod" {
		t.Fatalf("--use-context: %v %+v", err, result)
	}
}

func TestMergeIntoNothingAndRefusesBrokenFiles(t *testing.T) {
	merged, result, err := Merge(nil, []byte(issued), false)
	if err != nil || parse(t, merged)["current-context"] != "puzed-prod" || result.CurrentContext != "puzed-prod" {
		t.Fatalf("empty: %v %s", err, merged)
	}
	if _, _, err := Merge([]byte("clusters: {"), []byte(issued), false); err == nil {
		t.Fatal("invalid YAML merged")
	}
	if _, _, err := Merge([]byte("clusters: 3\n"), []byte(issued), false); err == nil {
		t.Fatal("clusters that are not a list merged")
	}
	if _, _, err := Merge([]byte("users:\n- user: {}\n"), []byte(issued), false); err == nil {
		t.Fatal("an unnamed entry merged")
	}
}

func TestMergeFileCreatesOwnerOnlyAndKeepsAnExistingMode(t *testing.T) {
	dir := t.TempDir()
	fresh := filepath.Join(dir, "new", "config")
	result, err := MergeFile(fresh, []byte(issued), false)
	if err != nil || !result.Created {
		t.Fatalf("%+v %v", result, err)
	}
	if info, _ := os.Stat(fresh); info.Mode().Perm() != 0o600 {
		t.Fatalf("new file mode = %04o", info.Mode().Perm())
	}

	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := MergeFile(link, []byte(issued), false); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(link); info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced by a file")
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %04o, want 0640", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	if names(parse(t, raw), "contexts") != "home,puzed-prod" {
		t.Fatalf("target not merged: %s", raw)
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".kubeconfig-") {
			t.Fatalf("temporary file left: %s", entry.Name())
		}
	}
}

func TestDefaultPath(t *testing.T) {
	get := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	sep := string(os.PathListSeparator)
	if got, _ := DefaultPath(get(map[string]string{"KUBECONFIG": sep + "/a/one" + sep + "/b/two", "HOME": "/h"})); got != "/a/one" {
		t.Fatalf("KUBECONFIG list: %q", got)
	}
	if got, _ := DefaultPath(get(map[string]string{"HOME": "/h"})); got != "/h/.kube/config" {
		t.Fatalf("default: %q", got)
	}
}
