package installer

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/loginpassword"
)

func testPassword(t *testing.T) loginpassword.Password {
	t.Helper()
	pw, err := loginpassword.New("exact-test-password")
	if err != nil {
		t.Fatal(err)
	}
	return pw
}

func TestInteractiveExitLeavesWorkerRunning(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	laterCalls := 0
	finalized := 0
	h := newWorkerHarness(t, nil, func(*InstallDecisions, func() error) []InstallStep {
		return []InstallStep{
			{Key: "binary.install", Name: "Binary", Run: plain(func() error {
				close(entered)
				<-release
				return nil
			})},
			{Key: "apt.base", Name: "Packages", Run: plain(func() error {
				laterCalls++
				return nil
			})},
		}
	}, nil)
	h.deps.complete = func(led *installLedger, _ int) error {
		finalized++
		return completeTestLedger(led, h.ledgerPath)
	}

	uiErr := errors.New("terminal lost")
	input := InteractiveInput{Password: testPassword(t)}
	var sess *InstallSession
	err := runInstallWithDeps(InstallOptions{}, func(_ InstallView, s *InstallSession) error {
		sess = s
		if err := s.Start(input); err != nil {
			return err
		}
		<-entered
		return uiErr
	}, h.deps)
	if !errors.Is(err, uiErr) {
		t.Fatalf("got err=%v, want %v", err, uiErr)
	}
	if err := sess.Start(input); err == nil {
		t.Fatal("closed session restarted")
	}

	// The worker is still holding the lock and waiting on step 1.
	if alive, err := h.deps.workerAlive(); err != nil || !alive {
		t.Fatalf("workerAlive = (%v, %v), want true", alive, err)
	}
	if _, err := h.deps.acquireRunLock(h.runtimeDir, h.lockPath); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected run lock to remain held by worker, got %v", err)
	}

	// Releasing step 1 lets the background worker finish completely.
	close(release)
	if err := h.waitWorker(); err != nil {
		t.Fatalf("worker failed after client exit: %v", err)
	}
	if laterCalls != 1 || finalized != 1 {
		t.Fatalf("laterCalls=%d finalized=%d, want 1, 1", laterCalls, finalized)
	}
	led := mustReadLedger(t, h.ledgerPath)
	if !led.done("binary.install") || !led.done("apt.base") || led.Status != ledgerComplete {
		t.Fatalf("unexpected ledger after background completion: %+v", led)
	}
}

func TestInteractiveFinalizationDoesNotNeedObserver(t *testing.T) {
	for _, failCompletion := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "publication failure"}[failCompletion], func(t *testing.T) {
			calls := 0
			var completionErr error
			if failCompletion {
				completionErr = errors.New("completion publication failed")
			}
			var capturedDec *InstallDecisions
			var h *workerHarness
			h = newWorkerHarness(t, nil, func(dec *InstallDecisions, _ func() error) []InstallStep {
				capturedDec = dec
				return []InstallStep{
					{Key: "binary.install", Name: "Binary", Run: plain(func() error { return nil })},
				}
			}, func(led *installLedger, _ int) error {
				calls++
				diskLed, err := readLedger(h.ledgerPath)
				if err != nil {
					return err
				}
				if !diskLed.done("binary.install") {
					return errors.New("finalization preceded durable step")
				}
				if completionErr != nil {
					return completionErr
				}
				return completeTestLedger(led, h.ledgerPath)
			})

			s := newLauncherSession(h.deps, true, nil, "")
			if err := s.Start(InteractiveInput{Password: testPassword(t)}); err != nil {
				t.Fatal(err)
			}
			// Wait for worker to finish completely without reading s.Events() first.
			_ = h.waitWorker()

			var events []InstallEvent
			for e := range s.Events() {
				events = append(events, e)
			}
			final, _, _ := s.close()
			if calls != 1 {
				t.Fatalf("completion calls = %d, want 1", calls)
			}
			if final == nil {
				t.Fatal("missing final wire event")
			}
			if len(events) != 3 || events[0].Status != StepRunning || events[1].Status != StepDone || !events[2].Final {
				t.Fatalf("expected running, done, final progress, got %+v", events)
			}
			if failCompletion {
				if events[2].CompletionErr == nil || !strings.Contains(events[2].CompletionErr.Error(), completionErr.Error()) {
					t.Fatalf("final event lost completion failure: %+v", events[2])
				}
			} else {
				if events[2].Result.Outcome != RunComplete || events[2].CompletionErr != nil {
					t.Fatalf("final event unexpected: %+v", events[2])
				}
			}
			if capturedDec.Password.Text() != "" {
				t.Fatal("completed worker retained password")
			}
		})
	}
}

func TestInteractiveFailureAndPublicationStopExecution(t *testing.T) {
	for _, publicationFailure := range []bool{false, true} {
		t.Run(map[bool]string{false: "step failure", true: "ledger failure"}[publicationFailure], func(t *testing.T) {
			failure := errors.New("step failed")
			later := 0
			var h *workerHarness
			h = newWorkerHarness(t, nil, func(*InstallDecisions, func() error) []InstallStep {
				return []InstallStep{
					{Key: "binary.install", Name: "Binary", Run: plain(func() error {
						if !publicationFailure {
							return failure
						}
						// Replace the ledger directory with a read-only file so
						// saving the ledger after step 1 fails.
						if err := os.Remove(h.ledgerPath); err != nil {
							return err
						}
						if err := os.Mkdir(h.ledgerPath, 0o500); err != nil {
							return err
						}
						t.Cleanup(func() {
							_ = os.Chmod(h.ledgerPath, 0o700)
							_ = os.RemoveAll(h.ledgerPath)
						})
						return nil
					})},
					{Key: "apt.base", Name: "Packages", Run: plain(func() error { later++; return nil })},
				}
			}, func(*installLedger, int) error {
				t.Error("failed run finalized")
				return nil
			})

			err := runInstallWithDeps(InstallOptions{}, func(_ InstallView, s *InstallSession) error {
				if err := s.Start(InteractiveInput{Password: testPassword(t)}); err != nil {
					return err
				}
				for range s.Events() {
				}
				return nil
			}, h.deps)
			_ = h.waitWorker()
			stop, ok := errors.AsType[*StopError](err)
			if !ok || stop.StepNum != 1 || stop.StepName != "Binary" || stop.Err == nil || later != 0 {
				t.Fatalf("err=%#v later=%d", err, later)
			}
			if !publicationFailure && !strings.Contains(stop.Err.Error(), failure.Error()) {
				t.Fatalf("step cause lost: %v", stop.Err)
			}
			if publicationFailure && !strings.Contains(stop.Err.Error(), "ledger publication failed") {
				t.Fatalf("publication uncertainty lost: %v", stop.Err)
			}
		})
	}
}

// A start with a password the policy refuses admits no step, and a retry
// with a good one can still start the install, once.
func TestInteractiveStartRefusesABadPasswordAndCanBeRetried(t *testing.T) {
	calls := 0
	h := newWorkerHarness(t, nil, func(*InstallDecisions, func() error) []InstallStep {
		return []InstallStep{
			{Key: "binary.install", Name: "Binary", Run: plain(func() error { calls++; return nil })},
		}
	}, nil)
	h.deps.complete = func(led *installLedger, _ int) error {
		return completeTestLedger(led, h.ledgerPath)
	}

	s := newLauncherSession(h.deps, true, nil, "")
	if !s.needIdentity {
		t.Fatal("a fresh install does not ask for the password")
	}
	if err := s.Start(InteractiveInput{}); err == nil {
		t.Fatal("missing password accepted")
	}
	if calls != 0 || s.started || s.refusal() == nil || h.workerRuns != 0 {
		t.Fatal("invalid input crossed mutation boundary")
	}
	input := InteractiveInput{Password: testPassword(t)}
	if err := s.Start(input); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(input); err == nil {
		t.Fatal("duplicate start accepted")
	}
	for range s.Events() {
	}
	_, _, _ = s.close()
	if err := h.waitWorker(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || s.refusal() != nil {
		t.Fatalf("calls=%d refusal=%v", calls, s.refusal())
	}
}

func TestInteractiveExitBeforeStartDoesNotLaunchWorker(t *testing.T) {
	h := newWorkerHarness(t, nil, func(*InstallDecisions, func() error) []InstallStep {
		return []InstallStep{
			{Key: "binary.install", Name: "Binary", Run: plain(func() error { t.Error("step ran"); return nil })},
		}
	}, func(*installLedger, int) error {
		t.Error("stopped run finalized")
		return nil
	})

	var sess *InstallSession
	err := runInstallWithDeps(InstallOptions{}, func(_ InstallView, s *InstallSession) error {
		sess = s
		return nil
	}, h.deps)
	stop, ok := errors.AsType[*StopError](err)
	if !ok || !stop.NotStarted {
		t.Fatalf("got %#v, want NotStarted StopError", err)
	}
	if h.workerRuns != 0 {
		t.Fatalf("worker launched %d times, want 0", h.workerRuns)
	}
	if err := sess.Start(InteractiveInput{Password: testPassword(t)}); err == nil {
		t.Fatal("delayed start accepted after frontend exit")
	}
	if _, ok := <-sess.Events(); ok {
		t.Fatal("early-exit event stream stayed open")
	}
}

func TestInteractiveResumeExecutesGateAndPublishesSkips(t *testing.T) {
	calls := make(map[string]int)
	sample := testSteps(map[string]int{})
	preDone := make([]string, 0, 6)
	for _, step := range sample[:6] {
		preDone = append(preDone, step.Key)
	}
	finalized := 0
	var h *workerHarness
	h = newWorkerHarness(t, preDone, func(*InstallDecisions, func() error) []InstallStep {
		return testSteps(calls)
	}, func(led *installLedger, _ int) error {
		finalized++
		return completeTestLedger(led, h.ledgerPath)
	})

	var view InstallView
	skips := 0
	err := runInstallWithDeps(InstallOptions{}, func(v InstallView, s *InstallSession) error {
		view = v
		if err := s.Start(InteractiveInput{}); err != nil {
			return err
		}
		for e := range s.Events() {
			if !e.Final && e.Status == StepSkipped {
				skips++
			}
		}
		return nil
	}, h.deps)
	if err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if err := h.waitWorker(); err != nil {
		t.Fatalf("worker failed: %v", err)
	}
	if view.NeedIdentity {
		t.Fatal("resume asked for the password again")
	}
	if finalized != 1 || skips != 5 || len(calls) != 2 || calls["firewall"] != 1 || calls["tor.configure"] != 1 {
		t.Fatalf("resume finalized=%d skips=%d calls=%v", finalized, skips, calls)
	}
	if !mustReadLedger(t, h.ledgerPath).done("tor.configure") {
		t.Fatal("resume did not publish remaining progress")
	}
}

// Once the install record shows root's SSH login turned off, every error says
// so, and the install screen learns it from the record before the run and again
// in the final event.
func TestRunInstallReportsDetachFailureAndRootLoginOff(t *testing.T) {
	rootOffAt := keyIndex(t, rootLoginOffStep)
	makeHarness := func(t *testing.T, done int, preflightErr error, fn func(i int) error) *workerHarness {
		t.Helper()
		h := newWorkerHarness(t, baseInstallStepKeys[:done], func(*InstallDecisions, func() error) []InstallStep {
			steps := buildInstallSteps(&InstallDecisions{}, nil)
			for i := range steps {
				idx := i
				steps[i].Run = plain(func() error { return fn(idx) })
			}
			return steps
		}, func(*installLedger, int) error {
			return errors.New("unexpected finalization")
		})
		if preflightErr != nil {
			h.deps.runPreflight = func() error { return preflightErr }
		}
		return h
	}

	t.Run("detach before root login is off", func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		h := makeHarness(t, 0, nil, func(i int) error {
			if i == 0 {
				close(entered)
				<-release
			}
			return nil
		})
		h.deps.complete = func(led *installLedger, _ int) error {
			return completeTestLedger(led, h.ledgerPath)
		}
		var view InstallView
		err := runInstallWithDeps(InstallOptions{}, func(v InstallView, s *InstallSession) error {
			view = v
			if err := s.Start(InteractiveInput{Password: testPassword(t)}); err != nil {
				return err
			}
			<-entered
			s.Detach()
			return nil
		}, h.deps)
		close(release)
		_ = h.waitWorker()

		stop, ok := errors.AsType[*StopError](err)
		if !ok || !stop.Detached || stop.RootLoginOff {
			t.Fatalf("got %#v, want Detached with root login on", err)
		}
		if view.RootLoginOff {
			t.Fatal("the screen was told root login is off")
		}
	})

	t.Run("failure after root login is off", func(t *testing.T) {
		stepErr := errors.New("step broke")
		h := makeHarness(t, rootOffAt+1, nil, func(i int) error {
			if i == rootOffAt+1 {
				return stepErr
			}
			return nil
		})
		var view InstallView
		var final InstallEvent
		err := runInstallWithDeps(InstallOptions{}, func(v InstallView, s *InstallSession) error {
			view = v
			if err := s.Start(InteractiveInput{}); err != nil {
				return err
			}
			for e := range s.Events() {
				if e.Final {
					final = e
				}
			}
			return nil
		}, h.deps)
		_ = h.waitWorker()

		stop, ok := errors.AsType[*StopError](err)
		if !ok || stop.Detached || stop.StepNum != rootOffAt+2 || !stop.RootLoginOff || !strings.Contains(stop.Err.Error(), stepErr.Error()) {
			t.Fatalf("got %#v, want failed step %d with root login off", err, rootOffAt+2)
		}
		if !view.RootLoginOff || !final.RootLoginOff {
			t.Fatal("the screen was not told root login is off")
		}
	})

	t.Run("check before any step, root login off or not", func(t *testing.T) {
		for _, done := range []int{rootOffAt, rootOffAt + 1} {
			checkErr := errors.New("machine check failed")
			h := makeHarness(t, done, checkErr, func(int) error {
				t.Error("a step ran after the machine check failed")
				return nil
			})
			err := runInstallWithDeps(InstallOptions{}, unexpectedInstallFrontend(t), h.deps)
			var stop *StopError
			rootOff := errors.As(err, &stop) && stop.RootLoginOff
			if !errors.Is(err, checkErr) || rootOff != (done > rootOffAt) {
				t.Fatalf("with %d steps done got %#v", done, err)
			}
		}
	})
}
