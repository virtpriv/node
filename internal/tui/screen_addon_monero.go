package tui

import (
	"fmt"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/bytesize"
	"github.com/virtpriv/node/internal/theme"
)

// MoneroDetailScreen shows live monerod sync status, peer counts, database
// footprint, and opens the Tor wallet connection screen.
type MoneroDetailScreen struct {
	ctx    *ScreenContext
	btnIdx int // 0=Wallet Connection, 1=Refresh
}

func NewMoneroDetailScreen(ctx *ScreenContext) *MoneroDetailScreen {
	return &MoneroDetailScreen{ctx: ctx}
}

func (s *MoneroDetailScreen) Init() tea.Cmd {
	return requestStatusCmd
}

func (s *MoneroDetailScreen) HandleKey(keyStr string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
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
		if s.btnIdx < 1 {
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
		if s.btnIdx == 0 {
			screen := NewMoneroWalletScreen(s.ctx)
			return s, func() tea.Msg {
				return openTabMsg{
					Kind:   tabMoneroWallet,
					Label:  "Wallet RPC",
					Screen: screen,
					Parent: tabMonero,
				}
			}
		}
		return s, requestStatusCmd
	}
	return s, nil
}

func (s *MoneroDetailScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	if _, ok := msg.(tabActivatedMsg); ok {
		return s, requestStatusCmd
	}
	return s, nil
}

func (s *MoneroDetailScreen) View(w, h int) string {
	p := newPane(w)
	p.title(theme.Header, "ɱ Monero")
	p.buttons([]string{"Wallet Connection", "Refresh"}, s.btnIdx, s.ctx.ContentFocused)
	p.blank()

	status := s.ctx.Status
	if status == nil {
		p.dim("Reading Monero status...")
		return p.render()
	}

	// Service status
	svcText := "unavailable"
	svcDot := theme.Dim.Render("?")
	if svc, ok := status.Services["monerod"]; ok && svc.Known() {
		if svc.Value {
			svcDot = theme.GreenDot.Render("●")
			svcText = "Running"
		} else {
			svcDot = theme.RedDot.Render("●")
			svcText = "Stopped"
		}
		if !svc.Fresh() {
			svcText += " (stale)"
		}
	}
	p.line(" " + theme.Label.Render("Service:   ") + svcDot + " " + theme.Value.Render(svcText))
	p.field("Mode:      ", "Mainnet, Pruned, Tor-only")
	p.blank()

	obs := status.Monero
	if !obs.Known() {
		if obs.Err != nil {
			p.warnWrapWords("RPC status unavailable: " + theme.PlainText(obs.Err.Error()))
		} else {
			p.dim("Waiting for monerod RPC...")
		}
	} else {
		info := obs.Value
		syncText := fmt.Sprintf("Syncing (%.2f%%)", info.SyncPercent())
		if info.Synchronized {
			syncText = "Synced"
		}
		if !obs.Fresh() {
			syncText += " (stale)"
		}
		p.field("Sync:      ", syncText)
		p.field("Height:    ", fmt.Sprintf("%d / %d", info.Height, info.EffectiveTarget()))
		p.field("Peers:     ", fmt.Sprintf("%d outgoing, %d incoming", info.OutgoingPeers, info.IncomingPeers))
		p.field("Database:  ", bytesize.Format(info.DatabaseSize))
		p.field("Tx Pool:   ", fmt.Sprintf("%d", info.TxPoolSize))
		if info.Version != "" {
			p.field("Version:   ", info.Version)
		}
	}

	p.blank()
	p.dimWrap("Manage the monerod service (start, stop, restart, logs) on System.")
	return p.render()
}

func (s *MoneroDetailScreen) HelpBindings() []key.Binding {
	return actionButtonBindings(s.btnIdx, s.ctx.HasTabs)
}
