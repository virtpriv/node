// internal/installer/client.go

package installer

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/loginpassword"
	"github.com/virtpriv/node/internal/paths"
)

const (
	workerDialTimeout       = 2 * time.Second
	workerHandshakeTimeout  = 10 * time.Second
	workerStartPollTimeout  = 15 * time.Second
	workerAttachPollTimeout = 5 * time.Second
	workerPollInterval      = 50 * time.Millisecond
	workerAliveGrace        = 500 * time.Millisecond
)

type workerClient struct {
	conn       *net.UnixConn
	br         *bufio.Reader
	snap       *installStatus
	statusPath string
}

func (c *workerClient) close() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *workerClient) readMessage() (workerMessage, error) {
	line, err := readLineBounded(c.br, maxWireLineBytes)
	if err != nil {
		return workerMessage{}, err
	}
	var msg workerMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return workerMessage{}, fmt.Errorf("decode worker message: %w", err)
	}
	return msg, nil
}

func (c *workerClient) fallbackFinal() *finalEventWire {
	st, err := readInstallStatus(c.statusPath)
	if err != nil || st == nil || st.RunID != c.snap.RunID || st.Final == nil {
		return nil
	}
	return st.Final
}

func readLineBounded(br *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		frag, isPrefix, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		out = append(out, frag...)
		if len(out) > limit {
			return nil, errors.New("worker message too large")
		}
		if !isPrefix {
			return out, nil
		}
	}
}

func dialInstallWorker(sockPath string, expectedUID uint32) (*net.UnixConn, error) {
	conn, err := net.DialTimeout("unix", sockPath, workerDialTimeout)
	if err != nil {
		return nil, err
	}
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("unexpected non-unix connection")
	}
	uid, err := peerUID(uc)
	if err != nil {
		_ = uc.Close()
		return nil, fmt.Errorf("verify worker peer: %w", err)
	}
	if uid != expectedUID {
		_ = uc.Close()
		return nil, fmt.Errorf("refusing worker owned by uid %d (want %d)", uid, expectedUID)
	}
	return uc, nil
}

func sendRequestAndReadSnapshot(
	conn *net.UnixConn, req workerRequest, statusPath string,
) (*workerClient, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(workerHandshakeTimeout))
	_, writeErr := conn.Write(data)
	clear(data)
	if writeErr != nil {
		return nil, writeErr
	}
	_ = conn.SetWriteDeadline(time.Time{})

	_ = conn.SetReadDeadline(time.Now().Add(workerHandshakeTimeout))
	br := bufio.NewReader(conn)
	line, err := readLineBounded(br, maxWireLineBytes)
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})

	var msg workerMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil, fmt.Errorf("decode worker handshake: %w", err)
	}
	switch msg.Type {
	case "error":
		return nil, errors.New(msg.Error)
	case "snapshot":
		if msg.Snapshot == nil {
			return nil, errors.New("worker sent empty snapshot")
		}
		return &workerClient{
			conn:       conn,
			br:         br,
			snap:       msg.Snapshot,
			statusPath: statusPath,
		}, nil
	default:
		return nil, fmt.Errorf("unexpected worker handshake message %q", msg.Type)
	}
}

func isSocketUnavailable(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, syscall.ECONNREFUSED)
}

// tryAttachRunningInstall connects to an already-running install worker if one
// is active. Returns (nil, false, nil) when no background install is running.
func tryAttachRunningInstall(deps installStartupDependencies) (*workerClient, bool, error) {
	expectedUID := deps.expectedPeerUID()
	deadline := time.Now().Add(workerAttachPollTimeout)
	for {
		conn, err := dialInstallWorker(deps.installSocket, expectedUID)
		if err == nil {
			client, err := sendRequestAndReadSnapshot(conn, workerRequest{Type: "attach"}, deps.installStatus)
			if err != nil {
				_ = conn.Close()
				if time.Now().Before(deadline) && deps.workerAlive != nil {
					if alive, aliveErr := deps.workerAlive(); aliveErr == nil && alive {
						time.Sleep(workerPollInterval)
						continue
					}
				}
				return nil, false, err
			}
			return client, true, nil
		}
		if !isSocketUnavailable(err) {
			return nil, false, err
		}
		if deps.workerAlive == nil {
			return nil, false, nil
		}
		alive, aliveErr := deps.workerAlive()
		if aliveErr != nil || !alive {
			return nil, false, nil
		}
		if !time.Now().Before(deadline) {
			return nil, false, errors.New("install service is active but its control socket did not answer")
		}
		time.Sleep(workerPollInterval)
	}
}

// startAndConnectWorker launches vpn-install.service, waits for its control
// socket, delivers the start payload over Unix socket memory, and returns the
// connected observer stream.
func startAndConnectWorker(
	deps installStartupDependencies,
	password loginpassword.Password,
	sshConn string,
) (*workerClient, error) {
	if err := deps.startWorker(); err != nil {
		return nil, err
	}
	expectedUID := deps.expectedPeerUID()
	startedAt := time.Now()
	deadline := startedAt.Add(workerStartPollTimeout)

	var conn *net.UnixConn
	for {
		var err error
		conn, err = dialInstallWorker(deps.installSocket, expectedUID)
		if err == nil {
			break
		}
		if !isSocketUnavailable(err) {
			return nil, err
		}
		if time.Since(startedAt) >= workerAliveGrace && deps.workerAlive != nil {
			if alive, aliveErr := deps.workerAlive(); aliveErr == nil && !alive {
				return nil, errors.New("install worker exited before starting; see " + paths.LogFile)
			}
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("timed out waiting for install worker socket %s", deps.installSocket)
		}
		time.Sleep(workerPollInterval)
	}

	req := workerRequest{
		Type:          "start",
		Password:      password.Text(),
		SSHConnection: sshConn,
	}
	client, err := sendRequestAndReadSnapshot(conn, req, deps.installStatus)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return client, nil
}

// trackStepKeys tracks which key milestones (vpnProgramStep, basePackagesStep,
// rootLoginOffStep) are complete across the snapshot and live events.
type stepTracker struct {
	steps []installStepState
	done  map[string]bool
	off   bool
}

func newStepTracker(snap *installStatus, ledger *installLedger) *stepTracker {
	t := &stepTracker{
		steps: append([]installStepState(nil), snap.Steps...),
		done:  make(map[string]bool),
		off:   snap.RootLoginOff || (ledger != nil && ledger.done(rootLoginOffStep)),
	}
	if ledger != nil {
		for k := range ledger.Steps {
			t.done[k] = true
		}
	}
	for _, s := range snap.Steps {
		if s.Status == StepDone || s.Status == StepSkipped {
			t.done[s.Key] = true
			if s.Key == rootLoginOffStep {
				t.off = true
			}
		}
	}
	return t
}

func (t *stepTracker) update(i int, status StepStatus) {
	if i < 0 || i >= len(t.steps) {
		return
	}
	t.steps[i].Status = status
	if status == StepDone || status == StepSkipped {
		t.done[t.steps[i].Key] = true
		if t.steps[i].Key == rootLoginOffStep {
			t.off = true
		}
	}
}

func (t *stepTracker) again(unattended bool) string {
	return againCommandFromState(unattended, t.done[vpnProgramStep], t.done[basePackagesStep])
}

// observeUnattended prints live step lines from the worker until completion,
// failure, or client detach via sigCh (SIGINT/SIGTERM).
func observeUnattended(
	client *workerClient,
	attached bool,
	ledger *installLedger,
	sigCh <-chan os.Signal,
) error {
	defer client.close()

	if attached {
		fmt.Printf("\n  Virtual Private Node, watching install in progress\n\n")
	} else {
		fmt.Printf("\n  Virtual Private Node, unattended install\n\n")
	}

	tracker := newStepTracker(client.snap, ledger)
	total := len(client.snap.Steps)
	live := term.IsTerminal(int(os.Stdout.Fd()))
	inProgressLine := false

	printStep := func(i int, status StepStatus) {
		if i < 0 || i >= len(tracker.steps) {
			return
		}
		n, name := i+1, tracker.steps[i].Name
		if live && inProgressLine && (status == StepDone || status == StepFailed) {
			fmt.Print("\r")
			inProgressLine = false
		}
		switch status {
		case StepRunning:
			if live {
				fmt.Printf("  [....] [%d/%d] %s", n, total, name)
				inProgressLine = true
			}
		case StepFailed:
			fmt.Printf("  [FAIL] [%d/%d] %s\n", n, total, name)
		case StepSkipped:
			fmt.Printf("  [skip] [%d/%d] %s\n", n, total, name)
		case StepDone:
			fmt.Printf("  [done] [%d/%d] %s\n", n, total, name)
		}
	}

	// Render steps already settled before we attached.
	if attached {
		for i, s := range client.snap.Steps {
			if s.Status != StepPending {
				printStep(i, s.Status)
			}
		}
	}

	// If the snapshot already carried a terminal state, finish immediately.
	if client.snap.Final != nil {
		return finishUnattendedFinal(client.snap.Final, tracker)
	}

	type readResult struct {
		msg workerMessage
		err error
	}
	done := make(chan struct{})
	defer close(done)
	msgs := make(chan readResult, 16)
	go func() {
		defer close(msgs)
		for {
			msg, err := client.readMessage()
			select {
			case msgs <- readResult{msg: msg, err: err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-sigCh:
			if live && inProgressLine {
				fmt.Println()
			}
			client.close()
			logger.Install("detached from running install; install continues in the background")
			return &StopError{
				Detached:     true,
				RootLoginOff: tracker.off,
				Again:        tracker.again(true),
			}
		case res, ok := <-msgs:
			if !ok || res.err != nil {
				if fin := client.fallbackFinal(); fin != nil {
					if live && inProgressLine {
						fmt.Println()
					}
					return finishUnattendedFinal(fin, tracker)
				}
				if live && inProgressLine {
					fmt.Println()
				}
				err := errors.New("install worker stopped unexpectedly")
				if res.err != nil && !errors.Is(res.err, io.EOF) {
					err = fmt.Errorf("lost connection to install worker: %w", res.err)
				}
				return &StopError{
					Err:          err,
					RootLoginOff: tracker.off,
					Again:        tracker.again(true),
				}
			}
			switch res.msg.Type {
			case "step":
				if res.msg.Step != nil {
					tracker.update(res.msg.Step.Index, res.msg.Step.Status)
					printStep(res.msg.Step.Index, res.msg.Step.Status)
				}
			case "final":
				if live && inProgressLine {
					fmt.Println()
				}
				return finishUnattendedFinal(res.msg.Final, tracker)
			}
		}
	}
}

func finishUnattendedFinal(f *finalEventWire, tracker *stepTracker) error {
	if f == nil {
		return &StopError{
			Err:          errors.New("install ended without a final status"),
			RootLoginOff: tracker.off,
			Again:        tracker.again(true),
		}
	}
	if f.State == installStateComplete && f.CompletionErr == "" && f.Failure == "" {
		printConnectInstructions()
		return nil
	}
	stop := finalToStopError(f, true, nil)
	if s, ok := errors.AsType[*StopError](stop); ok && s.Again == "" {
		s.Again = tracker.again(true)
	}
	return stop
}
