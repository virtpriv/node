// internal/installer/worker.go

package installer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/loginpassword"
)

const (
	defaultWorkerStartTimeout = 30 * time.Second
	workerFlushGrace          = 500 * time.Millisecond
	workerReadTimeout         = 5 * time.Second
	workerWriteTimeout        = 5 * time.Second
	workerAttachWait          = 3 * time.Second
	observerChanBuffer        = 128
	observerDoingHeadroom     = 32
	maxPanicStackLines        = 40
)

type startPayload struct {
	Password      loginpassword.Password
	SSHConnection string
}

type observerConn struct {
	ch chan workerMessage
}

// installHub owns the worker's live progress state, /run/vpn/install-status.json
// persistence, and Unix socket observer streaming.
type installHub struct {
	mu           sync.Mutex
	status       *installStatus
	statusPath   string
	needIdentity bool
	expectedUID  uint32

	started   bool
	finished  bool
	startedCh chan struct{}
	startCh   chan startPayload

	observers map[*observerConn]struct{}
	writers   sync.WaitGroup
}

func newInstallHub(
	runID string,
	steps []InstallStep,
	statusPath string,
	needIdentity bool,
	expectedUID uint32,
	ledger *installLedger,
) *installHub {
	stepStates := make([]installStepState, len(steps))
	for i, s := range steps {
		stepStates[i] = installStepState{
			Key:    s.Key,
			Name:   s.Name,
			Status: StepPending,
		}
	}
	return &installHub{
		status: &installStatus{
			RunID:        runID,
			State:        installStateWaiting,
			Steps:        stepStates,
			RootLoginOff: ledger != nil && ledger.done(rootLoginOffStep),
		},
		statusPath:   statusPath,
		needIdentity: needIdentity,
		expectedUID:  expectedUID,
		startedCh:    make(chan struct{}),
		startCh:      make(chan startPayload, 1),
		observers:    make(map[*observerConn]struct{}),
	}
}

func (h *installHub) serve(ln *net.UnixListener) {
	for {
		conn, err := ln.AcceptUnix()
		if err != nil {
			return
		}
		h.writers.Add(1)
		go func() {
			defer h.writers.Done()
			h.handleConn(conn)
		}()
	}
}

func (h *installHub) handleConn(conn *net.UnixConn) {
	defer conn.Close()

	uid, err := peerUID(conn)
	if err != nil || uid != h.expectedUID {
		return
	}

	_ = conn.SetReadDeadline(time.Now().Add(workerReadTimeout))
	line, err := readWireLine(conn)
	if err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	var req workerRequest
	err = json.Unmarshal(line, &req)
	clear(line)
	if err != nil {
		writeWireMessage(conn, workerMessage{Type: "error", Error: "invalid request"})
		return
	}

	switch req.Type {
	case "start":
		h.handleStart(conn, req)
	case "attach":
		h.handleAttach(conn)
	default:
		writeWireMessage(conn, workerMessage{Type: "error", Error: "unknown request"})
	}
}

func (h *installHub) handleStart(conn *net.UnixConn, req workerRequest) {
	var pw loginpassword.Password
	if h.needIdentity {
		var err error
		pw, err = loginpassword.New(req.Password)
		if err != nil {
			writeWireMessage(conn, workerMessage{Type: "error", Error: err.Error()})
			return
		}
	}

	h.mu.Lock()
	if h.started || h.finished {
		h.mu.Unlock()
		writeWireMessage(conn, workerMessage{Type: "error", Error: "installation already started"})
		return
	}
	h.started = true
	h.status.State = installStateRunning
	h.status.StartedAt = time.Now().UTC()
	_ = writeInstallStatus(h.statusPath, h.status)
	close(h.startedCh)

	obs := &observerConn{ch: make(chan workerMessage, observerChanBuffer)}
	h.observers[obs] = struct{}{}
	snap := h.status.clone()
	h.mu.Unlock()

	h.startCh <- startPayload{Password: pw, SSHConnection: req.SSHConnection}
	h.streamObserver(conn, obs, snap)
}

func (h *installHub) handleAttach(conn *net.UnixConn) {
	// If a second client arrives in the brief window between systemd-run and
	// the launching client's "start" request, wait briefly for startup.
	select {
	case <-h.startedCh:
	case <-time.After(workerAttachWait):
	}

	h.mu.Lock()
	if !h.started && !h.finished {
		h.mu.Unlock()
		writeWireMessage(conn, workerMessage{Type: "error", Error: "install is starting, try again in a moment"})
		return
	}
	snap := h.status.clone()
	if h.finished {
		fin := snap.Final
		h.mu.Unlock()
		if writeWireMessage(conn, workerMessage{Type: "snapshot", Snapshot: snap}) != nil {
			return
		}
		if fin != nil {
			_ = writeWireMessage(conn, workerMessage{Type: "final", Final: fin})
		}
		return
	}
	obs := &observerConn{ch: make(chan workerMessage, observerChanBuffer)}
	h.observers[obs] = struct{}{}
	h.mu.Unlock()

	h.streamObserver(conn, obs, snap)
}

func (h *installHub) streamObserver(conn *net.UnixConn, obs *observerConn, snap *installStatus) {
	defer func() {
		h.mu.Lock()
		delete(h.observers, obs)
		h.mu.Unlock()
	}()
	if writeWireMessage(conn, workerMessage{Type: "snapshot", Snapshot: snap}) != nil {
		return
	}
	for msg := range obs.ch {
		if writeWireMessage(conn, msg) != nil {
			return
		}
	}
}

func (h *installHub) onStep(i int, status StepStatus, err error, rootLoginOff bool) {
	now := time.Now().UTC()
	var errText string
	if err != nil {
		errText = err.Error()
	}

	h.mu.Lock()
	if i >= 0 && i < len(h.status.Steps) {
		h.status.Steps[i].Status = status
		h.status.Steps[i].Err = errText
		if status == StepRunning {
			t := now
			h.status.Steps[i].StartedAt = &t
			h.status.Steps[i].EndedAt = nil
		} else {
			t := now
			h.status.Steps[i].EndedAt = &t
			if h.status.DoingStep == i {
				h.status.DoingText = ""
			}
		}
	}
	if rootLoginOff {
		h.status.RootLoginOff = true
	}
	_ = writeInstallStatus(h.statusPath, h.status)
	msg := workerMessage{
		Type: "step",
		Step: &stepEventWire{
			Index:  i,
			Status: status,
			Err:    errText,
			At:     now,
		},
	}
	for obs := range h.observers {
		select {
		case obs.ch <- msg:
		default:
		}
	}
	h.mu.Unlock()
}

func (h *installHub) onDoing(i int, text string) {
	h.mu.Lock()
	h.status.DoingStep = i
	h.status.DoingText = text
	msg := workerMessage{
		Type:  "doing",
		Doing: &doingEventWire{Step: i, Text: text},
	}
	for obs := range h.observers {
		// Leave headroom so bursty doing updates never crowd out step or final events.
		if len(obs.ch) < cap(obs.ch)-observerDoingHeadroom {
			select {
			case obs.ch <- msg:
			default:
			}
		}
	}
	h.mu.Unlock()
}

func (h *installHub) finish(final *finalEventWire) {
	now := time.Now().UTC()
	h.mu.Lock()
	if h.finished {
		h.mu.Unlock()
		return
	}
	h.finished = true
	if !h.started {
		close(h.startedCh)
	}
	h.status.State = final.State
	h.status.EndedAt = &now
	h.status.DoingText = ""
	if final.RootLoginOff {
		h.status.RootLoginOff = true
	}
	h.status.Final = final
	_ = writeInstallStatus(h.statusPath, h.status)

	msg := workerMessage{Type: "final", Final: final}
	for obs := range h.observers {
		select {
		case obs.ch <- msg:
		default:
		}
		close(obs.ch)
		delete(h.observers, obs)
	}
	h.mu.Unlock()
}

func (h *installHub) closeListenerAndFlush(ln *net.UnixListener, sockPath string) {
	_ = ln.Close()
	done := make(chan struct{})
	go func() {
		h.writers.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(workerFlushGrace):
	}
	if sockPath != "" {
		_ = os.Remove(sockPath)
	}
}

func readWireLine(r io.Reader) ([]byte, error) {
	lr := io.LimitReader(r, maxWireLineBytes+1)
	br := bufio.NewReader(lr)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(line) > maxWireLineBytes {
		return nil, errors.New("message too large")
	}
	if len(line) == 0 {
		return nil, io.EOF
	}
	return line, nil
}

func writeWireMessage(conn *net.UnixConn, msg workerMessage) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(workerWriteTimeout))
	_, err = conn.Write(data)
	return err
}

// RunInstallWorker is the `vpn install-worker` entry point started by systemd.
func RunInstallWorker() error {
	if os.Geteuid() != 0 {
		return errors.New("vpn install-worker runs as root from systemd, it is not meant to be started by hand")
	}
	return runInstallWorkerWithDeps(newInstallStartupDependencies())
}

func logPanic(r any) {
	logger.Install("install PANICKED: %v", r)
	for i, line := range strings.Split(strings.TrimSpace(string(debug.Stack())), "\n") {
		if i >= maxPanicStackLines {
			logger.Install("panic stack: ... (truncated)")
			break
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			logger.Install("panic stack: %s", trimmed)
		}
	}
}

func runInstallWorkerWithDeps(deps installStartupDependencies) (retErr error) {
	// Registered first so it runs last, recording any failure (including panics)
	// as the final line in /var/log/vpn.log.
	defer func() { logEnd(retErr) }()
	defer func() {
		if r := recover(); r != nil {
			logPanic(r)
			retErr = fmt.Errorf("internal error (panic): %v", r)
		}
	}()

	// Package operations run without prompts for the whole run, so debconf asks nothing.
	os.Setenv("DEBIAN_FRONTEND", "noninteractive")
	// A server named in no_proxy would make apt skip Tor for it.
	os.Unsetenv("no_proxy")

	runLock, err := deps.acquireRunLock(deps.runtimeDir, deps.installLock)
	if err != nil {
		return err
	}
	defer runLock.Close()

	lifecycle, err := deps.classifyLifecycle(deps.fs, deps.lookup)
	if err != nil {
		return err
	}
	ledger := lifecycle.Ledger
	if lifecycle.Disposition == lifecycleCompleted {
		logger.Install("already installed, no changes were made")
		return nil
	}

	hold := &restartHold{take: deps.inhibitShutdown}
	defer hold.release()
	if err := hold.ensure(); err != nil {
		if deps.systemBusRunning() || (ledger != nil && ledger.done(basePackagesStep)) {
			return &StopError{NotStarted: true, StartErr: err}
		}
		logger.Install("the system bus is not running, so restarts are held off once step 2 has started it")
	}

	dec := &InstallDecisions{}
	defer func() { dec.Password = loginpassword.Password{} }()

	steps := deps.buildSteps(dec, hold.ensure)
	if deps.validateSteps {
		if err := validateBaseInstallSteps(steps); err != nil {
			return err
		}
	}

	needIdentity := lifecycle.Disposition != lifecycleCompletionPending &&
		(ledger == nil || !ledger.done("identity.access"))

	// Bind the root-only control socket while holding install.lock.
	_ = os.Remove(deps.installSocket)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: deps.installSocket, Net: "unix"})
	if err != nil {
		return fmt.Errorf("listen install socket %s: %w", deps.installSocket, err)
	}
	if err := os.Chmod(deps.installSocket, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(deps.installSocket)
		return fmt.Errorf("chmod install socket %s: %w", deps.installSocket, err)
	}

	hub := newInstallHub(makeRunID(), steps, deps.installStatus, needIdentity, deps.expectedPeerUID(), ledger)
	defer hub.closeListenerAndFlush(ln, deps.installSocket)

	go hub.serve(ln)

	return runInstallWorkerBody(deps, hub, lifecycle, ledger, steps, dec, needIdentity)
}

func runInstallWorkerBody(
	deps installStartupDependencies,
	hub *installHub,
	lifecycle lifecycleState,
	ledger *installLedger,
	steps []InstallStep,
	dec *InstallDecisions,
	needIdentity bool,
) (retErr error) {
	// Catch any panic while the hub is live so status reflects failure,
	// connected observers receive a clean failure event before the socket
	// flushes, and logEnd writes the final FAILED line after lock release.
	defer func() {
		if r := recover(); r != nil {
			logPanic(r)
			panicErr := fmt.Errorf("internal error (panic): %v", r)
			retErr = panicErr
			hub.finish(&finalEventWire{
				State:        installStateFailed,
				Total:        len(steps),
				Failure:      panicErr.Error(),
				RootLoginOff: ledger != nil && ledger.done(rootLoginOffStep),
			})
		}
	}()

	startTimeout := deps.startTimeout
	if startTimeout <= 0 {
		startTimeout = defaultWorkerStartTimeout
	}
	var payload startPayload
	select {
	case payload = <-hub.startCh:
	case <-time.After(startTimeout):
		err := errors.New("install worker timed out waiting for start request")
		hub.finish(&finalEventWire{
			State:        installStateFailed,
			Total:        len(steps),
			Failure:      err.Error(),
			RootLoginOff: ledger != nil && ledger.done(rootLoginOffStep),
		})
		return err
	}

	if needIdentity {
		dec.Password = payload.Password
	}
	if payload.SSHConnection != "" {
		os.Setenv("SSH_CONNECTION", payload.SSHConnection)
	} else {
		os.Unsetenv("SSH_CONNECTION")
	}

	var err error
	if lifecycle.Disposition == lifecyclePristine {
		ledger, err = deps.initializeLifecycle(deps.fs, deps.lookup)
		if err != nil {
			hub.finish(&finalEventWire{
				State:        installStateFailed,
				Total:        len(steps),
				Failure:      err.Error(),
				RootLoginOff: false,
			})
			return err
		}
	} else if lifecycle.Disposition == lifecycleBootstrap {
		ledger, err = resumeLifecycleBootstrap(deps.fs, deps.lookup)
		if err != nil {
			hub.finish(&finalEventWire{
				State:        installStateFailed,
				Total:        len(steps),
				Failure:      err.Error(),
				RootLoginOff: false,
			})
			return err
		}
	}

	if lifecycle.Disposition == lifecycleCompletionPending {
		for i := range steps {
			hub.onStep(i, StepSkipped, nil, ledger.done(rootLoginOffStep))
		}
		if err := deps.complete(ledger, len(steps)); err != nil {
			compMsg := fmt.Sprintf("every step is done, but the install did not finish: %v. Run sudo vpn install again to finish it", err)
			hub.finish(&finalEventWire{
				State:         installStateFailed,
				Total:         len(steps),
				CompletionErr: compMsg,
				FactResults:   encodeFactResults(err),
				RootLoginOff:  ledger.done(rootLoginOffStep),
			})
			return &StopError{Err: err, RootLoginOff: ledger.done(rootLoginOffStep)}
		}
		hub.finish(&finalEventWire{
			State:        installStateComplete,
			Total:        len(steps),
			RootLoginOff: ledger.done(rootLoginOffStep),
		})
		return nil
	}

	runner, err := newStepRunner(steps, appVersion, ledger, deps.fs.ledger)
	if err != nil {
		hub.finish(&finalEventWire{
			State:        installStateFailed,
			Total:        len(steps),
			Failure:      err.Error(),
			RootLoginOff: ledger.done(rootLoginOffStep),
		})
		return err
	}
	runner.show = func(i int, status StepStatus, stepErr error) {
		hub.onStep(i, status, stepErr, ledger.done(rootLoginOffStep))
	}
	runner.onSay = func(i int, text string) {
		hub.onDoing(i, text)
	}

	res := runner.run(context.Background())
	dec.Password = loginpassword.Password{}

	if res.Outcome != RunComplete {
		mayBeOff := rootLoginMayBeOff(res.Err)
		rootOff := ledger.done(rootLoginOffStep)
		var failureText string
		if res.Err != nil {
			failureText = res.Err.Error()
		}
		hub.finish(&finalEventWire{
			State:             installStateFailed,
			StepName:          res.StepName,
			StepNum:           res.StepNum,
			Total:             res.Total,
			Failure:           failureText,
			RootLoginOff:      rootOff,
			RootLoginMayBeOff: !rootOff && mayBeOff,
		})
		return &StopError{
			StepName:          res.StepName,
			StepNum:           res.StepNum,
			Total:             res.Total,
			Err:               res.Err,
			RootLoginOff:      rootOff,
			RootLoginMayBeOff: !rootOff && mayBeOff,
		}
	}

	if err := deps.complete(ledger, len(steps)); err != nil {
		compMsg := fmt.Sprintf("every step is done, but the install did not finish: %v. Run sudo vpn install again to finish it", err)
		hub.finish(&finalEventWire{
			State:         installStateFailed,
			Total:         len(steps),
			CompletionErr: compMsg,
			FactResults:   encodeFactResults(err),
			RootLoginOff:  ledger.done(rootLoginOffStep),
		})
		return &StopError{Err: err, RootLoginOff: ledger.done(rootLoginOffStep)}
	}

	hub.finish(&finalEventWire{
		State:        installStateComplete,
		Total:        len(steps),
		RootLoginOff: ledger.done(rootLoginOffStep),
	})
	return nil
}
