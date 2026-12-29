package tui

import (
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/theme"
)

// ── SSHKeyDetailScreen ─────────────────────────────────
// Key detail with Cancel / Remove buttons + confirm step.
// Opened as its own tab from SSHKeysScreen list. The detail
// and its confirm step are in one screen, and the tab closes
// when the key is removed.

type sshKeyDetailStep int

const (
	sshKeyDetailStepView sshKeyDetailStep = iota
	sshKeyDetailStepConfirm
	sshKeyDetailStepWorking

	sshDetailChipCopyFingerprint = 0
)

type SSHKeyDetailScreen struct {
	attempt    uint64
	removed    bool
	ctx        *ScreenContext
	step       sshKeyDetailStep
	keyInfo    app.SSHKey
	viewBtnIdx int // 0=Cancel, 1=Remove
	confirmIdx int
	removeErr  string
}

func NewSSHKeyDetailScreen(
	ctx *ScreenContext,
	k app.SSHKey,
) *SSHKeyDetailScreen {
	return &SSHKeyDetailScreen{
		ctx:     ctx,
		keyInfo: k,
	}
}

// ── Screen interface ────────────────────────────────────

func (s *SSHKeyDetailScreen) Init() tea.Cmd {
	return fetchSSHPasswordAuthCmd()
}

func (s *SSHKeyDetailScreen) HandleKey(
	keyStr string, msg tea.KeyPressMsg,
) (Screen, tea.Cmd) {
	if s.removed {
		return s, closeSSHScreenCmd(s)
	}
	switch s.step {
	case sshKeyDetailStepView:
		return s.handleViewKey(keyStr)
	case sshKeyDetailStepConfirm:
		return s.handleConfirmKey(keyStr)
	case sshKeyDetailStepWorking:
		if keyStr == "ctrl+c" {
			return s, tea.Quit
		}
	}
	return s, nil
}

func (s *SSHKeyDetailScreen) HandleMsg(
	msg tea.Msg,
) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tabActivatedMsg:
		return s, fetchSSHPasswordAuthCmd()
	case sshKeyRemoveMsg:
		if msg.owner != s || msg.attempt != s.attempt || s.step != sshKeyDetailStepWorking {
			return s, nil
		}
		if msg.err != nil {
			s.removeErr = msg.err.Error()
			s.step = sshKeyDetailStepView
			return s, refreshSSHKeysCmd
		}
		s.step = sshKeyDetailStepView
		s.removed = true
		// Success — close this tab and refresh the
		// parent SSH Keys list.
		return s, tea.Batch(closeSSHScreenCmd(s), refreshSSHKeysCmd)
	}
	return s, nil
}

func (s *SSHKeyDetailScreen) View(w, h int) string {
	switch s.step {
	case sshKeyDetailStepView:
		return s.viewDetail(w, h)
	case sshKeyDetailStepConfirm:
		return s.viewConfirm(w, h)
	case sshKeyDetailStepWorking:
		return s.viewWorking(w, h)
	}
	return ""
}

func (s *SSHKeyDetailScreen) HelpBindings() []key.Binding {
	switch s.step {
	case sshKeyDetailStepView:
		binds := detailActionBindings(
			"remove", s.viewBtnIdx, s.ctx.HasTabs)
		if s.keyInfo.Fingerprint != "" {
			binds = append(binds, bind("c", "copy", "c"))
		}
		return binds
	case sshKeyDetailStepConfirm:
		return tabButtonBindings(s.ctx.HasTabs)
	case sshKeyDetailStepWorking:
		return waitingBindings()
	}
	return nil
}

// ── View step ───────────────────────────────────────────

func (s *SSHKeyDetailScreen) handleViewKey(
	keyStr string,
) (Screen, tea.Cmd) {
	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit
	case "left":
		if s.viewBtnIdx > 0 {
			s.viewBtnIdx--
			return s, nil
		}
		return s, emitFocusSidebar
	case "right":
		if s.viewBtnIdx < 1 {
			s.viewBtnIdx++
		}
		return s, nil
	case "up", "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil
	case "down", "tab":
		return s, nil
	case "backspace":
		return s, emitFocusParent
	case "c":
		if s.keyInfo.Fingerprint != "" {
			return s, copyToClipboardCmd("fingerprint", s.keyInfo.Fingerprint)
		}
		return s, nil
	case "enter":
		if s.viewBtnIdx == 0 {
			return s, closeSSHScreenCmd(s)
		}
		s.step = sshKeyDetailStepConfirm
		s.confirmIdx = 0
		s.removeErr = ""
		return s, nil
	}
	return s, nil
}

func (s *SSHKeyDetailScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if s.step == sshKeyDetailStepView && hit.Kind == hitCardButton && hit.Idx == sshDetailChipCopyFingerprint {
		if s.keyInfo.Fingerprint != "" {
			return s, copyToClipboardCmd("fingerprint", s.keyInfo.Fingerprint)
		}
		return s, nil
	}
	if hit.Kind != hitButton {
		return s, nil
	}
	switch s.step {
	case sshKeyDetailStepView:
		if hit.Idx == 0 || hit.Idx == 1 {
			s.viewBtnIdx = hit.Idx
			return s.handleViewKey("enter")
		}
	case sshKeyDetailStepConfirm:
		if hit.Idx == 0 || hit.Idx == 1 {
			s.confirmIdx = hit.Idx
			return s.handleConfirmKey("enter")
		}
	}
	return s, nil
}

func (s *SSHKeyDetailScreen) viewDetail(
	w, h int,
) string {
	k := s.keyInfo
	p := newPaneCtx(s.ctx, w)

	comment := theme.PlainText(k.Comment)
	if comment == "" {
		comment = "(no comment)"
	}
	p.screenHeader(comment, "Authorized SSH public key for vpn")

	innerW := max(w-4, 20)
	rows := []string{
		" " + theme.Label.Render("Type:        ") + theme.Value.Render(k.Type),
		" " + theme.Label.Render("Fingerprint:"),
	}
	rows = append(rows, wrapMonoCardLines(k.Fingerprint, innerW)...)
	if k.Comment != "" {
		rows = append(rows, " "+theme.Label.Render("Comment:     ")+theme.Value.Render(theme.PlainText(k.Comment)))
	}
	fpChip := ""
	if k.Fingerprint != "" {
		fpChip = theme.ChipNormal.Render("c Copy Fingerprint")
	}
	p.infoCardChip("Key Details", fpChip, sshDetailChipCopyFingerprint, rows, theme.CardBorder)

	p.appendError(s.removeErr)

	return p.renderWithBottomButtons(
		[]string{"Cancel", "Remove"}, s.viewBtnIdx,
		s.ctx.ContentFocused, h)
}

// ── Confirm step ────────────────────────────────────────

func (s *SSHKeyDetailScreen) handleConfirmKey(
	keyStr string,
) (Screen, tea.Cmd) {
	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit
	case "left":
		if s.confirmIdx > 0 {
			s.confirmIdx--
			return s, nil
		}
		return s, emitFocusSidebar
	case "right":
		if s.confirmIdx < 1 {
			s.confirmIdx++
		}
		return s, nil
	case "up", "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil
	case "down", "tab":
		return s, nil
	case "backspace":
		s.step = sshKeyDetailStepView
		return s, nil
	case "enter":
		switch s.confirmIdx {
		case 0: // Go Back
			s.step = sshKeyDetailStepView
			return s, nil
		case 1: // Remove
			s.step = sshKeyDetailStepWorking
			return s, s.removeCommand()
		}
	}
	return s, nil
}

func (s *SSHKeyDetailScreen) viewConfirm(
	w, h int,
) string {
	p := newPaneCtx(s.ctx, w)

	comment := theme.PlainText(s.keyInfo.Comment)
	if comment == "" {
		comment = "this key"
	}
	p.screenHeader("Remove "+comment+"?", "Confirm SSH public key removal")

	innerW := max(w-4, 20)
	rows := []string{
		" " + theme.Label.Render("Type:        ") + theme.Value.Render(s.keyInfo.Type),
		" " + theme.Label.Render("Fingerprint:"),
	}
	rows = append(rows, wrapMonoCardLines(s.keyInfo.Fingerprint, innerW)...)
	if s.keyInfo.Comment != "" {
		rows = append(rows, " "+theme.Label.Render("Comment:     ")+theme.Value.Render(theme.PlainText(s.keyInfo.Comment)))
	}
	p.infoCard("Key to Remove", theme.BadgeDanger.Render("● Danger"), rows, theme.CardBorderDanger)
	p.blank()

	p.warn("Keep another tested way to log in.")
	p.dim("The current keys and password-auth setting")
	p.dim("will be checked before removing the last key.")
	p.dim("All copies of this fingerprint will be removed.")
	p.warn("Keep this session open and test a new login.")
	buttons := []string{"Go Back", "Remove"}
	confirmIdx := s.confirmIdx

	return p.renderWithBottomButtons(
		buttons, confirmIdx,
		s.ctx.ContentFocused, h)
}

// ── Working step ────────────────────────────────────────

func (s *SSHKeyDetailScreen) viewWorking(
	w, h int,
) string {
	p := newPane(w)
	p.title(theme.Header, "Removing key")
	p.blank()
	p.line(" " + theme.Value.Render("Working..."))
	return p.renderWithBottomButtons(
		[]string{"Working..."}, 0, false, h)
}
