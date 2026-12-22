// internal/installer/protocol.go

package installer

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/virtpriv/node/internal/system"
)

const (
	installStateWaiting  = "waiting"
	installStateRunning  = "running"
	installStateComplete = "complete"
	installStateFailed   = "failed"
)

const maxWireLineBytes = 64 << 10

// workerRequest is sent once per Unix socket connection from `vpn install`
// to `vpn install-worker`.
type workerRequest struct {
	Type          string `json:"type"` // "start" or "attach"
	Password      string `json:"password,omitempty"`
	SSHConnection string `json:"ssh_connection,omitempty"`
}

// workerMessage is streamed line-by-line (NDJSON) from the worker to each
// connected observer.
type workerMessage struct {
	Type     string          `json:"type"` // "error", "snapshot", "step", "doing", "final"
	Error    string          `json:"error,omitempty"`
	Snapshot *installStatus  `json:"snapshot,omitempty"`
	Step     *stepEventWire  `json:"step,omitempty"`
	Doing    *doingEventWire `json:"doing,omitempty"`
	Final    *finalEventWire `json:"final,omitempty"`
}

type stepEventWire struct {
	Index  int        `json:"index"`
	Status StepStatus `json:"status"`
	Err    string     `json:"err,omitempty"`
	At     time.Time  `json:"at"`
}

type doingEventWire struct {
	Step int    `json:"step"`
	Text string `json:"text"`
}

type factCheckWire struct {
	Name string `json:"name"`
	Err  string `json:"err,omitempty"`
}

type finalEventWire struct {
	State             string          `json:"state"` // "complete" or "failed"
	StepName          string          `json:"step_name,omitempty"`
	StepNum           int             `json:"step_num,omitempty"`
	Total             int             `json:"total"`
	Failure           string          `json:"failure,omitempty"`
	CompletionErr     string          `json:"completion_err,omitempty"`
	FactResults       []factCheckWire `json:"fact_results,omitempty"`
	RootLoginOff      bool            `json:"root_login_off,omitempty"`
	RootLoginMayBeOff bool            `json:"root_login_may_be_off,omitempty"`
}

type installStepState struct {
	Key       string     `json:"key"`
	Name      string     `json:"name"`
	Status    StepStatus `json:"status"`
	Err       string     `json:"err,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// installStatus is both the initial snapshot sent over the Unix socket and the
// non-secret JSON written atomically to /run/vpn/install-status.json. It never
// contains passwords or secrets.
type installStatus struct {
	RunID     string             `json:"run_id"`
	State     string             `json:"state"`
	StartedAt time.Time          `json:"started_at"`
	EndedAt   *time.Time         `json:"ended_at,omitempty"`
	Steps     []installStepState `json:"steps"`
	DoingStep int                `json:"doing_step"`
	DoingText string             `json:"doing_text,omitempty"`
	// RootLoginOff tracks whether ssh.harden is recorded in the ledger.
	RootLoginOff bool            `json:"root_login_off,omitempty"`
	Final        *finalEventWire `json:"final,omitempty"`
}

func (s *installStatus) clone() *installStatus {
	cp := *s
	cp.Steps = make([]installStepState, len(s.Steps))
	for i, st := range s.Steps {
		cp.Steps[i] = st
		if st.StartedAt != nil {
			t := *st.StartedAt
			cp.Steps[i].StartedAt = &t
		}
		if st.EndedAt != nil {
			t := *st.EndedAt
			cp.Steps[i].EndedAt = &t
		}
	}
	if s.EndedAt != nil {
		t := *s.EndedAt
		cp.EndedAt = &t
	}
	if s.Final != nil {
		f := *s.Final
		if len(s.Final.FactResults) > 0 {
			f.FactResults = append([]factCheckWire(nil), s.Final.FactResults...)
		}
		cp.Final = &f
	}
	return &cp
}

func makeRunID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102-150405"), hex.EncodeToString(b[:]))
}

// writeInstallStatus writes s atomically with mode 0600 inside its directory.
func writeInstallStatus(path string, s *installStatus) error {
	if path == "" {
		return nil
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".install-status-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func readInstallStatus(path string) (*installStatus, error) {
	if path == "" {
		return nil, os.ErrNotExist
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s installStatus
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func encodeFactResults(err error) []factCheckWire {
	facts, ok := errors.AsType[factsFailed](err)
	if !ok {
		return nil
	}
	out := make([]factCheckWire, len(facts.results))
	for i, r := range facts.results {
		out[i].Name = r.Name
		if r.Err != nil {
			out[i].Err = r.Err.Error()
		}
	}
	return out
}

func decodeFactResults(wire []factCheckWire) error {
	if len(wire) == 0 {
		return nil
	}
	results := make([]PreflightResult, len(wire))
	for i, w := range wire {
		results[i].Name = w.Name
		if w.Err != "" {
			results[i].Err = errors.New(w.Err)
		}
	}
	return factsFailed{results: results}
}

// finalToInstallEvent converts the worker's wire final event into the
// InstallEvent consumed by the interactive wizard.
func finalToInstallEvent(f *finalEventWire) InstallEvent {
	ev := InstallEvent{
		Final:             true,
		RootLoginOff:      f.RootLoginOff,
		RootLoginMayBeOff: f.RootLoginMayBeOff,
	}
	if f.State == installStateComplete && f.CompletionErr == "" && f.Failure == "" {
		ev.Result = RunResult{Outcome: RunComplete, Total: f.Total}
		return ev
	}
	if f.CompletionErr != "" || len(f.FactResults) > 0 {
		ev.Result = RunResult{Outcome: RunComplete, Total: f.Total}
		if factErr := decodeFactResults(f.FactResults); factErr != nil {
			ev.CompletionErr = fmt.Errorf("every step is done, but the install did not finish: %w. Run sudo vpn install again to finish it", factErr)
		} else {
			ev.CompletionErr = errors.New(f.CompletionErr)
		}
		return ev
	}
	var stepErr error
	if f.Failure != "" {
		stepErr = errors.New(f.Failure)
	} else {
		stepErr = errors.New("install failed")
	}
	ev.Result = RunResult{
		Outcome:  RunFailed,
		StepName: f.StepName,
		StepNum:  f.StepNum,
		Total:    f.Total,
		Err:      stepErr,
	}
	return ev
}

// finalToStopError converts a failed final event into a *StopError for the
// shell. Returns nil when the install completed cleanly.
func finalToStopError(f *finalEventWire, unattended bool, led *installLedger) error {
	if f == nil {
		return errors.New("install ended without a final status")
	}
	if f.State == installStateComplete && f.CompletionErr == "" && f.Failure == "" {
		return nil
	}
	again := againCommand(unattended, led)
	if len(f.FactResults) > 0 {
		return &StopError{
			Err:          decodeFactResults(f.FactResults),
			RootLoginOff: f.RootLoginOff,
			Again:        again,
		}
	}
	if f.CompletionErr != "" {
		return &StopError{
			Err:          errors.New(f.CompletionErr),
			RootLoginOff: f.RootLoginOff,
			Again:        again,
		}
	}
	var err error
	if f.Failure != "" {
		err = errors.New(f.Failure)
	} else {
		err = errors.New("install failed")
	}
	return &StopError{
		StepName:          f.StepName,
		StepNum:           f.StepNum,
		Total:             f.Total,
		Err:               err,
		RootLoginOff:      f.RootLoginOff,
		RootLoginMayBeOff: f.RootLoginMayBeOff,
		Again:             again,
	}
}

func snapshotToInstallView(s *installStatus) InstallView {
	view := InstallView{
		Attached:     true,
		StartedAt:    s.StartedAt,
		DoingStep:    s.DoingStep,
		DoingText:    s.DoingText,
		Address:      system.PublicIPv4(),
		RootLoginOff: s.RootLoginOff,
	}
	for _, st := range s.Steps {
		sv := InstallStepView{
			Name:   st.Name,
			Status: st.Status,
		}
		if st.Err != "" {
			sv.Err = errors.New(st.Err)
		}
		if st.StartedAt != nil {
			sv.StartedAt = *st.StartedAt
		}
		if st.EndedAt != nil {
			sv.EndedAt = *st.EndedAt
		}
		view.Steps = append(view.Steps, sv)
	}
	return view
}
