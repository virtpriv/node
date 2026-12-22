// internal/installer/interactive.go

package installer

import (
	"errors"
	"sync"
	"time"

	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/loginpassword"
	"github.com/virtpriv/node/internal/system"
)

// InstallFrontend presents one root installation session. Returning closes
// this terminal's view without stopping a running background install worker.
// The frontend never opens the node TUI: the owner reaches it over SSH.
type InstallFrontend func(InstallView, *InstallSession) error

// InstallView contains observations and presentation data, never ledger access
// or executable installation steps.
type InstallView struct {
	// Attached is true when re-attaching to an already-running install service.
	Attached     bool
	NeedIdentity bool
	StartedAt    time.Time
	DoingStep    int
	DoingText    string
	Steps        []InstallStepView
	Address      string
	// RootLoginOff is set when the install record already shows root's SSH
	// login turned off.
	RootLoginOff bool
}

// InstallStepView describes a step without granting execution authority.
type InstallStepView struct {
	Name      string
	Status    StepStatus
	Err       error
	StartedAt time.Time
	EndedAt   time.Time
}

// InteractiveInput holds the owner's password, the one choice the interactive
// install asks for.
type InteractiveInput struct {
	Password loginpassword.Password
}

// InstallEvent reports ordered progress or the worker's terminal outcome.
type InstallEvent struct {
	Index         int
	Status        StepStatus
	Err           error
	Final         bool
	Result        RunResult
	CompletionErr error
	// RootLoginOff, on the final event, is set when the install record
	// shows root's SSH login turned off. RootLoginMayBeOff is set when the
	// SSH step failed after it may have turned it off.
	RootLoginOff, RootLoginMayBeOff bool
}

// InstallSession connects the interactive install screen to the background
// install worker over /run/vpn/install.sock. Closing or detaching leaves the
// background worker running to completion.
type InstallSession struct {
	mu           sync.Mutex
	deps         installStartupDependencies
	ledger       *installLedger
	sshConn      string
	needIdentity bool

	starting     bool
	started      bool
	detached     bool
	closed       bool
	eventsClosed bool
	streamLost   bool

	client  *workerClient
	tracker *stepTracker
	final   *finalEventWire

	doingStep int
	doingText string

	events chan InstallEvent
	stopCh chan struct{}
	wg     sync.WaitGroup

	// began bounds the SSH log read, so only a login during this install counts.
	began time.Time
	// startErr is why the last Start was refused, kept for the shell if
	// the owner then leaves.
	startErr error
}

func newLauncherSession(
	deps installStartupDependencies,
	needIdentity bool,
	ledger *installLedger,
	sshConn string,
) *InstallSession {
	return &InstallSession{
		deps:         deps,
		ledger:       ledger,
		sshConn:      sshConn,
		needIdentity: needIdentity,
		events:       make(chan InstallEvent, 128),
		stopCh:       make(chan struct{}),
		began:        time.Now(),
	}
}

func newAttachedSession(client *workerClient) *InstallSession {
	began := client.snap.StartedAt
	if began.IsZero() {
		began = time.Now()
	}
	s := &InstallSession{
		started:   true,
		client:    client,
		tracker:   newStepTracker(client.snap, nil),
		doingStep: client.snap.DoingStep,
		doingText: client.snap.DoingText,
		events:    make(chan InstallEvent, 128),
		stopCh:    make(chan struct{}),
		began:     began,
	}
	s.wg.Add(1)
	go s.readLoop(client)
	return s
}

// Start validates the password (when needed), launches vpn-install.service,
// and begins streaming progress events. It may be retried after a refusal,
// but a started or closed session is final.
func (s *InstallSession) Start(input InteractiveInput) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("installation closed")
	}
	if s.started || s.starting {
		s.mu.Unlock()
		return errors.New("installation already started")
	}
	var password loginpassword.Password
	if s.needIdentity {
		var err error
		password, err = loginpassword.New(input.Password.Text())
		if err != nil {
			s.refuseLocked(err)
			s.mu.Unlock()
			return err
		}
	}
	s.startErr = nil
	s.starting = true
	deps := s.deps
	sshConn := s.sshConn
	s.mu.Unlock()

	client, err := startAndConnectWorker(deps, password, sshConn)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.starting = false
	if err != nil {
		s.refuseLocked(err)
		return err
	}
	if s.closed {
		// The frontend left while systemd-run was starting; close our socket
		// and let the worker continue in the background.
		client.close()
		return errors.New("installation closed")
	}
	s.started = true
	s.client = client
	s.tracker = newStepTracker(client.snap, s.ledger)
	s.doingStep = client.snap.DoingStep
	s.doingText = client.snap.DoingText
	if !client.snap.StartedAt.IsZero() {
		s.began = client.snap.StartedAt
	}
	s.wg.Add(1)
	go s.readLoop(client)
	return nil
}

// refuseLocked keeps why Start was refused and logs it, because the screens
// point to the log. The caller holds s.mu.
func (s *InstallSession) refuseLocked(err error) {
	s.startErr = err
	logger.Install("could not start the install: %v", err)
}

// Detach disconnects this terminal from the running install service while
// letting installation continue in the background.
func (s *InstallSession) Detach() {
	s.mu.Lock()
	if s.detached {
		s.mu.Unlock()
		return
	}
	s.detached = true
	wasClosed := s.closed
	s.closed = true
	if !wasClosed {
		close(s.stopCh)
	}
	client := s.client
	s.mu.Unlock()

	if client != nil {
		client.close()
	}
	logger.Install("detached from running install; install continues in the background")
}

// Events supplies one ordered stream for the frontend's single observer.
func (s *InstallSession) Events() <-chan InstallEvent { return s.events }

// Doing returns the step that last said what it is doing, counted from 0,
// and that line, empty once the step has ended.
func (s *InstallSession) Doing() (step int, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doingStep, s.doingText
}

// SSHLoginSeen reports whether SSH's log shows a login as vpn since this
// install began. A log that cannot be read is an error, never a login.
func (s *InstallSession) SSHLoginSeen() (bool, error) {
	s.mu.Lock()
	began := s.began
	s.mu.Unlock()
	return host.AdminLoginObserved(began)
}

func (s *InstallSession) readLoop(client *workerClient) {
	defer s.wg.Done()
	defer client.close()
	defer func() {
		s.mu.Lock()
		if !s.eventsClosed {
			s.eventsClosed = true
			close(s.events)
		}
		s.mu.Unlock()
	}()

	emit := func(ev InstallEvent) bool {
		select {
		case s.events <- ev:
			return true
		case <-s.stopCh:
			return false
		}
	}

	// If the snapshot already carried a terminal state, deliver it immediately.
	if client.snap.Final != nil {
		s.mu.Lock()
		s.final = client.snap.Final
		s.mu.Unlock()
		emit(finalToInstallEvent(client.snap.Final))
		return
	}

	for {
		msg, err := client.readMessage()
		if err != nil {
			s.mu.Lock()
			detachedOrClosed := s.detached || s.closed
			s.mu.Unlock()
			if detachedOrClosed {
				return
			}
			if fin := client.fallbackFinal(); fin != nil {
				s.mu.Lock()
				s.final = fin
				s.mu.Unlock()
				emit(finalToInstallEvent(fin))
				return
			}
			s.mu.Lock()
			s.streamLost = true
			s.mu.Unlock()
			return
		}
		switch msg.Type {
		case "step":
			if msg.Step == nil {
				continue
			}
			var stepErr error
			if msg.Step.Err != "" {
				stepErr = errors.New(msg.Step.Err)
			}
			s.mu.Lock()
			if s.tracker != nil {
				s.tracker.update(msg.Step.Index, msg.Step.Status)
			}
			if msg.Step.Status != StepRunning && s.doingStep == msg.Step.Index {
				s.doingText = ""
			}
			s.mu.Unlock()
			if !emit(InstallEvent{
				Index:  msg.Step.Index,
				Status: msg.Step.Status,
				Err:    stepErr,
			}) {
				return
			}
		case "doing":
			if msg.Doing == nil {
				continue
			}
			s.mu.Lock()
			s.doingStep = msg.Doing.Step
			s.doingText = msg.Doing.Text
			s.mu.Unlock()
		case "final":
			if msg.Final == nil {
				return
			}
			s.mu.Lock()
			s.final = msg.Final
			s.doingText = ""
			s.mu.Unlock()
			emit(finalToInstallEvent(msg.Final))
			return
		}
	}
}

func (s *InstallSession) close() (final *finalEventWire, detached bool, started bool) {
	s.mu.Lock()
	wasClosed := s.closed
	s.closed = true
	if !wasClosed {
		close(s.stopCh)
	}
	client := s.client
	if !s.started && !s.eventsClosed {
		s.eventsClosed = true
		close(s.events)
	}
	s.mu.Unlock()

	if client != nil {
		client.close()
	}
	s.wg.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.final, s.detached, s.started
}

func (s *InstallSession) lostStream() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streamLost
}

func (s *InstallSession) refusal() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startErr
}

func (s *InstallSession) rootLoginOff() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.final != nil && s.final.RootLoginOff {
		return true
	}
	if s.tracker != nil {
		return s.tracker.off
	}
	return s.ledger != nil && s.ledger.done(rootLoginOffStep)
}

func (s *InstallSession) againCommand() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tracker != nil {
		return s.tracker.again(false)
	}
	return againCommand(false, s.ledger)
}

// rootLoginMayBeOff reports whether a step's error says the SSH setting that
// turns root's login off may have been written.
func rootLoginMayBeOff(err error) bool {
	return errors.Is(err, host.ErrSSHSettingNotConfirmed)
}

func runInstallInteractive(
	s *InstallSession, view InstallView, frontend InstallFrontend,
) (final *finalEventWire, detached bool, started bool, err error) {
	defer func() {
		final, detached, started = s.close()
	}()
	return nil, false, false, frontend(view, s)
}

func launcherInstallView(steps []InstallStep, needIdentity bool, ledger *installLedger) InstallView {
	view := InstallView{
		NeedIdentity: needIdentity,
		Address:      system.PublicIPv4(),
		RootLoginOff: ledger != nil && ledger.done(rootLoginOffStep),
	}
	for _, step := range steps {
		view.Steps = append(view.Steps, InstallStepView{Name: step.Name})
	}
	return view
}
