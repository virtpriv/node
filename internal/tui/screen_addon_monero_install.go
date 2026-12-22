package tui

import (
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/theme"
	"github.com/virtpriv/node/internal/tui/steplist"
)

type moneroInstallStep int

const (
	moneroInstallConfirm moneroInstallStep = iota
	moneroInstallProgress
)

type moneroInstallLatestMsg struct {
	owner *MoneroInstallScreen
	job   api.Job
	found bool
}

type moneroInstallUpdateMsg struct {
	owner  *MoneroInstallScreen
	update app.JobUpdate
}

// MoneroInstallScreen guides installation of the optional Monero node directly
// inside the Monero section home and watches its vpnd job through the shared
// steplist renderer.
type MoneroInstallScreen struct {
	ctx     *ScreenContext
	step    moneroInstallStep
	btnIdx  int
	updates <-chan app.JobUpdate
	job     api.Job
	done    bool
	outcome app.JobOutcome
	errText string
	spin    steplist.Spinner
}

func NewMoneroInstallScreen(ctx *ScreenContext) *MoneroInstallScreen {
	return &MoneroInstallScreen{
		ctx:    ctx,
		step:   moneroInstallConfirm,
		btnIdx: 0, // default focus on Install Monero
		spin:   steplist.NewSpinner(),
	}
}

func (s *MoneroInstallScreen) spinner() *steplist.Spinner { return &s.spin }
func (s *MoneroInstallScreen) stepRuns() bool {
	return s.step == moneroInstallProgress && !s.done
}

func (s *MoneroInstallScreen) ProgressBar() *tea.ProgressBar {
	if !s.stepRuns() {
		return nil
	}
	if len(s.job.Steps) > 0 && s.job.StepNumber > 0 {
		pct := min(100, ((s.job.StepNumber-1)*100)/len(s.job.Steps))
		return tea.NewProgressBar(tea.ProgressBarDefault, pct)
	}
	return tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
}

func (s *MoneroInstallScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if hit.Kind != hitButton {
		return s, nil
	}
	if s.step == moneroInstallConfirm {
		if hit.Idx == 0 {
			s.btnIdx = 0
			return s.startInstall()
		}
		return s, nil
	}
	buttons := s.progressButtons()
	if s.done && hit.Idx >= 0 && hit.Idx < len(buttons) {
		s.btnIdx = hit.Idx
		return s.handleProgressKey("enter")
	}
	return s, nil
}

// Init checks for an already-running Monero install job (started from another
// TUI or earlier session) and attaches to it.
func (s *MoneroInstallScreen) Init() tea.Cmd {
	runner := s.ctx.jobs()
	return func() tea.Msg {
		job, found, err := runner.Latest(api.KindMoneroInstall)
		return moneroInstallLatestMsg{owner: s, job: job, found: found && err == nil}
	}
}

func watchMoneroInstallCmd(owner *MoneroInstallScreen, updates <-chan app.JobUpdate) tea.Cmd {
	return func() tea.Msg {
		u, ok := <-updates
		if !ok {
			return nil
		}
		return moneroInstallUpdateMsg{owner: owner, update: u}
	}
}

func (s *MoneroInstallScreen) HandleKey(keyStr string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
	if s.step == moneroInstallProgress {
		return s.handleProgressKey(keyStr)
	}
	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit
	case "left", "backspace":
		return s, emitFocusSidebar
	case "up", "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil
	case "enter":
		return s.startInstall()
	}
	return s, nil
}

func (s *MoneroInstallScreen) handleProgressKey(keyStr string) (Screen, tea.Cmd) {
	buttons := s.progressButtons()
	if s.btnIdx >= len(buttons) {
		s.btnIdx = max(len(buttons)-1, 0)
	}
	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit
	case "left":
		if s.btnIdx > 0 {
			s.btnIdx--
			return s, nil
		}
		return s, emitFocusSidebar
	case "right", "tab":
		if s.btnIdx+1 < len(buttons) {
			s.btnIdx++
		}
		return s, nil
	case "up", "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil
	case "backspace":
		return s, emitFocusSidebar
	case "l":
		if s.done && s.outcome != app.JobCompleted && s.job.ID != "" {
			return s, showJournal(s.ctx, api.JobUnit(s.job.ID), tabMain, nil)
		}
		return s, nil
	case "enter":
		if !s.done || s.btnIdx >= len(buttons) {
			return s, nil
		}
		switch buttons[s.btnIdx] {
		case "Open Monero":
			s.step = moneroInstallConfirm
			s.done = false
			s.btnIdx = 0
			return s, requestStatusCmd
		case "Try Again":
			s.step = moneroInstallConfirm
			s.done = false
			s.errText = ""
			s.btnIdx = 0
			return s, nil
		case "View Logs":
			if s.job.ID != "" {
				return s, showJournal(s.ctx, api.JobUnit(s.job.ID), tabMain, nil)
			}
		}
	}
	return s, nil
}

func (s *MoneroInstallScreen) startInstall() (Screen, tea.Cmd) {
	s.step = moneroInstallProgress
	s.done = false
	s.btnIdx = 0
	s.errText = ""
	s.updates = s.ctx.jobs().Start(api.KindMoneroInstall, nil)
	return s, watchMoneroInstallCmd(s, s.updates)
}

func (s *MoneroInstallScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	switch m := msg.(type) {
	case moneroInstallLatestMsg:
		if m.owner != s || !m.found || m.job.Finished() || s.step != moneroInstallConfirm {
			return s, nil
		}
		s.step = moneroInstallProgress
		s.job = m.job
		s.done = false
		s.btnIdx = 0
		s.updates = s.ctx.jobs().Watch(m.job.ID)
		return s, watchMoneroInstallCmd(s, s.updates)
	case moneroInstallUpdateMsg:
		if m.owner != s {
			return s, nil
		}
		if m.update.Job.ID != "" {
			s.job = m.update.Job
		}
		if !m.update.Final {
			return s, watchMoneroInstallCmd(s, s.updates)
		}
		s.done = true
		s.outcome = m.update.Outcome
		s.updates = nil
		if err := m.update.Error(); err != nil {
			s.errText = jobReason(m.update)
			logger.TUI("Monero install: %v", err)
		}
		if s.outcome == app.JobCompleted {
			if s.ctx.Cfg != nil {
				s.ctx.Cfg.MoneroEnabled = true
			}
			s.btnIdx = 0 // focus Open Monero
			return s, tea.Batch(
				requestStatusCmd,
				clearReleasesFolderCmd(s.ctx.NodeUpdates, s.ctx.Version, true),
			)
		}
		s.btnIdx = 0
		return s, requestStatusCmd
	}
	return s, nil
}

func (s *MoneroInstallScreen) progressButtons() []string {
	if !s.done {
		return nil
	}
	if s.outcome == app.JobCompleted {
		return []string{"Open Monero"}
	}
	if s.job.ID != "" {
		return []string{"Try Again", "View Logs"}
	}
	return []string{"Try Again"}
}

func (s *MoneroInstallScreen) View(w, h int) string {
	if s.step == moneroInstallProgress {
		return s.viewProgress(w, h)
	}
	p := newPaneCtx(s.ctx, w)
	p.screenHeader("Monero", "Optional pruned mainnet node routed exclusively over Tor")

	innerW := max(w-4, 20)
	specs := [][2]string{
		{"Release", "Monero v" + component.MoneroVersion + " (monerod)"},
		{"Storage", "Pruned mainnet (~150 GiB free)"},
		{"Network", "Tor-only (no open firewall ports)"},
		{"Wallet RPC", "Tor v3 hidden service (port 18089)"},
	}
	p.infoCard("Node Configuration", theme.Dim.Render("Not installed"), kvGrid(specs, innerW), theme.CardBorder)
	p.blank()

	steps := []string{
		" " + theme.Value.Render("• Install verified monerod binary and systemd unit"),
		" " + theme.Value.Render("• Configure Tor hidden service and digest-auth RPC credentials"),
		" " + theme.Value.Render("• Start monerod and register it under System → Services"),
	}
	p.infoCard("What Install Does", "", steps, theme.CardBorder)
	p.blank()

	p.dimWrap("Downloads over Tor, or uses " + component.ArchiveName(component.Monero, component.MoneroVersion) +
		" from " + paths.ReleasesFolder + " if present and matching the pinned hash.")

	return p.renderWithBottomButtons(
		[]string{"Install Monero"},
		0, s.ctx.ContentFocused, h)
}

func (s *MoneroInstallScreen) viewProgress(w, h int) string {
	p := newPaneCtx(s.ctx, w)
	subtitle := "You may switch sections while installation continues in the background."
	if s.done {
		subtitle = "Installation finished."
	}
	p.screenHeader("Installing Monero", subtitle)

	if len(s.job.Steps) > 0 {
		at := func(times []time.Time, i int) time.Time {
			if i < len(times) {
				return times[i]
			}
			return time.Time{}
		}
		list := make([]steplist.Step, len(s.job.Steps))
		for i, name := range s.job.Steps {
			number := i + 1
			st := steplist.Step{Name: name, Started: at(s.job.StepStarts, i), Ended: at(s.job.StepEnds, i)}
			switch {
			case s.done && s.outcome == app.JobCompleted:
				st.State = steplist.Done
			case number < s.job.StepNumber:
				st.State = steplist.Done
			case number == s.job.StepNumber:
				if s.done {
					st.State, st.Err = steplist.Failed, s.errText
				} else {
					st.State = steplist.Running
				}
			default:
				st.State = steplist.Ahead
			}
			list[i] = st
		}
		rows, from, to := steplist.Rows(list, max(w-1, 16), s.spin.View(), time.Now(), 3)
		p.lines = append(p.lines, steplist.Window(rows, from, to, max(h-12, 6), s.done && s.outcome == app.JobCompleted)...)
	} else if !s.done {
		p.line(" " + s.spin.View() + " " + theme.Value.Render("Starting Monero installation..."))
	}

	p.blank()
	if !s.done {
		return p.render()
	}

	switch s.outcome {
	case app.JobCompleted:
		p.success("Monero installed and started.")
		p.blank()
		p.dimWrap("Open Monero to see sync progress and remote wallet Tor credentials.")
	case app.JobNotStarted:
		p.warnWrapWords(withReason("Monero installation was not started; nothing was changed", s.errText))
	case app.JobUnconfirmed:
		p.warnWrapWords("Monero installation outcome is unconfirmed. Check journalctl -t vpnd before trying again.")
	default:
		p.warnWrapWords(withReason("Monero installation failed", s.errText))
		if s.job.ID != "" {
			p.blank()
			p.dim("Press l or select View Logs to inspect the job journal.")
		}
	}

	buttons := s.progressButtons()
	idx := min(s.btnIdx, max(len(buttons)-1, 0))
	return p.renderWithBottomButtons(buttons, idx, s.ctx.ContentFocused, h)
}

func (s *MoneroInstallScreen) HelpBindings() []key.Binding {
	if s.step == moneroInstallConfirm {
		binds := []key.Binding{kSidebar, kEnter}
		if s.ctx.HasTabs {
			binds = append(binds, kUpTabBar)
		}
		return append(binds, kQuit)
	}
	if !s.done {
		binds := []key.Binding{kSidebar}
		if s.ctx.HasTabs {
			binds = append(binds, kUpTabBar)
		}
		return append(binds, kQuit)
	}
	binds := actionButtonBindings(s.btnIdx, s.ctx.HasTabs)
	if s.outcome != app.JobCompleted && s.job.ID != "" && !strings.EqualFold(s.job.ID, "") {
		binds = append(binds, bind("l", "logs", "l"))
	}
	return binds
}
