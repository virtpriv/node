package host

// The questions behind vpn's promises to owners. Each fact is asked of the
// program that decides it, and an answer vpn cannot read refuses, as one
// that does not hold does. A fact is asked from the first moment it can
// hold: before the install changes anything, right after the step that
// writes its part, when the install finishes, at a later change of the
// part, and afterwards for System, which only reads. The list of facts and
// its moments are in facts.go.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// aptToolTimeout limits apt's tools and the programs the apt checks ask.
	aptToolTimeout = 60 * time.Second
	// questionTimeout limits sshd, ss, iptables-save and fail2ban-client,
	// which had no limit before. About thirty times the slowest of them on an
	// emulated VM.
	questionTimeout = 30 * time.Second
)

// unread is an answer vpn could not read, from a program that did not answer
// or answered with an error, or from a file that could not be read. Every
// moment of the install refuses it as it refuses a fact that does not hold.
// System tells the two apart.
type unread struct {
	// who is the program that did not answer, "" for a file.
	who string
	// line is System's line for it, "" for the usual one.
	line string
	// exited is a program that ran and ended with a failure of its own,
	// which for a program that only checks files is its answer.
	exited bool
	// stands is an answer that asking again cannot change until someone
	// acts on the machine.
	stands bool
	err    error
}

func (e unread) Error() string { return e.err.Error() }
func (e unread) Unwrap() error { return e.err }

// cannotRead marks err as an answer vpn could not read and keeps its words.
// who names the program, "" for a file.
func cannotRead(who string, err error) error { return unread{who: who, err: err} }

// shown is a finding with the line System shows for it in place of the
// fact's own. A bare one has nothing more to show than its line.
type shown struct {
	line string
	bare bool
	err  error
}

func (e shown) Error() string { return e.err.Error() }
func (e shown) Unwrap() error { return e.err }

// refused reads the failure of a program that only checks settings files,
// sshd -t or visudo -c. When it ran and refused them, that is a finding with
// its own line, not an answer vpn could not read. The words stay the
// program's.
func refused(line string, err error) error {
	if u, ok := errors.AsType[unread](err); ok && u.exited {
		return shown{line: line, err: errors.New(err.Error())}
	}
	return err
}

// toolNames are the programs whose name on System is not the tool's own.
var toolNames = map[string]string{"fail2ban-client": "fail2ban"}

// askTool runs one of Debian's tools in the C locale, and systemd's tools
// without colors or links, whatever the caller's environment asks, and stops
// it after limit. When it fails, the error carries the tool's own message,
// which names the file at fault, and counts as an answer vpn could not read.
func askTool(limit time.Duration, name string, args ...string) (string, error) {
	out, exited, err := runTool(limit, name, args...)
	if err != nil {
		who := filepath.Base(name)
		if as, ok := toolNames[who]; ok {
			who = as
		}
		return "", unread{who: who, exited: exited, err: err}
	}
	return out, nil
}

// runTool also reports whether a failed program ran to its own end.
func runTool(limit time.Duration, name string, args ...string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_URLIFY=0")
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", false, fmt.Errorf("%s did not answer within %d seconds", name, int(limit.Seconds()))
		}
		_, exited := errors.AsType[*exec.ExitError](err)
		if msg := strings.Join(strings.Fields(stderr.String()), " "); msg != "" {
			return "", exited, fmt.Errorf("%s: %s", name, msg)
		}
		return "", exited, fmt.Errorf("%s: %w", name, err)
	}
	return strings.TrimSpace(string(out)), false, nil
}

// runAptTool is askTool with apt's limit.
func runAptTool(name string, args ...string) (string, error) {
	return askTool(aptToolTimeout, name, args...)
}

// findings collects one check's findings, each a paragraph of its own. One
// made from an answer vpn could not read is itself not read. One that starts
// with "cannot read " gets no fix.
type findings struct {
	texts []string
	// found counts the findings that get a fix, read the findings that
	// were read.
	found, read int
	// line is System's line for the first finding that was read, when it
	// names one.
	line string
	// who is the program behind the first finding vpn could not read.
	who string
}

func (f *findings) add(format string, args ...any) { f.addLine("", format, args...) }

// addLine adds a finding with the line System shows when it is the first
// one, in place of the fact's own.
func (f *findings) addLine(line, format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	if slices.Contains(f.texts, s) {
		return
	}
	f.texts = append(f.texts, s)
	if !strings.HasPrefix(s, "cannot read ") {
		f.found++
	}
	for _, a := range args {
		if err, ok := a.(error); ok {
			if u, ok := errors.AsType[unread](err); ok {
				if f.who == "" {
					f.who = u.who
				}
				return
			}
		}
	}
	if f.read == 0 {
		f.line = line
	}
	f.read++
}

// err joins the findings and then the fix, which starts with undo, the word
// for what to do with a finding. A file or answer that could not be read gets
// no fix, since undoing it is not the advice. Findings of which none was
// read are an answer vpn could not read.
func (f findings) err(undo, fix string) error {
	if len(f.texts) == 0 {
		return nil
	}
	text := strings.Join(f.texts, "\n\n")
	switch {
	case f.found == 1:
		text += "\n\n" + undo + " it, " + fix
	case f.found > 1:
		text += "\n\n" + undo + " them, " + fix
	}
	switch {
	case f.read == 0:
		return cannotRead(f.who, errors.New(text))
	case f.line != "":
		return shown{line: f.line, err: errors.New(text)}
	}
	return errors.New(text)
}
