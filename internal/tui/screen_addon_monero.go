package tui

import (
	"fmt"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/bytesize"
	"github.com/virtpriv/node/internal/theme"
	"github.com/virtpriv/node/internal/tui/steplist"
)

// MoneroHomeScreen is the direct section home for the Monero sidebar section.
// When Monero is not yet enabled (or while an installation is in progress /
// showing its completion summary), it displays MoneroInstallScreen directly.
// Once installed and opened, it displays live Monero sync status and opens
// Wallet Connection as a single-level detail tab.
type MoneroHomeScreen struct {
	ctx        *ScreenContext
	detail     *MoneroDetailScreen
	install    *MoneroInstallScreen
	initCalled bool
}

func NewMoneroHomeScreen(ctx *ScreenContext) *MoneroHomeScreen {
	return &MoneroHomeScreen{
		ctx:     ctx,
		detail:  NewMoneroDetailScreen(ctx),
		install: NewMoneroInstallScreen(ctx),
	}
}

func (s *MoneroHomeScreen) showInstall() bool {
	return !s.ctx.moneroEnabled() || s.install.step == moneroInstallProgress
}

func (s *MoneroHomeScreen) spinner() *steplist.Spinner { return s.install.spinner() }
func (s *MoneroHomeScreen) stepRuns() bool {
	return s.showInstall() && s.install.stepRuns()
}

func (s *MoneroHomeScreen) ProgressBar() *tea.ProgressBar {
	if s.showInstall() {
		return s.install.ProgressBar()
	}
	return nil
}

func (s *MoneroHomeScreen) Init() tea.Cmd {
	if s.showInstall() {
		s.initCalled = true
		return s.install.Init()
	}
	return s.detail.Init()
}

func (s *MoneroHomeScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if s.showInstall() {
		_, cmd := s.install.HandleClick(hit)
		return s, cmd
	}
	_, cmd := s.detail.HandleClick(hit)
	return s, cmd
}

func (s *MoneroHomeScreen) HandleKey(keyStr string, msg tea.KeyPressMsg) (Screen, tea.Cmd) {
	if s.showInstall() {
		_, cmd := s.install.HandleKey(keyStr, msg)
		return s, cmd
	}
	_, cmd := s.detail.HandleKey(keyStr, msg)
	return s, cmd
}

func (s *MoneroHomeScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg.(type) {
	case tabActivatedMsg:
		if s.showInstall() {
			if !s.initCalled && s.install.step == moneroInstallConfirm {
				s.initCalled = true
				return s, s.install.Init()
			}
			return s, nil
		}
		return s, requestStatusCmd
	case moneroInstallLatestMsg, moneroInstallUpdateMsg:
		_, cmd := s.install.HandleMsg(msg)
		return s, cmd
	}
	if s.showInstall() {
		_, cmd := s.install.HandleMsg(msg)
		return s, cmd
	}
	_, cmd := s.detail.HandleMsg(msg)
	return s, cmd
}

func (s *MoneroHomeScreen) View(w, h int) string {
	if s.showInstall() {
		return s.install.View(w, h)
	}
	return s.detail.View(w, h)
}

func (s *MoneroHomeScreen) HelpBindings() []key.Binding {
	if s.showInstall() {
		return s.install.HelpBindings()
	}
	return s.detail.HelpBindings()
}

// MoneroDetailScreen shows live monerod sync status, thick solid progress bar,
// peer counts, database footprint, and opens the Tor wallet connection tab.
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

func (s *MoneroDetailScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if hit.Kind == hitButton && (hit.Idx == 0 || hit.Idx == 1) {
		s.btnIdx = hit.Idx
		return s.activateButton()
	}
	return s, nil
}

func (s *MoneroDetailScreen) activateButton() (Screen, tea.Cmd) {
	if s.btnIdx == 0 {
		screen := NewMoneroWalletScreen(s.ctx)
		return s, func() tea.Msg {
			return openTabMsg{
				Kind:   tabMoneroWallet,
				Label:  "Wallet RPC",
				Screen: screen,
				Parent: tabMain,
			}
		}
	}
	return s, requestStatusCmd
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
		return s, emitFocusSidebar
	case "enter":
		return s.activateButton()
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
	p := newPaneCtx(s.ctx, w)
	p.screenHeader("Monero", "Pruned mainnet node routed exclusively over Tor")

	buttons := []string{"Wallet Connection", "Refresh"}
	innerW := max(w-4, 20)
	status := s.ctx.Status
	if status == nil {
		p.infoCard("Sync Status", "", []string{
			" " + theme.Dim.Render("Reading Monero status..."),
		}, theme.CardBorder)
		return p.renderWithBottomButtons(buttons, s.btnIdx, s.ctx.ContentFocused, h)
	}

	// Service badge for the Sync Status card header.
	svcBadge := theme.Dim.Render("? unavailable")
	if svc, ok := status.Services["monerod"]; ok && svc.Known() {
		if svc.Value {
			svcBadge = theme.BadgeSuccess.Render("● Running")
		} else {
			svcBadge = theme.BadgeDanger.Render("● Stopped")
		}
		if !svc.Fresh() {
			svcBadge = theme.BadgeWarn.Render("? Stale")
		}
	}

	obs := status.Monero
	if !obs.Known() {
		var syncRows []string
		if obs.Err != nil {
			syncRows = append(syncRows, " "+theme.Warning.Render("RPC status unavailable: "+theme.PlainText(obs.Err.Error())))
		} else {
			syncRows = append(syncRows, " "+theme.Dim.Render("Waiting for monerod RPC..."))
		}
		p.infoCard("Sync Status", svcBadge, syncRows, theme.CardBorder)
	} else {
		info := obs.Value
		syncPct := info.SyncPercent()
		syncText := fmt.Sprintf("Syncing (%.2f%%)", syncPct)
		syncStyle := theme.Value
		if info.Synchronized {
			syncText = "Synced (100%)"
			syncStyle = theme.Success
			syncPct = 100
		}
		if !obs.Fresh() {
			syncText += " (stale)"
			syncStyle = theme.Warn
		}
		barW := max(innerW-2, 16)
		syncRows := []string{
			" " + theme.Label.Render("State:  ") + syncStyle.Render(syncText),
			" " + renderSyncBar(syncPct/100.0, info.Synchronized, barW),
		}
		p.infoCard("Sync Status", svcBadge, syncRows, theme.CardBorder)
		p.blank()

		pairs := [][2]string{
			{"Height", fmt.Sprintf("%d / %d", info.Height, info.EffectiveTarget())},
			{"Peers", fmt.Sprintf("%d out, %d in", info.OutgoingPeers, info.IncomingPeers)},
			{"Database", bytesize.Format(info.DatabaseSize)},
			{"Tx Pool", fmt.Sprintf("%d", info.TxPoolSize)},
			{"Mode", "Mainnet · Pruned · Tor"},
		}
		if info.Version != "" {
			pairs = append(pairs, [2]string{"Version", info.Version})
		}
		p.infoCard("Node Metrics", "", kvGrid(pairs, innerW), theme.CardBorder)
	}

	p.blank()
	p.dimWrap("Manage the monerod service (start, stop, restart, logs) on System.")
	return p.renderWithBottomButtons(buttons, s.btnIdx, s.ctx.ContentFocused, h)
}

func (s *MoneroDetailScreen) HelpBindings() []key.Binding {
	return actionButtonBindings(s.btnIdx, s.ctx.HasTabs)
}
