package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/update/files"
)

// Authentication uses the owner's password. Credential caching remains host
// policy: neither installation nor the running TUI writes a timeout override.
const operatorSudoPolicy = "# Virtual Private Node owner access\n" +
	"Defaults:vpn authenticate, !rootpw, !targetpw, !runaspw, !exempt_group\n" +
	"vpn ALL=(ALL:ALL) PASSWD: ALL\n"

// ConfigureOperatorSudo runs only during admitted installation, after password
// application. Conflicting policy is refused rather than overwritten on resume.
func ConfigureOperatorSudo() error {
	if os.Geteuid() != 0 {
		return errors.New("owner sudo provisioning requires root")
	}
	return provisionOperatorSudo(paths.AdminSudoers, sudoOutput, VerifyOperatorSudo)
}

func provisionOperatorSudo(path string, run func(string, ...string) (string, error), verify func() error) error {
	dir := filepath.Dir(path)
	if err := checkSudoersDir(dir); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if !sudoRuleAsPublished(info) {
			return fmt.Errorf("found %s with an owner, mode or size vpn does not give it. Inspect it before you continue the install", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(data) != operatorSudoPolicy {
			return fmt.Errorf("found %s changed. Inspect it before you continue the install", path)
		}
		return verify()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := run("/usr/sbin/visudo", "-c"); err != nil {
		return fmt.Errorf("existing sudo policy is invalid: %w", err)
	}
	if err := publishOperatorSudo(path, run); err != nil {
		return err
	}
	if err := verify(); err != nil {
		return errors.Join(fmt.Errorf("owner sudo policy not confirmed: %w", err), os.Remove(path))
	}
	return files.Sync(dir)
}

func checkSudoersDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspect sudoers directory: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || st.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("sudoers directory must be a root-owned directory without group or other write access")
	}
	return nil
}

// sudoRuleAsPublished reports whether a file has the kind, owner, mode and
// size vpn's sudo rule gets.
func sudoRuleAsPublished(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return info.Mode().IsRegular() && ok && st.Uid == 0 && st.Gid == 0 && st.Nlink == 1 &&
		info.Mode().Perm() == 0440 && info.Size() == int64(len(operatorSudoPolicy))
}

// publishOperatorSudo writes vpn's sudo rule beside path, has visudo check
// it there and renames it over path. A rule visudo refuses leaves path as it
// was.
func publishOperatorSudo(path string, run func(string, ...string) (string, error)) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".vpn-sudo-*.tmp")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	defer file.Close()
	if _, err := file.WriteString(operatorSudoPolicy); err != nil {
		return err
	}
	if err := file.Chown(0, 0); err != nil {
		return err
	}
	if err := file.Chmod(0440); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if _, err := run("/usr/sbin/visudo", "-cf", temp); err != nil {
		return fmt.Errorf("validate owner sudo rule: %w", err)
	}
	return os.Rename(temp, path)
}

// sudoRuleChanged reports whether vpn's sudo rule is missing or is not the
// file the install publishes.
func sudoRuleChanged(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, cannotRead("", fmt.Errorf("cannot read %s: %w", path, unwrapPath(err)))
	}
	if !sudoRuleAsPublished(info) {
		return true, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, cannotRead("", fmt.Errorf("cannot read %s: %w", path, unwrapPath(err)))
	}
	return string(data) != operatorSudoPolicy, nil
}

// putBackOperatorSudo writes vpn's sudo rule over a changed or missing one,
// for Put back. It differs from the install in two ways. It does not first
// ask visudo about the files as they are, since the changed rule itself can
// be what visudo refuses. And it leaves vpn's rule in place when sudo's
// answer for the vpn account still fails after it, since that rule is the
// one every install writes and taking it away could cost the owner the way
// to root. Put back asks the fact again after it.
func putBackOperatorSudo(path string, run func(string, ...string) (string, error)) error {
	dir := filepath.Dir(path)
	if err := checkSudoersDir(dir); err != nil {
		return err
	}
	if err := publishOperatorSudo(path, run); err != nil {
		return err
	}
	return files.Sync(dir)
}

// VerifyOperatorSudo inspects sudo's matched rules, including command defaults.
// It conservatively refuses conflicting authentication rules rather than trying
// to reproduce sudo's precedence logic or changing independent host policy.
// It does not authenticate a password or replace an actual owner login test.
func VerifyOperatorSudo() error {
	if os.Geteuid() != 0 {
		return errors.New("owner sudo verification requires root")
	}
	if _, err := sudoOutput("/usr/sbin/visudo", "-c"); err != nil {
		return refused("sudo refuses its settings files.", fmt.Errorf("cannot confirm sudo's settings with visudo -c: %w", err))
	}
	out, err := sudoOutput("/usr/bin/sudo", "-n", "-ll", "-U", paths.AdminUser)
	if err != nil {
		return fmt.Errorf("cannot read sudo's rules for the vpn account: %w", err)
	}
	return verifyOperatorSudoListing(out)
}

var unsafeSudoAuthentication = regexp.MustCompile(`(^|[\s,])(!authenticate|rootpw|targetpw|runaspw|exempt_group=[^,\s]+)([\s,]|$)`)

func verifyOperatorSudoListing(out string) error {
	if unsafeSudoAuthentication.MatchString(out) {
		return shown{line: "A sudo setting changes which password sudo asks for.",
			err: errors.New("found a sudo setting that changes which password sudo asks the vpn account for. Inspect sudo -ll -U vpn")}
	}
	grant := false
	for _, entry := range strings.Split(out, "Sudoers entry:")[1:] {
		users, groups, authenticate, all := false, false, false, false
		commands := false
		for _, line := range strings.Split(entry, "\n") {
			line = strings.TrimSpace(line)
			switch {
			case line == "RunAsUsers: ALL":
				users = true
			case line == "RunAsGroups: ALL":
				groups = true
			case strings.HasPrefix(line, "Options:"):
				for _, option := range strings.Split(strings.TrimPrefix(line, "Options:"), ",") {
					if strings.TrimSpace(option) == "authenticate" {
						authenticate = true
					}
				}
			case line == "Commands:":
				commands = true
			case commands && strings.HasPrefix(line, "!"):
				return errors.New("found a sudo rule that denies the vpn account a command. Inspect sudo -ll -U vpn")
			case commands && line == "ALL":
				all = true
			}
		}
		grant = grant || users && groups && authenticate && all
	}
	if !grant {
		return errors.New("found no sudo rule that lets the vpn account run every command with its password. Inspect sudo -ll -U vpn")
	}
	return nil
}

// sudoOutput runs visudo or sudo, stopped after 15 seconds, with the
// program's own message when it fails.
func sudoOutput(name string, args ...string) (string, error) {
	return askTool(15*time.Second, name, args...)
}
