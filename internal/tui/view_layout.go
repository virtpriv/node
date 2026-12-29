package tui

import (
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/theme"
)

// frameLayout describes the responsive geometry of the TUI inside the terminal.
type frameLayout struct {
	termW, termH     int
	frameW, frameH   int // outer bordered frame (excludes 1-row help bar below)
	offsetX, offsetY int // top-left of outer frame in terminal coordinates
	insideW          int
	sidebarW         int
	contentW         int
	bodyH            int // height of sidebar (from below header divider to bottom border)
	hasTabs          bool
	contentX         int // terminal X of content pane top-left
	contentY         int // terminal Y of content pane top-left
	contentH         int // height available to active screen
}

func computeLayout(termW, termH int, hasTabs bool) frameLayout {
	if termW <= 0 {
		termW = theme.FrameWidth
	}
	if termH <= 0 {
		termH = theme.FrameHeight + 1
	}

	frameW := min(termW, theme.MaxFrameWidth)
	if termW >= theme.MinFrameWidth && frameW < theme.MinFrameWidth {
		frameW = theme.MinFrameWidth
	}
	if frameW < 40 {
		frameW = 40
	}

	// Leave 1 row below the frame for the help bar.
	availH := max(termH-1, 14)
	frameH := min(availH, theme.MaxFrameHeight)
	if availH >= theme.MinFrameHeight && frameH < theme.MinFrameHeight {
		frameH = theme.MinFrameHeight
	}

	totalH := frameH + 1
	offsetX := max(0, (termW-frameW)/2)
	offsetY := max(0, (termH-totalH)/2)

	insideW := frameW - 2
	sidebarW := theme.TUISidebarW
	if frameW < 80 {
		sidebarW = theme.SidebarWidth
	}
	contentW := max(1, insideW-sidebarW-1)

	// Rows inside frame:
	//   row 0: top border
	//   row 1: top tab bar (spanning sidebar + content, with right-aligned toast)
	//   row 2: top divider
	//   rows 3 .. frameH-2: body (bodyH rows)
	//   row frameH-1: bottom border
	bodyH := max(4, frameH-4)

	contentY := offsetY + 3
	contentH := bodyH

	return frameLayout{
		termW:    termW,
		termH:    termH,
		frameW:   frameW,
		frameH:   frameH,
		offsetX:  offsetX,
		offsetY:  offsetY,
		insideW:  insideW,
		sidebarW: sidebarW,
		contentW: contentW,
		bodyH:    bodyH,
		hasTabs:  hasTabs,
		contentX: offsetX + 1 + sidebarW + 1,
		contentY: contentY,
		contentH: contentH,
	}
}

func (m Model) View() tea.View {
	if m.width == 0 {
		v := tea.NewView("Loading...")
		v.BackgroundColor, v.ForegroundColor = theme.ColorBackground, theme.ColorText
		v.AltScreen = true
		v.WindowTitle = "Virtual Private Node"
		if m.mouseEnabled() {
			v.MouseMode = tea.MouseModeCellMotion
		} else {
			v.MouseMode = tea.MouseModeNone
		}
		v.ReportFocus = true
		return v
	}

	hits := &hitMap{}
	lay := computeLayout(m.width, m.height, m.hasDetailTabs())
	hits.contentRect = image.Rect(
		lay.contentX, lay.contentY,
		lay.contentX+lay.contentW, lay.contentY+lay.contentH,
	)

	// Base frame (with header, sidebar, tabs, content, help bar).
	frameStr := m.viewMainWithHits(lay, hits)

	// If the active screen has a floating confirmation modal, composite it
	// cleanly over the frame using Lip Gloss v2's Compositor/Layer.
	if spec := m.activeModal(); spec != nil {
		baseLayer := lipgloss.NewLayer(frameStr).X(0).Y(0).Z(0).ID("base")
		modalLayer := renderModalLayer(spec, lay.frameW, lay.frameH, lay.offsetX, lay.offsetY, hits)
		comp := lipgloss.NewCompositor(baseLayer, modalLayer)
		frameStr = comp.Render()
	}

	placed := lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, frameStr)
	v := tea.NewView(placed)
	v.BackgroundColor, v.ForegroundColor = theme.ColorBackground, theme.ColorText
	v.AltScreen = true
	v.WindowTitle = "Virtual Private Node"
	v.ReportFocus = true
	v.ProgressBar = m.activeProgressBar()
	if m.mouseEnabled() {
		v.MouseMode = tea.MouseModeCellMotion
		v.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
			switch e := msg.(type) {
			case tea.MouseWheelMsg:
				mouse := e.Mouse()
				if !hits.InContent(mouse.X, mouse.Y) {
					return nil
				}
				delta := 0
				switch mouse.Button {
				case tea.MouseWheelUp:
					delta = -3
				case tea.MouseWheelDown:
					delta = 3
				default:
					return nil
				}
				return func() tea.Msg {
					return uiWheelMsg{Delta: delta, X: mouse.X, Y: mouse.Y}
				}
			case tea.MouseClickMsg:
				mouse := e.Mouse()
				if mouse.Button != tea.MouseLeft {
					return nil
				}
				hit, ok := hits.Hit(mouse.X, mouse.Y)
				if !ok {
					return nil
				}
				return func() tea.Msg {
					return uiClickMsg{Hit: hit, X: mouse.X, Y: mouse.Y}
				}
			}
			return nil
		}
	} else {
		v.MouseMode = tea.MouseModeNone
	}
	return v
}

// viewMain renders the frame (including any active floating modal) using the
// model's current terminal dimensions (or default frame dimensions if unset).
func (m Model) viewMain() string {
	lay := computeLayout(m.width, m.height, m.hasDetailTabs())
	hits := &hitMap{}
	frameStr := m.viewMainWithHits(lay, hits)
	if spec := m.activeModal(); spec != nil {
		baseLayer := lipgloss.NewLayer(frameStr).X(0).Y(0).Z(0).ID("base")
		modalLayer := renderModalLayer(spec, lay.frameW, lay.frameH, lay.offsetX, lay.offsetY, hits)
		frameStr = lipgloss.NewCompositor(baseLayer, modalLayer).Render()
	}
	return frameStr
}

// viewMainWithHits draws the responsive frame: persistent top tab bar (with
// right-aligned transient toast), vertical navigation sidebar, active screen,
// and help bar.
func (m Model) viewMainWithHits(lay frameLayout, hits *hitMap) string {
	border := theme.FrameBorder
	topBarLine := m.renderTopTabBar(lay, hits)

	// Register content catch-all at Z=0 so clicking empty content focuses it.
	hits.Add(0, hitContentArea, 0, "", lay.contentX, lay.contentY, lay.contentW, lay.contentH)

	// Render active screen with hit-testing context bound for this View() pass.
	m.screenCtx.Hits = hits
	m.screenCtx.ContentOriginX = lay.contentX
	m.screenCtx.ContentOriginY = lay.contentY
	rawContent := m.renderActiveTabContent(lay.contentW, lay.contentH)
	m.screenCtx.Hits = nil

	contentLines := strings.Split(rawContent, "\n")

	rightRows := make([]string, 0, lay.bodyH)
	for r := range lay.contentH {
		line := ""
		if r < len(contentLines) {
			line = contentLines[r]
		}
		rightRows = append(rightRows, clampLine(line, lay.contentW))
	}
	for len(rightRows) < lay.bodyH {
		rightRows = append(rightRows, strings.Repeat(" ", lay.contentW))
	}

	warning := m.screenCtx.Status != nil && m.screenCtx.Status.SystemWarning()
	sideRows, sideDividers := m.nav.RenderRows(
		lay.sidebarW, lay.bodyH, warning,
		hits, lay.offsetX+1, lay.offsetY+3,
	)

	output := make([]string, 0, lay.frameH+1)
	output = append(output,
		border.Render("╭"+strings.Repeat("─", lay.insideW)+"╮"),
		border.Render("│")+clampLine(topBarLine, lay.insideW)+border.Render("│"),
		border.Render("├"+strings.Repeat("─", lay.sidebarW)+"┬"+strings.Repeat("─", lay.contentW)+"┤"),
	)

	for r := range lay.bodyH {
		leftEdge := "│"
		midChar := "│"
		if sideDividers[r] {
			leftEdge = "├"
			midChar = "┤"
		}
		output = append(output,
			border.Render(leftEdge)+sideRows[r]+border.Render(midChar)+rightRows[r]+border.Render("│"),
		)
	}

	output = append(output,
		border.Render("╰"+strings.Repeat("─", lay.sidebarW)+"┴"+strings.Repeat("─", lay.contentW)+"╯"),
		centerInWidth(m.renderHelpBar(lay.frameW), lay.frameW),
	)
	return strings.Join(output, "\n")
}

func (m Model) hasDetailTabs() bool {
	sec := m.nav.ActiveSection()
	for _, t := range m.tabs {
		if t.Section == sec {
			return true
		}
	}
	return false
}

// renderTopTabBar draws the persistent 1-row top frame bar with desktop pill
// tabs (section Home + open detail tabs with inline clickable × targets) on
// the left and any transient toast right-aligned on the right.
func (m Model) renderTopTabBar(lay frameLayout, hits *hitMap) string {
	tabs := m.effectiveTabs()
	originX := lay.offsetX + 1
	originY := lay.offsetY + 1
	maxW := lay.insideW

	rightPill := ""
	rightW := 0
	if m.toastText != "" {
		rightPill = theme.Toast.Render("✓ "+m.toastText) + " "
		rightW = lipgloss.Width(rightPill)
	} else if !m.mouseEnabled() {
		rightPill = theme.ChipNormal.Render("Mouse off · "+theme.KeyCtrlG) + " "
		rightW = lipgloss.Width(rightPill)
	}
	tabAreaW := maxW
	if rightW > 0 {
		tabAreaW = max(1, maxW-rightW-1)
	}

	type tabItem struct {
		tabIdx    int
		rendered  string
		labelW    int
		closeOffX int // relative X of × inside rendered (0 if not closable)
		closeW    int
		totalW    int
	}

	var items []tabItem
	// Home tab (index 0)
	homeLabel := tabs[0].Label
	homeStyle := theme.TabInactive
	if m.activeTab == 0 {
		homeStyle = theme.TabActive
		if m.tabFocused {
			homeStyle = theme.TabFocused
		}
	}
	homeStr := homeStyle.Render(homeLabel)
	items = append(items, tabItem{
		tabIdx:   0,
		rendered: homeStr,
		labelW:   lipgloss.Width(homeStr),
		totalW:   lipgloss.Width(homeStr),
	})

	// Detail tabs (index 1..N)
	for i := 1; i < len(tabs); i++ {
		label := tabs[i].Label
		if len(label) > 16 {
			label = label[:14] + "…"
		}
		isActive := m.activeTab == i
		isFocusedTab := m.tabFocused && isActive && m.tabCursorX == 0
		isFocusedClose := m.tabFocused && isActive && m.tabCursorX == 1

		var labelPart, closePart string
		switch {
		case isFocusedTab:
			labelPart = theme.TabFocused.Render(label)
			closePart = lipgloss.NewStyle().
				Foreground(theme.ColorAccentFg).
				Background(theme.ColorAccent).
				Render("× ")
		case isFocusedClose:
			labelPart = theme.TabActive.Render(label)
			closePart = theme.TabCloseFocused.Render(" × ")
		case isActive:
			labelPart = theme.TabActive.Render(label)
			closePart = lipgloss.NewStyle().
				Foreground(theme.ColorDim).
				Background(theme.ColorSurfaceAlt).
				Render("× ")
		default:
			labelPart = theme.TabInactive.Render(label)
			closePart = theme.TabClose.Render("× ")
		}

		lw := lipgloss.Width(labelPart)
		cw := lipgloss.Width(closePart)
		items = append(items, tabItem{
			tabIdx:    i,
			rendered:  labelPart + closePart,
			labelW:    lw,
			closeOffX: lw,
			closeW:    cw,
			totalW:    lw + cw,
		})
	}

	var b strings.Builder
	b.WriteString(" ")
	col := 1
	for idx, it := range items {
		sepW := 0
		if idx > 0 {
			sepW = 1
		}
		if col+sepW+it.totalW > tabAreaW-1 && idx > 0 {
			b.WriteString(theme.Dim.Render(" ▶"))
			break
		}
		if idx > 0 {
			b.WriteString(" ")
			col++
		}
		b.WriteString(it.rendered)
		hits.Add(2, hitTabSelect, it.tabIdx, "", originX+col, originY, it.labelW, 1)
		if it.closeW > 0 {
			hits.Add(3, hitTabClose, it.tabIdx, "", originX+col+it.closeOffX, originY, it.closeW, 1)
		}
		col += it.totalW
	}

	leftStr := b.String()
	if rightW > 0 {
		leftW := lipgloss.Width(leftStr)
		if leftW+1+rightW <= maxW {
			gap := maxW - leftW - rightW
			return leftStr + strings.Repeat(" ", gap) + rightPill
		}
	}
	return clampLine(leftStr, maxW)
}

func (m Model) effectiveTabs() []openTab {
	sec := m.nav.ActiveSection()
	label := "System"
	if sec >= 0 && sec < len(theme.Sections) {
		label = theme.Sections[sec]
	}
	tabs := []openTab{
		{Kind: tabMain, Label: label, Section: sec},
	}
	for _, t := range m.tabs {
		if t.Section == sec {
			tabs = append(tabs, t)
		}
	}
	return tabs
}

func (m Model) activeScreen() Screen {
	tabs := m.effectiveTabs()
	idx := m.activeTab
	if idx < 0 || idx >= len(tabs) {
		idx = 0
	}
	screen := tabs[idx].Screen
	sec := m.nav.ActiveSection()
	if screen == nil && sec >= 0 && sec < numSections {
		screen = m.sectionScreens[sec]
	}
	return screen
}

func (m Model) activeModal() *ModalSpec {
	s := m.activeScreen()
	if mp, ok := s.(modalProvider); ok {
		return mp.ActiveModal()
	}
	return nil
}

func (m Model) activeProgressBar() *tea.ProgressBar {
	if s := m.activeScreen(); s != nil {
		if pr, ok := s.(progressReporter); ok {
			if pb := pr.ProgressBar(); pb != nil {
				return pb
			}
		}
	}
	// Also report background jobs running on section home screens.
	if home, ok := m.sectionScreens[secSystem].(*SystemHomeScreen); ok && home.pkgPending != nil {
		return tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	if mh, ok := m.sectionScreens[secMonero].(*MoneroHomeScreen); ok {
		if pb := mh.ProgressBar(); pb != nil {
			return pb
		}
	}
	return nil
}

func (m Model) renderActiveTabContent(w, h int) string {
	screen := m.activeScreen()
	if screen == nil {
		return ""
	}
	m.screenCtx.HasTabs = m.hasDetailTabs()
	m.screenCtx.ContentFocused = m.contentFocused
	return screen.View(w, h)
}

// ── Helpers ──────────────────────────────────────────────

func clampLine(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= w {
		return s + strings.Repeat(" ",
			w-lipgloss.Width(s))
	}
	r := []rune(s)
	for lipgloss.Width(string(r)) > w-1 && len(r) > 0 {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

func centerInWidth(s string, w int) string {
	vis := lipgloss.Width(s)
	if vis >= w {
		return s
	}
	left := (w - vis) / 2
	right := w - vis - left
	return strings.Repeat(" ", left) + s +
		strings.Repeat(" ", right)
}
