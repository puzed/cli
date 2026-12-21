package apiclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNormalizeBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://puzed.example":         "https://puzed.example",
		" https://puzed.example/ ":      "https://puzed.example",
		"https://puzed.example/api/v1/": "https://puzed.example",
		"http://10.0.0.1:8080/prefix/":  "http://10.0.0.1:8080/prefix",
	} {
		if got, err := NormalizeBaseURL(in); err != nil || got != want {
			t.Fatalf("NormalizeBaseURL(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "puzed.example", "ftp://x", "https://x/?a=1", "https:///path"} {
		if _, err := NormalizeBaseURL(bad); err == nil {
			t.Fatalf("NormalizeBaseURL(%q) accepted", bad)
		}
	}
}

func TestParseErrorUnderstandsEveryErrorShape(t *testing.T) {
	cases := []struct {
		body        string
		code, msg   string
		description string
	}{
		{`{"code":"insufficient_scope","message":"kubernetes:read is required"}`, "insufficient_scope", "kubernetes:read is required", "server error"},
		{`{"title":"Unprocessable Entity","status":422,"detail":"validation failed"}`, "", "validation failed", "problem document"},
		{`{"kind":"Status","message":"the proxy needs kubernetes_access:write","reason":"Forbidden","details":{"causes":[{"reason":"insufficient_scope"}]}}`, "insufficient_scope", "the proxy needs kubernetes_access:write", "Status from the proxy"},
		{`{"kind":"Status","message":"deployments.apps \"x\" is forbidden","reason":"Forbidden"}`, "Forbidden", `deployments.apps "x" is forbidden`, "Status from the cluster"},
		{"<html>bad gateway</html>", "", "<html>bad gateway</html>", "not JSON"},
	}
	for _, tc := range cases {
		err := ParseError(403, []byte(tc.body))
		if err.Code != tc.code || err.Message != tc.msg || !err.AuthFailure() {
			t.Fatalf("%s: %+v", tc.description, err)
		}
	}
	if (&APIError{Status: 404}).AuthFailure() {
		t.Fatal("404 is not an auth failure")
	}
}

func TestDoSendsTheBearerKeyAndReportsUnreachable(t *testing.T) {
	var auth, agent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, agent = r.Header.Get("Authorization"), r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(`{"principal_type":"api_key","org":{"id":"o","slug":"acme","status":"active"},"effective_scopes":{}}`))
	}))
	client := &Client{BaseURL: server.URL, Token: "vms_k", UserAgent: "puzed/test"}
	me, err := client.GetMe(context.Background())
	if err != nil || me.Org.Slug != "acme" || auth != "Bearer vms_k" || agent != "puzed/test" {
		t.Fatalf("GetMe = %+v, %v; auth %q agent %q", me, err, auth, agent)
	}
	server.Close()
	_, err = client.GetMe(context.Background())
	var unreachable *UnreachableError
	if !errors.As(err, &unreachable) {
		t.Fatalf("closed server: %T %v", err, err)
	}
}
