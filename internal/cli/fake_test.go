package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakePlatform is the part of the Puzed Platform API the CLI uses, with a fake Kubernetes API behind the proxy
// path. It checks bearer keys and scopes the way the API does.
type fakePlatform struct {
	t      *testing.T
	server *httptest.Server

	mu sync.Mutex
	// keys maps a bearer token to its scopes; a missing token is 401 key_invalid.
	keys       map[string]map[string]string
	principal  string // principal_type returned by /me
	clusters   []map[string]any
	version    string
	kubeconfig string
	issued     []map[string]any
	// plainHTTP makes kubeconfig issue answer as an API reached over http does.
	plainHTTP bool
	// devices are the private network's devices; deviceBodies the create requests it saw.
	devices      []map[string]any
	deviceBodies []map[string]any
}

const testKey = "vms_testkey0123456789abcdef"

func newFakePlatform(t *testing.T) *fakePlatform {
	t.Helper()
	f := &fakePlatform{
		t:         t,
		keys:      map[string]map[string]string{testKey: {"*": "write", "kubernetes": "write", "kubernetes_access": "write"}},
		principal: "api_key",
		clusters: []map[string]any{{
			"id": "0190a7d4-0000-7000-8000-000000000001", "name": "prod", "distribution": "k3s", "version": "v1.37.2+k3s1",
			"state": "ready", "pod_cidr": "10.42.0.0/16", "service_cidr": "10.43.0.0/16", "node_count": 3, "ready_node_count": 3,
			"resource_version": 4, "created_at": "2026-11-30T10:00:00Z", "updated_at": "2026-11-30T10:00:00Z",
		}},
		version: "v1.4.0",
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakePlatform) URL() string { return f.server.URL }

func (f *fakePlatform) addCluster(name string, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cluster := map[string]any{}
	for k, v := range f.clusters[0] {
		cluster[k] = v
	}
	cluster["name"], cluster["id"] = name, id
	f.clusters = append(f.clusters, cluster)
}

func writeTestJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func apiError(w http.ResponseWriter, status int, code string, message string) {
	writeTestJSON(w, status, map[string]string{"code": code, "message": message})
}

func (f *fakePlatform) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/install/artifacts/VERSION" {
		if f.version == "" {
			http.Error(w, "worker install artifacts are not bundled with this API build", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, f.version+"\n")
		return
	}
	if r.URL.Path == "/openapi.json" {
		writeTestJSON(w, 200, map[string]any{"info": map[string]string{"version": "dev"}})
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	scopes, ok := f.keys[token]
	clusterPrefix := "/api/v1/kubernetes/clusters/"
	if !ok {
		apiError(w, 401, "key_invalid", "invalid API key")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/me":
		writeTestJSON(w, 200, map[string]any{
			"principal_type": f.principal, "org": map[string]string{"id": "org-1", "slug": "acme", "status": "active"},
			"effective_scopes": scopes, "key": map[string]string{"id": "key-1", "name": "laptop", "prefix": token[:8]},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/workers":
		page := map[string]any{"items": []map[string]any{{
			"id": "w1", "name": "host-a", "status": "online", "agent_version": "v1.4.0", "arch": "amd64", "address": "10.0.0.2",
			"draining": false, "fault_state": "ok",
		}}}
		if r.URL.Query().Get("cursor") == "" {
			page["next_cursor"] = "page2"
		} else {
			page["items"] = []map[string]any{{"id": "w2", "name": "host-b", "status": "offline", "agent_version": "v1.3.0", "arch": "arm64", "address": "10.0.0.3", "draining": true, "fault_state": "ok"}}
		}
		writeTestJSON(w, 200, page)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/kubernetes/clusters":
		if scopes["kubernetes"] == "" && scopes["*"] == "" {
			apiError(w, 403, "insufficient_scope", "kubernetes:read is required")
			return
		}
		writeTestJSON(w, 200, map[string]any{"items": f.clusters})
	case strings.HasPrefix(r.URL.Path, clusterPrefix):
		rest := strings.TrimPrefix(r.URL.Path, clusterPrefix)
		id, sub, _ := strings.Cut(rest, "/")
		if !f.hasCluster(id) {
			apiError(w, 404, "not_found", "kubernetes cluster not found")
			return
		}
		switch {
		case r.Method == http.MethodGet && sub == "nodes":
			writeTestJSON(w, 200, map[string]any{"items": []map[string]any{
				{"id": "n1", "cluster_id": id, "node_pool_id": "p1", "machine_name": "prod-server-1", "node_name": "prod-server-1", "state": "ready", "version": "v1.37.2+k3s1", "ready": true, "step": "done", "step_attempt": 1, "resource_version": 1, "created_at": "x", "updated_at": "x"},
				{"id": "n2", "cluster_id": id, "node_pool_id": "p2", "machine_name": "prod-agent-1", "state": "provisioning", "version": "v1.37.2+k3s1", "ready": false, "step": "join", "step_attempt": 2, "resource_version": 1, "created_at": "x", "updated_at": "x"},
			}})
		case r.Method == http.MethodPost && sub == "kubeconfig":
			if scopes["kubernetes_access"] != "write" {
				apiError(w, 403, "insufficient_scope", "kubernetes_access:write is required")
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if f.plainHTTP && body["direct"] != true {
				apiError(w, 409, "kubeconfig_requires_https", "Puzed Platform is reached at "+f.server.URL+", not over https, and kubectl never sends a kubeconfig's token over plain http, so a kubeconfig through Puzed Platform would always be refused. Serve Puzed Platform over https and set VMS_PUBLIC_URL to that address, or issue a direct kubeconfig")
				return
			}
			f.issued = append(f.issued, body)
			name := "puzed-" + f.clusterName(id)
			kubeconfig := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: %[1]s
  cluster:
    server: %[2]s/api/v1/kubernetes/clusters/%[3]s/proxy
users:
- name: %[1]s
  user:
    token: vms_kubeconfigtoken%[4]d
contexts:
- name: %[1]s
  context:
    cluster: %[1]s
    user: %[1]s
current-context: %[1]s
`, name, f.server.URL, id, len(f.issued))
			f.kubeconfig = kubeconfig
			w.Header().Set("Cache-Control", "no-store")
			writeTestJSON(w, 200, map[string]any{
				"kubeconfig": kubeconfig, "server": f.server.URL, "context": name, "role": "admin", "direct": false,
				"expires_at": "2026-11-30T11:00:00Z", "credential_id": "cred-1",
			})
		default:
			apiError(w, 404, "not_found", "not found")
		}
	case strings.HasPrefix(r.URL.Path, "/api/v1/private-network"):
		f.servePrivateNetwork(w, r, scopes)
	default:
		apiError(w, 404, "not_found", "not found: "+r.URL.Path)
	}
}

func (f *fakePlatform) hasCluster(id string) bool {
	return f.clusterName(id) != ""
}

func (f *fakePlatform) clusterName(id string) string {
	for _, cluster := range f.clusters {
		if cluster["id"] == id {
			return cluster["name"].(string)
		}
	}
	return ""
}

// result is one CLI run.
type result struct {
	code   int
	stdout string
	stderr string
}

// harness runs the CLI with a controlled environment.
type harness struct {
	t    *testing.T
	env  map[string]string
	home string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	home := t.TempDir()
	return &harness{
		t:    t,
		home: home,
		env: map[string]string{
			"HOME":         home,
			"PUZED_CONFIG": filepath.Join(home, ".config", "puzed", "config.json"),
			"KUBECONFIG":   filepath.Join(home, ".kube", "config"),
		},
	}
}

func (h *harness) configPath() string { return h.env["PUZED_CONFIG"] }

func (h *harness) run(stdin string, args ...string) result {
	h.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, Env{
		Stdin:   strings.NewReader(stdin),
		Stdout:  &stdout,
		Stderr:  &stderr,
		Getenv:  func(key string) string { return h.env[key] },
		Version: "v1.4.2",
	})
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (h *harness) mustRun(stdin string, args ...string) result {
	h.t.Helper()
	res := h.run(stdin, args...)
	if res.code != 0 {
		h.t.Fatalf("puzed %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), res.code, res.stdout, res.stderr)
	}
	return res
}

func (h *harness) login(f *fakePlatform) {
	h.t.Helper()
	h.mustRun(testKey+"\n", "login", "--url", f.URL())
}
