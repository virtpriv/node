package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/release"
	"github.com/virtpriv/node/internal/theme"
	"github.com/virtpriv/node/internal/update/protocol"
)

// SettingsScreen opens from the System tab's Settings button. It offers
// Accounts (local accounts, SSH keys, and vpn login authentication) and Test
// release (which asks the node to review a release named by its tag and hands
// the answer to Node Updates, where it is approved and installed like any
// other update). Node Updates stays under Updates, its own home.
type SettingsScreen struct {
	ctx    *ScreenContext
	button int // 0=Accounts, 1=Test release, 2=Mouse (or 0=Cancel, 1=Review in form)
	// release is the Test release form's field, nil while the form is closed.
	release *textinput.Model
	// checking is set while the node prepares the review.
	checking bool
	err      string
	attempt  uint64
}

const (
	settingsAccountsButton     = "Accounts"
	settingsTestReleaseButton  = "Test release"
	settingsDisableMouseButton = "Disable Mouse"
	settingsEnableMouseButton  = "Enable Mouse"
)

// settingsReviewMsg carries the node's answer for a test release back to its
// form. It says whether an update is still on its way, or else carries the
// review or the error.
type settingsReviewMsg struct {
	owner      *SettingsScreen
	attempt    uint64
	version    string
	unfinished bool
	review     protocol.Review
	err        error
}

func openSettingsCmd(ctx *ScreenContext) tea.Cmd {
	return func() tea.Msg {
		return openTabMsg{Kind: tabSettings, Label: "Settings", Screen: &SettingsScreen{ctx: ctx}}
	}
}

func (s *SettingsScreen) Init() tea.Cmd { return nil }

func (s *SettingsScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	switch m := msg.(type) {
	case tea.PasteMsg:
		if s.release == nil || !s.release.Focused() || s.checking {
			return s, nil
		}
		value := strings.TrimSpace(m.Content)
		if len(value) > s.release.CharLimit || validatePrintableASCII(value) != nil {
			s.err = "Enter a release tag, such as vX.Y.Z-rc.N."
			return s, nil
		}
		s.release.SetValue(value)
	case settingsPrepareMsg:
		if m.owner != s || m.attempt != s.attempt || s.release == nil || s.checking {
			return s, nil
		}
		s.release.SetValue("v" + m.job.Version)
		s.release.Blur()
		s.checking, s.err = true, ""
		s.attempt++
		msg := settingsReviewMsg{owner: s, attempt: s.attempt, version: m.job.Version}
		client := s.ctx.NodeUpdates
		return s, func() tea.Msg {
			msg.review, msg.err = client.AwaitPrepare(m.job.ID)
			return msg
		}
	case settingsReviewWaitingMsg:
		if m.owner != s || m.attempt != s.attempt || s.release == nil || s.checking ||
			!s.ctx.reviewWaiting(m.job, m.status) {
			return s, nil
		}
		s.closeForm()
		screen := NewNodeUpdateScreen(s.ctx)
		return s, func() tea.Msg {
			return openTabMsg{Kind: tabNodeUpdates, Label: "Node Updates", Screen: screen, Parent: tabUpdates, Replace: true}
		}
	case settingsReviewMsg:
		if m.owner != s || m.attempt != s.attempt || s.release == nil {
			return s, nil
		}
		s.checking = false
		if m.err != nil {
			s.err = m.err.Error()
			return s, s.release.Focus()
		}
		s.closeForm()
		if m.unfinished {
			// The update on its way is shown. Its tab, when open, is kept.
			screen := NewNodeUpdateScreen(s.ctx)
			return s, func() tea.Msg {
				return openTabMsg{Kind: tabNodeUpdates, Label: "Node Updates", Screen: screen, Parent: tabUpdates}
			}
		}
		screen := newReviewedRelease(s.ctx, m.version, m.review)
		return s, func() tea.Msg {
			return openTabMsg{Kind: tabNodeUpdates, Label: "Node Updates", Screen: screen, Parent: tabUpdates, Replace: true}
		}
	}
	return s, nil
}

// settingsPrepareMsg is a Prepare job found running when the Test release
// form opens, started before this screen was closed or by another TUI.
type settingsPrepareMsg struct {
	owner   *SettingsScreen
	attempt uint64
	job     app.PrepareJob
}

// settingsReviewWaitingMsg is a review a Prepare job finished after the form
// was left, not yet shown in this TUI.
type settingsReviewWaitingMsg struct {
	owner   *SettingsScreen
	attempt uint64
	job     app.PrepareJob
	status  protocol.Status
}

// awaitRunningPrepare looks for the newest Prepare job when the form opens.
// One still running is shown on the form with its review to come, so a
// second one is not started. A review it finished since is opened on Node
// Updates, by the rule Node Updates uses when it opens.
func (s *SettingsScreen) awaitRunningPrepare() tea.Cmd {
	client, attempt := s.ctx.NodeUpdates, s.attempt
	if client == nil {
		return nil
	}
	return func() tea.Msg {
		job, found, err := client.LastPrepare()
		if err != nil || !found {
			return nil
		}
		if job.Running {
			return settingsPrepareMsg{owner: s, attempt: attempt, job: job}
		}
		status, err := client.Status()
		if err != nil {
			return nil
		}
		return settingsReviewWaitingMsg{owner: s, attempt: attempt, job: job, status: status}
	}
}

func (s *SettingsScreen) closeForm() {
	s.release, s.err, s.button = nil, "", 1
}

func (s *SettingsScreen) openReleaseForm() tea.Cmd {
	input := textinput.New()
	input.Placeholder = "vX.Y.Z-rc.N"
	input.CharLimit = 64
	input.SetWidth(40)
	input.Validate = validatePrintableASCII
	input.Prompt = "  "
	applyInputStyles(&input)
	s.release, s.err, s.button = &input, "", 0
	return tea.Batch(input.Focus(), s.awaitRunningPrepare())
}

func (s *SettingsScreen) activateButton(idx int) (Screen, tea.Cmd) {
	switch idx {
	case 0:
		return s, openAccountsCmd(s.ctx)
	case 1:
		return s, s.openReleaseForm()
	case 2:
		return s, emitToggleMouse
	}
	return s, nil
}

func (s *SettingsScreen) HandleKey(k string, msg tea.KeyPressMsg) (Screen, tea.Cmd) {
	if s.release != nil {
		return s.handleFormKey(k, msg)
	}
	s.button = min(max(s.button, 0), 2)
	switch k {
	case "ctrl+c":
		return s, tea.Quit
	case "backspace":
		return s, emitFocusParent
	case "left":
		if s.button > 0 {
			s.button--
			return s, nil
		}
		return s, emitFocusSidebar
	case "right", "tab":
		if s.button < 2 {
			s.button++
		}
		return s, nil
	case "up", "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
	case "enter":
		return s.activateButton(s.button)
	}
	return s, nil
}

// handleFormKey moves between the field and the Cancel and Review buttons
// below it. Backspace on the buttons goes back to Settings.
func (s *SettingsScreen) handleFormKey(k string, msg tea.KeyPressMsg) (Screen, tea.Cmd) {
	if k == "ctrl+c" {
		return s, tea.Quit
	}
	if s.checking {
		// Preparing can take minutes over Tor. Cancel leaves it, and the
		// node's late answer, for an attempt no longer current, is dropped.
		if k == "enter" || k == "backspace" {
			s.checking = false
			s.attempt++
			s.closeForm()
		}
		return s, nil
	}
	if s.release.Focused() {
		switch k {
		case "tab", "down", "enter":
			s.release.Blur()
			s.button = 1
			return s, nil
		}
		var cmd tea.Cmd
		*s.release, cmd = s.release.Update(msg)
		return s, cmd
	}
	switch k {
	case "up", "shift+tab":
		return s, s.release.Focus()
	case "left":
		if s.button == 0 {
			return s, emitFocusSidebar
		}
		s.button = 0
	case "right", "tab":
		s.button = 1
	case "backspace":
		s.closeForm()
	case "enter":
		if s.button == 0 {
			s.closeForm()
			return s, nil
		}
		return s, s.review()
	}
	return s, nil
}

// review asks the node for the named release's review. A tag that is not a
// newer release is refused here. An update still on its way, or paused at
// Continue, is not reviewed over. The node is not asked and Node Updates
// shows that update. After an update that needs Retry, or when the status
// cannot be read, the node decides. It refuses a review while an unfinished
// update needs a repair release.
func (s *SettingsScreen) review() tea.Cmd {
	version := strings.TrimPrefix(strings.TrimSpace(s.release.Value()), "v")
	if newer, err := release.Newer(s.ctx.Version, version); err != nil || !newer {
		s.err = "Enter a release newer than v" + s.ctx.Version + "."
		if !release.ValidVersion(s.ctx.Version) {
			s.err = "This development build cannot install a release."
		}
		return s.release.Focus()
	}
	s.checking, s.err = true, ""
	s.attempt++
	msg := settingsReviewMsg{owner: s, attempt: s.attempt, version: version}
	client := s.ctx.NodeUpdates
	return func() tea.Msg {
		if client == nil {
			msg.err = errNodeUpdatesUnavailable
			return msg
		}
		if st, err := client.Status(); err == nil && st.Active && (st.Phase != "failed" || expectedStop(st)) {
			msg.unfinished = true
			return msg
		}
		msg.review, msg.err = client.Prepare(version)
		return msg
	}
}

func (s *SettingsScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if hit.Kind != hitButton {
		return s, nil
	}
	if s.release == nil {
		if hit.Idx >= 0 && hit.Idx <= 2 {
			s.button = hit.Idx
			return s.activateButton(hit.Idx)
		}
		return s, nil
	}
	if s.checking {
		s.checking = false
		s.attempt++
		s.closeForm()
		return s, nil
	}
	if hit.Idx == 0 {
		s.closeForm()
		return s, nil
	}
	if hit.Idx == 1 {
		s.release.Blur()
		s.button = 1
		return s, s.review()
	}
	return s, nil
}

func (s *SettingsScreen) View(w, h int) string {
	p := newPaneCtx(s.ctx, w)
	if s.release != nil {
		p.screenHeader("Test Release", "Review a specific release tag before installing")
		p.input("Release tag:", s.release.View(), s.release.Focused())
		switch {
		case s.checking:
			p.blank()
			p.line(" " + preparingLine(s.ctx, strings.TrimPrefix(strings.TrimSpace(s.release.Value()), "v")))
		case s.err != "":
			p.blank()
			p.fitText(theme.Warning, s.err, nodeUpdateActionRows)
		}
		if s.checking {
			return p.renderWithBottomButtons([]string{"Cancel"}, 0, s.ctx.ContentFocused, h)
		}
		return p.renderWithBottomButtons([]string{"Cancel", "Review"}, s.button,
			s.ctx.ContentFocused && !s.release.Focused(), h)
	}
	p.screenHeader("Settings", "Accounts, release testing, and terminal preferences")
	innerW := max(w-4, 20)
	spaced := h >= 22
	p.infoCard(
		"Accounts",
		"",
		wrapCardLines(theme.Dim, "Local accounts, SSH keys, and vpn login auth.", innerW),
		theme.CardBorder,
	)
	if spaced {
		p.blank()
	}
	p.infoCard(
		"Test Release",
		"",
		wrapCardLines(theme.Dim, "Review and install a specific release tag.", innerW),
		theme.CardBorder,
	)
	if spaced {
		p.blank()
	}
	mouseOn := s.ctx == nil || !s.ctx.MouseDisabled
	mouseBadge := theme.BadgeSuccess.Render("● Enabled")
	mouseBtn := settingsDisableMouseButton
	mouseDesc := "Turn off for native select/paste (Ctrl+G anytime)."
	if !mouseOn {
		mouseBadge = theme.BadgeWarn.Render("● Disabled")
		mouseBtn = settingsEnableMouseButton
		mouseDesc = "Native select/paste active (Ctrl+G turns back on)."
	}
	p.infoCard(
		"Mouse Capture",
		mouseBadge,
		wrapCardLines(theme.Dim, mouseDesc, innerW),
		theme.CardBorder,
	)
	return p.renderWithBottomButtons(
		[]string{settingsAccountsButton, settingsTestReleaseButton, mouseBtn},
		min(max(s.button, 0), 2),
		s.ctx.ContentFocused,
		h,
	)
}

func (s *SettingsScreen) HelpBindings() []key.Binding {
	if s.release != nil {
		switch {
		case s.checking:
			return []key.Binding{kEnter, kBack, kQuit}
		case s.release.Focused():
			return []key.Binding{kTabButtons, kQuit}
		}
		return append(buttonNav(s.button), kEnter, kShiftTabInput, kBack, kQuit)
	}
	return actionButtonBindings(s.button, s.ctx.HasTabs)
}
