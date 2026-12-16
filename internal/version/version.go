package version

import "runtime/debug"

// Get returns the module version stamped into the binary at build time
// (a pseudo-version derived from the git commit when built inside the repo).
func Get() string {
	bi, ok := debug.ReadBuildInfo()
	if ok {
		return bi.Main.Version
	}

	return "unavailable"
}
