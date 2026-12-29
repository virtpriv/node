package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/theme"
)

// ── SSHKeyAddScreen ────────────────────────────────────
// Paste-a-key flow opened as its own tab from
// SSHKeysScreen. Three steps: input → working → result.
// On result Done, closes the tab and refreshes the
// parent list.

type sshAddStep int

const (
	sshAddStepInput sshAddStep = iota
	sshAddStepWorking
	sshAddStepResult
)

const (
	sshAddZoneButtons = 0
	sshAddZoneInput   = 2 // distinct from buttons (see decision 92)

	sshAddChipCopyKeygen = 0
	sshAddChipCopyCat    = 1

	sshKeyGenCmd = "ssh-keygen -t ed25519 -f ~/.ssh/vpn_key -C vpn"
	sshKeyCatCmd = "cat ~/.ssh/vpn_key.pub"
)

type SSHKeyAddScreen struct {
	attempt   uint64
	ctx       *ScreenContext
	step      sshAddStep
	keyInput  textinput.Model
	focusZone int
	btnIdx    int
	addErr    string
	resultMsg string
	resultErr string
}

func NewSSHKeyAddScreen(
	ctx *ScreenContext,
) *SSHKeyAddScreen {
	in := newSSHKeyInput()
	in.Focus()
	return &SSHKeyAddScreen{
		ctx:       ctx,
		step:      sshAddStepInput,
		keyInput:  in,
		focusZone: sshAddZoneInput,
	}
}

// ── Screen interface ────────────────────────────────────

func (s *SSHKeyAddScreen) Init() tea.Cmd { return nil }

func (s *SSHKeyAddScreen) HandleKey(
	keyStr string, msg tea.KeyPressMsg,
) (Screen, tea.Cmd) {
	switch s.step {
	case sshAddStepInput:
		return s.handleInputKey(keyStr, msg)
	case sshAddStepWorking:
		if keyStr == "ctrl+c" {
			return s, tea.Quit
		}
	case sshAddStepResult:
		return s.handleResultKey(keyStr)
	}
	return s, nil
}

func (s *SSHKeyAddScreen) HandleMsg(
	msg tea.Msg,
) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case sshKeyAddMsg:
		if msg.owner != s || msg.attempt != s.attempt || s.step != sshAddStepWorking {
			return s, nil
		}
		s.step = sshAddStepResult
		if msg.err != nil {
			s.resultErr = msg.err.Error()
			s.resultMsg = ""
		} else {
			s.resultMsg = "Key added successfully"
			s.resultErr = ""
		}
		return s, refreshSSHKeysCmd

	case tea.PasteMsg:
		if s.step == sshAddStepInput &&
			s.focusZone == sshAddZoneInput {
			line := strings.TrimSpace(msg.Content)
			if strings.ContainsAny(line, "\r\n") {
				s.keyInput.SetValue("")
				s.addErr = "Paste one public key at a time"
				return s, nil
			}
			if len(line) > app.MaxSSHKeyLineBytes {
				s.keyInput.SetValue("")
				s.addErr = "Public key exceeds the 8 KiB OpenSSH limit"
				return s, nil
			}
			s.addErr = ""
			s.keyInput.SetValue(line)
		}
		return s, nil
	}
	return s, nil
}

func (s *SSHKeyAddScreen) View(w, h int) string {
	switch s.step {
	case sshAddStepInput:
		return s.viewInput(w, h)
	case sshAddStepWorking:
		return s.viewWorking(w, h)
	case sshAddStepResult:
		return s.viewResult(w, h)
	}
	return ""
}

func (s *SSHKeyAddScreen) HelpBindings() []key.Binding {
	switch s.step {
	case sshAddStepInput:
		return s.inputBindings()
	case sshAddStepWorking:
		return waitingBindings()
	case sshAddStepResult:
		return resultBindings(s.ctx.HasTabs)
	}
	return nil
}

// ── Input step ──────────────────────────────────────────

func (s *SSHKeyAddScreen) handleInputKey(
	keyStr string, msg tea.KeyPressMsg,
) (Screen, tea.Cmd) {
	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit

	case "up":
		if s.focusZone == sshAddZoneButtons {
			s.focusZone = sshAddZoneInput
			s.keyInput.Focus()
			return s, nil
		}
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil

	case "down":
		if s.focusZone == sshAddZoneInput {
			s.focusZone = sshAddZoneButtons
			s.keyInput.Blur()
			s.btnIdx = 1 // default to Add
		}
		return s, nil

	case "tab":
		if s.focusZone == sshAddZoneInput {
			s.focusZone = sshAddZoneButtons
			s.keyInput.Blur()
			s.btnIdx = 1
		}
		return s, nil

	case "shift+tab":
		if s.focusZone == sshAddZoneButtons {
			s.focusZone = sshAddZoneInput
			s.keyInput.Focus()
		} else if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil

	case "left":
		if s.focusZone == sshAddZoneButtons &&
			s.btnIdx > 0 {
			s.btnIdx--
			return s, nil
		}
		if s.focusZone == sshAddZoneInput {
			if s.keyInput.Value() != "" {
				var cmd tea.Cmd
				s.keyInput, cmd =
					s.keyInput.Update(tea.Msg(msg))
				return s, cmd
			}
		}
		return s, emitFocusSidebar

	case "right":
		if s.focusZone == sshAddZoneButtons &&
			s.btnIdx < 1 {
			s.btnIdx++
			return s, nil
		}
		if s.focusZone == sshAddZoneInput {
			var cmd tea.Cmd
			s.keyInput, cmd =
				s.keyInput.Update(tea.Msg(msg))
			return s, cmd
		}
		return s, nil

	case "backspace":
		if s.focusZone == sshAddZoneInput {
			var cmd tea.Cmd
			s.keyInput, cmd =
				s.keyInput.Update(tea.Msg(msg))
			return s, cmd
		}
		return s, emitFocusParent

	case "enter":
		if s.focusZone == sshAddZoneButtons {
			switch s.btnIdx {
			case 0: // Cancel
				return s, closeSSHScreenCmd(s)
			case 1: // Add
				return s.submit()
			}
			return s, nil
		}
		// Enter in the input advances to the buttons.
		s.focusZone = sshAddZoneButtons
		s.keyInput.Blur()
		s.btnIdx = 1
		return s, nil

	default:
		if s.focusZone == sshAddZoneInput {
			var cmd tea.Cmd
			s.keyInput, cmd =
				s.keyInput.Update(tea.Msg(msg))
			return s, cmd
		}
		switch keyStr {
		case "1":
			return s, copyToClipboardCmd("ssh-keygen cmd", sshKeyGenCmd)
		case "2":
			return s, copyToClipboardCmd("cat key cmd", sshKeyCatCmd)
		}
	}
	return s, nil
}

func (s *SSHKeyAddScreen) submit() (Screen, tea.Cmd) {
	value := strings.TrimSpace(s.keyInput.Value())
	if value == "" {
		s.addErr = "Paste a public key"
		return s, nil
	}
	if _, err := app.ParseSSHKey(value); err != nil {
		s.addErr = "Invalid SSH key: " + err.Error()
		return s, nil
	}
	s.addErr = ""
	s.step = sshAddStepWorking
	return s, s.addCommand(value)
}

func (s *SSHKeyAddScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if s.step != sshAddStepInput {
		return s, nil
	}
	switch hit.Kind {
	case hitCardButton:
		switch hit.Idx {
		case sshAddChipCopyKeygen:
			return s, copyToClipboardCmd("ssh-keygen cmd", sshKeyGenCmd)
		case sshAddChipCopyCat:
			return s, copyToClipboardCmd("cat key cmd", sshKeyCatCmd)
		}
	case hitButton:
		if hit.Idx == 0 || hit.Idx == 1 {
			s.focusZone = sshAddZoneButtons
			s.keyInput.Blur()
			s.btnIdx = hit.Idx
			return s.HandleKey("enter", tea.KeyPressMsg{})
		}
	}
	return s, nil
}

func (s *SSHKeyAddScreen) viewInput(w, h int) string {
	p := newPaneCtx(s.ctx, w)
	p.screenHeader("Add SSH Key", "Authorize a new SSH public key for vpn login")

	innerW := max(w-4, 20)
	isFocused := s.ctx.ContentFocused
	btnFocused := isFocused && s.focusZone == sshAddZoneButtons
	keygenChipLabel := "Copy"
	catChipLabel := "Copy"
	if btnFocused {
		keygenChipLabel = "1 Copy"
		catChipLabel = "2 Copy"
	}

	p.infoCardChip(
		"1. Generate Key (Local, with passphrase)",
		theme.ChipNormal.Render(keygenChipLabel),
		sshAddChipCopyKeygen,
		wrapMonoCardLines(sshKeyGenCmd, innerW),
		theme.CardBorder,
	)
	if h >= 21 {
		p.blank()
	}
	p.infoCardChip(
		"2. Show Public Key & Paste Below",
		theme.ChipNormal.Render(catChipLabel),
		sshAddChipCopyCat,
		wrapMonoCardLines(sshKeyCatCmd, innerW),
		theme.CardBorder,
	)
	p.blank()

	inputFocused := isFocused &&
		s.focusZone == sshAddZoneInput
	p.input("Public Key:", s.keyInput.View(), inputFocused)

	p.appendError(s.addErr)

	return p.renderWithBottomButtons(
		[]string{"Cancel", "Add"}, s.btnIdx,
		btnFocused, h)
}

func (s *SSHKeyAddScreen) inputBindings() []key.Binding {
	var binds []key.Binding

	if s.focusZone == sshAddZoneButtons &&
		!s.keyInput.Focused() {
		binds = append(binds, buttonNav(s.btnIdx)...)
		binds = append(binds,
			kEnter,
			bind("1/2", "copy cmd", "1", "2"),
			kShiftTabInput,
			kBack)
	} else {
		binds = append(binds,
			kTabButtons,
			bind(theme.KeyEnter, "add", "enter"),
			kSidebar)
		if s.ctx.HasTabs {
			binds = append(binds, kShiftTabBar)
		}
	}

	binds = append(binds, kQuit)
	return binds
}

// ── Working step ────────────────────────────────────────

func (s *SSHKeyAddScreen) viewWorking(
	w, h int,
) string {
	p := newPane(w)
	p.title(theme.Header, "Adding key")
	p.blank()
	p.line(" " + theme.Value.Render("Working..."))
	return p.renderWithBottomButtons(
		[]string{"Working..."}, 0, false, h)
}

// ── Result step ─────────────────────────────────────────

func (s *SSHKeyAddScreen) handleResultKey(
	keyStr string,
) (Screen, tea.Cmd) {
	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit
	case "enter":
		// The parent list was refreshed when the operation completed.
		return s, closeSSHScreenCmd(s)
	case "left":
		return s, emitFocusSidebar
	case "up", "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
	case "backspace":
		return s, emitFocusParent
	}
	return s, nil
}

func (s *SSHKeyAddScreen) viewResult(
	w, h int,
) string {
	p := newPane(w)

	if s.resultErr != "" {
		p.title(theme.Warning, "Error")
		p.warnWrap(s.resultErr)
	} else {
		p.title(theme.Success, s.resultMsg)
	}

	return p.renderWithBottomButtons(
		[]string{"Done"}, 0,
		s.ctx.ContentFocused, h)
}
