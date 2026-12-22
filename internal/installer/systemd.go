// internal/installer/systemd.go

package installer

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/virtpriv/node/internal/system"
)

// installUnitName is the transient systemd unit that runs `vpn install-worker`
// outside the caller's SSH session scope so disconnects cannot kill the install.
const installUnitName = "vpn-install.service"

// startInstallWorkerUnit launches `vpn install-worker` as a transient systemd
// service using the currently running executable (so it works before step 1
// installs /usr/local/bin/vpn).
func startInstallWorkerUnit() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate vpn binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	// Clear any uncollected failed unit before starting a new transient unit.
	_ = exec.Command("systemctl", "reset-failed", installUnitName).Run()
	args := []string{
		"--unit=" + installUnitName,
		"--collect",
		"--quiet",
		"--description=Virtual Private Node installer",
		"--property=Type=exec",
		"--property=SyslogIdentifier=vpn-install",
		"--",
		exe, "install-worker",
	}
	out, err := exec.Command("systemd-run", args...).CombinedOutput()
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return fmt.Errorf("systemd-run: %s", msg)
	}
	if e, ok := errors.AsType[*exec.Error](err); ok {
		err = e.Err
	}
	return fmt.Errorf("systemd-run: %w", err)
}

// installWorkerUnitAlive reports whether vpn-install.service is currently active.
func installWorkerUnitAlive() (bool, error) {
	out, err := exec.Command("systemctl", "show", "--property=ActiveState", "--value", installUnitName).Output()
	if err != nil {
		return false, fmt.Errorf("read %s: %w", installUnitName, system.CommandError(err, nil))
	}
	switch state := strings.TrimSpace(string(out)); state {
	case "active", "activating", "deactivating", "reloading", "refreshing":
		return true, nil
	case "inactive", "failed":
		return false, nil
	default:
		return false, fmt.Errorf("%s is %q", installUnitName, state)
	}
}
