package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/puzed/cli/internal/apiclient"
	"github.com/puzed/cli/internal/config"
)

func (a *app) readKey(baseURL string) (string, error) {
	if a.env.StdinIsTerminal() && a.env.ReadSecret != nil {
		fmt.Fprintf(a.env.Stderr, "API key for %s: ", baseURL)
		key, err := a.env.ReadSecret()
		fmt.Fprintln(a.env.Stderr)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(key), nil
	}
	line, err := bufio.NewReader(a.env.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (a *app) login(ctx context.Context, args []string) error {
	cmd := a.newCommand("login", "puzed login --url <api-url> [--profile name]\n\nThe API key is read from a prompt on a terminal, otherwise one line from standard input.\nIt is never taken as an argument.", false)
	var rawURL string
	cmd.fs.StringVar(&rawURL, "url", "", "the Puzed Platform address, e.g. https://puzed.example.com (default: PUZED_API_URL, then the profile's)")
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	path, file, err := a.loadConfig()
	if err != nil {
		return err
	}
	profile := cmd.profile
	if profile == "" {
		profile = a.env.Getenv("PUZED_PROFILE")
	}
	if profile == "" {
		profile = config.DefaultProfile
	}
	if rawURL == "" {
		rawURL = a.env.Getenv("PUZED_API_URL")
	}
	if rawURL == "" {
		rawURL = file.Profiles[profile].URL
	}
	if rawURL == "" {
		return usagef("login: --url is required")
	}
	baseURL, err := apiclient.NormalizeBaseURL(rawURL)
	if err != nil {
		return usagef("login: %v", err)
	}
	if insecureURL(baseURL) {
		fmt.Fprintf(a.env.Stderr, "puzed: warning: %s is plain http; the API key will cross the network unencrypted\n", baseURL)
	}
	key, err := a.readKey(baseURL)
	if err != nil {
		return err
	}
	if key == "" {
		return usagef("login: no API key given")
	}
	client := a.newClient(baseURL, key)
	me, err := client.GetMe(ctx)
	if err != nil {
		return err
	}
	if me.PrincipalType != "api_key" || me.Key == nil {
		return &authError{msg: fmt.Sprintf("login: that credential is a %s, not an API key; create one under API keys", me.PrincipalType)}
	}
	file.Profiles[profile] = config.Profile{URL: baseURL, APIKey: key}
	file.CurrentProfile = profile
	if err := config.Save(path, file); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stdout, "Logged in to %s as API key %q (%s...) in org %s; saved as profile %q in %s\n", baseURL, me.Key.Name, me.Key.Prefix, me.Org.Slug, profile, path)
	return nil
}

// insecureURL reports a plain-http URL to anything but this machine.
func insecureURL(baseURL string) bool {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme != "http" {
		return false
	}
	host := parsed.Hostname()
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func (a *app) logout(args []string) error {
	cmd := a.newCommand("logout", "puzed logout [--profile name]", false)
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	path, file, err := a.loadConfig()
	if err != nil {
		return err
	}
	profile := config.SelectProfile(cmd.profile, a.env.Getenv, file)
	if _, ok := file.Profiles[profile]; !ok {
		fmt.Fprintf(a.env.Stdout, "Profile %q is not logged in\n", profile)
		return nil
	}
	delete(file.Profiles, profile)
	if file.CurrentProfile == profile {
		file.CurrentProfile = ""
	}
	if err := config.Save(path, file); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stdout, "Logged out of profile %q; its key is no longer stored (it is still valid until revoked)\n", profile)
	return nil
}

func (a *app) whoami(ctx context.Context, args []string) error {
	cmd := a.newCommand("whoami", "puzed whoami [--output json]", true)
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	s, err := a.session(cmd.profile)
	if err != nil {
		return err
	}
	me, err := s.client.GetMe(ctx)
	if err != nil {
		return err
	}
	if cmd.json() {
		return writeJSON(a.env.Stdout, me)
	}
	out := a.env.Stdout
	fmt.Fprintf(out, "API:     %s\n", s.url)
	fmt.Fprintf(out, "Org:     %s\n", me.Org.Slug)
	switch {
	case me.Key != nil:
		fmt.Fprintf(out, "Key:     %s (%s...)\n", me.Key.Name, me.Key.Prefix)
	default:
		fmt.Fprintf(out, "Principal: %s\n", me.PrincipalType)
	}
	scopes := make([]string, 0, len(me.EffectiveScopes))
	for resource, level := range me.EffectiveScopes {
		if level == "" || level == "none" {
			continue
		}
		scopes = append(scopes, resource+":"+level)
	}
	sort.Strings(scopes)
	fmt.Fprintf(out, "Scopes:  %s\n", strings.Join(scopes, " "))
	return nil
}

func (a *app) version(ctx context.Context, args []string) error {
	cmd := a.newCommand("version", "puzed version [--output json]", true)
	if _, err := cmd.parse(args, 0); err != nil {
		return err
	}
	result := struct {
		Client string `json:"client"`
		API    string `json:"api,omitempty"`
		URL    string `json:"url,omitempty"`
	}{Client: a.env.Version}
	s, sessionErr := a.session(cmd.profile)
	if sessionErr == nil {
		apiVersion, err := apiVersion(ctx, s.client)
		if err != nil {
			return err
		}
		result.API, result.URL = apiVersion, s.url
	}
	if cmd.json() {
		return writeJSON(a.env.Stdout, result)
	}
	fmt.Fprintf(a.env.Stdout, "Client: %s\n", result.Client)
	if result.API != "" {
		fmt.Fprintf(a.env.Stdout, "API:    %s (%s)\n", result.API, result.URL)
	} else {
		fmt.Fprintf(a.env.Stdout, "API:    unknown (not logged in)\n")
	}
	return nil
}

// apiVersion is the platform's version: the bundled /install/artifacts/VERSION, else the
// info.version of /openapi.json.
func apiVersion(ctx context.Context, client *apiclient.Client) (string, error) {
	resp, err := client.Request(ctx, http.MethodGet, "/install/artifacts/VERSION", nil, "", nil)
	if err != nil {
		return "", err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		if version := strings.TrimSpace(string(raw)); version != "" {
			return version, nil
		}
	}
	var doc struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := client.Do(ctx, http.MethodGet, "/openapi.json", nil, nil, &doc); err != nil {
		return "", err
	}
	return doc.Info.Version, nil
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
