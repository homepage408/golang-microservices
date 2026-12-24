// Package buildinfo exposes the version and commit a binary was built from.
package buildinfo

import "runtime/debug"

const unknown = "unknown"

// version and commit are set at build time with -ldflags "-X ...".
var (
	version = "dev"
	commit  = ""
)

// Info identifies a build.
type Info struct {
	Version string
	Commit  string
}

// Get returns the build information. When no commit was set at build time, it
// falls back to the VCS revision the Go toolchain embeds in the binary.
func Get() Info {
	return resolve(version, commit, debug.ReadBuildInfo)
}

func resolve(version, commit string, read func() (*debug.BuildInfo, bool)) Info {
	info := Info{Version: version, Commit: commit}
	if info.Commit != "" {
		return info
	}

	info.Commit = unknown
	bi, ok := read()
	if !ok {
		return info
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" && s.Value != "" {
			info.Commit = s.Value
		}
	}
	return info
}
