package host

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/update/files"
)

// stagingBoard publishes deliberately shared credentials and display facts to
// the admin user (group vpn) without exposing daemon-private files.
type stagingBoard struct {
	dir string
	gid int
}

func productionStagingBoard() (stagingBoard, error) {
	if os.Geteuid() != 0 {
		return stagingBoard{}, fmt.Errorf("credential staging requires root")
	}
	gid, err := vpnGID()
	if err != nil {
		return stagingBoard{}, err
	}
	return stagingBoard{dir: paths.StateDir, gid: gid}, nil
}

// writeBoard accepts only the fixed destinations selected by host operations.
func writeBoard(path string, data []byte) error {
	b, err := productionStagingBoard()
	if err != nil {
		return err
	}
	return b.write(path, data, os.Rename)
}

// StageMoneroRPCPassword publishes the generated Monero RPC password so the
// unprivileged TUI can query local RPC and show wallet connection credentials.
func StageMoneroRPCPassword(password string) error {
	return writeBoard(paths.StateMoneroRPCPass, []byte(password+"\n"))
}

// StageMoneroRPCOnion publishes the Tor v3 hostname for Monero's restricted
// remote-wallet RPC hidden service.
func StageMoneroRPCOnion(hostname string) error {
	if !ValidV3OnionHostname(hostname) {
		return fmt.Errorf("invalid Monero onion hostname %q", hostname)
	}
	return writeBoard(paths.StateMoneroRPCOnion, []byte(hostname+"\n"))
}

func vpnGID() (int, error) {
	g, err := user.LookupGroup(paths.AdminUser)
	if err != nil {
		return 0, fmt.Errorf("credential staging needs the %s group: %w", paths.AdminUser, err)
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return 0, fmt.Errorf("group %s has id %q", paths.AdminUser, g.Gid)
	}
	return gid, nil
}

// ensureDir creates the board directory with root:vpn 0750, refusing symlinks
// or non-root ownership.
func (b stagingBoard) ensureDir() error {
	if err := os.MkdirAll(filepath.Dir(b.dir), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(b.dir), err)
	}
	if err := os.MkdirAll(b.dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", b.dir, err)
	}
	fi, err := os.Lstat(b.dir)
	if err != nil {
		return fmt.Errorf("stat %s: %w", b.dir, err)
	}
	if !fi.Mode().IsDir() {
		return fmt.Errorf("%s is not a directory, refusing to stage", b.dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
		return fmt.Errorf("%s is not owned by root, refusing to stage", b.dir)
	}
	if err := os.Chown(b.dir, 0, b.gid); err != nil {
		return fmt.Errorf("chown %s: %w", b.dir, err)
	}
	return os.Chmod(b.dir, 0o750)
}

func (b stagingBoard) write(path string, data []byte, rename func(string, string) error) error {
	if err := b.ensureDir(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(b.dir, "."+filepath.Base(path)+".tmp-")
	if err != nil {
		return fmt.Errorf("stage %s: %w", path, err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("stage %s: write: %w", path, err)
	}
	if err := tmp.Chmod(0o640); err != nil {
		tmp.Close()
		return fmt.Errorf("stage %s: chmod: %w", path, err)
	}
	if err := tmp.Chown(0, b.gid); err != nil {
		tmp.Close()
		return fmt.Errorf("stage %s: chown: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("stage %s: sync: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("stage %s: close: %w", path, err)
	}
	if err := rename(tmpPath, filepath.Join(b.dir, filepath.Base(path))); err != nil {
		return fmt.Errorf("stage %s: rename: %w", path, err)
	}
	if err := files.Sync(b.dir); err != nil {
		return fmt.Errorf("stage %s: %w", path, err)
	}
	return nil
}
