package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/puzed/cli/internal/wireguard"
)

const testRelayKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE="

// servePrivateNetwork is the private network part of the fake API: one relay and the devices
// added through it. It checks scopes as the API does: networks:read, private_network:write.
func (f *fakePlatform) servePrivateNetwork(w http.ResponseWriter, r *http.Request, scopes map[string]string) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/private-network")
	if r.Method != http.MethodGet && scopes["private_network"] != "write" {
		apiError(w, 403, "insufficient_scope", "private_network:write is required")
		return
	}
	relay := map[string]any{"id": "m-relay", "kind": "worker", "name": "host-b", "address": "10.200.0.1", "endpoint": "203.0.113.10:51871", "public_key": testRelayKey,
		"relay": true, "routes": []string{"192.0.2.0/24"}, "accept_routes": false, "resource_version": 1, "created_at": "x", "updated_at": "x",
		"status": map[string]any{"state": "applied", "version": 4, "applied_version": 4, "peers": []any{}, "skipped_routes": []any{}}}
	// config is a device's wg-quick file as the API renders it: with a placeholder for the key.
	config := func(id string) (string, bool) {
		for _, d := range f.devices {
			if d["id"] == id {
				return fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = %s/32\nDNS = 10.200.0.1, vms.internal\n\n[Peer]\nPublicKey = %s\nAllowedIPs = 10.200.0.0/16, 192.0.2.0/24\nEndpoint = 203.0.113.10:51871\nPersistentKeepalive = 25\n",
					wireguard.PrivateKeyPlaceholder, d["address"], testRelayKey), true
			}
		}
		return "", false
	}
	switch {
	case r.Method == http.MethodGet && path == "":
		all := []any{relay}
		for _, d := range f.devices {
			all = append(all, d)
		}
		writeTestJSON(w, 200, map[string]any{"private_network": map[string]any{
			"exists": true, "enabled": true, "cidr": "10.200.0.0/16", "listen_port": 51871, "mtu": 1420, "dns_suffix": "vms.internal",
			"relay_member_id": "m-relay", "version": 4, "resource_version": 2, "members": all, "indirect_pairs": []any{},
		}})
	case r.Method == http.MethodPost && path == "/members":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.deviceBodies = append(f.deviceBodies, body)
		id := "m-dev" + string(rune('0'+len(f.devices)))
		device := map[string]any{"id": id, "kind": "device", "name": body["name"], "public_key": body["public_key"], "address": "10.200.0." + string(rune('2'+len(f.devices))),
			"key_fingerprint": "0123456789abcdef", "relay": false, "routes": []string{}, "accept_routes": false, "resource_version": 1, "created_at": "x", "updated_at": "x"}
		f.devices = append(f.devices, device)
		rendered, _ := config(id)
		writeTestJSON(w, 201, map[string]any{"member": device, "config": rendered})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/config"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/members/"), "/config")
		rendered, ok := config(id)
		if !ok {
			apiError(w, 404, "not_found", "device not found")
			return
		}
		writeTestJSON(w, 200, map[string]any{"config": rendered, "filename": "x.conf"})
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/members/"):
		id := strings.TrimPrefix(path, "/members/")
		kept := f.devices[:0:0]
		for _, d := range f.devices {
			if d["id"] != id {
				kept = append(kept, d)
			}
		}
		f.devices = kept
		writeTestJSON(w, 200, map[string]any{"version": 5})
	default:
		apiError(w, 404, "not_found", "not found")
	}
}

// Add generates the key locally, sends only the public key, writes the
// config 0600 and never overwrites; config re-renders it from the key file; ls and revoke work;
// --qr prints a code.
func TestNetworkDevices(t *testing.T) {
	f := newFakePlatform(t)
	f.keys[testKey]["private_network"] = "write"
	h := newHarness(t)
	h.login(f)
	out := filepath.Join(h.home, "laptop.conf")

	res := h.mustRun("", "network", "devices", "add", "laptop", "--out", out, "--qr")
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(out)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	private, err := wireguard.PrivateKeyFromConfig(string(raw))
	if err != nil || strings.Contains(string(raw), wireguard.PrivateKeyPlaceholder) {
		t.Fatalf("config without its key:\n%s", raw)
	}
	public, _ := wireguard.PublicKeyOf(private)
	body := f.deviceBodies[0]
	if body["public_key"] != public || body["kind"] != "device" || body["private_key"] != nil {
		t.Fatalf("sent %v", body)
	}
	sent, _ := json.Marshal(f.deviceBodies)
	if strings.Contains(string(sent), private) || strings.Contains(res.stdout, private) {
		t.Fatal("the private key left the machine or was printed")
	}
	if !strings.Contains(string(raw), "Endpoint = 203.0.113.10:51871") || !strings.Contains(res.stdout, "wg-quick up") || !strings.Contains(res.stdout, "█") {
		t.Fatalf("stdout:\n%s\nconfig:\n%s", res.stdout, raw)
	}

	// Never overwritten.
	if res := h.run("", "network", "devices", "add", "laptop2", "--out", out); res.code == 0 || !strings.Contains(res.stderr, "never overwritten") {
		t.Fatalf("overwrite = %+v", res)
	}
	if len(f.deviceBodies) != 1 {
		t.Fatal("a refused add still registered a device")
	}

	res = h.mustRun("", "network", "devices", "config", "laptop", "--key-file", out)
	if res.stdout != string(raw) {
		t.Fatalf("config again:\n%s\nwant:\n%s", res.stdout, raw)
	}
	res = h.mustRun("", "network", "devices", "ls", "--output", "json")
	var devices []map[string]any
	if err := json.Unmarshal([]byte(res.stdout), &devices); err != nil || len(devices) != 1 || devices[0]["name"] != "laptop" {
		t.Fatalf("ls = %s", res.stdout)
	}
	res = h.mustRun("", "network", "status")
	if !strings.Contains(res.stdout, "relay host-b") || !strings.Contains(res.stdout, "applied") {
		t.Fatalf("status = %s", res.stdout)
	}
	res = h.mustRun("", "network", "devices", "revoke", "laptop")
	if !strings.Contains(res.stdout, "version 5") || len(f.devices) != 0 {
		t.Fatalf("revoke = %s", res.stdout)
	}
	// Without private_network:write, add is refused with the permission exit code.
	delete(f.keys[testKey], "private_network")
	if res := h.run("", "network", "devices", "add", "phone", "--out", filepath.Join(h.home, "phone.conf")); res.code != ExitAuth {
		t.Fatalf("without the scope = %+v", res)
	}
}
