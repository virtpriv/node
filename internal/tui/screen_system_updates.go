package tui

import (
	"slices"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/theme"
)

// UpdatesScreen opens from the System tab's Updates button. It offers Node
// Updates for vpn and the node software, and Update Packages for Debian's
// packages. The System screen keeps watching an Update Packages job, so
// closing this tab loses neither a running job's step nor its outcome.
type UpdatesScreen struct {
	ctx          *ScreenContext
	home         *SystemHomeScreen
	button       int
	confirm      bool
	modalConfirm bool
}

const (
	updatesNodeButton     = "Node Updates"
	updatesPackagesButton = "Update Packages"
)

func openUpdatesCmd(home *SystemHomeScreen) tea.Cmd {
	return func() tea.Msg {
		return openTabMsg{Kind: tabUpdates, Label: "Updates", Screen: &UpdatesScreen{ctx: home.ctx, home: home}}
	}
}

func (s *UpdatesScreen) Init() tea.Cmd                       { return nil }
func (s *UpdatesScreen) HandleMsg(tea.Msg) (Screen, tea.Cmd) { return s, nil }

func (s *UpdatesScreen) ActiveModal() *ModalSpec {
	if !s.confirm {
		return nil
	}
	return &ModalSpec{
		Title:        "Update Debian packages?",
		Body:         "Install available Debian security and system package updates now? You can leave this tab while the update runs.",
		ConfirmLabel: "Update",
		CancelLabel:  "Cancel",
		Danger:       false,
		FocusConfirm: s.modalConfirm,
	}
}

func (s *UpdatesScreen) ToggleModalFocus(confirm bool) {
	s.modalConfirm = confirm
}

func (s *UpdatesScreen) HandleModalAction(confirm bool) (Screen, tea.Cmd) {
	if confirm {
		return s.HandleKey("y", tea.KeyPressMsg{})
	}
	return s.HandleKey("n", tea.KeyPressMsg{})
}

func (s *UpdatesScreen) ProgressBar() *tea.ProgressBar {
	if s.home != nil && s.home.pkgPending != nil {
		return tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	return nil
}

// buttons names the actions. labels gives what each button shows.
func (s *UpdatesScreen) buttons() []string {
	return []string{updatesNodeButton, updatesPackagesButton}
}

func (s *UpdatesScreen) labels() []string {
	labels := s.buttons()
	if s.home.pkgPending != nil {
		labels[slices.Index(labels, updatesPackagesButton)] = "Updating..."
	}
	return labels
}

func (s *UpdatesScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if hit.Kind == hitButton {
		buttons := s.buttons()
		if hit.Idx >= 0 && hit.Idx < len(buttons) {
			s.button = hit.Idx
			return s.activateButton(buttons[hit.Idx])
		}
	}
	return s, nil
}

func (s *UpdatesScreen) activateButton(name string) (Screen, tea.Cmd) {
	switch name {
	case updatesNodeButton:
		screen := NewNodeUpdateScreen(s.ctx)
		return s, func() tea.Msg {
			return openTabMsg{Kind: tabNodeUpdates, Label: "Node Updates", Screen: screen, Parent: tabUpdates}
		}
	case updatesPackagesButton:
		if s.home.pkgPending == nil {
			s.confirm = true
			s.modalConfirm = false
		}
	}
	return s, nil
}

func (s *UpdatesScreen) HandleKey(k string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
	if s.confirm {
		s.confirm = false
		s.modalConfirm = false
		if k != "y" || s.home.pkgPending != nil {
			return s, nil
		}
		attempt := &packageAttempt{}
		s.home.pkgPending, s.home.pkgResult, s.home.pkgLog = attempt, "", ""
		return s, packageUpdateCmd(s.home, attempt)
	}
	buttons := s.buttons()
	s.button = min(max(s.button, 0), len(buttons)-1)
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
		if s.button+1 < len(buttons) {
			s.button++
		}
	case "up", "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
	case "l":
		if s.home.pkgLog != "" {
			return s, showJournal(s.ctx, s.home.pkgLog, tabUpdates, nil)
		}
	case "enter":
		return s.activateButton(buttons[s.button])
	}
	return s, nil
}

func (s *UpdatesScreen) View(w, h int) string {
	p := newPaneCtx(s.ctx, w)
	p.screenHeader("Updates", "Manage node software releases and Debian system packages")

	innerW := max(w-4, 20)
	nodeBadge := ""
	if s.home != nil && s.home.hasUpdate() {
		nodeBadge = theme.BadgeSuccess.Render("↑ v" + s.ctx.offeredRelease() + " available")
	}
	p.infoCard(
		"Node Updates",
		nodeBadge,
		wrapCardLines(theme.Dim, "Install verified releases of vpn and bundled node software.", innerW),
		theme.CardBorder,
	)
	p.blank()

	pkgBadge := ""
	pkgRows := wrapCardLines(theme.Dim, "Install available Debian security and system package updates now.", innerW)
	if pending := s.home.pkgPending; pending != nil {
		pkgBadge = theme.BadgeWarn.Render("● Running")
		if line := jobStepLine(pending.job); line != "" {
			pkgRows = append(pkgRows, "")
			pkgRows = append(pkgRows, wrapCardLines(theme.Value, line, innerW)...)
		}
	}
	p.infoCard("Debian Packages", pkgBadge, pkgRows, theme.CardBorder)

	// The last result is not shown under the question for a new run.
	if s.home.pkgResult != "" && !s.confirm {
		p.blank()
		rows := wrapCardLines(theme.Value, s.home.pkgResult, innerW)
		if s.home.pkgLog != "" {
			rows = append(rows, " "+theme.Dim.Render("Press l to view job logs."))
		}
		p.infoCard("Last Package Update", "", rows, theme.CardBorder)
	}
	if status := s.ctx.Status; status != nil && status.Reboot.Fresh() && status.Reboot.Value.Required {
		p.blank()
		p.infoCard(
			"Reboot Required",
			theme.BadgeWarn.Render("↻ Restart pending"),
			wrapCardLines(theme.Warning, "A reboot is required. Select Reboot on the System tab.", innerW),
			theme.CardBorderWarn,
		)
	}

	focused := s.ctx.ContentFocused && !s.confirm
	labels := s.labels()
	var disabled []int
	if s.home.pkgPending != nil {
		disabled = append(disabled, 1)
	}
	return p.renderWithBottomButtons(
		labels,
		min(max(s.button, 0), len(labels)-1),
		focused,
		h,
		disabled...,
	)
}

func (s *UpdatesScreen) HelpBindings() []key.Binding {
	if s.confirm {
		return confirmDialogBindings()
	}
	bindings := actionButtonBindings(s.button, s.ctx.HasTabs)
	if s.home.pkgPending != nil && s.buttons()[min(s.button, len(s.buttons())-1)] == updatesPackagesButton {
		bindings = slices.DeleteFunc(bindings, func(b key.Binding) bool { return slices.Contains(b.Keys(), "enter") })
	}
	if s.home.pkgLog != "" {
		bindings = append(bindings, bind("l", "logs", "l"))
	}
	return bindings
}
