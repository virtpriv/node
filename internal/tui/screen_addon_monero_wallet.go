package tui

import (
	"fmt"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/monero"
	"github.com/virtpriv/node/internal/theme"
)

type moneroWalletInfoMsg struct {
	owner *MoneroWalletScreen
	info  monero.ConnectionInfo
}

// MoneroWalletScreen displays the staged Tor v3 .onion hostname, restricted
// RPC port (18089), username, and password so the owner can connect phone or
// laptop wallets to their node over Tor.
type MoneroWalletScreen struct {
	ctx          *ScreenContext
	loaded       bool
	info         monero.ConnectionInfo
	showPassword bool
	btnIdx       int
	readInfo     func() monero.ConnectionInfo
}

func NewMoneroWalletScreen(ctx *ScreenContext) *MoneroWalletScreen {
	return &MoneroWalletScreen{
		ctx:      ctx,
		readInfo: monero.ReadConnectionInfo,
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
	case "enter":
		if !s.loaded || s.btnIdx >= len(buttons) {
			return s, nil
		}
		switch buttons[s.btnIdx] {
		case "Show Password", "Hide Password":
			s.showPassword = !s.showPassword
		case "Refresh":
			s.showPassword = false
			return s, s.refresh()
		}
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
	p := newPane(w)
	p.title(theme.Header, "ɱ Monero Wallet RPC (Tor)")

	if !s.loaded {
		p.dim("Reading wallet connection credentials...")
		return p.renderWithBottomButtons(s.buttons(), s.btnIdx, false, h)
	}

	p.labelLine("Tor Onion Host:")
	if s.info.OnionErr != nil {
		p.warnWrapWords("Tor onion address unavailable. Check: systemctl status vpn-monero-onion.service")
	} else {
		p.monoWrap(s.info.OnionHost)
	}
	p.blank()
	p.field("Port:     ", fmt.Sprintf("%d", s.info.Port))
	p.field("Username: ", s.info.Username)
	if s.info.PassErr != nil || s.info.Password == "" {
		p.warnWrapWords("Staged RPC password unavailable. Check: journalctl -t vpnd")
	} else if s.showPassword {
		p.field("Password: ", s.info.Password)
	} else {
		p.field("Password: ", "••••••••")
	}
	p.blank()
	p.dim("In your wallet (Cake, Feather, Monero GUI), enable Tor routing,")
	p.dim("enter the onion host, port, username and password above, and leave")
	p.dim("TLS/SSL disabled (Tor encrypts the connection end-to-end).")

	buttons := s.buttons()
	idx := min(s.btnIdx, max(len(buttons)-1, 0))
	return p.renderWithBottomButtons(buttons, idx, s.ctx.ContentFocused, h)
}

func (s *MoneroWalletScreen) HelpBindings() []key.Binding {
	return actionButtonBindings(s.btnIdx, s.ctx.HasTabs)
}
