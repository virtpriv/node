package installer

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/loginpassword"
)

const goodPassword = "exact-test-password"

func keyIndex(t *testing.T, key string) int {
	t.Helper()
	for i, k := range baseInstallStepKeys {
		if k == key {
			return i
		}
	}
	t.Fatalf("no step %q", key)
	return -1
}

// stopHarness prepares a workerHarness with the first done base steps recorded
// and returns a runner of runInstallWithDeps whose host steps are replaced by fn.
func stopHarness(t *testing.T, done int) (run func(start bool, password string, fn func(s *InstallSession, i int) error) error) {
	t.Helper()
	return func(start bool, password string, fn func(s *InstallSession, i int) error) error {
		var currentSession *InstallSession
		h := newWorkerHarness(t, baseInstallStepKeys[:done], func(*InstallDecisions, func() error) []InstallStep {
			steps := buildInstallSteps(&InstallDecisions{}, nil)
			for i := range steps {
				idx := i
				steps[i].Run = plain(func() error { return fn(currentSession, idx) })
			}
			return steps
		}, func(*installLedger, int) error {
			return errors.New("unexpected finalization")
		})
		err := runInstallWithDeps(InstallOptions{}, func(_ InstallView, s *InstallSession) error {
			currentSession = s
			if !start {
				return nil
			}
			// A password the policy refuses is passed on as typed, so the
			// session is the one that refuses it.
			typed, _ := loginpassword.New(password)
			if err := s.Start(InteractiveInput{Password: typed}); err != nil {
				return nil // the owner reads the refusal, then chooses Exit
			}
			for range s.Events() {
			}
			return nil
		}, h.deps)
		_ = h.waitWorker()
		return err
	}
}

func noStep(t *testing.T) func(*InstallSession, int) error {
	return func(_ *InstallSession, i int) error {
		t.Errorf("step %d ran", i+1)
		return nil
	}
}

func TestExitBeforeStartIsNotStarted(t *testing.T) {
	for _, tc := range []struct {
		name string
		done int
	}{
		{"fresh install", 0},
		{"rerun before starting worker", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := stopHarness(t, tc.done)
			err := run(false, "", noStep(t))
			stop, ok := errors.AsType[*StopError](err)
			if !ok || !stop.NotStarted || stop.Detached {
				t.Fatalf("got %#v, want NotStarted", err)
			}
		})
	}
}

// After a refused start the owner can only leave. The shell then prints why,
// and the log keeps it, because the screen points there.
func TestExitAfterARefusedStartKeepsTheReason(t *testing.T) {
	var log bytes.Buffer
	prev := logger.SetOutput(&log)
	t.Cleanup(func() { logger.SetOutput(prev) })
	run := stopHarness(t, 0)
	err := run(true, "short", noStep(t))
	stop, ok := errors.AsType[*StopError](err)
	if !ok || !stop.NotStarted || stop.StartErr == nil {
		t.Fatalf("got %#v, want not started with the refusal", err)
	}
	why := stop.StartErr.Error()
	if lines := strings.Join(stop.Lines(), "\n"); !strings.Contains(lines, "The install did not start.") ||
		!strings.Contains(lines, why[1:]) {
		t.Errorf("shell lines %q leave out the reason %q", stop.Lines(), why)
	}
	if !strings.Contains(log.String(), why) {
		t.Errorf("log %q leaves out the reason", log.String())
	}
}

// The SSH step writes the setting before it restarts sshd. A failure after
// the write may leave root's SSH login already off.
func TestSSHChangeNotConfirmedWarnsAboutRootLogin(t *testing.T) {
	off := keyIndex(t, rootLoginOffStep)
	for _, tc := range []struct {
		name string
		err  error
		may  bool
	}{
		{"restart failed after the write", fmt.Errorf("restart sshd: %w", host.ErrSSHSettingNotConfirmed), true},
		{"setting refused and restored", errors.New("sshd did not confirm vpn's SSH settings, so the earlier file is back and sshd was not restarted"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := stopHarness(t, off)
			err := run(true, goodPassword, func(_ *InstallSession, i int) error {
				if i == off {
					return tc.err
				}
				return nil
			})
			stop, ok := errors.AsType[*StopError](err)
			if !ok || stop.RootLoginMayBeOff != tc.may || stop.RootLoginOff {
				t.Fatalf("got %#v, want may be off %v", err, tc.may)
			}
		})
	}
}

// After a failed step the shell names the command that continues the install
// the way this run was started. It names none while vpn may not be installed,
// and no sudo while root runs on a machine that may not have it yet.
func TestAFailedStepNamesTheCommandThatContinues(t *testing.T) {
	isRoot := os.Geteuid() == 0
	for _, tc := range []struct {
		name        string
		done        int
		sudoUID     string
		wantRoot    string
		wantNonRoot string
	}{
		{"step 1 failed, so vpn may not be installed", 0, "1000", "", ""},
		{"step 2 failed for root, so sudo may not be installed", 1, "", "vpn install", "sudo vpn install"},
		{"step 2 failed in a run that came through sudo", 1, "1000", "sudo vpn install", "sudo vpn install"},
		{"a later step failed, after step 2 installed sudo", 2, "", "sudo vpn install", "sudo vpn install"},
		{"a step failed after root's login went off", keyIndex(t, rootLoginOffStep) + 1, "", "sudo vpn install", "sudo vpn install"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SUDO_UID", tc.sudoUID)
			want := tc.wantNonRoot
			if isRoot {
				want = tc.wantRoot
			}
			run := stopHarness(t, tc.done)
			err := run(true, goodPassword, func(_ *InstallSession, i int) error {
				if i == tc.done {
					return errors.New("boom")
				}
				return nil
			})
			stop, ok := errors.AsType[*StopError](err)
			if !ok || stop.StepNum != tc.done+1 || stop.Again != want {
				t.Fatalf("got %#v, want step %d failed and the command %q", err, tc.done+1, want)
			}
			// The command stands alone on the last line, under the notice
			// about root's login. With no command the lines end in words.
			lines := stop.Lines()
			last := lines[len(lines)-1]
			if (want != "" && last != want) || (want == "" && last == "") {
				t.Fatalf("the shell ends with %q in %q", last, lines)
			}
		})
	}
}
