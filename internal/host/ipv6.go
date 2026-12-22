package host

// IPv6 stays turned off on the host via sysctl. Writing /etc/sysctl.d alone
// does not prove IPv6 stayed off across a reboot or against network managers
// that re-enable IPv6 per interface, so CheckIPv6Disabled reads both vpn's
// sysctl file and the live kernel state under /proc.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/system"
)

const (
	procSysNetDir   = "/proc/sys/net"
	procIPv6ConfDir = "/proc/sys/net/ipv6/conf"
	procIfInet6File = "/proc/net/if_inet6"
)

// disableIPv6Settings is vpn's sysctl file. It turns IPv6 off for every
// existing interface, for interfaces added later, and for loopback.
const disableIPv6Settings = `# Virtual Private Node turns IPv6 off.
net.ipv6.conf.all.disable_ipv6 = 1
net.ipv6.conf.default.disable_ipv6 = 1
net.ipv6.conf.lo.disable_ipv6 = 1
`

// ipv6RequiredKnobs are the three sysctl keys disableIPv6Settings sets.
var ipv6RequiredKnobs = []string{"all", "default", "lo"}

// DisableIPv6 writes vpn's sysctl file and applies it to the running kernel.
func DisableIPv6() error {
	if err := os.MkdirAll(filepath.Dir(paths.DisableIPv6Conf), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(paths.DisableIPv6Conf), err)
	}
	if err := system.WriteFileRoot(paths.DisableIPv6Conf, []byte(disableIPv6Settings), 0o644); err != nil {
		return err
	}
	if disabled, err := ipv6AbsentInKernel(procSysNetDir, procIPv6ConfDir); err == nil && disabled {
		return nil
	}
	return system.RunRootSilent("sysctl", "--system")
}

// CheckIPv6Disabled is the fact "IPv6 is turned off": vpn's sysctl file is
// intact so the setting survives a restart, every interface in /proc has
// disable_ipv6 = 1, and no interface holds an IPv6 address.
func CheckIPv6Disabled() error {
	return checkIPv6Disabled(paths.DisableIPv6Conf, procSysNetDir, procIPv6ConfDir, procIfInet6File)
}

func checkIPv6Disabled(confFile, procNetDir, ipv6ConfDir, ifInet6Path string) error {
	var f findings

	data, err := os.ReadFile(confFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		f.add("found %s missing, so IPv6 would return after a restart", confFile)
	case err != nil:
		f.add("cannot read %s: %v", confFile, cannotRead("", unwrapPath(err)))
	case string(data) != disableIPv6Settings:
		f.add("found %s changed, so IPv6 may return after a restart", confFile)
	}

	absent, err := ipv6AbsentInKernel(procNetDir, ipv6ConfDir)
	if err != nil {
		f.add("cannot read %s: %v", ipv6ConfDir, cannotRead("", unwrapPath(err)))
		return f.err("undo what changed", "so IPv6 stays turned off")
	}
	if absent {
		// The kernel booted without an IPv6 stack (for example ipv6.disable=1).
		return f.err("undo what changed", "so IPv6 stays turned off")
	}

	entries, err := os.ReadDir(ipv6ConfDir)
	if err != nil {
		f.add("cannot read %s: %v", ipv6ConfDir, cannotRead("", unwrapPath(err)))
		return f.err("undo what changed", "so IPv6 stays turned off")
	}

	seen := map[string]bool{}
	flaggedIfaces := map[string]bool{}

	for _, name := range ipv6RequiredKnobs {
		seen[name] = true
		path := filepath.Join(ipv6ConfDir, name, "disable_ipv6")
		raw, err := os.ReadFile(path)
		if err != nil {
			f.add("cannot read %s: %v", path, cannotRead("", unwrapPath(err)))
			continue
		}
		if val := strings.TrimSpace(string(raw)); val != "1" {
			f.add("found net.ipv6.conf.%s.disable_ipv6 = %s, where vpn sets 1", name, val)
			if name == "lo" {
				flaggedIfaces["lo"] = true
			}
		}
	}

	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || seen[name] {
			continue
		}
		path := filepath.Join(ipv6ConfDir, name, "disable_ipv6")
		raw, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			// A transient interface disappeared between ReadDir and ReadFile.
			continue
		}
		if err != nil {
			f.add("cannot read %s: %v", path, cannotRead("", unwrapPath(err)))
			continue
		}
		if val := strings.TrimSpace(string(raw)); val != "1" {
			f.add("found IPv6 turned on for %s (net.ipv6.conf.%s.disable_ipv6 = %s)", name, name, val)
			flaggedIfaces[name] = true
		}
	}

	rawAddrs, err := os.ReadFile(ifInet6Path)
	if err != nil {
		f.add("cannot read %s: %v", ifInet6Path, cannotRead("", unwrapPath(err)))
	} else {
		for line := range strings.SplitSeq(string(rawAddrs), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if len(fields) >= 6 {
				iface := fields[5]
				if flaggedIfaces[iface] {
					continue
				}
				flaggedIfaces[iface] = true
				f.add("found an IPv6 address assigned to %s", iface)
			} else {
				f.add("found an IPv6 address in %s", ifInet6Path)
			}
		}
	}

	return f.err("undo what changed", "so IPv6 stays turned off")
}

// ipv6AbsentInKernel reports whether /proc/sys/net exists while
// /proc/sys/net/ipv6/conf does not, meaning the kernel has no IPv6 stack active.
func ipv6AbsentInKernel(procNetDir, ipv6ConfDir string) (bool, error) {
	if _, err := os.Stat(ipv6ConfDir); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if _, err := os.Stat(procNetDir); err != nil {
		return false, err
	}
	return true, nil
}

// ipv6Changed reports whether vpn's own sysctl file or any of the three sysctl
// values it sets (all, default, lo) differ from what vpn writes. A per-interface
// override by another program while vpn's file and those three knobs remain 1
// is left to the owner rather than offered to Put back, because reapplying
// sysctl --system when all.disable_ipv6 is already 1 is a kernel no-op on other
// interfaces.
func ipv6Changed() (string, error) {
	return ipv6ChangedWith(paths.DisableIPv6Conf, procSysNetDir, procIPv6ConfDir)
}

func ipv6ChangedWith(confFile, procNetDir, ipv6ConfDir string) (string, error) {
	const what = "turn IPv6 off"
	if found, err := filesChanged(what, ownFile{confFile, []string{disableIPv6Settings}}); found != "" || err != nil {
		return found, err
	}
	absent, err := ipv6AbsentInKernel(procNetDir, ipv6ConfDir)
	if err != nil {
		return "", cannotRead("", fmt.Errorf("cannot read %s: %w", ipv6ConfDir, unwrapPath(err)))
	}
	if absent {
		return "", nil
	}
	for _, name := range ipv6RequiredKnobs {
		path := filepath.Join(ipv6ConfDir, name, "disable_ipv6")
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", cannotRead("", fmt.Errorf("cannot read %s: %w", path, unwrapPath(err)))
		}
		if strings.TrimSpace(string(raw)) != "1" {
			return what, nil
		}
	}
	return "", nil
}
