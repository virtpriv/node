package tui

import (
	"fmt"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/monero"
	"github.com/virtpriv/node/internal/theme"
)

type moneroWalletInfoMsg struct {
	owner *MoneroWalletScreen
	info  monero.ConnectionInfo
}

// MoneroWalletScreen displays the staged Tor v3 .onion hostname, restricted
// RPC port (18089), username, and password so the owner can connect phone or
// laptop wallets to their node over Tor. Supports OSC 52 clipboard copy.
type MoneroWalletScreen struct {
	ctx          *ScreenContext
	loaded       bool
	info         monero.ConnectionInfo
	showPassword bool
	btnIdx       int
	readInfo     func() monero.ConnectionInfo
}

func NewMoneroWalletScreen(ctx *ScreenContext) *MoneroWalletScreen {
	reader := monero.ReadConnectionInfo
	if ctx != nil && ctx.ReadMoneroWallet != nil {
		reader = ctx.ReadMoneroWallet
	}
	return &MoneroWalletScreen{
		ctx:      ctx,
		readInfo: reader,
	}
}

func (s *MoneroWalletScreen) Init() tea.Cmd {
	return s.refresh()
}

func (s *MoneroWalletScreen) refresh() tea.Cmd {
	read := s.readInfo
	if read == nil {
		read = monero.ReadConnectionInfo
	}
	return func() tea.Msg {
		return moneroWalletInfoMsg{owner: s, info: read()}
	}
}

const (
	walletChipCopyOnion    = 0
	walletChipCopyPassword = 1
)

func (s *MoneroWalletScreen) buttons() []string {
	if !s.loaded {
		return []string{"Reading..."}
	}
	var out []string
	if s.info.PassErr == nil && s.info.Password != "" {
		if s.showPassword {
			out = append(out, "Hide Password")
		} else {
			out = append(out, "Show Password")
		}
	}
	out = append(out, "Refresh")
	return out
}

func (s *MoneroWalletScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	switch hit.Kind {
	case hitCardButton:
		if !s.loaded {
			return s, nil
		}
		switch hit.Idx {
		case walletChipCopyOnion:
			if s.info.OnionErr == nil && s.info.OnionHost != "" {
				return s, copyToClipboardCmd("onion host", s.info.OnionHost)
			}
		case walletChipCopyPassword:
			if s.info.PassErr == nil && s.info.Password != "" {
				return s, copyToClipboardCmd("RPC password", s.info.Password)
			}
		}
	case hitButton:
		buttons := s.buttons()
		if hit.Idx >= 0 && hit.Idx < len(buttons) {
			s.btnIdx = hit.Idx
			return s.activateButton(buttons[hit.Idx])
		}
	}
	return s, nil
}

func (s *MoneroWalletScreen) activateButton(name string) (Screen, tea.Cmd) {
	if !s.loaded {
		return s, nil
	}
	switch name {
	case "Show Password", "Hide Password":
		s.showPassword = !s.showPassword
	case "Refresh":
		s.showPassword = false
		return s, s.refresh()
	}
	return s, nil
}

func (s *MoneroWalletScreen) HandleKey(keyStr string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
	buttons := s.buttons()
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
		return s, emitFocusParent
	case "c":
		if s.loaded && s.info.OnionErr == nil && s.info.OnionHost != "" {
			return s, copyToClipboardCmd("onion host", s.info.OnionHost)
		}
		return s, nil
	case "p":
		if s.loaded && s.info.PassErr == nil && s.info.Password != "" {
			return s, copyToClipboardCmd("RPC password", s.info.Password)
		}
		return s, nil
	case "enter":
		if !s.loaded || s.btnIdx >= len(buttons) {
			return s, nil
		}
		return s.activateButton(buttons[s.btnIdx])
	}
	return s, nil
}

func (s *MoneroWalletScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	switch m := msg.(type) {
	case tabActivatedMsg:
		s.showPassword = false
		return s, s.refresh()
	case moneroWalletInfoMsg:
		if m.owner != s {
			return s, nil
		}
		s.loaded = true
		s.info = m.info
	}
	return s, nil
}

func (s *MoneroWalletScreen) View(w, h int) string {
	p := newPaneCtx(s.ctx, w)
	p.screenHeader("Monero Wallet RPC", "Tor v3 hidden service credentials for remote wallets")

	if !s.loaded {
		p.infoCard("Connection Details", "", []string{
			" " + theme.Dim.Render("Reading wallet connection credentials..."),
		}, theme.CardBorder)
		return p.renderWithBottomButtons(s.buttons(), s.btnIdx, false, h)
	}

	boxW := max(w-2, 24)
	innerW := boxW - 2

	var onionRows []string
	onionRight := ""
	if s.info.OnionErr != nil {
		onionRows = append(onionRows, wrapCardLines(theme.Warning, "Tor onion address unavailable. Check: systemctl status vpn-monero-onion.service", innerW)...)
	} else {
		if s.info.OnionHost != "" {
			onionRight = theme.ChipNormal.Render("c Copy Onion")
		}
		host := s.info.OnionHost
		lineW := max(innerW-1, 16)
		for len(host) > 0 {
			end := min(lineW, len(host))
			onionRows = append(onionRows, " "+theme.Mono.Render(host[:end]))
			host = host[end:]
		}
	}
	onionCardY := p.lineCount()
	p.infoCard("Tor Onion Host", onionRight, onionRows, theme.CardBorder)
	if onionRight != "" {
		cw := lipgloss.Width(onionRight)
		cx := 2 + innerW - 1 - cw
		p.ctx.addContentHit(2, hitCardButton, walletChipCopyOnion, "", cx, onionCardY+1, cw, 1)
	}
	p.blank()

	passVal := "••••••••"
	passRight := ""
	if s.info.PassErr != nil || s.info.Password == "" {
		passVal = "unavailable"
	} else {
		passRight = theme.ChipNormal.Render("p Copy Password")
		if s.showPassword {
			passVal = s.info.Password
		}
	}
	credPairs := [][2]string{
		{"Port", fmt.Sprintf("%d", s.info.Port)},
		{"Username", s.info.Username},
		{"Password", passVal},
		{"TLS / SSL", "Disabled (Tor)"},
	}
	credRows := kvGrid(credPairs, innerW)
	if s.info.PassErr != nil || s.info.Password == "" {
		credRows = append(credRows, "", " "+theme.Warning.Render("Staged RPC password unavailable. Check: journalctl -t vpnd"))
	}
	credCardY := p.lineCount()
	p.infoCard("RPC Credentials", passRight, credRows, theme.CardBorder)
	if passRight != "" {
		cw := lipgloss.Width(passRight)
		cx := 2 + innerW - 1 - cw
		p.ctx.addContentHit(2, hitCardButton, walletChipCopyPassword, "", cx, credCardY+1, cw, 1)
	}
	p.blank()

	p.dimWrap("In Cake, Feather, or Monero GUI, enable Tor routing, enter the onion host, " +
		"port, username, and password above, and leave TLS/SSL disabled.")

	buttons := s.buttons()
	idx := min(s.btnIdx, max(len(buttons)-1, 0))
	return p.renderWithBottomButtons(buttons, idx, s.ctx.ContentFocused, h)
}

func (s *MoneroWalletScreen) HelpBindings() []key.Binding {
	binds := actionButtonBindings(s.btnIdx, s.ctx.HasTabs)
	if s.loaded && s.info.OnionErr == nil && s.info.OnionHost != "" {
		binds = append(binds, bind("c", "copy onion", "c"))
	}
	if s.loaded && s.info.PassErr == nil && s.info.Password != "" {
		binds = append(binds, bind("p", "copy pass", "p"))
	}
	return binds
}
