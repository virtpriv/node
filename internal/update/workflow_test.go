package update

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/update/protocol"
)

func workflowFixture() *job {
	h := strings.Repeat("a", 64)
	source := protocol.Versions{VPN: "0.7.0"}
	m := protocol.Manifest{
		Protocol: protocol.Protocol, Platform: "debian-13-amd64", Version: "0.7.1",
		Summary: "Fixture only", MinimumFreeMiB: 2048, Sources: []protocol.Versions{source},
		Monero: protocol.Artifact{Version: component.MoneroVersion, SHA256: component.MoneroArchiveSHA256},
	}
	return &job{
		Schema: jobSchema, Review: protocol.Review{Digest: h, Manifest: m, Source: source},
		WorkerHash: h, PlanHash: h, ConfigHash: h, Phase: "accepted",
		Started: map[protocol.Component]bool{}, MayHaveRun: map[protocol.Component]bool{},
		Completed: map[string]bool{}, BinaryHashes: map[string]string{}, Affected: m.Affected(source),
	}
}

func moneroWorkflowFixture() *job {
	h := strings.Repeat("a", 64)
	source := protocol.Versions{VPN: "0.7.0", Monero: "0.18.5.4"}
	m := protocol.Manifest{
		Protocol: protocol.Protocol, Platform: "debian-13-amd64", Version: "0.7.1",
		Summary: "Fixture only", MinimumFreeMiB: 2048, Sources: []protocol.Versions{source},
		Monero: protocol.Artifact{Version: component.MoneroVersion, SHA256: component.MoneroArchiveSHA256},
	}
	return &job{
		Schema: jobSchema, Review: protocol.Review{Digest: h, Manifest: m, Source: source},
		WorkerHash: h, PlanHash: h, ConfigHash: h, Phase: "accepted",
		Started: map[protocol.Component]bool{}, MayHaveRun: map[protocol.Component]bool{},
		Completed: map[string]bool{}, BinaryHashes: map[string]string{}, Affected: m.Affected(source),
	}
}

// workflowHarness runs the worker's steps against real files for the record
// and the program, and stand-ins for host service and storage boundaries.
type workflowHarness struct {
	t              *testing.T
	root           string
	binary         string
	events         []string
	running        map[protocol.Component]bool
	interrupt      string
	after          bool
	failure        string
	failWith       error
	absentReason   error
	quarantineErr  error
	hostStepTitles map[string]string
	// crash, when set, is asked after each durable save whether power is lost.
	crash func(*job) bool
	// seen, when set, is told each event before it happens.
	seen func(event string)
}

func (h *workflowHarness) checkpoint(j *job) error {
	if err := saveJob(h.root, j); err != nil {
		return err
	}
	if h.crash != nil && h.crash(j) {
		panic("power loss")
	}
	return nil
}

func (h *workflowHarness) reload() *job {
	h.t.Helper()
	j, err := loadJob(h.root)
	if err != nil || j == nil {
		h.t.Fatalf("reload saved job: %v", err)
	}
	return j
}

func (h *workflowHarness) installed() string {
	h.t.Helper()
	data, err := os.ReadFile(h.binary)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(data)
}

func (h *workflowHarness) checkRunning(c protocol.Component) error {
	if !h.running[c] {
		if h.absentReason != nil {
			return fmt.Errorf("%s %w", c, h.absentReason)
		}
		return errors.New("process absent")
	}
	return nil
}

func (h *workflowHarness) effect(name string, fn func() error) error {
	if h.seen != nil {
		h.seen(name)
	}
	h.events = append(h.events, name)
	if h.interrupt == name && !h.after {
		panic("power loss")
	}
	if h.failure == name {
		if h.failWith != nil {
			return h.failWith
		}
		return errors.New("injected failure")
	}
	if fn != nil {
		if err := fn(); err != nil {
			return err
		}
	}
	if h.interrupt == name && h.after {
		panic("power loss")
	}
	return nil
}

func (h *workflowHarness) ops() workflowOps {
	return workflowOps{
		save: h.checkpoint,
		check: func(j *job) error {
			return h.effect("check", func() error {
				return observeServices(j, h.checkRunning)
			})
		},
		stage:    func(*job) error { return h.effect("stage", nil) },
		capacity: func(*job) error { return h.effect("capacity", nil) },
		discard:  func(*job) error { return h.effect("discard", nil) },
		guard:    func([]protocol.Component) error { return h.effect("guard", nil) },
		stop: func(c protocol.Component) error {
			return h.effect("stop:"+string(c), func() error { h.running[c] = false; return nil })
		},
		install: func(*job) error { return h.effect("install", nil) },
		hostStepTitle: func(id string) string {
			if title, ok := h.hostStepTitles[id]; ok {
				return title
			}
			return hostStepTitle(id)
		},
		runHostStep: func(id string) error {
			if !h.reload().HostChanges {
				h.t.Fatal("ran host step before saving HostChanges")
			}
			return h.effect("host:"+id, nil)
		},
		start: func(c protocol.Component) error {
			j := h.reload()
			if !j.Started[c] || !j.MayHaveRun[c] {
				h.t.Fatal("started a component before saving the database boundary")
			}
			return h.effect("start:"+string(c), func() error { h.running[c] = true; return nil })
		},
		running: h.checkRunning,
		health:  func(_ *job, c protocol.Component) error { return h.effect("health:"+string(c), nil) },
		commit: func(j *job) error {
			return h.effect("commit", func() error {
				return commitJob(h.root, h.binary, j, h.checkRunning, func([]protocol.Component) error { return nil })
			})
		},
		quarantine: func(components []protocol.Component) error {
			return h.effect("quarantine", func() error {
				for _, c := range components {
					h.running[c] = false
				}
				return h.quarantineErr
			})
		},
	}
}

func newHarness(t *testing.T, j *job) *workflowHarness {
	root, binary := workerFiles(t, j)
	h := &workflowHarness{t: t, root: root, binary: binary, running: map[protocol.Component]bool{}}
	for _, c := range j.Affected {
		h.running[c] = true
	}
	if err := h.checkpoint(j); err != nil {
		t.Fatal(err)
	}
	return h
}

func runInterrupted(t *testing.T, j *job, ops workflowOps) {
	t.Helper()
	defer func() {
		if r := recover(); r != "power loss" && r != nil {
			panic(r)
		}
	}()
	err := runJob(j, ops)
	t.Fatalf("did not reach interruption boundary: %v", err)
}

var everyStep = []string{"check", "capacity", "commit"}

// stepOwner names the screen step that is running while the worker does
// event.
func stepOwner(event string) string {
	return map[string]string{
		"check":         "Check the node",
		"stage":         "Download and verify release files",
		"capacity":      "Check free space",
		"guard":         "Prepare services",
		"stop:monero":   "Stop monero",
		"install":       "Install new files",
		"start:monero":  "Start and check monero",
		"health:monero": "Start and check monero",
		"commit":        "Finish VPN update",
	}[event]
}

// savedStep is the step the saved record says is running.
func savedStep(t *testing.T, h *workflowHarness) string {
	t.Helper()
	j := h.reload()
	if j.StepNumber < 1 || j.StepNumber > len(j.Steps) {
		t.Fatalf("step number %d outside a list of %d steps", j.StepNumber, len(j.Steps))
	}
	return j.Steps[j.StepNumber-1]
}

// watchSteps fails the test when the saved record names another step than
// the one doing the work.
func watchSteps(t *testing.T, h *workflowHarness) {
	h.seen = func(event string) {
		if want := stepOwner(event); want != "" {
			if got := savedStep(t, h); got != want {
				t.Fatalf("during %s the record names step %q, want %q", event, got, want)
			}
		}
	}
}

func TestUpdateChecksTheNodeAndTheSpaceBeforeItReplacesVPN(t *testing.T) {
	j := workflowFixture()
	h := newHarness(t, j)
	watchSteps(t, h)
	if err := runJob(j, h.ops()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.events, everyStep) {
		t.Fatalf("the update did %v, want %v", h.events, everyStep)
	}
	saved := h.reload()
	if saved.Phase != "complete" || saved.StepNumber != len(saved.Steps) || saved.Ended.IsZero() {
		t.Fatalf("finished update at phase %s, step %d of %d", saved.Phase, saved.StepNumber, len(saved.Steps))
	}
	if !slices.Equal(saved.Steps, []string{"Check the node", "Check free space", "Finish VPN update"}) {
		t.Fatalf("step list %q", saved.Steps)
	}
	if h.installed() != "new VPN" {
		t.Fatal("a finished update left the old program")
	}
	h.events = nil
	if err := runJob(h.reload(), h.ops()); err != nil || len(h.events) != 0 {
		t.Fatal("completed job repeated host changes on relaunch", err, h.events)
	}
}

// A power cut at any point leaves the old program or the whole new one. The
// record says the program may have been replaced before it is, so Cancel is
// refused from then on, and the next run finishes the update from the record.
func TestInterruptedUpdateContinuesFromTheSavedRecord(t *testing.T) {
	type cut struct {
		name  string
		apply func(*workflowHarness)
	}
	cuts := []cut{
		{"before the node check", func(h *workflowHarness) { h.interrupt = "check" }},
		{"before the space check", func(h *workflowHarness) { h.interrupt = "capacity" }},
		{"before the program is replaced", func(h *workflowHarness) { h.interrupt = "commit" }},
		{"after the program is replaced", func(h *workflowHarness) { h.interrupt, h.after = "commit", true }},
	}
	// A cut right after each save of the record, as many as a run makes.
	saves := 0
	{
		j := workflowFixture()
		h := newHarness(t, j)
		h.crash = func(*job) bool { saves++; return false }
		if err := runJob(j, h.ops()); err != nil {
			t.Fatal(err)
		}
	}
	for n := 1; n <= saves; n++ {
		cuts = append(cuts, cut{fmt.Sprintf("after save %d of %d", n, saves), func(h *workflowHarness) {
			seen := 0
			h.crash = func(*job) bool { seen++; return seen == n }
		}})
	}
	for _, c := range cuts {
		t.Run(c.name, func(t *testing.T) {
			j := workflowFixture()
			h := newHarness(t, j)
			c.apply(h)
			runInterrupted(t, j, h.ops())
			saved := h.reload()
			was := h.installed()
			if was != "old VPN" && was != "new VPN" {
				t.Fatalf("the cut left a program that is neither the old nor the new one: %q", was)
			}
			if was == "new VPN" && !saved.HostChanges {
				t.Fatal("the program was replaced before the record said it may be")
			}
			if saved.active() {
				// Cancel is tried on the record and the record put back, so
				// the same cut also shows how the next run continues.
				path := filepath.Join(h.root, "current.json")
				record, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if cancelErr := cancelUpdate(h.root, saved.Review.Digest); (cancelErr == nil) == saved.HostChanges {
					t.Fatalf("with changes begun %v, Cancel answered %v", saved.HostChanges, cancelErr)
				}
				if err := os.WriteFile(path, record, 0600); err != nil {
					t.Fatal(err)
				}
			}
			h.interrupt, h.crash, h.events = "", nil, nil
			if err := runJob(h.reload(), h.ops()); err != nil {
				t.Fatal("the next run did not finish the update:", err)
			}
			if h.reload().Phase != "complete" || h.installed() != "new VPN" {
				t.Fatalf("after the next run: phase %s, program %q", h.reload().Phase, h.installed())
			}
		})
	}
}

// A failure is saved with the step it happened in and the words for the
// screen, and waits for Retry. Before the program may have been replaced the
// update can still be canceled, and the program is the old one.
func TestFailureIsSavedAndWaitsForRetry(t *testing.T) {
	for _, failure := range everyStep {
		t.Run(failure, func(t *testing.T) {
			j := workflowFixture()
			h := newHarness(t, j)
			h.failure = failure
			if runJob(j, h.ops()) == nil {
				t.Fatal("reported success")
			}
			saved := h.reload()
			if saved.Phase != "failed" || !strings.Contains(saved.Error, "injected failure") {
				t.Fatal("lost its failure record", saved)
			}
			if got := savedStep(t, h); got != stepOwner(failure) {
				t.Fatalf("failed step %q, want %q", got, stepOwner(failure))
			}
			if saved.HostChanges != (failure == "commit") {
				t.Fatalf("changes begun is %v after a failed %s", saved.HostChanges, failure)
			}
			if next, advice := protocol.Advise(nil, !saved.HostChanges); saved.Next != next || saved.Advice != advice {
				t.Fatalf("saved next step %q and advice %q", saved.Next, saved.Advice)
			}
			if h.installed() != "old VPN" {
				t.Fatal("a failed update replaced the program")
			}
			h.events = nil
			if err := runJob(h.reload(), h.ops()); err != nil || len(h.events) != 0 {
				t.Fatal("known failure automatically retried on boot")
			}
			if failure == "commit" {
				// Retry must not reopen the choice to cancel.
				if err := retryUpdate(h.root, j.Review.Digest); err != nil {
					t.Fatal(err)
				}
			}
			if err := cancelUpdate(h.root, j.Review.Digest); (err == nil) != (failure != "commit") {
				t.Fatal("wrong cancellation boundary:", err)
			}
		})
	}
}

// Retry runs every step again, so the node and the space are checked again
// before the program is replaced, and leaves nothing of the failure behind.
func TestRetryChecksAgainAndFinishes(t *testing.T) {
	for _, failure := range everyStep {
		t.Run(failure, func(t *testing.T) {
			j := workflowFixture()
			h := newHarness(t, j)
			h.failure = failure
			if runJob(j, h.ops()) == nil {
				t.Fatal("fixture did not fail")
			}
			if err := retryUpdate(h.root, j.Review.Digest); err != nil {
				t.Fatal(err)
			}
			h.failure, h.events = "", nil
			watchSteps(t, h)
			if err := runJob(h.reload(), h.ops()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(h.events, everyStep) {
				t.Fatalf("Retry did %v, want %v", h.events, everyStep)
			}
			saved := h.reload()
			if saved.Phase != "complete" || saved.Error != "" || saved.Next != "" || saved.Advice != "" {
				t.Fatalf("after Retry: %+v", saved)
			}
			if h.installed() != "new VPN" {
				t.Fatal("Retry left the old program")
			}
		})
	}
}

// The record must say the program may be replaced before it is. A record
// that cannot be saved stops the update there.
func TestUnsavedRecordStopsBeforeTheProgramIsReplaced(t *testing.T) {
	j := workflowFixture()
	h := newHarness(t, j)
	ops := h.ops()
	ops.save = func(j *job) error {
		if j.HostChanges {
			return errors.New("disk full")
		}
		return h.checkpoint(j)
	}
	if runJob(j, ops) == nil {
		t.Fatal("ignored failed record write")
	}
	if slices.Contains(h.events, "commit") || h.installed() != "old VPN" {
		t.Fatal("replaced the program with no durable record that it may be", h.events)
	}
}

// A resumed run may find a list of steps another worker wrote. It writes
// its own.
func TestRestartWritesItsOwnStepList(t *testing.T) {
	j := workflowFixture()
	h := newHarness(t, j)
	h.interrupt = "capacity"
	runInterrupted(t, j, h.ops())
	j = h.reload()
	j.Steps, j.StepNumber = []string{"An older step"}, 1
	if err := saveJob(h.root, j); err != nil {
		t.Fatal(err)
	}
	h.interrupt = ""
	watchSteps(t, h)
	if err := runJob(j, h.ops()); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.reload().Steps, "An older step") {
		t.Fatal("the restart kept a list it did not write")
	}
}

// fakeClock makes the worker's clock move one second on each reading, and
// returns a way to move it further, as time passing between two runs.
func fakeClock(t *testing.T) (wait func(time.Duration)) {
	tick := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	old := now
	t.Cleanup(func() { now = old })
	now = func() time.Time { tick = tick.Add(time.Second); return tick }
	return func(d time.Duration) { tick = tick.Add(d) }
}

// Each step keeps when it began across the saves made while it runs, and
// gets when it ended once the next step begins or the update ends, so the
// screen can show how long each step took without working it out from the
// step after it.
func TestEachStepKeepsWhenItBeganAndEnded(t *testing.T) {
	fakeClock(t)
	j := workflowFixture()
	h := newHarness(t, j)
	began := map[string]time.Time{}
	h.seen = func(event string) {
		step := stepOwner(event)
		saved := h.reload()
		i := slices.Index(saved.Steps, step)
		if i < 0 || i >= len(saved.StepStarts) || saved.StepStarts[i].IsZero() {
			t.Fatalf("step %q has no start during %s", step, event)
		}
		if first, ok := began[step]; ok && !first.Equal(saved.StepStarts[i]) {
			t.Fatalf("step %q's start moved during %s", step, event)
		}
		began[step] = saved.StepStarts[i]
		if i < len(saved.StepEnds) && !saved.StepEnds[i].IsZero() {
			t.Fatalf("step %q has an end while it runs", step)
		}
		for k := range i {
			if k >= len(saved.StepEnds) || saved.StepEnds[k].IsZero() {
				t.Fatalf("step %q has no end while %q runs", saved.Steps[k], step)
			}
		}
	}
	if err := runJob(j, h.ops()); err != nil {
		t.Fatal(err)
	}
	saved := h.reload()
	if len(saved.StepStarts) != len(saved.Steps) || len(saved.StepEnds) != len(saved.Steps) {
		t.Fatalf("%d starts and %d ends for %d steps", len(saved.StepStarts), len(saved.StepEnds), len(saved.Steps))
	}
	for i := range saved.Steps {
		if saved.StepEnds[i].Before(saved.StepStarts[i]) || saved.StepEnds[i].IsZero() {
			t.Fatalf("step %q ended before it began, or never", saved.Steps[i])
		}
		if i > 0 && saved.StepStarts[i].Before(saved.StepEnds[i-1]) {
			t.Fatalf("step %d began before the one ahead of it ended", i+1)
		}
	}
}

// A Retry does every step again on the 3-step path, so each begins again.
// However long the owner waited before Retry, no step's time counts that wait.
func TestRetryDoesNotCountTheWaitBeforeIt(t *testing.T) {
	wait := fakeClock(t)
	j := workflowFixture()
	h := newHarness(t, j)
	h.failure = "capacity"
	if err := runJob(j, h.ops()); err == nil {
		t.Fatal("injected failure did not fail the update")
	}
	failed := h.reload()
	at := slices.Index(failed.Steps, "Check free space")
	if at < 0 || at >= len(failed.StepEnds) || failed.StepEnds[at].IsZero() {
		t.Fatal("the failed step has no end")
	}
	wait(40 * time.Minute)
	if err := retryUpdate(h.root, j.Review.Digest); err != nil {
		t.Fatal(err)
	}
	h.failure = ""
	if err := runJob(h.reload(), h.ops()); err != nil {
		t.Fatal(err)
	}
	done := h.reload()
	for i, step := range done.Steps {
		if !done.StepStarts[i].After(failed.StepEnds[at]) {
			t.Fatalf("%q did not begin again", step)
		}
		if took := done.StepEnds[i].Sub(done.StepStarts[i]); took > time.Minute {
			t.Fatalf("%q took %s, which counts the wait before Retry", step, took)
		}
	}
}

func TestMoneroWorkflowStagesBeforeDowntimeAndCommitsVPNLast(t *testing.T) {
	j := moneroWorkflowFixture()
	h := newHarness(t, j)
	watchSteps(t, h)
	if err := runJob(j, h.ops()); err != nil {
		t.Fatal(err)
	}
	before := func(a, b string) {
		t.Helper()
		i, k := slices.Index(h.events, a), slices.Index(h.events, b)
		if i < 0 || k < 0 || i >= k {
			t.Fatalf("%s must precede %s: %v", a, b, h.events)
		}
	}
	before("check", "stage")
	before("stage", "capacity")
	before("capacity", "guard")
	before("guard", "stop:monero")
	before("stop:monero", "install")
	before("install", "start:monero")
	before("start:monero", "health:monero")
	before("health:monero", "commit")
	before("commit", "discard")
	if h.reload().Phase != "complete" || h.installed() != "new VPN" {
		t.Fatal("Monero update completion was not durable")
	}
	h.events = nil
	if err := runJob(h.reload(), h.ops()); err != nil || len(h.events) != 0 {
		t.Fatal("completed Monero job repeated host changes on relaunch", err, h.events)
	}
}

func TestMoneroWorkflowInterruptionRequiresRetryAfterUncertainStart(t *testing.T) {
	boundaries := []struct {
		name         string
		mayHaveRun   bool
		changesState bool
	}{
		{"stage", false, false},
		{"guard", false, false},
		{"stop:monero", false, true},
		{"install", false, false},
		{"start:monero", true, true},
		{"health:monero", true, false},
		{"commit", true, true},
	}
	for _, boundary := range boundaries {
		for _, after := range []bool{false, true} {
			if after && !boundary.changesState {
				continue
			}
			for _, reboot := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/after=%v/reboot=%v", boundary.name, after, reboot), func(t *testing.T) {
					j := moneroWorkflowFixture()
					h := newHarness(t, j)
					h.interrupt, h.after = boundary.name, after
					runInterrupted(t, j, h.ops())
					j = h.reload()
					history := maps.Clone(j.MayHaveRun)
					h.interrupt = ""
					h.events = nil
					if reboot {
						h.running = map[protocol.Component]bool{}
					}
					beforeBinary := h.installed()
					err := runJob(j, h.ops())
					wantRetry := (reboot && boundary.mayHaveRun) || (!after && boundary.name == "start:monero")
					if wantRetry {
						if err == nil || h.reload().Phase != "failed" {
							t.Fatal("uncertain start did not require explicit retry", err)
						}
						if !slices.Contains(h.events, "quarantine") || slices.ContainsFunc(h.events, func(event string) bool {
							return event != "quarantine" && event != "health:monero" && !(event == "commit" && boundary.name == "commit")
						}) {
							t.Fatal("uncertain start caused further host changes", h.events)
						}
						if h.installed() != beforeBinary {
							t.Fatal("uncertain start replaced VPN")
						}
					} else if err != nil || h.reload().Phase != "complete" {
						t.Fatal("safe continuation failed", err, j.Phase)
					}
					for c, v := range history {
						if v && !h.reload().MayHaveRun[c] {
							t.Fatal("forgot possible database migration")
						}
					}
				})
			}
		}
	}
}

func TestMoneroRejectedArtifactLeavesServiceAloneAndFailureQuarantines(t *testing.T) {
	failures := []string{"stage", "guard", "stop:monero", "install", "start:monero", "health:monero"}
	// The last entry repeats the download failure for a repair job, which
	// starts with host changes already begun.
	for i, failure := range append(failures, "stage") {
		j := moneroWorkflowFixture()
		if i == len(failures) {
			j.Previous, j.HostChanges = strings.Repeat("b", 64), true
		}
		h := newHarness(t, j)
		h.failure = failure
		if runJob(j, h.ops()) == nil {
			t.Fatal(failure, "reported success")
		}
		if saved := h.reload(); saved.Phase != "failed" || !strings.Contains(saved.Error, "injected failure") {
			t.Fatal(failure, "lost its failure record", saved)
		}
		if h.installed() != "old VPN" || slices.Contains(h.events, "commit") {
			t.Fatal("installed VPN before healthy Monero")
		}
		if failure == "stage" && !h.running[protocol.Monero] {
			t.Fatal("staging failure stopped Monero")
		}
		if failure != "stage" && h.running[protocol.Monero] {
			t.Fatal(failure, "left unverified Monero running instead of quarantining")
		}
		h.events = nil
		if err := runJob(h.reload(), h.ops()); err != nil || len(h.events) != 0 {
			t.Fatal("known failure automatically retried on boot")
		}
	}
}

func TestMoneroFailedBoundarySavePreventsStart(t *testing.T) {
	j := moneroWorkflowFixture()
	h := newHarness(t, j)
	ops := h.ops()
	ops.save = func(j *job) error {
		if j.Started[protocol.Monero] {
			return errors.New("disk full")
		}
		return h.checkpoint(j)
	}
	if runJob(j, ops) == nil {
		t.Fatal("ignored failed journal write")
	}
	if slices.Contains(h.events, "start:monero") {
		t.Fatal("started Monero with no durable migration boundary")
	}
}

func TestMoneroCancellationStopsWhereHostChangesBegin(t *testing.T) {
	for _, tc := range []struct {
		failure     string
		cancellable bool
	}{
		{"stage", true}, {"guard", false}, {"stop:monero", false}, {"start:monero", false},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			j := moneroWorkflowFixture()
			h := newHarness(t, j)
			h.failure = tc.failure
			if runJob(j, h.ops()) == nil {
				t.Fatal("fixture did not fail")
			}
			if !tc.cancellable {
				if err := retryUpdate(h.root, j.Review.Digest); err != nil {
					t.Fatal(err)
				}
			}
			err := cancelUpdate(h.root, j.Review.Digest)
			if (err == nil) != tc.cancellable {
				t.Fatal("wrong cancellation boundary:", err)
			}
			if h.reload().active() == tc.cancellable {
				t.Fatal("maintenance restriction does not match the cancellation")
			}
		})
	}
}

func TestMoneroSpaceRefusalLeavesServiceAsFound(t *testing.T) {
	for _, tc := range []struct {
		name        string
		reach       func(*testing.T, *workflowHarness, *job)
		discards    bool
		running     bool
		cancellable bool
	}{
		{"first run", func(*testing.T, *workflowHarness, *job) {}, true, true, true},
		{"resumed after download, before host changes", func(t *testing.T, h *workflowHarness, j *job) {
			h.crash = func(j *job) bool { return j.Completed["staged"] && !j.HostChanges }
			runInterrupted(t, j, h.ops())
			h.crash = nil
		}, true, true, true},
		{"repair before its download finishes", func(t *testing.T, h *workflowHarness, j *job) {
			j.Previous, j.HostChanges = strings.Repeat("b", 64), true
			if err := h.checkpoint(j); err != nil {
				t.Fatal(err)
			}
		}, true, true, false},
		{"resumed at the service guard", func(t *testing.T, h *workflowHarness, j *job) {
			h.interrupt = "guard"
			runInterrupted(t, j, h.ops())
			h.interrupt = ""
		}, false, true, false},
		{"retry after quarantine", func(t *testing.T, h *workflowHarness, j *job) {
			h.failure = "start:monero"
			if runJob(j, h.ops()) == nil {
				t.Fatal("fixture did not fail")
			}
			if err := retryUpdate(h.root, j.Review.Digest); err != nil {
				t.Fatal(err)
			}
		}, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := moneroWorkflowFixture()
			h := newHarness(t, j)
			tc.reach(t, h, j)
			j = h.reload()
			history := maps.Clone(j.MayHaveRun)
			h.events, h.failure = nil, "capacity"
			if runJob(j, h.ops()) == nil {
				t.Fatal("ignored insufficient space")
			}
			if slices.ContainsFunc(h.events, func(e string) bool { return e != "check" && e != "stage" && e != "capacity" && e != "discard" }) {
				t.Fatalf("space refusal touched services: %v", h.events)
			}
			if slices.Contains(h.events, "discard") != tc.discards {
				t.Fatalf("wrong download retention: %v", h.events)
			}
			saved := h.reload()
			if saved.Phase != "failed" || !strings.Contains(saved.Error, "injected failure") || !maps.Equal(saved.MayHaveRun, history) {
				t.Fatal("lost the refusal or migration history", saved)
			}
			if h.running[protocol.Monero] != tc.running {
				t.Fatal("space refusal changed service state", h.running)
			}
			if saved.Completed["staged"] == tc.discards {
				t.Fatal("download record disagrees with the files on disk")
			}
			if (cancelUpdate(h.root, j.Review.Digest) == nil) != tc.cancellable {
				t.Fatal("wrong cancellation boundary")
			}
		})
	}
}

func TestMoneroPreCheckSavesKnownFailureCodes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason error
		code   protocol.FailureCode
		next   protocol.Next
	}{
		{"stopped monerod", host.ErrUpdateServiceNotActive, protocol.FailureServiceNotRunning, protocol.NextCancel},
		{"changed monerod executable", host.ErrUpdateServiceChanged, protocol.FailureServiceChanged, protocol.NextCancel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := moneroWorkflowFixture()
			h := newHarness(t, j)
			h.running[protocol.Monero] = false
			h.absentReason = tc.reason
			if runJob(j, h.ops()) == nil {
				t.Fatal("accepted unhealthy monerod before host changes")
			}
			saved := h.reload()
			if saved.HostChanges || saved.Failure == nil || saved.Failure.Code != tc.code || saved.Failure.Service != protocol.Monero || saved.Next != tc.next {
				t.Fatalf("saved failure = %+v, next = %q, hostChanges = %v", saved.Failure, saved.Next, saved.HostChanges)
			}
			if slices.Contains(h.events, "stage") || slices.Contains(h.events, "guard") {
				t.Fatalf("pre-check refusal continued into %v", h.events)
			}
			if err := cancelUpdate(h.root, j.Review.Digest); err != nil {
				t.Fatalf("pre-check refusal could not be canceled: %v", err)
			}
		})
	}
}

func TestMoneroStopFailedSavesKnownFailureCode(t *testing.T) {
	j := moneroWorkflowFixture()
	h := newHarness(t, j)
	h.failure = "stop:monero"
	h.failWith = fmt.Errorf("monero %w", host.ErrUpdateServiceStop)
	if runJob(j, h.ops()) == nil {
		t.Fatal("accepted dirty stop")
	}
	saved := h.reload()
	if saved.Failure == nil || saved.Failure.Code != protocol.FailureStopFailed || saved.Failure.Service != protocol.Monero {
		t.Fatalf("saved failure = %+v", saved.Failure)
	}
}

func TestMoneroFailedCleanupDoesNotUndoCompletion(t *testing.T) {
	j := moneroWorkflowFixture()
	h := newHarness(t, j)
	h.failure = "discard"
	if err := runJob(j, h.ops()); err != nil || h.reload().Phase != "complete" {
		t.Fatal("leftover downloads failed a completed update", err)
	}
}

func TestVPNOnlyUpdateWithHostSteps(t *testing.T) {
	j := workflowFixture()
	j.Review.Manifest.HostSteps = []string{"fail2ban-ssh-normal-mode"}
	h := newHarness(t, j)
	if err := runJob(j, h.ops()); err != nil {
		t.Fatal(err)
	}
	wantEvents := []string{"check", "capacity", "host:fail2ban-ssh-normal-mode", "commit"}
	if !slices.Equal(h.events, wantEvents) {
		t.Fatalf("events = %v, want %v", h.events, wantEvents)
	}
	saved := h.reload()
	wantSteps := []string{stepCheckNode, stepSpace, "Update fail2ban SSH settings", stepFinish}
	if !slices.Equal(saved.Steps, wantSteps) {
		t.Fatalf("steps = %v, want %v", saved.Steps, wantSteps)
	}
	if saved.Phase != "complete" || !saved.HostChanges || !saved.Completed[hostStepKey("fail2ban-ssh-normal-mode")] {
		t.Fatalf("unexpected saved job: %+v", saved)
	}
	if h.installed() != "new VPN" {
		t.Fatalf("installed = %q, want new VPN", h.installed())
	}
	for i := range saved.Steps {
		if saved.StepStarts[i].IsZero() || saved.StepEnds[i].IsZero() {
			t.Fatalf("step %d (%s) missing timestamps: start=%v end=%v", i, saved.Steps[i], saved.StepStarts[i], saved.StepEnds[i])
		}
	}
}

func TestVPNOnlyHostStepFailureRetryAndCrashRecovery(t *testing.T) {
	t.Run("pre-check refusal stays cancellable and skips host step", func(t *testing.T) {
		j := workflowFixture()
		j.Review.Manifest.HostSteps = []string{"fail2ban-ssh-normal-mode"}
		h := newHarness(t, j)
		h.failure = "check"
		if runJob(j, h.ops()) == nil {
			t.Fatal("accepted failing pre-check")
		}
		saved := h.reload()
		if saved.HostChanges || slices.Contains(h.events, "host:fail2ban-ssh-normal-mode") {
			t.Fatalf("pre-check refusal mutated host: hostChanges=%v events=%v", saved.HostChanges, h.events)
		}
		if err := cancelUpdate(h.root, j.Review.Digest); err != nil {
			t.Fatalf("pre-check refusal could not be canceled: %v", err)
		}
	})

	t.Run("second host step failure refuses cancel and retry skips completed first step", func(t *testing.T) {
		j := workflowFixture()
		j.Review.Manifest.HostSteps = []string{"step-a", "step-b"}
		h := newHarness(t, j)
		h.hostStepTitles = map[string]string{"step-a": "Host step A", "step-b": "Host step B"}
		h.failure = "host:step-b"
		if runJob(j, h.ops()) == nil {
			t.Fatal("ignored host step failure")
		}
		saved := h.reload()
		if !saved.HostChanges || !saved.Completed[hostStepKey("step-a")] || saved.Completed[hostStepKey("step-b")] {
			t.Fatalf("unexpected state after host step failure: %+v", saved)
		}
		if cancelUpdate(h.root, j.Review.Digest) == nil {
			t.Fatal("allowed Cancel after host changes began")
		}
		stepAStart, stepAEnd := saved.StepStarts[2], saved.StepEnds[2]
		if stepAStart.IsZero() || stepAEnd.IsZero() {
			t.Fatalf("completed step-a missing timestamps: start=%v end=%v", stepAStart, stepAEnd)
		}
		if err := retryUpdate(h.root, j.Review.Digest); err != nil {
			t.Fatal(err)
		}
		h.events, h.failure = nil, ""
		if err := runJob(h.reload(), h.ops()); err != nil {
			t.Fatal(err)
		}
		wantEvents := []string{"host:step-b", "commit"}
		if !slices.Equal(h.events, wantEvents) {
			t.Fatalf("retry events = %v, want %v", h.events, wantEvents)
		}
		done := h.reload()
		if done.Phase != "complete" || !done.StepStarts[2].Equal(stepAStart) || !done.StepEnds[2].Equal(stepAEnd) {
			t.Fatalf("retry did not complete cleanly or lost step-a timestamps: %+v", done)
		}
	})

	t.Run("commit failure after host step retries commit directly", func(t *testing.T) {
		j := workflowFixture()
		j.Review.Manifest.HostSteps = []string{"fail2ban-ssh-normal-mode"}
		h := newHarness(t, j)
		h.failure = "commit"
		if runJob(j, h.ops()) == nil {
			t.Fatal("ignored commit failure")
		}
		if err := retryUpdate(h.root, j.Review.Digest); err != nil {
			t.Fatal(err)
		}
		h.events, h.failure = nil, ""
		if err := runJob(h.reload(), h.ops()); err != nil {
			t.Fatal(err)
		}
		wantEvents := []string{"commit"}
		if !slices.Equal(h.events, wantEvents) {
			t.Fatalf("retry events = %v, want %v", h.events, wantEvents)
		}
		if h.reload().Phase != "complete" || h.installed() != "new VPN" {
			t.Fatal("retry did not finish commit")
		}
	})

	for _, after := range []bool{false, true} {
		name := "power loss before host step resumes cleanly"
		if after {
			name = "power loss after host step resumes cleanly"
		}
		t.Run(name, func(t *testing.T) {
			j := workflowFixture()
			j.Review.Manifest.HostSteps = []string{"fail2ban-ssh-normal-mode"}
			h := newHarness(t, j)
			h.interrupt, h.after = "host:fail2ban-ssh-normal-mode", after
			runInterrupted(t, j, h.ops())
			h.interrupt = ""
			if err := runJob(h.reload(), h.ops()); err != nil {
				t.Fatal(err)
			}
			if h.reload().Phase != "complete" || h.installed() != "new VPN" {
				t.Fatal("resumed worker did not finish update")
			}
		})
	}
}

func TestMoneroUpdateWithHostStepAndBinaryUpgrade(t *testing.T) {
	j := moneroWorkflowFixture()
	j.Review.Manifest.HostSteps = []string{"fail2ban-ssh-normal-mode"}
	h := newHarness(t, j)
	if err := runJob(j, h.ops()); err != nil {
		t.Fatal(err)
	}
	wantEvents := []string{
		"check", "stage", "capacity", "guard", "stop:monero", "install",
		"host:fail2ban-ssh-normal-mode", "start:monero", "health:monero", "commit", "discard",
	}
	if !slices.Equal(h.events, wantEvents) {
		t.Fatalf("events = %v, want %v", h.events, wantEvents)
	}
	wantSteps := []string{
		stepCheckNode, stepDownload, stepSpace, stepPrepare,
		stopStep(protocol.Monero), stepInstall, "Update fail2ban SSH settings",
		startStep(protocol.Monero), stepFinish,
	}
	if !slices.Equal(h.reload().Steps, wantSteps) {
		t.Fatalf("steps = %v, want %v", h.reload().Steps, wantSteps)
	}
}

func TestHostServicesWithoutBinaryDownload(t *testing.T) {
	fixture := func() *job {
		j := moneroWorkflowFixture()
		j.Review.Source.Monero = component.MoneroVersion
		j.Review.Manifest.Sources = []protocol.Versions{j.Review.Source}
		j.Review.Manifest.HostSteps = []string{"monero-config"}
		j.Review.Manifest.HostServices = []protocol.Component{protocol.Monero}
		j.Affected = j.Review.Manifest.Affected(j.Review.Source)
		return j
	}

	t.Run("runs guarded stop, host step, start, and commit without staging or installing binaries", func(t *testing.T) {
		j := fixture()
		h := newHarness(t, j)
		h.hostStepTitles = map[string]string{"monero-config": "Update Monero settings"}
		if err := runJob(j, h.ops()); err != nil {
			t.Fatal(err)
		}
		wantEvents := []string{
			"check", "capacity", "guard", "stop:monero", "host:monero-config",
			"start:monero", "health:monero", "commit",
		}
		if !slices.Equal(h.events, wantEvents) {
			t.Fatalf("events = %v, want %v", h.events, wantEvents)
		}
		wantSteps := []string{
			stepCheckNode, stepSpace, stepPrepare, stopStep(protocol.Monero),
			"Update Monero settings", startStep(protocol.Monero), stepFinish,
		}
		if !slices.Equal(h.reload().Steps, wantSteps) {
			t.Fatalf("steps = %v, want %v", h.reload().Steps, wantSteps)
		}
		if h.reload().Phase != "complete" || !h.running[protocol.Monero] || h.installed() != "new VPN" {
			t.Fatal("host_services update did not complete cleanly")
		}
	})

	t.Run("host step failure quarantines service and retry finishes without binary download", func(t *testing.T) {
		j := fixture()
		h := newHarness(t, j)
		h.hostStepTitles = map[string]string{"monero-config": "Update Monero settings"}
		h.failure = "host:monero-config"
		if runJob(j, h.ops()) == nil {
			t.Fatal("ignored host step failure")
		}
		if h.running[protocol.Monero] || !slices.Contains(h.events, "quarantine") {
			t.Fatalf("failed host step did not quarantine Monero: running=%v events=%v", h.running, h.events)
		}
		if cancelUpdate(h.root, j.Review.Digest) == nil {
			t.Fatal("allowed Cancel after service guard")
		}
		if err := retryUpdate(h.root, j.Review.Digest); err != nil {
			t.Fatal(err)
		}
		h.events, h.failure = nil, ""
		if err := runJob(h.reload(), h.ops()); err != nil {
			t.Fatal(err)
		}
		wantEvents := []string{
			"capacity", "guard", "stop:monero", "host:monero-config",
			"start:monero", "health:monero", "commit",
		}
		if !slices.Equal(h.events, wantEvents) {
			t.Fatalf("retry events = %v, want %v", h.events, wantEvents)
		}
		if h.reload().Phase != "complete" || !h.running[protocol.Monero] {
			t.Fatal("retry did not finish host_services update")
		}
	})

	t.Run("space refusal before host changes leaves service running and skips discard", func(t *testing.T) {
		j := fixture()
		h := newHarness(t, j)
		h.failure = "capacity"
		if runJob(j, h.ops()) == nil {
			t.Fatal("ignored space refusal")
		}
		wantEvents := []string{"check", "capacity"}
		if !slices.Equal(h.events, wantEvents) {
			t.Fatalf("events = %v, want %v", h.events, wantEvents)
		}
		if !h.running[protocol.Monero] {
			t.Fatal("space refusal stopped Monero")
		}
		if err := cancelUpdate(h.root, j.Review.Digest); err != nil {
			t.Fatalf("space refusal could not be canceled: %v", err)
		}
	})
}
