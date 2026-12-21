package cli

import "runtime/debug"

// Version is set by release builds: -ldflags "-X github.com/puzed/cli/internal/cli.Version=v1.2.3".
var Version = ""

// buildVersion is the release version, the module version of a `go install`, or "dev".
func buildVersion() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
