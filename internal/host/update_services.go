package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/system"
	"github.com/virtpriv/node/internal/update/files"
	"github.com/virtpriv/node/internal/update/protocol"
)

// moneroServiceTimeout exceeds monerod.service's TimeoutStopSec=300 so systemd
// reaches its own stop limit before the update helper gives up waiting.
const moneroServiceTimeout = 10 * time.Minute

func UpdateUnit(c protocol.Component) string {
	switch c {
	case protocol.Monero:
		return "monerod.service"
	}
	return ""
}

func updateBinary(c protocol.Component) string {
	switch c {
	case protocol.Monero:
		return paths.MoneroBinary
	}
	return ""
}

type versionObserver struct {
	checkFile     func(path string, dir bool) error
	lstat         func(path string) (os.FileInfo, error)
	vpnVersion    func() (string, error)
	moneroVersion func() (string, error)
	moneroResidue []string
	moneroBinPath string
	vpnBinaryPath string
}

func ObserveUpdateVersions(vpn string, cfg *config.AppConfig) (protocol.Versions, error) {
	return observeUpdateVersions(vpn, cfg, versionObserver{
		checkFile: files.Check,
		lstat:     os.Lstat,
		vpnVersion: func() (string, error) {
			return system.RunRootOutputWithTimeout(10*time.Second, paths.BinaryPath, "version")
		},
		moneroVersion: func() (string, error) {
			return system.RunRootOutputWithTimeout(10*time.Second, paths.MoneroBinary, "--version")
		},
		moneroResidue: []string{paths.MoneroBinary, paths.MoneroConfigFile},
		moneroBinPath: paths.MoneroBinary,
		vpnBinaryPath: paths.BinaryPath,
	})
}

func observeUpdateVersions(vpn string, cfg *config.AppConfig, obs versionObserver) (protocol.Versions, error) {
	v := protocol.Versions{VPN: vpn}
	if err := obs.checkFile(obs.vpnBinaryPath, false); err != nil {
		return v, err
	}
	installed, err := obs.vpnVersion()
	if err != nil {
		return v, err
	}
	if strings.TrimSpace(installed) != vpn {
		return v, errors.New("VPN executable changed, reconnect before reviewing an update")
	}
	for _, c := range protocol.Components {
		if c == protocol.Monero && !cfg.MoneroEnabled {
			for _, p := range obs.moneroResidue {
				if _, err := obs.lstat(p); !os.IsNotExist(err) {
					return v, errors.New("monero installation disagrees with node configuration")
				}
			}
			continue
		}
		if err := obs.checkFile(obs.moneroBinPath, false); err != nil {
			return v, err
		}
		out, err := obs.moneroVersion()
		if err != nil {
			return v, fmt.Errorf("read %s version: %w", c, err)
		}
		version := componentVersion(c, out)
		if version == "" {
			return v, fmt.Errorf("unrecognized %s version", c)
		}
		switch c {
		case protocol.Monero:
			v.Monero = version
		}
	}
	return v, nil
}

// componentVersion finds the version in a program's own version output. A
// version in the format this build knows is preferred, so known releases read
// as they always have. Otherwise the first word that looks like a version is
// returned, because after a failed update the installed side must still name a
// program that a later release installed, so that its repair release can be
// reviewed.
func componentVersion(c protocol.Component, out string) string {
	later := ""
	for _, word := range strings.Fields(out) {
		word = strings.Trim(word, "()")
		word = strings.TrimPrefix(word, "v")
		if c == protocol.Monero {
			word = strings.TrimSuffix(word, "-release")
		}
		if protocol.ValidVersion(c, word) {
			return word
		}
		if later == "" && strings.Contains(word, ".") && protocol.SafeVersion(word) {
			later = word
		}
	}
	return later
}

func permitPath(runtimeDir string, c protocol.Component) string {
	return filepath.Join(runtimeDir, "update-allow-"+string(c))
}

func updateDropIn(systemdDir string, c protocol.Component) string {
	return filepath.Join(systemdDir, UpdateUnit(c)+".d", "90-vpn-update.conf")
}

// GuardUpdateServices requires a permit under /run, so a reboot closes the
// gate. Conditions are evaluated only at start. Removing the permit leaves a
// healthy process up.
func GuardUpdateServices(components []protocol.Component) error {
	return guardUpdateServices(paths.RuntimeDir, "/etc/systemd/system", func() error {
		return system.RunRoot("systemctl", "daemon-reload")
	}, components)
}

func guardUpdateServices(runtimeDir, systemdDir string, reload func() error, components []protocol.Component) error {
	if err := files.Directory(runtimeDir, 0755); err != nil {
		return err
	}
	for _, c := range components {
		if UpdateUnit(c) == "" {
			return errors.New("unsupported managed service")
		}
		permit := permitPath(runtimeDir, c)
		if err := files.Remove(permit); err != nil {
			return err
		}
		p := updateDropIn(systemdDir, c)
		if err := files.Directory(filepath.Dir(p), 0755); err != nil {
			return err
		}
		body := "[Unit]\nConditionPathExists=" + permit + "\n\n[Service]\nRestart=no\n"
		if err := files.Write(p, []byte(body), 0644); err != nil {
			return err
		}
	}
	return reload()
}

func ReleaseUpdateGuards(components []protocol.Component) error {
	return releaseUpdateGuards(paths.RuntimeDir, "/etc/systemd/system", func() error {
		return system.RunRoot("systemctl", "daemon-reload")
	}, components)
}

func releaseUpdateGuards(runtimeDir, systemdDir string, reload func() error, components []protocol.Component) error {
	for _, c := range components {
		if UpdateUnit(c) == "" {
			return errors.New("unsupported managed service")
		}
		if err := files.Remove(permitPath(runtimeDir, c)); err != nil {
			return err
		}
		p := updateDropIn(systemdDir, c)
		if err := files.Remove(p); err != nil {
			return err
		}
		// Leave independently owned drop-ins untouched and remove the drop-in
		// directory only when it is empty.
		entries, err := os.ReadDir(filepath.Dir(p))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && len(entries) == 0 {
			if err := os.Remove(filepath.Dir(p)); err != nil {
				return err
			}
			if err := files.Sync(systemdDir); err != nil {
				return err
			}
		}
	}
	return reload()
}

func updateServiceProperties(c protocol.Component) (map[string]string, error) {
	unit := UpdateUnit(c)
	if unit == "" {
		return nil, errors.New("unsupported managed service")
	}
	out, err := system.RunRootOutputWithTimeout(10*time.Second, "systemctl", "show", unit, "--property=MainPID,ControlPID,ActiveState,Result,Restart,NeedDaemonReload,DropInPaths")
	if err != nil {
		return nil, err
	}
	return parseServiceProperties(out), nil
}

func parseServiceProperties(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			m[k] = v
		}
	}
	return m
}

// The update worker recognises these with errors.Is to name a failure for
// Node Updates. Each follows the service name in the error text.
var (
	ErrUpdateServiceNotActive = errors.New("is not active")
	ErrUpdateServiceChanged   = errors.New("is running a different executable")
	ErrUpdateServiceStop      = errors.New("did not stop cleanly, no binaries were replaced")
)

func StopUpdateService(c protocol.Component) error {
	return stopUpdateService(c, paths.RuntimeDir, updateServiceProperties,
		func(unit string) error { return system.RunRoot("systemctl", "reset-failed", unit) },
		func(unit string) error {
			_, err := system.RunRootOutputWithTimeout(moneroServiceTimeout, "systemctl", "stop", unit)
			return err
		})
}

func stopUpdateService(
	c protocol.Component,
	runtimeDir string,
	props func(protocol.Component) (map[string]string, error),
	resetFailed func(unit string) error,
	stop func(unit string) error,
) error {
	unit := UpdateUnit(c)
	if unit == "" {
		return errors.New("unsupported managed service")
	}
	if err := files.Remove(permitPath(runtimeDir, c)); err != nil {
		return err
	}
	before, err := props(c)
	if err != nil {
		return err
	}
	if before["MainPID"] == "0" && before["ControlPID"] == "0" && (before["ActiveState"] == "inactive" || before["ActiveState"] == "failed") {
		// A previous failed invocation has already exited. Clear its systemd
		// start limit only on this explicitly admitted update/retry path.
		return resetFailed(unit)
	}
	if err := stop(unit); err != nil {
		return fmt.Errorf("stop %s: %w", c, err)
	}
	p, err := props(c)
	if err != nil {
		return err
	}
	if p["MainPID"] != "0" || p["ControlPID"] != "0" || p["ActiveState"] != "inactive" || p["Result"] != "success" {
		return fmt.Errorf("%s %w", c, ErrUpdateServiceStop)
	}
	return nil
}

func StartUpdateService(c protocol.Component) error {
	return startUpdateService(c, paths.RuntimeDir, "/etc/systemd/system", updateServiceProperties,
		func(unit string) error {
			_, err := system.RunRootOutputWithTimeout(moneroServiceTimeout, "systemctl", "start", unit)
			return err
		})
}

func startUpdateService(
	c protocol.Component,
	runtimeDir, systemdDir string,
	props func(protocol.Component) (map[string]string, error),
	start func(unit string) error,
) error {
	unit := UpdateUnit(c)
	if unit == "" {
		return errors.New("unsupported managed service")
	}
	p, err := props(c)
	if err != nil {
		return err
	}
	if p["Restart"] != "no" || p["NeedDaemonReload"] != "no" || !strings.Contains(p["DropInPaths"], updateDropIn(systemdDir, c)) {
		return errors.New("update service guard is not loaded")
	}
	permit := permitPath(runtimeDir, c)
	if err := files.Write(permit, []byte("permitted\n"), 0600); err != nil {
		return err
	}
	defer files.Remove(permit)
	return start(unit)
}

// CheckUpdateProcess verifies the running inode, not just systemd's active flag.
func CheckUpdateProcess(c protocol.Component) error {
	return checkUpdateProcess(c, updateServiceProperties,
		func(pid int) (os.FileInfo, error) { return os.Stat(fmt.Sprintf("/proc/%d/exe", pid)) },
		func(c protocol.Component) (os.FileInfo, error) { return os.Stat(updateBinary(c)) })
}

func checkUpdateProcess(
	c protocol.Component,
	props func(protocol.Component) (map[string]string, error),
	statLive func(pid int) (os.FileInfo, error),
	statInstalled func(protocol.Component) (os.FileInfo, error),
) error {
	if UpdateUnit(c) == "" {
		return errors.New("unsupported managed service")
	}
	p, err := props(c)
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(p["MainPID"])
	if err != nil || pid <= 0 || p["ActiveState"] != "active" {
		return fmt.Errorf("%s %w", c, ErrUpdateServiceNotActive)
	}
	live, err := statLive(pid)
	if err != nil {
		return err
	}
	installed, err := statInstalled(c)
	if err != nil {
		return err
	}
	if !os.SameFile(live, installed) {
		return fmt.Errorf("%s %w", c, ErrUpdateServiceChanged)
	}
	return nil
}
