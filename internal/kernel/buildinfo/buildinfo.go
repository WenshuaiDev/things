// Package buildinfo exposes the identity of the running platform binary.
package buildinfo

// The supported build entry point sets both values at link time.
var (
	version = "devel"
	commit  = "unknown"
)

type Info struct {
	Version string
	Commit  string
}

func Current() Info {
	return Info{Version: version, Commit: commit}
}
