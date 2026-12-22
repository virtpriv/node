// internal/system/exec.go

package system

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/virtpriv/node/internal/logger"
)

// maxCapturedStderr caps diagnostic stderr retained for command errors so a
// noisy subprocess cannot grow memory without bound. Excess bytes are
// discarded rather than failing writes, so a succeeding command that writes
// warnings to stderr is never broken by SIGPIPE.
const maxCapturedStderr = 8 << 10

// StderrBuffer retains up to maxCapturedStderr bytes written to it and
// discards any further bytes without returning an error.
type StderrBuffer struct {
	buf bytes.Buffer
}

func (b *StderrBuffer) Write(p []byte) (int, error) {
	if remain := maxCapturedStderr - b.buf.Len(); remain > 0 {
		b.buf.Write(p[:min(len(p), remain)])
	}
	return len(p), nil
}

// Bytes returns the retained stderr bytes.
func (b *StderrBuffer) Bytes() []byte {
	return b.buf.Bytes()
}

// CommandError attaches captured stderr to a failed command error while
// preserving error unwrapping (%w). When stderr is empty and err wraps an
// *exec.ExitError with Stderr (as cmd.Output populates), that stderr is used.
// Runs of whitespace are collapsed so multi-line tool diagnostics fit cleanly
// in single-line errors and logs.
func CommandError(err error, stderr []byte) error {
	if err == nil {
		return nil
	}
	msg := collapseWhitespace(string(stderr))
	if msg == "" {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			msg = collapseWhitespace(string(exitErr.Stderr))
		}
	}
	if msg == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, msg)
}

// CommandContextError is CommandError for commands run with a context. When
// ctx has ended (for example on timeout), ctx.Err() becomes the wrapped error
// while preserving any stderr captured before termination.
func CommandContextError(ctx context.Context, err error, stderr []byte) error {
	if err == nil {
		return nil
	}
	if len(stderr) == 0 {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			stderr = exitErr.Stderr
		}
	}
	if ctx != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return CommandError(err, stderr)
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Run executes a command and returns an error with output on failure.
func Run(name string, args ...string) error {
	return run(nil, name, args...)
}

func run(env []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %s: %s", name, strings.Join(args, " "), err, output)
	}
	return nil
}

// requireRoot checks the process's effective UID. It never elevates privileges.
// The root installer, vpnd and its jobs can use these wrappers.
// Unprivileged callers must use vpnd's fixed requests for root work.
func requireRoot(name string) error {
	if os.Geteuid() == 0 {
		return nil
	}
	return fmt.Errorf(
		"%s requires root: this operation must go through "+
			"vpnd, not run directly. This is a bug worth reporting", name)
}

// RunRoot requires the process to be root, then executes the command directly.
func RunRoot(name string, args ...string) error {
	if err := requireRoot(name); err != nil {
		return err
	}
	return Run(name, args...)
}

// RunRootCLocale is RunRoot with the program's messages in the C locale, so
// that the caller can recognize one and they read the same on every machine.
func RunRootCLocale(name string, args ...string) error {
	if err := requireRoot(name); err != nil {
		return err
	}
	return run([]string{"LC_ALL=C"}, name, args...)
}

// RunOutput returns trimmed stdout on success and discards stdout on error,
// attaching any captured stderr to the returned error.
func RunOutput(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Stderr = nil
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), CommandError(err, nil))
	}
	return strings.TrimSpace(string(output)), nil
}

// commandWaitDelay bounds how long a command's output is still read after
// its timeout, or after it exits, when a child process it left behind keeps
// the output open.
const commandWaitDelay = 2 * time.Second

// RunOutputWithTimeout returns trimmed stdout on success using its own timeout.
// It does not accept a caller context. Stdout is discarded on error, while any
// captured stderr is attached to the returned error. Expiry kills the command.
// A child process that still holds the output then delays the return by at
// most commandWaitDelay. A command that exits but leaves a child holding its
// output or error stream for longer than that fails, and its output is
// discarded.
func RunOutputWithTimeout(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = nil
	cmd.WaitDelay = commandWaitDelay
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), CommandContextError(ctx, err, nil))
	}
	return strings.TrimSpace(string(output)), nil
}

// RunRootOutputWithTimeout requires root and uses RunOutputWithTimeout's
// output and timeout behavior, including its bounded wait for output.
func RunRootOutputWithTimeout(timeout time.Duration, name string, args ...string) (string, error) {
	if err := requireRoot(name); err != nil {
		return "", err
	}
	return RunOutputWithTimeout(timeout, name, args...)
}

// RunSilent executes a command and discards all output.
func RunSilent(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run()
}

// RunRootSilent requires root and executes a command, discarding all output.
func RunRootSilent(name string, args ...string) error {
	if err := requireRoot(name); err != nil {
		return err
	}
	return RunSilent(name, args...)
}

// WriteFileRoot requires root and replaces path with content and mode perm,
// so that a power cut leaves either the old file or the complete new one.
// The new file is root owned. Callers must ensure the destination is suitable.
// Failures are logged centrally.
func WriteFileRoot(path string, content []byte, perm os.FileMode) error {
	return writeFileRootLogged(path, func() error {
		return writeFile(path, content, perm, keepOwner, keepOwner)
	})
}

// WriteFileRootOwned is WriteFileRoot for a file another account reads. The
// file reaches its name already owned by owner and group, so that account
// never finds a new file it cannot read. If the owner or the group cannot be
// found, or the owner cannot be set, the old file is left as it was.
func WriteFileRootOwned(path string, content []byte, perm os.FileMode, owner, group string) error {
	return writeFileRootLogged(path, func() error {
		uid, gid, err := lookupOwner(owner, group)
		if err != nil {
			return fmt.Errorf("write %s: look up owner: %w", path, err)
		}
		return writeFile(path, content, perm, uid, gid)
	})
}

func writeFileRootLogged(path string, write func() error) error {
	err := requireRoot("write " + path)
	if err == nil {
		err = write()
	}
	if err != nil {
		logger.System("%v", err)
	}
	return err
}

// lookupOwner returns the numeric ids of an account and a group.
func lookupOwner(owner, group string) (uid, gid int, err error) {
	u, err := user.Lookup(owner)
	if err != nil {
		return 0, 0, err
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return 0, 0, err
	}
	if uid, err = strconv.Atoi(u.Uid); err != nil {
		return 0, 0, fmt.Errorf("account %s has id %q", owner, u.Uid)
	}
	if gid, err = strconv.Atoi(g.Gid); err != nil {
		return 0, 0, fmt.Errorf("group %s has id %q", group, g.Gid)
	}
	return uid, gid, nil
}

// keepOwner leaves the owner or the group as the new file gets it.
const keepOwner = -1

// writeFile writes a private temporary file with an unused random name in the
// target's folder, sets the owner and then the final mode, saves it to disk,
// renames it over the target and then saves the folder. The owner is set on
// the open file, which never follows a link. The rename replaces a link at the
// target instead of writing through it. If a step before the rename fails, the
// target is left as it was and the temporary file is removed. A failure to
// save the folder is returned after the target has been replaced.
func writeFile(path string, content []byte, perm os.FileMode, uid, gid int) error {
	fail := func(step string, err error) error {
		return fmt.Errorf("write %s: %s: %w", path, step, err)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fail("create temporary", err)
	}
	tmpPath := tmp.Name()
	published := false
	defer func() {
		if !published {
			tmp.Close()
			os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(content); err != nil {
		return fail("write temporary", err)
	}
	// Before the mode, since changing the owner can clear mode bits.
	if uid != keepOwner || gid != keepOwner {
		if err := tmp.Chown(uid, gid); err != nil {
			return fail("set owner", err)
		}
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail("set mode", err)
	}
	if err := tmp.Sync(); err != nil {
		return fail("sync temporary", err)
	}
	if err := tmp.Close(); err != nil {
		return fail("close temporary", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fail("replace", err)
	}
	published = true

	folder, err := os.Open(dir)
	if err != nil {
		return fail("open folder", err)
	}
	defer folder.Close()
	if err := folder.Sync(); err != nil {
		return fail("sync folder", err)
	}
	return nil
}

// TorSocksProxy is Debian Tor's default local SOCKS5 address.
const TorSocksProxy = "127.0.0.1:9050"

var (
	torSocksProxy      = TorSocksProxy
	downloadRetryDelay = 2 * time.Second
)

// torCurlArgs builds curl arguments that route an HTTPS request strictly
// through Tor's SOCKS5 proxy with remote DNS resolution.
//
//   - -q (must be first): ignore any user or root .curlrc.
//   - --socks5-hostname 127.0.0.1:9050: send TCP and DNS through Tor.
//   - --noproxy "": prevent NO_PROXY / no_proxy env vars from bypassing Tor.
//   - --proto =https --proto-redir =https: forbid plaintext HTTP or other
//     schemes, including after redirects.
//   - -fsSL: fail on HTTP 4xx/5xx, stay silent except on errors, follow
//     redirects.
//   - --proxy-user <random>:x: unique SOCKS5 credential per call so Tor's
//     default IsolateSOCKSAuth assigns a separate circuit.
func torCurlArgs(extra ...string) ([]string, error) {
	user, err := torIsolationUser()
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, 12+len(extra))
	args = append(args,
		"-q",
		"--socks5-hostname", torSocksProxy,
		"--proxy-user", user+":x",
		"--noproxy", "",
		"--proto", "=https",
		"--proto-redir", "=https",
		"-fsSL",
	)
	args = append(args, extra...)
	return args, nil
}

func torIsolationUser() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate Tor circuit isolation token: %w", err)
	}
	return "vpn-" + hex.EncodeToString(b[:]), nil
}

// FetchOverTor fetches an HTTPS URL through Tor's SOCKS5 proxy using curl and
// returns its trimmed response body. Each call runs on a fresh Tor circuit.
// timeout is curl's transfer limit (--max-time); the subprocess wait allows a
// small grace margin beyond timeout so curl can exit cleanly.
func FetchOverTor(timeout time.Duration, url string) (string, error) {
	if _, err := exec.LookPath("curl"); err != nil {
		return "", fmt.Errorf("curl not available, cannot fetch over Tor")
	}
	secs := strconv.FormatFloat(max(timeout.Seconds(), 1), 'f', -1, 64)
	args, err := torCurlArgs("--max-time", secs, "--", url)
	if err != nil {
		return "", err
	}
	return RunOutputWithTimeout(timeout+5*time.Second, "curl", args...)
}

// DownloadRequireTor fetches an HTTPS URL to dest through Tor's SOCKS5 proxy
// using curl. It makes up to three attempts, with two-second gaps, each on a
// separate Tor circuit. Each attempt has a 60-second connect timeout and an
// 1800-second transfer limit. Partial files left by a failed attempt are
// removed.
func DownloadRequireTor(url, dest string) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		lastErr = doDownload(url, dest)
		if lastErr == nil {
			return nil
		}
		if attempt < 2 {
			time.Sleep(downloadRetryDelay)
		}
	}
	return lastErr
}

// doDownload runs one curl fetch through Tor's SOCKS5 proxy.
func doDownload(url, dest string) error {
	if _, err := exec.LookPath("curl"); err != nil {
		return fmt.Errorf("curl not available, cannot download over Tor")
	}
	args, err := torCurlArgs(
		"--connect-timeout", "60",
		"--max-time", "1800",
		"-o", dest,
		"--", url,
	)
	if err != nil {
		return err
	}
	if err := Run("curl", args...); err != nil {
		_ = os.Remove(dest)
		return err
	}
	return nil
}

// ReadFileRoot requires the process to be root and returns os.ReadFile's result,
// preserving errors for os.IsNotExist checks.
func ReadFileRoot(path string) ([]byte, error) {
	if os.Geteuid() == 0 {
		return os.ReadFile(path)
	}
	return nil, requireRoot("read " + path)
}
