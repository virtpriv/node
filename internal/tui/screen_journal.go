package tui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/theme"
)

type journalLoadedMsg struct {
	owner   *JournalScreen
	request uint64
	lines   string
	err     error
}

// JournalScreen renders systemd journal output inside a scrollable Bubbles v2
// viewport tab with mouse wheel, keyboard navigation, refresh, and clipboard copy.
type JournalScreen struct {
	ctx      *ScreenContext
	unit     string
	backMsg  tea.Msg
	request  uint64
	loading  bool
	content  string
	err      error
	btnIdx   int // 0=Refresh, 1=Copy Logs
	vp       viewport.Model
	vpReady  bool
	vpW, vpH int
	jumpEnd  bool
}

func NewJournalScreen(ctx *ScreenContext, unit string, back tea.Msg) *JournalScreen {
	vp := viewport.New()
	vp.SoftWrap = true
	vp.FillHeight = true
	vp.MouseWheelEnabled = true
	vp.MouseWheelDelta = 3
	return &JournalScreen{
		ctx:     ctx,
		unit:    unit,
		backMsg: back,
		vp:      vp,
		jumpEnd: true,
	}
}

func openJournalCmd(ctx *ScreenContext, unit string, parent tabKind, back tea.Msg) tea.Cmd {
	label := "Logs: " + unit
	if len(label) > 18 {
		label = "Logs"
	}
	screen := NewJournalScreen(ctx, unit, back)
	return func() tea.Msg {
		return openTabMsg{
			Kind:    tabJournal,
			Label:   label,
			Screen:  screen,
			Replace: true,
			Parent:  parent,
		}
	}
}

func defaultReadJournal(unit string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "journalctl", "-u", unit, "-n", "200", "--no-pager")
	out, err := cmd.CombinedOutput()
	text := strings.TrimRight(string(out), "\n")
	if err != nil && text == "" {
		return "", err
	}
	return text, err
}

func (s *JournalScreen) Init() tea.Cmd {
	return s.refresh()
}

func (s *JournalScreen) refresh() tea.Cmd {
	s.request++
	s.loading = true
	req := s.request
	unit := s.unit
	reader := defaultReadJournal
	if s.ctx != nil && s.ctx.ReadJournal != nil {
		reader = s.ctx.ReadJournal
	}
	return func() tea.Msg {
		text, err := reader(unit)
		return journalLoadedMsg{
			owner:   s,
			request: req,
			lines:   text,
			err:     err,
		}
	}
}

func (s *JournalScreen) closeCmd() tea.Cmd {
	if s.backMsg != nil {
		back := s.backMsg
		return tea.Batch(emitCloseTab, func() tea.Msg { return back })
	}
	return emitCloseTab
}

func (s *JournalScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	switch m := msg.(type) {
	case tabActivatedMsg:
		return s, s.refresh()
	case journalLoadedMsg:
		if m.owner != s || m.request != s.request {
			return s, nil
		}
		s.loading = false
		s.err = m.err
		s.content = sanitizeJournalLines(m.lines)
		s.jumpEnd = true
		if s.vpReady {
			s.syncViewportContent()
		}
	}
	return s, nil
}

func sanitizeJournalLines(raw string) string {
	if raw == "" {
		return ""
	}
	parts := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i, line := range parts {
		parts[i] = theme.PlainText(line)
	}
	return strings.Join(parts, "\n")
}

func (s *JournalScreen) syncViewportContent() {
	if s.content == "" {
		s.vp.SetContent(theme.Dim.Render("No journal entries found for " + s.unit + "."))
	} else {
		s.vp.SetContent(s.content)
	}
	if s.jumpEnd {
		s.vp.GotoBottom()
		s.jumpEnd = false
	}
}

func (s *JournalScreen) HandleWheel(delta int) (Screen, tea.Cmd) {
	if delta < 0 {
		s.vp.ScrollUp(-delta)
	} else if delta > 0 {
		s.vp.ScrollDown(delta)
	}
	return s, nil
}

func (s *JournalScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if hit.Kind == hitButton && (hit.Idx == 0 || hit.Idx == 1) {
		s.btnIdx = hit.Idx
		return s.activateButton(hit.Idx)
	}
	return s, nil
}

func (s *JournalScreen) activateButton(idx int) (Screen, tea.Cmd) {
	switch idx {
	case 0:
		return s, s.refresh()
	case 1:
		if s.content != "" {
			return s, copyToClipboardCmd(s.unit+" logs", s.content)
		}
	}
	return s, nil
}

func (s *JournalScreen) HandleKey(k string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
	switch k {
	case "ctrl+c":
		return s, tea.Quit
	case "esc", "backspace":
		return s, s.closeCmd()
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
	case "shift+tab":
		if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil
	case "up", "k":
		s.vp.ScrollUp(1)
		return s, nil
	case "down", "j":
		s.vp.ScrollDown(1)
		return s, nil
	case "pgup", "b":
		s.vp.PageUp()
		return s, nil
	case "pgdown", "f", "space":
		s.vp.PageDown()
		return s, nil
	case "g", "home":
		s.vp.GotoTop()
		return s, nil
	case "G", "end":
		s.vp.GotoBottom()
		return s, nil
	case "r":
		return s, s.refresh()
	case "c":
		if s.content != "" {
			return s, copyToClipboardCmd(s.unit+" logs", s.content)
		}
		return s, nil
	case "enter":
		return s.activateButton(s.btnIdx)
	}
	return s, nil
}

func (s *JournalScreen) View(w, h int) string {
	w, h = max(w, 20), max(h, 8)
	isFocused := s.ctx.ContentFocused

	// Header row: title + scroll indicator
	pct := "100%"
	if s.vpReady {
		switch {
		case s.vp.AtTop() && s.vp.AtBottom():
			pct = "All"
		case s.vp.AtTop():
			pct = "Top"
		case s.vp.AtBottom():
			pct = "Bottom"
		default:
			pct = fmt.Sprintf("%d%%", int(s.vp.ScrollPercent()*100))
		}
	}
	statusText := fmt.Sprintf("journalctl -u %s  •  %s", s.unit, pct)
	if s.loading {
		statusText = "Reading journal for " + s.unit + "..."
	}

	var head []string
	head = append(head, "")
	head = append(head, " "+theme.Header.Render("Service Logs: "+s.unit)+"   "+theme.Dim.Render(statusText))
	head = append(head, "")

	if s.err != nil {
		head = append(head, " "+theme.Warning.Render("journalctl: "+theme.PlainText(s.err.Error())))
		head = append(head, "")
	}

	headStr := strings.Join(head, "\n")
	headH := strings.Count(headStr, "\n") + 1

	btnLabels := []string{"Refresh", "Copy Logs"}
	var disabled []int
	if s.content == "" {
		disabled = append(disabled, 1)
	}
	btnSample := renderButtons(btnLabels, s.btnIdx, isFocused, w, disabled...)
	btnH := lipgloss.Height(btnSample)
	spacer := 1
	if h-headH-btnH-spacer-2 < 3 {
		spacer = 0
	}

	boxW := max(w-2, 18)
	boxInnerW := max(boxW-4, 14) // 2 border + 2 horizontal padding
	boxInnerH := max(h-headH-btnH-spacer-2, 3)

	if !s.vpReady || s.vpW != boxInnerW || s.vpH != boxInnerH {
		s.vp.SetWidth(boxInnerW)
		s.vp.SetHeight(boxInnerH)
		s.vpW, s.vpH = boxInnerW, boxInnerH
		s.vpReady = true
		s.syncViewportContent()
	}

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(theme.ColorBorder).
		Width(boxW).
		Padding(0, 1).
		Render(s.vp.View())

	indentedBox := lipgloss.NewStyle().PaddingLeft(1).Render(box)
	boxH := strings.Count(indentedBox, "\n") + 1
	btnRowY := headH + boxH + spacer
	btnLine := renderButtonsWithHits(
		s.ctx, btnRowY, hitButton, "",
		btnLabels, s.btnIdx, isFocused, w, disabled...,
	)
	return headStr + "\n" + indentedBox + strings.Repeat("\n", spacer+1) + btnLine
}

func (s *JournalScreen) HelpBindings() []key.Binding {
	return []key.Binding{
		bind(theme.KeyUp+theme.KeyDown+"/wheel", "scroll", "up", "down"),
		bind("g/G", "top/end", "g", "G"),
		bind("r", "refresh", "r"),
		bind("c", "copy", "c"),
		kBack,
		kQuit,
	}
}
