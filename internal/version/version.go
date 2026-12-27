package version

import (
	"regexp"
	"runtime/debug"
)

var release string

var tagged = regexp.MustCompile(`^v\d+\.\d+\.\d+(-[a-z]+\.\d+)?$`)

func Version() string {
	if release != "" {
		return release
	}
	// "go install" builds a tagged module without setting release. Go also makes up versions for
	// untagged commits, for which there is no probe image.
	if info, ok := debug.ReadBuildInfo(); ok && tagged.MatchString(info.Main.Version) {
		return info.Main.Version[1:]
	}
	return "dev"
}

func ProbeImage() string { return "ghcr.io/areebahmeddd/superbox-probe:" + Version() }
