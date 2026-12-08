// Package version reports a binary's version from the best source it has.
package version

import "runtime/debug"

// String is stamped, the value `make install` sets from the git tag; else the
// module version `go install ...@vX.Y.Z` records; else the VCS revision of a
// local build; else "dev".
func String(stamped string) string {
	if stamped != "dev" && stamped != "" {
		return stamped
	}
	version := "dev"
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	rev, dirty := "", false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return version
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if dirty {
		rev += "-dirty"
	}
	return rev
}
