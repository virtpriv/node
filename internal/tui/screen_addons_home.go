package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/theme"
)

// AddonsHomeScreen is the section home for Add-On. Enter opens Monero
// management if enabled, or the Monero install flow if not yet enabled.
type AddonsHomeScreen struct {
	ctx    *ScreenContext
	cursor int // 0=Monero
}

func NewAddonsHomeScreen(ctx *ScreenContext) *AddonsHomeScreen {
	return &AddonsHomeScreen{ctx: ctx}
}

func (s *AddonsHomeScreen) Init() tea.Cmd { return nil }

func (s *AddonsHomeScreen) HandleKey(keyStr string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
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
	case "enter", "right":
		return s.handleEnter()
	}
	return s, nil
}

func (s *AddonsHomeScreen) handleEnter() (Screen, tea.Cmd) {
	if s.ctx.moneroEnabled() {
		screen := NewMoneroDetailScreen(s.ctx)
		return s, func() tea.Msg {
			return openTabMsg{
				Kind:   tabMonero,
				Label:  "Monero",
				Screen: screen,
			}
		}
	}
	screen := NewMoneroInstallScreen(s.ctx)
	return s, func() tea.Msg {
		return openTabMsg{
			Kind:   tabMoneroInstall,
			Label:  "Install Monero",
			Screen: screen,
		}
	}
}

func (s *AddonsHomeScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	if _, ok := msg.(tabActivatedMsg); ok && s.ctx.moneroEnabled() {
		return s, requestStatusCmd
	}
	return s, nil
}

func (s *AddonsHomeScreen) View(w, h int) string {
	isFocused := s.ctx.ContentFocused
	selected := isFocused && s.cursor == 0

	ttl := theme.AddonTitleNormal
	marker := "  "
	if selected {
		ttl = theme.AddonTitleActive
		marker = theme.NavActive.Render("▸") + " "
	}

	var stat1, stat2 string
	if s.ctx.moneroEnabled() {
		stat1 = theme.GreenDot.Render("●") + " " + theme.Success.Render("Enabled")
		stat2 = moneroSummaryLine(s.ctx.Status)
	} else {
		stat1 = theme.RedDot.Render("●") + " " + theme.Dim.Render("Not enabled")
		stat2 = theme.Dim.Render("Requires 150 GiB free space on /var/lib")
	}

	sectionLines := []string{
		marker + "ɱ " + ttl.Render("Monero"),
		"",
		"   " + theme.Dim.Render("Pruned Tor-only mainnet node for remote wallets"),
		"",
		"   " + stat1,
		"",
		"   " + stat2,
	}

	bodyH := max(h, 4)
	topH := (bodyH - 1) / 2
	botH := bodyH - 1 - topH

	centerInHalf := func(content []string, halfH int) []string {
		pad := max((halfH-len(content))/2, 0)
		var out []string
		for range pad {
			out = append(out, "")
		}
		out = append(out, content...)
		for len(out) < halfH {
			out = append(out, "")
		}
		return out
	}

	var lines []string
	lines = append(lines, centerInHalf(sectionLines, topH)...)
	lines = append(lines, theme.CardBorder.Render(strings.Repeat("─", w)))
	for range botH {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

func moneroSummaryLine(status *statusSnapshot) string {
	if status == nil {
		return theme.Dim.Render("Reading node status...")
	}
	if svc, ok := status.Services["monerod"]; ok && svc.Known() && !svc.Value {
		return theme.Warning.Render("Service stopped")
	}
	obs := status.Monero
	if !obs.Known() {
		return theme.Dim.Render("Status unavailable")
	}
	info := obs.Value
	var text string
	if info.Synchronized {
		text = fmt.Sprintf("Synced (height %d)", info.Height)
	} else {
		text = fmt.Sprintf("Syncing %.1f%% (height %d)", info.SyncPercent(), info.Height)
	}
	if !obs.Fresh() {
		text += " (stale)"
	}
	return theme.Dim.Render(text)
}

func (s *AddonsHomeScreen) HelpBindings() []key.Binding {
	binds := []key.Binding{
		bind(theme.KeyEnter, "open", "enter"),
		bind(theme.KeyLeft+"/"+theme.KeyBackspace, "sidebar", "left", "backspace"),
	}
	if s.ctx.HasTabs {
		binds = append(binds, kUpTabBar)
	}
	binds = append(binds, kQuit)
	return binds
}
