package component

import (
	"regexp"
	"strconv"
	"strings"
)

// Component identifies one pinned upstream program that VPN can install.
type Component string

const (
	Monero Component = "monero"
)

// All lists every pinned component.
var All = []Component{Monero}

var moneroVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// ValidVersion reports whether version matches the accepted shape for c.
func ValidVersion(c Component, version string) bool {
	switch c {
	case Monero:
		return moneroVersion.MatchString(version)
	}
	return false
}

// Name is how screens and logs name c.
func Name(c Component) string {
	switch c {
	case Monero:
		return "Monero"
	}
	return string(c)
}

// ArchiveName is the file name upstream gives the Linux amd64 archive of c at
// version. The node looks for exactly this name in a releases folder.
func ArchiveName(c Component, version string) string {
	switch c {
	case Monero:
		return "monero-linux-x64-v" + version + ".tar.bz2"
	}
	return ""
}

// ArchiveURL is where upstream publishes the archive of c at version.
func ArchiveURL(c Component, version string) string {
	switch c {
	case Monero:
		return "https://downloads.getmonero.org/cli/" + ArchiveName(c, version)
	}
	return ""
}

// ArchiveVersion returns the component and version an exact archive name
// belongs to, for the names ArchiveName gives and nothing else.
func ArchiveVersion(name string) (Component, string, bool) {
	for _, c := range All {
		prefix, suffix, _ := strings.Cut(ArchiveName(c, "\x00"), "\x00")
		rest, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		if version, ok := strings.CutSuffix(rest, suffix); ok && ValidVersion(c, version) {
			return c, version, true
		}
	}
	return "", "", false
}

// UsedArchive reports the component of an exact archive name whose version is
// the one this release pins or older. A node that runs this release has
// installed it or moved past it, so the file is no longer needed.
func UsedArchive(name string) (Component, bool) {
	c, version, ok := ArchiveVersion(name)
	if !ok {
		return "", false
	}
	pinned, _ := Pinned(c)
	return c, compareVersions(version, pinned) <= 0
}

// Pinned is the version and archive SHA-256 this release pins for c.
func Pinned(c Component) (version, sha256 string) {
	switch c {
	case Monero:
		return MoneroVersion, MoneroArchiveSHA256
	}
	return "", ""
}

// compareVersions compares two dot-separated numeric versions (such as
// Monero's four-part 0.18.5.5). Both inputs must be validated first.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, _ := strconv.Atoi(pa[i])
		nb, _ := strconv.Atoi(pb[i])
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
	}
	switch {
	case len(pa) < len(pb):
		return -1
	case len(pa) > len(pb):
		return 1
	default:
		return 0
	}
}
