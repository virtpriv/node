// internal/installer/worker_test.go

package installer

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/loginpassword"
)

func completeTestLedger(led *installLedger, path string) error {
	for _, key := range baseInstallStepKeys {
		if !led.done(key) {
			if err := led.markDone(key, "test"); err != nil {
				return err
			}
		}
	}
	return publishTerminalLedger(led, path)
}

// workerHarness runs the real client <-> Unix socket <-> worker stack inside
// a test process without requiring root or systemd.
type workerHarness struct {
	t          *testing.T
	dir        string
	runtimeDir string
	lockPath   string
	sockPath   string
	statusPath string
	ledgerPath string

	mu          sync.Mutex
	workerAlive bool
	workerErr   chan error
	workerRuns  int
	ledger      *installLedger
	disposition lifecycleDisposition

	deps installStartupDependencies
}

func newWorkerHarness(
	t *testing.T,
	preDone []string,
	buildSteps func(*InstallDecisions, func() error) []InstallStep,
	complete func(*installLedger, int) error,
) *workerHarness {
	t.Helper()
	dir := t.TempDir()
	runtimeDir := filepath.Join(dir, "run")
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(dir, "install-state.json")

	h := &workerHarness{
		t:           t,
		dir:         dir,
		runtimeDir:  runtimeDir,
		lockPath:    filepath.Join(runtimeDir, "install.lock"),
		sockPath:    filepath.Join(runtimeDir, "install.sock"),
		statusPath:  filepath.Join(runtimeDir, "install-status.json"),
		ledgerPath:  ledgerPath,
		disposition: lifecyclePristine,
	}

	if len(preDone) > 0 {
		led := newLedger()
		for _, k := range preDone {
			if err := led.markDone(k, "test"); err != nil {
				t.Fatal(err)
			}
		}
		if err := led.save(ledgerPath); err != nil {
			t.Fatal(err)
		}
		h.ledger = led
		h.disposition = lifecycleResumable
	}

	uid := uint32(os.Geteuid())
	if complete == nil {
		complete = func(led *installLedger, _ int) error {
			return completeTestLedger(led, ledgerPath)
		}
	}

	h.deps = installStartupDependencies{
		runtimeDir:    h.runtimeDir,
		installLock:   h.lockPath,
		installSocket: h.sockPath,
		installStatus: h.statusPath,
		fs:            lifecycleFS{ledger: h.ledgerPath},
		acquireRunLock: func(dir, path string) (*os.File, error) {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
			f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
			if err != nil {
				return nil, err
			}
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				f.Close()
				return nil, errors.New("another `vpn install` is already running")
			}
			return f, nil
		},
		classifyLifecycle: func(lifecycleFS, identityLookup) (lifecycleState, error) {
			if _, err := os.Stat(ledgerPath); errors.Is(err, os.ErrNotExist) {
				return lifecycleState{Disposition: lifecyclePristine}, nil
			}
			led, err := readLedger(ledgerPath)
			if err != nil {
				return lifecycleState{}, err
			}
			if led.Status == ledgerComplete {
				return lifecycleState{Disposition: lifecycleCompleted, Ledger: led}, nil
			}
			return lifecycleState{Disposition: lifecycleResumable, Ledger: led}, nil
		},
		initializeLifecycle: func(lifecycleFS, identityLookup) (*installLedger, error) {
			led := newLedger()
			if err := led.save(ledgerPath); err != nil {
				return nil, err
			}
			return led, nil
		},
		runPreflight:     func() error { return nil },
		inhibitShutdown:  func(string) (func(), error) { return func() {}, nil },
		systemBusRunning: func() bool { return true },
		buildSteps:       buildSteps,
		validateSteps:    false,
		complete:         complete,
		peerUID:          &uid,
		startTimeout:     5 * time.Second,
	}

	h.deps.workerAlive = func() (bool, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.workerAlive, nil
	}
	h.deps.startWorker = func() error {
		h.mu.Lock()
		if h.workerAlive {
			h.mu.Unlock()
			return errors.New("unit already active")
		}
		h.workerAlive = true
		h.workerRuns++
		errCh := make(chan error, 1)
		h.workerErr = errCh
		depsCopy := h.deps
		h.mu.Unlock()

		go func() {
			err := runInstallWorkerWithDeps(depsCopy)
			h.mu.Lock()
			h.workerAlive = false
			h.mu.Unlock()
			errCh <- err
			close(errCh)
		}()
		return nil
	}

	t.Cleanup(func() {
		h.waitWorker()
	})
	return h
}

func (h *workerHarness) waitWorker() error {
	h.mu.Lock()
	ch := h.workerErr
	h.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		h.t.Fatal("timed out waiting for background worker to exit")
		return nil
	}
}

// basePrefixSteps returns the first n base install steps with no-op Run
// functions, allowing callers to override individual steps by key while
// preserving valid ledger step ordering.
func basePrefixSteps(n int, overrides map[string]func(context.Context, func(string)) error) []InstallStep {
	all := buildInstallSteps(&InstallDecisions{}, nil)[:n]
	for i := range all {
		if fn, ok := overrides[all[i].Key]; ok {
			all[i].Run = fn
		} else {
			all[i].Run = plain(func() error { return nil })
		}
	}
	return all
}

func TestWorkerInteractiveDetachReattachAndComplete(t *testing.T) {
	var logBuf bytes.Buffer
	prevLog := logger.SetOutput(&logBuf)
	t.Cleanup(func() { logger.SetOutput(prevLog) })

	const secret = "super-secret-owner-passphrase"
	const wantSSH = "203.0.113.10 54321 198.51.100.2 22"
	t.Setenv("SSH_CONNECTION", wantSSH)

	identityIdx := keyIndex(t, "identity.access")
	stepEntered := make(chan struct{})
	releaseStep := make(chan struct{})
	var gotPassword, gotSSH string
	var afterIdentityRuns atomic.Int32

	h := newWorkerHarness(t, nil, func(dec *InstallDecisions, _ func() error) []InstallStep {
		return basePrefixSteps(identityIdx+2, map[string]func(context.Context, func(string)) error{
			"binary.install": plain(func() error {
				gotSSH = os.Getenv("SSH_CONNECTION")
				return nil
			}),
			"identity.access": func(_ context.Context, say func(string)) error {
				gotPassword = dec.Password.Text()
				say("Waiting for identity release")
				close(stepEntered)
				<-releaseStep
				return nil
			},
			baseInstallStepKeys[identityIdx+1]: plain(func() error {
				afterIdentityRuns.Add(1)
				return nil
			}),
		})
	}, nil)

	// Client 1 starts the install interactively, then detaches during identity.access.
	pw, err := loginpassword.New(secret)
	if err != nil {
		t.Fatal(err)
	}
	err1 := runInstallWithDeps(InstallOptions{}, func(view InstallView, s *InstallSession) error {
		if view.Attached || !view.NeedIdentity {
			t.Fatalf("client 1 view = %+v, want launcher needing identity", view)
		}
		if err := s.Start(InteractiveInput{Password: pw}); err != nil {
			return err
		}
		<-stepEntered
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st, txt := s.Doing(); st == identityIdx && txt == "Waiting for identity release" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		s.Detach()
		return nil
	}, h.deps)

	stop1, ok := errors.AsType[*StopError](err1)
	if !ok || !stop1.Detached {
		t.Fatalf("client 1 got %#v, want Detached StopError", err1)
	}
	if !strings.Contains(strings.Join(stop1.Lines(), "\n"), "Installation continues in the background.") {
		t.Fatalf("detach lines missing background notice: %q", stop1.Lines())
	}

	// Verify status JSON exists, reflects running state, and NEVER contains the password.
	rawStatus, err := os.ReadFile(h.statusPath)
	if err != nil {
		t.Fatalf("read status JSON: %v", err)
	}
	if strings.Contains(string(rawStatus), secret) {
		t.Fatal("password leaked into install-status.json")
	}
	if !strings.Contains(string(rawStatus), `"state":"running"`) {
		t.Fatalf("expected running state in status JSON, got %s", rawStatus)
	}

	// Client 2 runs `vpn install` while the worker is still active: automatically re-attaches.
	var sawAttachedView InstallView
	var sawFinal InstallEvent
	err2 := runInstallWithDeps(InstallOptions{}, func(view InstallView, s *InstallSession) error {
		sawAttachedView = view
		close(releaseStep)
		for ev := range s.Events() {
			if ev.Final {
				sawFinal = ev
			}
		}
		return nil
	}, h.deps)
	if err2 != nil {
		t.Fatalf("client 2 re-attach failed: %v", err2)
	}
	if !sawAttachedView.Attached || sawAttachedView.NeedIdentity {
		t.Fatalf("client 2 view = %+v, want Attached without NeedIdentity", sawAttachedView)
	}
	if len(sawAttachedView.Steps) != identityIdx+2 ||
		sawAttachedView.Steps[0].Status != StepDone ||
		sawAttachedView.Steps[identityIdx].Status != StepRunning {
		t.Fatalf("client 2 snapshot steps = %+v", sawAttachedView.Steps)
	}
	if sawAttachedView.DoingStep != identityIdx || sawAttachedView.DoingText != "Waiting for identity release" {
		t.Fatalf("client 2 snapshot doing = (%d, %q)", sawAttachedView.DoingStep, sawAttachedView.DoingText)
	}
	if !sawFinal.Final || sawFinal.Result.Outcome != RunComplete {
		t.Fatalf("client 2 final event = %+v, want RunComplete", sawFinal)
	}
	if err := h.waitWorker(); err != nil {
		t.Fatalf("worker returned error: %v", err)
	}
	if h.workerRuns != 1 {
		t.Fatalf("worker launched %d times, want 1", h.workerRuns)
	}
	if gotPassword != secret {
		t.Fatalf("worker received wrong password")
	}
	if gotSSH != wantSSH {
		t.Fatalf("worker SSH_CONNECTION = %q, want %q", gotSSH, wantSSH)
	}
	if afterIdentityRuns.Load() != 1 {
		t.Fatalf("post-identity step ran %d times, want 1", afterIdentityRuns.Load())
	}

	// Verify final status JSON is complete and still contains no secret, and log contains no secret.
	rawStatus, err = os.ReadFile(h.statusPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawStatus), `"state":"complete"`) {
		t.Fatalf("final status JSON = %s", rawStatus)
	}
	if strings.Contains(string(rawStatus), secret) || strings.Contains(logBuf.String(), secret) {
		t.Fatal("password leaked into status JSON or log")
	}
	if _, err := os.Stat(h.sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worker left control socket behind: %v", err)
	}
}

func TestWorkerUnattendedPasswordFileAndStdin(t *testing.T) {
	identityIdx := keyIndex(t, "identity.access")

	t.Run("missing password-file rejected before worker starts", func(t *testing.T) {
		h := newWorkerHarness(t, nil, func(*InstallDecisions, func() error) []InstallStep {
			return basePrefixSteps(identityIdx+1, nil)
		}, nil)
		err := runInstallWithDeps(InstallOptions{Unattended: true}, nil, h.deps)
		stop, ok := errors.AsType[*StopError](err)
		if !ok || !stop.NotStarted || !strings.Contains(err.Error(), "--password-file") {
			t.Fatalf("got %#v, want NotStarted requiring --password-file", err)
		}
		if h.workerRuns != 0 {
			t.Fatal("worker launched despite missing --password-file")
		}
	})

	t.Run("password from stdin completes install", func(t *testing.T) {
		const secret = "stdin-unattended-secret-123"
		var gotPW string
		h := newWorkerHarness(t, nil, func(dec *InstallDecisions, _ func() error) []InstallStep {
			return basePrefixSteps(identityIdx+1, map[string]func(context.Context, func(string)) error{
				"identity.access": plain(func() error {
					gotPW = dec.Password.Text()
					return nil
				}),
			})
		}, nil)
		h.deps.stdin = strings.NewReader(secret + "\n")

		_, err := captureRunInstallOutput(t, func() error {
			return runInstallWithDeps(InstallOptions{Unattended: true, PasswordFile: "-"}, nil, h.deps)
		})
		if err != nil {
			t.Fatalf("unattended install failed: %v", err)
		}
		if err := h.waitWorker(); err != nil {
			t.Fatalf("worker failed: %v", err)
		}
		if gotPW != secret {
			t.Fatalf("worker password mismatch")
		}
	})

	t.Run("resume after identity.access does not require --password-file", func(t *testing.T) {
		ran := false
		nextKey := baseInstallStepKeys[identityIdx+1]
		h := newWorkerHarness(t, baseInstallStepKeys[:identityIdx+1], func(*InstallDecisions, func() error) []InstallStep {
			return basePrefixSteps(identityIdx+2, map[string]func(context.Context, func(string)) error{
				"binary.install":  plain(func() error { t.Error("binary.install reran"); return nil }),
				"identity.access": plain(func() error { t.Error("identity.access reran"); return nil }),
				nextKey: plain(func() error {
					ran = true
					return nil
				}),
			})
		}, nil)

		_, err := captureRunInstallOutput(t, func() error {
			return runInstallWithDeps(InstallOptions{Unattended: true}, nil, h.deps)
		})
		if err != nil {
			t.Fatalf("resume failed: %v", err)
		}
		if err := h.waitWorker(); err != nil {
			t.Fatalf("worker failed: %v", err)
		}
		if !ran {
			t.Fatal("remaining step did not run")
		}
	})
}

func TestWorkerUnattendedSignalDetachesAndReattaches(t *testing.T) {
	identityIdx := keyIndex(t, "identity.access")
	nextKey := baseInstallStepKeys[identityIdx+1]
	stepEntered := make(chan struct{})
	releaseStep := make(chan struct{})
	h := newWorkerHarness(t, baseInstallStepKeys[:identityIdx+1], func(*InstallDecisions, func() error) []InstallStep {
		return basePrefixSteps(identityIdx+2, map[string]func(context.Context, func(string)) error{
			nextKey: plain(func() error {
				close(stepEntered)
				<-releaseStep
				return nil
			}),
		})
	}, nil)

	client, err := startAndConnectWorker(h.deps, loginpassword.Password{}, "")
	if err != nil {
		t.Fatal(err)
	}
	sigCh := make(chan os.Signal, 1)
	go func() {
		<-stepEntered
		sigCh <- syscall.SIGINT
	}()
	_, err = captureRunInstallOutput(t, func() error {
		return observeUnattended(client, false, nil, sigCh)
	})
	stop, ok := errors.AsType[*StopError](err)
	if !ok || !stop.Detached {
		t.Fatalf("observeUnattended on SIGINT got %#v, want Detached", err)
	}

	// Re-attach unattended without --password-file and let worker finish.
	close(releaseStep)
	out, err := captureRunInstallOutput(t, func() error {
		return runInstallWithDeps(InstallOptions{Unattended: true}, nil, h.deps)
	})
	if err != nil {
		t.Fatalf("unattended re-attach failed: %v", err)
	}
	if !strings.Contains(out, "watching install in progress") {
		t.Fatalf("expected re-attach banner, got %q", out)
	}
	if err := h.waitWorker(); err != nil {
		t.Fatalf("worker failed: %v", err)
	}
}

func TestWorkerPanicRecoveryLogsStackAndFailsCleanly(t *testing.T) {
	var logBuf bytes.Buffer
	prevLog := logger.SetOutput(&logBuf)
	t.Cleanup(func() { logger.SetOutput(prevLog) })

	identityIdx := keyIndex(t, "identity.access")
	nextKey := baseInstallStepKeys[identityIdx+1]
	h := newWorkerHarness(t, baseInstallStepKeys[:identityIdx+1], func(*InstallDecisions, func() error) []InstallStep {
		return basePrefixSteps(identityIdx+2, map[string]func(context.Context, func(string)) error{
			nextKey: plain(func() error {
				panic("simulated nil dereference")
			}),
		})
	}, nil)

	_, err := captureRunInstallOutput(t, func() error {
		return runInstallWithDeps(InstallOptions{Unattended: true}, nil, h.deps)
	})
	if err == nil || !strings.Contains(err.Error(), "simulated nil dereference") {
		t.Fatalf("client got %v, want panic failure", err)
	}
	workerErr := h.waitWorker()
	if workerErr == nil || !strings.Contains(workerErr.Error(), "simulated nil dereference") {
		t.Fatalf("worker got %v, want panic failure", workerErr)
	}

	logText := logBuf.String()
	if !strings.Contains(logText, "install PANICKED: simulated nil dereference") {
		t.Fatalf("log missing panic line:\n%s", logText)
	}
	if !strings.Contains(logText, "panic stack:") {
		t.Fatalf("log missing panic stack trace:\n%s", logText)
	}
	lines := strings.Split(strings.TrimSpace(logText), "\n")
	lastLine := lines[len(lines)-1]
	if !strings.Contains(lastLine, "install FAILED: internal error (panic): simulated nil dereference") {
		t.Fatalf("final log line = %q, want install FAILED panic line", lastLine)
	}

	st, err := readInstallStatus(h.statusPath)
	if err != nil {
		t.Fatalf("read status JSON after panic: %v", err)
	}
	if st.State != installStateFailed || st.Final == nil || !strings.Contains(st.Final.Failure, "simulated nil dereference") {
		t.Fatalf("status after panic = %+v", st)
	}
	if _, err := os.Stat(h.sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind after panic: %v", err)
	}
}

func TestWorkerRejectsWrongPeerUID(t *testing.T) {
	wrongUID := uint32(os.Geteuid()) + 1
	h := newWorkerHarness(t, nil, func(*InstallDecisions, func() error) []InstallStep {
		return basePrefixSteps(1, nil)
	}, nil)
	h.deps.peerUID = &wrongUID
	h.deps.startTimeout = 200 * time.Millisecond

	if err := h.deps.startWorker(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(h.sockPath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Dial directly bypassing client-side UID check to test server-side SO_PEERCRED rejection.
	conn, err := dialInstallWorker(h.sockPath, uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := sendRequestAndReadSnapshot(conn, workerRequest{Type: "attach"}, h.statusPath); err == nil {
		t.Fatal("worker accepted connection from wrong UID")
	}
	_ = h.waitWorker()
}

func TestWorkerPropagatesFactsFailedAndSSHMayBeOff(t *testing.T) {
	identityIdx := keyIndex(t, "identity.access")

	t.Run("completion factsFailed", func(t *testing.T) {
		h := newWorkerHarness(t, baseInstallStepKeys[:identityIdx+1], func(*InstallDecisions, func() error) []InstallStep {
			return basePrefixSteps(identityIdx+1, nil)
		}, func(*installLedger, int) error {
			return factsFailed{results: []PreflightResult{
				{Name: "SSH answers", Err: errors.New("port 22 closed")},
			}}
		})
		_, err := captureRunInstallOutput(t, func() error {
			return runInstallWithDeps(InstallOptions{Unattended: true}, nil, h.deps)
		})
		_ = h.waitWorker()
		stop, ok := errors.AsType[*StopError](err)
		if !ok {
			t.Fatalf("got %#v, want StopError", err)
		}
		lines := strings.Join(stop.Lines(), "\n")
		if !strings.Contains(lines, "Checking this machine before finishing") || !strings.Contains(lines, "port 22 closed") {
			t.Fatalf("factsFailed lost across socket boundary: %q", lines)
		}
	})

	t.Run("SSH ErrSSHSettingNotConfirmed sets RootLoginMayBeOff", func(t *testing.T) {
		offIdx := keyIndex(t, rootLoginOffStep)
		h := newWorkerHarness(t, baseInstallStepKeys[:offIdx], func(*InstallDecisions, func() error) []InstallStep {
			return basePrefixSteps(offIdx+1, map[string]func(context.Context, func(string)) error{
				rootLoginOffStep: plain(func() error {
					return host.ErrSSHSettingNotConfirmed
				}),
			})
		}, nil)
		_, err := captureRunInstallOutput(t, func() error {
			return runInstallWithDeps(InstallOptions{Unattended: true}, nil, h.deps)
		})
		_ = h.waitWorker()
		stop, ok := errors.AsType[*StopError](err)
		if !ok || !stop.RootLoginMayBeOff || stop.RootLoginOff {
			t.Fatalf("got %#v, want RootLoginMayBeOff=true RootLoginOff=false", err)
		}
	})
}
