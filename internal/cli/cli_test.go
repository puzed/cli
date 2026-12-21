package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func assertNoKey(t *testing.T, res result) {
	t.Helper()
	if strings.Contains(res.stdout, testKey) || strings.Contains(res.stderr, testKey) {
		t.Fatalf("output contains the API key\nstdout: %s\nstderr: %s", res.stdout, res.stderr)
	}
}

// The key is stored owner-only, never printed, never taken as an argument.
func TestLoginStoresTheKeyOwnerOnlyAndNeverPrintsIt(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)

	res := h.mustRun(testKey+"\n", "login", "--url", f.URL()+"/api/v1/")
	assertNoKey(t, res)
	if !strings.Contains(res.stdout, `"laptop"`) || !strings.Contains(res.stdout, "acme") {
		t.Fatalf("login output = %q", res.stdout)
	}
	info, err := os.Stat(h.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %04o, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(h.configPath()))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("config dir mode = %04o, want 0700", dirInfo.Mode().Perm())
	}
	var stored struct {
		CurrentProfile string `json:"current_profile"`
		Profiles       map[string]struct {
			URL    string `json:"url"`
			APIKey string `json:"api_key"`
		} `json:"profiles"`
	}
	raw, _ := os.ReadFile(h.configPath())
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.CurrentProfile != "default" || stored.Profiles["default"].URL != f.URL() || stored.Profiles["default"].APIKey != testKey {
		t.Fatalf("stored config = %+v", stored)
	}

	// Every command that uses the key keeps it out of its output.
	for _, args := range [][]string{
		{"whoami"}, {"whoami", "--output", "json"}, {"version"}, {"workers", "ls"}, {"k8s", "clusters", "ls", "--output", "json"},
		{"k8s", "nodes", "ls"}, {"k8s", "kubeconfig"}, {"api", "GET", "/me"},
	} {
		assertNoKey(t, h.mustRun("", args...))
	}

	// No command accepts the key as an argument.
	for _, args := range [][]string{
		{"login", "--url", f.URL(), "--api-key", testKey},
		{"login", "--url", f.URL(), "--key", testKey},
		{"login", "--url", f.URL(), testKey},
		{"whoami", "--api-key", testKey},
		{"k8s", "deploy", "--token", testKey},
	} {
		res := h.run("", args...)
		if res.code != ExitUsage {
			t.Fatalf("puzed %v: exit %d, want %d", args, res.code, ExitUsage)
		}
		assertNoKey(t, res)
	}

	// A config file someone made readable is narrowed by the next write.
	if err := os.Chmod(h.configPath(), 0o644); err != nil {
		t.Fatal(err)
	}
	warned := h.mustRun("", "whoami")
	if !strings.Contains(warned.stderr, "readable by others") {
		t.Fatalf("no permission warning: %q", warned.stderr)
	}
	h.mustRun(testKey+"\n", "login", "--profile", "ci", "--url", f.URL())
	if info, _ := os.Stat(h.configPath()); info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode after login = %04o", info.Mode().Perm())
	}
}

func TestLoginRefusesBadKeysAndNonKeyCredentials(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)

	if res := h.run("vms_wrong\n", "login", "--url", f.URL()); res.code != ExitAuth || !strings.Contains(res.stderr, "key_invalid") {
		t.Fatalf("bad key: exit %d stderr %q", res.code, res.stderr)
	}
	if res := h.run("\n", "login", "--url", f.URL()); res.code != ExitUsage {
		t.Fatalf("empty key: exit %d", res.code)
	}
	if res := h.run(testKey+"\n", "login"); res.code != ExitUsage {
		t.Fatalf("no url: exit %d", res.code)
	}
	for url, warn := range map[string]bool{"http://puzed.lan": true, "http://10.0.0.5:8080": true, "http://127.0.0.1:8080": false, "http://localhost": false, "https://puzed.lan": false} {
		if got := insecureURL(url); got != warn {
			t.Fatalf("insecureURL(%s) = %v", url, got)
		}
	}
	if res := h.run(testKey+"\n", "login", "--url", "ftp://x"); res.code != ExitUsage {
		t.Fatalf("bad url: exit %d", res.code)
	}
	f.principal = "oidc_user"
	if res := h.run(testKey+"\n", "login", "--url", f.URL()); res.code != ExitAuth || !strings.Contains(res.stderr, "not an API key") {
		t.Fatalf("session token: exit %d stderr %q", res.code, res.stderr)
	}
	if _, err := os.Stat(h.configPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused login wrote the config: %v", err)
	}
}

func TestProfilesSelectAndLogoutRemovesOnlyTheSelectedOne(t *testing.T) {
	f := newFakePlatform(t)
	other := newFakePlatform(t)
	h := newHarness(t)
	h.mustRun(testKey+"\n", "login", "--url", f.URL())
	h.mustRun(testKey+"\n", "login", "--profile", "staging", "--url", other.URL())

	// The last login is current; --profile and PUZED_PROFILE select another.
	if res := h.mustRun("", "whoami"); !strings.Contains(res.stdout, other.URL()) {
		t.Fatalf("current profile: %s", res.stdout)
	}
	if res := h.mustRun("", "whoami", "--profile", "default"); !strings.Contains(res.stdout, f.URL()) {
		t.Fatalf("--profile: %s", res.stdout)
	}
	h.env["PUZED_PROFILE"] = "default"
	if res := h.mustRun("", "whoami"); !strings.Contains(res.stdout, f.URL()) {
		t.Fatalf("PUZED_PROFILE: %s", res.stdout)
	}
	delete(h.env, "PUZED_PROFILE")
	if res := h.run("", "whoami", "--profile", "nope"); res.code != ExitUsage {
		t.Fatalf("unknown profile: exit %d", res.code)
	}

	// Logging out of the current profile (staging) leaves the default one.
	h.mustRun("", "logout")
	if res := h.run("", "whoami", "--profile", "staging"); res.code != ExitUsage {
		t.Fatalf("logged-out profile: exit %d %q", res.code, res.stderr)
	}
	if res := h.mustRun("", "whoami"); !strings.Contains(res.stdout, f.URL()) {
		t.Fatalf("other profile lost: %s", res.stdout)
	}
	h.mustRun("", "logout")
	if res := h.run("", "whoami"); res.code != ExitAuth || !strings.Contains(res.stderr, "not logged in") {
		t.Fatalf("after logging out of both: exit %d %q", res.code, res.stderr)
	}
}

// With PUZED_API_URL and PUZED_API_KEY set and no config file, every command works.
func TestEveryCommandWorksFromTheEnvironmentWithoutAConfigFile(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)
	h.env["PUZED_API_URL"] = f.URL()
	h.env["PUZED_API_KEY"] = testKey
	// A config file that cannot be read proves it is never opened.
	h.env["PUZED_CONFIG"] = filepath.Join(h.home, "missing", "config.json")
	if err := os.MkdirAll(filepath.Dir(h.env["PUZED_CONFIG"]), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.env["PUZED_CONFIG"], []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"whoami"}, {"workers", "ls"}, {"k8s", "clusters", "ls"}, {"k8s", "nodes", "ls"}, {"k8s", "kubeconfig"},
		{"k8s", "kubeconfig", "--merge"}, {"api", "GET", "/me"}, {"version"},
	} {
		res := h.mustRun("", args...)
		assertNoKey(t, res)
	}
}

// Listing commands print valid JSON with --output json.
func TestListingCommandsPrintValidJSON(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)
	h.login(f)

	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"workers", "ls", "--output", "json"}, []string{"host-a", "host-b"}},
		{[]string{"k8s", "clusters", "ls", "--output", "json"}, []string{"prod"}},
		{[]string{"k8s", "nodes", "ls", "--output", "json"}, []string{"prod-server-1", "prod-agent-1"}},
	} {
		res := h.mustRun("", tc.args...)
		var items []map[string]any
		if err := json.Unmarshal([]byte(res.stdout), &items); err != nil {
			t.Fatalf("%v: not a JSON array: %v\n%s", tc.args, err, res.stdout)
		}
		if len(items) != len(tc.want) {
			t.Fatalf("%v: %d items, want %d (every page)", tc.args, len(items), len(tc.want))
		}
		for i, name := range tc.want {
			if items[i]["name"] != name && items[i]["machine_name"] != name {
				t.Fatalf("%v item %d = %v", tc.args, i, items[i])
			}
		}
	}
	for _, args := range [][]string{{"whoami", "--output", "json"}, {"version", "--output", "json"}} {
		var object map[string]any
		if err := json.Unmarshal([]byte(h.mustRun("", args...).stdout), &object); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if res := h.run("", "workers", "ls", "--output", "yaml"); res.code != ExitUsage {
		t.Fatalf("--output yaml: exit %d", res.code)
	}

	table := h.mustRun("", "workers", "ls").stdout
	if !strings.Contains(table, "host-b") || !strings.Contains(table, "offline (draining)") || !strings.Contains(table, "v1.3.0") {
		t.Fatalf("workers table:\n%s", table)
	}
	nodes := h.mustRun("", "k8s", "nodes", "ls").stdout
	if !strings.Contains(nodes, "prod-agent-1") || !strings.Contains(nodes, "no") {
		t.Fatalf("nodes table:\n%s", nodes)
	}
}

func TestClusterSelection(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)
	h.login(f)
	f.addCluster("staging", "0190a7d4-0000-7000-8000-000000000002")

	if res := h.run("", "k8s", "nodes", "ls"); res.code != ExitUsage || !strings.Contains(res.stderr, "prod, staging") {
		t.Fatalf("two clusters, none chosen: exit %d %q", res.code, res.stderr)
	}
	if res := h.run("", "k8s", "nodes", "ls", "--cluster", "nope"); res.code != ExitFailed {
		t.Fatalf("unknown cluster: exit %d", res.code)
	}
	h.mustRun("", "k8s", "nodes", "ls", "--cluster", "staging")
	h.mustRun("", "k8s", "nodes", "ls", "--cluster", "0190a7d4-0000-7000-8000-000000000002")
	h.env["PUZED_CLUSTER"] = "prod"
	h.mustRun("", "k8s", "nodes", "ls")
}

// Printing the issued kubeconfig, and merging it without losing the user's other contexts.
// An API reached over plain http refuses a kubeconfig through Puzed Platform (kubectl would never send its
// token); the CLI says what to do instead and exits 1. A direct kubeconfig is still issued.
func TestKubeconfigOverPlainHTTPExplainsTheRefusal(t *testing.T) {
	f := newFakePlatform(t)
	f.plainHTTP = true
	h := newHarness(t)
	h.login(f)
	res := h.run("", "k8s", "kubeconfig")
	if res.code != ExitFailed || res.stdout != "" {
		t.Fatalf("exit %d, stdout %q", res.code, res.stdout)
	}
	for _, want := range []string{"kubeconfig_requires_https", "not over https", "--direct", "puzed login --url https://"} {
		if !strings.Contains(res.stderr, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, res.stderr)
		}
	}
	if res := h.run("", "k8s", "kubeconfig", "--merge"); res.code != ExitFailed {
		t.Fatalf("--merge exit %d", res.code)
	}
	h.mustRun("", "k8s", "kubeconfig", "--direct")
}

func TestKubeconfigPrintsAndMergesWithoutRemovingOtherContexts(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)
	h.login(f)

	printed := h.mustRun("", "k8s", "kubeconfig", "--ttl", "2h", "--direct")
	if printed.stdout != f.kubeconfig {
		t.Fatalf("printed kubeconfig differs:\n%s", printed.stdout)
	}
	if got := f.issued[0]; got["ttl_seconds"] != float64(7200) || got["direct"] != true {
		t.Fatalf("request body = %v", got)
	}
	h.mustRun("", "k8s", "kubeconfig")
	if got := f.issued[1]; len(got) != 0 {
		t.Fatalf("defaults sent fields: %v", got)
	}
	for _, args := range [][]string{{"k8s", "kubeconfig", "--use-context"}, {"k8s", "kubeconfig", "--ttl", "1.5s"}} {
		if res := h.run("", args...); res.code != ExitUsage {
			t.Fatalf("%v: exit %d", args, res.code)
		}
	}

	existing := `apiVersion: v1
kind: Config
preferences:
  colors: true
clusters:
- name: home
  cluster:
    server: https://home.example:6443
users:
- name: home-admin
  user:
    token: other-token
contexts:
- name: home
  context:
    cluster: home
    user: home-admin
current-context: home
`
	path := h.env["KUBECONFIG"]
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(existing), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil { // whatever the umask
		t.Fatal(err)
	}
	res := h.mustRun("", "k8s", "kubeconfig", "--merge")
	if !strings.Contains(res.stdout, "puzed-prod") || strings.Contains(res.stdout, "vms_kubeconfigtoken") {
		t.Fatalf("merge output = %q", res.stdout)
	}
	first := readKubeconfig(t, path)
	if first["current-context"] != "home" || first["preferences"] == nil {
		t.Fatalf("merge changed the current context or dropped fields: %v", first)
	}
	assertNames(t, first, "contexts", "home", "puzed-prod")
	assertNames(t, first, "users", "home-admin", "puzed-prod")
	assertNames(t, first, "clusters", "home", "puzed-prod")
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %04o, want 0640 kept", info.Mode().Perm())
	}

	// Again, switching to it: the entry is replaced (new token), not duplicated.
	h.mustRun("", "k8s", "kubeconfig", "--merge", "--use-context")
	second := readKubeconfig(t, path)
	assertNames(t, second, "users", "home-admin", "puzed-prod")
	if second["current-context"] != "puzed-prod" {
		t.Fatalf("current-context = %v", second["current-context"])
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "vms_kubeconfigtoken") || strings.Count(string(raw), "token: vms_kubeconfigtoken") != 1 {
		t.Fatalf("token not refreshed exactly once:\n%s", raw)
	}
}

func readKubeconfig(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := yaml.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertNames(t *testing.T, doc map[string]any, section string, want ...string) {
	t.Helper()
	list, _ := doc[section].([]any)
	var names []string
	for _, item := range list {
		names = append(names, item.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("%s = %v, want %v", section, names, want)
	}
}

func TestUsageErrorsExitTwo(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{}, {"bogus"}, {"workers"}, {"k8s"}, {"k8s", "clusters"}, {"api", "GET"}, {"k8s", "deploy"}, {"stack", "ls"},
	} {
		if res := h.run("", args...); res.code != ExitUsage {
			t.Fatalf("puzed %v: exit %d, want 2 (stderr %q)", args, res.code, res.stderr)
		}
	}
	if res := h.run("", "help"); res.code != ExitOK || !strings.Contains(res.stdout, "k8s kubeconfig") {
		t.Fatalf("help: %d %q", res.code, res.stdout)
	}
	if res := h.run("", "k8s", "kubeconfig", "--help"); res.code != ExitOK || !strings.Contains(res.stdout, "-cluster") {
		t.Fatalf("kubeconfig --help: %d %q", res.code, res.stdout)
	}
	if res := h.run("", "whoami"); res.code != ExitAuth {
		t.Fatalf("not logged in: exit %d", res.code)
	}
}

func TestVersionShowsClientAndAPI(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)
	if res := h.mustRun("", "version"); !strings.Contains(res.stdout, "v1.4.2") || !strings.Contains(res.stdout, "not logged in") {
		t.Fatalf("not logged in: %+v", res)
	}
	h.login(f)
	if res := h.mustRun("", "version"); !strings.Contains(res.stdout, "v1.4.2") || !strings.Contains(res.stdout, "v1.4.0") {
		t.Fatalf("logged in: %+v", res)
	}
	// Without a bundle the API's version comes from /openapi.json.
	f.version = ""
	if res := h.mustRun("", "version"); !strings.Contains(res.stdout, "API:    dev") {
		t.Fatalf("unbundled API: %+v", res)
	}
}

func TestRawAPICallUsesTheKeyAndMapsStatuses(t *testing.T) {
	f := newFakePlatform(t)
	h := newHarness(t)
	h.login(f)

	res := h.mustRun("", "api", "get", "me")
	if !strings.Contains(res.stdout, `"principal_type":"api_key"`) {
		t.Fatalf("api get me = %q", res.stdout)
	}
	if res := h.run("", "api", "GET", "/api/v1/nope"); res.code != ExitFailed || !strings.Contains(res.stderr, "not_found") {
		t.Fatalf("404: exit %d %q", res.code, res.stderr)
	}
	f.keys = map[string]map[string]string{testKey: {"kubernetes": "read"}}
	if res := h.run("", "k8s", "kubeconfig"); res.code != ExitAuth || !strings.Contains(res.stderr, "insufficient_scope") {
		t.Fatalf("missing scope: exit %d %q", res.code, res.stderr)
	}
	f.keys = map[string]map[string]string{}
	if res := h.run("", "api", "GET", "/me"); res.code != ExitAuth {
		t.Fatalf("401: exit %d", res.code)
	}
}

func TestUnreachableAPIExitsFour(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	h := newHarness(t)
	h.env["PUZED_API_URL"] = url
	h.env["PUZED_API_KEY"] = testKey
	for _, args := range [][]string{{"whoami"}, {"workers", "ls"}, {"k8s", "clusters", "ls"}, {"version"}} {
		if res := h.run("", args...); res.code != ExitUnreachable || !strings.Contains(res.stderr, "cannot reach") {
			t.Fatalf("%v: exit %d %q", args, res.code, res.stderr)
		}
	}
}
