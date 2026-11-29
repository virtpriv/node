package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/theme"
)

// putBackAttempt is one Put back job this TUI watches. steps are what the
// card's warnings named when the owner pressed the button.
type putBackAttempt struct {
	steps   []string
	updates <-chan app.JobUpdate
}

type putBackRequestMsg struct {
	owner   *SystemHomeScreen
	attempt *putBackAttempt
}

type putBackResultMsg struct {
	owner   *SystemHomeScreen
	attempt *putBackAttempt
	update  app.JobUpdate
}

func watchPutBackCmd(owner *SystemHomeScreen, attempt *putBackAttempt) tea.Cmd {
	updates := attempt.updates
	return func() tea.Msg {
		u, ok := <-updates
		if !ok {
			return nil
		}
		return putBackResultMsg{owner: owner, attempt: attempt, update: u}
	}
}

// putBackSentence names the button and what it does: one change or two by
// name, more by their number. Two whose names do not fit the card's line are
// counted too.
func putBackSentence(steps []api.PutBackStep, room int) string {
	const lead = "Select Put back to "
	what := func(i int) string { return theme.PlainText(steps[i].What) }
	switch len(steps) {
	case 1:
		return lead + what(0) + "."
	case 2:
		if named := lead + what(0) + " and " + what(1) + "."; lipgloss.Width(named) <= room {
			return named
		}
	}
	return fmt.Sprintf(lead+"undo the %d changes vpn can undo.", len(steps))
}

// startPutBack asks vpnd for the job. vpnd looks again at each thing named
// and writes only what is still changed.
func (s *SystemHomeScreen) startPutBack() tea.Cmd {
	if s.putBackPending != nil || s.ctx.Status == nil {
		return nil
	}
	var ids []string
	for _, step := range app.PutBackSteps(s.ctx.Status.Promises.Value) {
		ids = append(ids, step.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	attempt := &putBackAttempt{steps: ids}
	s.putBackPending, s.putBackResult = attempt, ""
	return func() tea.Msg { return putBackRequestMsg{owner: s, attempt: attempt} }
}

func (m *Model) startPutBack(msg putBackRequestMsg) tea.Cmd {
	if msg.owner == nil || m.sectionScreens[secSystem] != msg.owner ||
		msg.attempt == nil || msg.owner.putBackPending != msg.attempt || msg.attempt.updates != nil {
		return nil
	}
	// Invalidate on the event loop before vpnd can accept the request. Put
	// back changes what the promise facts read, not Tor, the disk or memory.
	m.invalidatePromises(errors.New("put back may have changed host state"))
	msg.attempt.updates = m.screenCtx.jobs().Start(api.KindPutBack, api.PutBackParams{Steps: msg.attempt.steps})
	return watchPutBackCmd(msg.owner, msg.attempt)
}

func (m *Model) completePutBack(msg putBackResultMsg) tea.Cmd {
	if msg.owner == nil || m.sectionScreens[secSystem] != msg.owner ||
		msg.attempt == nil || msg.owner.putBackPending != msg.attempt || msg.attempt.updates == nil {
		return nil
	}
	if !msg.update.Final {
		return watchPutBackCmd(msg.owner, msg.attempt)
	}
	msg.owner.putBackPending = nil
	msg.owner.applyPutBackResult(msg.update)
	if err := msg.update.Error(); err != nil {
		logger.TUI("Put back: %v", err)
	}
	// The offers in hand were acted on. The read that follows says what
	// Put back can still do, so the button is gone until it answers.
	if status := m.screenCtx.Status; status != nil {
		for i := range status.Promises.Value.Facts {
			status.Promises.Value.Facts[i].PutBack = nil
		}
	}
	m.invalidateHostStatus(errors.New("put back may have changed host state"))
	return m.refreshAfterChange()
}

// applyPutBackResult words a finished Put back job. A failed one shows
// vpn's own sentence from the job's record. An unknown outcome stays
// unknown. Whatever the outcome, a job that wrote vpn's SSH file has
// switched password login on, and the line says so.
func (s *SystemHomeScreen) applyPutBackResult(u app.JobUpdate) {
	var result api.PutBackResult
	read := json.Unmarshal(u.Job.Result, &result) == nil
	switch u.Outcome {
	case app.JobCompleted:
		s.putBackResult = "Put back completed."
		if read && len(result.Done) == 0 {
			// Someone put it back between the read and the press.
			s.putBackResult = "Nothing needed putting back."
		}
	case app.JobNotStarted:
		s.putBackResult = withReason("Put back was not started", jobReason(u))
	case app.JobFailed:
		s.putBackResult = sentence(jobReason(u))
	default:
		s.putBackResult = withReason("Put back outcome unconfirmed", jobReason(u))
	}
	if read && slices.Contains(result.Done, api.PutBackSSHFile) {
		s.putBackResult += " SSH password login is on, as after the install."
	}
}
