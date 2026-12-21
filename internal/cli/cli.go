// Package cli implements the puzed commands. Run is the whole program: main only
// supplies the process environment, so tests drive every command in-process.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/puzed/cli/internal/apiclient"
	"github.com/puzed/cli/internal/config"
)

// Exit codes.
const (
	ExitOK          = 0
	ExitFailed      = 1
	ExitUsage       = 2
	ExitAuth        = 3
	ExitUnreachable = 4
)

// Env is everything the commands take from the process.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	HTTP   *http.Client
	// StdinIsTerminal reports whether login should prompt; ReadSecret reads a line without echo.
	StdinIsTerminal func() bool
	ReadSecret      func() (string, error)
	// Version is the client's version; it defaults to the build's.
	Version string
}

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// authError is a local credential problem (not logged in, wrong principal).
type authError struct{ msg string }

func (e *authError) Error() string { return e.msg }

// exitCode maps an error to an exit code.
func exitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var usage *usageError
	var local *authError
	var apiErr *apiclient.APIError
	var unreachable *apiclient.UnreachableError
	switch {
	case errors.As(err, &usage):
		return ExitUsage
	case errors.As(err, &local):
		return ExitAuth
	case errors.As(err, &apiErr) && apiErr.AuthFailure():
		return ExitAuth
	case errors.As(err, &unreachable):
		return ExitUnreachable
	}
	return ExitFailed
}

type app struct {
	env Env
}

// Run runs one command line and returns the exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if env.Getenv == nil {
		env.Getenv = func(string) string { return "" }
	}
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if env.Stdin == nil {
		env.Stdin = strings.NewReader("")
	}
	if env.StdinIsTerminal == nil {
		env.StdinIsTerminal = func() bool { return false }
	}
	if env.Version == "" {
		env.Version = buildVersion()
	}
	a := &app{env: env}
	err := a.dispatch(ctx, args)
	if errors.Is(err, flag.ErrHelp) {
		return ExitOK
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "puzed: %s\n", err)
		var usage *usageError
		if errors.As(err, &usage) {
			fmt.Fprintln(env.Stderr, "Run `puzed help` for usage.")
		}
	}
	return exitCode(err)
}

const mainUsage = `puzed is the command-line client for Puzed Platform.

Usage:
  puzed <command> [flags]

Commands:
  login --url <api-url>        Store an API key (read from a prompt or standard input)
  logout                       Remove the stored key of the selected profile
  whoami                       Show the org, the key's name and its scopes
  workers ls                   List workers with state and version
  k8s clusters ls              List Kubernetes clusters
  k8s nodes ls                 List a cluster's nodes with readiness
  k8s kubeconfig               Print a kubeconfig for a cluster, or merge it with --merge
  network status               Show the private network, its relay and its workers
  network devices ls           List devices with address and last handshake
  network devices add <name>   Add a device; writes its configuration with a fresh key (--qr)
  network devices config <name> --key-file FILE
                               Print a device's configuration again with its key
  network devices revoke <name>
                               Revoke a device
  api <method> <path>          Send an authenticated request to the API
  version                      Show the client's and the API's versions

Every command takes --profile. Run 'puzed <command> --help' for its flags.

Environment:
  PUZED_API_URL, PUZED_API_KEY  Use this API and key instead of the stored profile (for CI)
  PUZED_PROFILE                 Select a stored profile
  PUZED_CLUSTER                 Default cluster for k8s commands (name or id)
  PUZED_CONFIG                  Config file (default ~/.config/puzed/config.json)

Exit codes: 0 success, 1 failure, 2 usage error, 3 authentication or permission error,
4 API unreachable.
`

func (a *app) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.env.Stderr, mainUsage)
		return usagef("no command given")
	}
	command, rest := args[0], args[1:]
	switch command {
	case "help", "-h", "--help":
		fmt.Fprint(a.env.Stdout, mainUsage)
		return nil
	case "login":
		return a.login(ctx, rest)
	case "logout":
		return a.logout(rest)
	case "whoami":
		return a.whoami(ctx, rest)
	case "workers":
		if len(rest) > 0 && (rest[0] == "ls" || rest[0] == "list") {
			return a.workersList(ctx, rest[1:])
		}
		return usagef("usage: puzed workers ls")
	case "k8s", "kubernetes":
		return a.k8s(ctx, rest)
	case "network":
		return a.network(ctx, rest)
	case "api":
		return a.rawAPI(ctx, rest)
	case "version", "--version":
		return a.version(ctx, rest)
	}
	return usagef("unknown command %q", command)
}

func (a *app) k8s(ctx context.Context, args []string) error {
	const usage = "usage: puzed k8s clusters ls | nodes ls | kubeconfig"
	if len(args) == 0 {
		return usagef(usage)
	}
	switch args[0] {
	case "clusters", "cluster":
		if len(args) > 1 && (args[1] == "ls" || args[1] == "list") {
			return a.clustersList(ctx, args[2:])
		}
	case "nodes", "node":
		if len(args) > 1 && (args[1] == "ls" || args[1] == "list") {
			return a.nodesList(ctx, args[2:])
		}
	case "kubeconfig":
		return a.kubeconfig(ctx, args[1:])
	case "-h", "--help", "help":
		fmt.Fprintln(a.env.Stdout, usage)
		return nil
	}
	return usagef(usage)
}

var flagValuePattern = regexp.MustCompile(`invalid (boolean )?value "[^"]*"`)

// command is a flag set for one command, with the flags every command shares.
type command struct {
	fs      *flag.FlagSet
	usage   func()
	profile string
	output  string
}

func (a *app) newCommand(name string, usage string, withOutput bool) *command {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	c := &command{fs: fs}
	fs.StringVar(&c.profile, "profile", "", "stored profile to use (default: PUZED_PROFILE, then the last login)")
	if withOutput {
		fs.StringVar(&c.output, "output", "", "output format: json")
	}
	// The flag package calls Usage on every parse error; only --help prints it.
	fs.Usage = func() {}
	c.usage = func() {
		fmt.Fprintf(a.env.Stdout, "Usage: %s\n\nFlags:\n", usage)
		fs.SetOutput(a.env.Stdout)
		fs.PrintDefaults()
		fs.SetOutput(io.Discard)
	}
	return c
}

// parse accepts flags before and after positional arguments, and returns the positionals.
func (c *command) parse(args []string, maxPositional int) ([]string, error) {
	var positional []string
	for {
		if err := c.fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				c.usage()
				return nil, err
			}
			// Never echo a flag's value: it may be a secret pasted in the wrong place.
			return nil, usagef("%s: %s", c.fs.Name(), flagValuePattern.ReplaceAllString(err.Error(), "invalid value"))
		}
		args = c.fs.Args()
		if len(args) == 0 {
			break
		}
		if args[0] == "--" {
			positional = append(positional, args[1:]...)
			break
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
	if len(positional) > maxPositional {
		// The argument is not echoed: it may be a secret pasted in the wrong place.
		if maxPositional == 0 {
			return nil, usagef("%s takes no arguments", c.fs.Name())
		}
		return nil, usagef("%s takes at most %d argument(s), got %d", c.fs.Name(), maxPositional, len(positional))
	}
	if c.output != "" && c.output != "json" {
		return nil, usagef("%s: --output must be json", c.fs.Name())
	}
	return positional, nil
}

func (c *command) json() bool { return c.output == "json" }

// session is a resolved API URL and key.
type session struct {
	client  *apiclient.Client
	url     string
	profile string
}

func (a *app) newClient(baseURL string, key string) *apiclient.Client {
	return &apiclient.Client{BaseURL: baseURL, Token: key, HTTP: a.env.HTTP, UserAgent: "puzed/" + a.env.Version}
}

// loadConfig reads the config file, printing its permission warning.
func (a *app) loadConfig() (string, *config.File, error) {
	path, err := config.Path(a.env.Getenv)
	if err != nil {
		return "", nil, err
	}
	file, warning, err := config.Load(path)
	if err != nil {
		return "", nil, err
	}
	if warning != "" {
		fmt.Fprintf(a.env.Stderr, "puzed: warning: %s\n", warning)
	}
	return path, file, nil
}

// session resolves the URL and key: PUZED_API_URL and PUZED_API_KEY first, then the profile.
// With both variables set the config file is not read.
func (a *app) session(profileFlag string) (*session, error) {
	rawURL := a.env.Getenv("PUZED_API_URL")
	key := a.env.Getenv("PUZED_API_KEY")
	profile := ""
	if rawURL == "" || key == "" {
		_, file, err := a.loadConfig()
		if err != nil {
			return nil, err
		}
		profile = config.SelectProfile(profileFlag, a.env.Getenv, file)
		stored, ok := file.Profiles[profile]
		if !ok && profileFlag != "" {
			return nil, usagef("no profile %q; run `puzed login --profile %s --url <api-url>`", profile, profile)
		}
		if rawURL == "" {
			rawURL = stored.URL
		}
		if key == "" {
			key = stored.APIKey
		}
	}
	if rawURL == "" || key == "" {
		return nil, &authError{msg: "not logged in: run `puzed login --url <api-url>`, or set PUZED_API_URL and PUZED_API_KEY"}
	}
	baseURL, err := apiclient.NormalizeBaseURL(rawURL)
	if err != nil {
		return nil, usagef("%v", err)
	}
	return &session{client: a.newClient(baseURL, key), url: baseURL, profile: profile}, nil
}
