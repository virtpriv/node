package tui

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/theme"
)

// Section IDs: the sections and the theme toggle.
const (
	secSystem      = 0
	secMonero      = 1
	secThemeToggle = 2
)

const numSections = len(theme.Sections)

type NavItem struct {
	Label   string
	Section int
}

type NavSidebar struct {
	Items      []NavItem
	Cursor     int
	ActiveItem int
	Focused    bool
}

func NewNavSidebar() NavSidebar {
	items := []NavItem{
		{theme.Sections[secSystem], secSystem},
		{theme.Sections[secMonero], secMonero},
		{theme.ThemeIcon(), secThemeToggle},
	}
	return NavSidebar{
		Items:      items,
		Cursor:     0,
		ActiveItem: 0,
		Focused:    true,
	}
}

func (n *NavSidebar) Focus() { n.Focused = true }
func (n *NavSidebar) Blur()  { n.Focused = false }

func (n *NavSidebar) clamp() {
	if n.Cursor < 0 {
		n.Cursor = 0
	}
	if n.Cursor >= len(n.Items) {
		n.Cursor = len(n.Items) - 1
	}
	if n.ActiveItem < 0 {
		n.ActiveItem = 0
	}
	// ActiveItem must stay on a real section, never
	// on the theme toggle.
	if n.ActiveItem >= numSections {
		n.ActiveItem = numSections - 1
	}
}

func (n *NavSidebar) MoveUp() {
	if n.Cursor > 0 {
		n.Cursor--
	}
}

func (n *NavSidebar) MoveDown() {
	if n.Cursor < len(n.Items)-1 {
		n.Cursor++
	}
}

func (n *NavSidebar) Activate() int {
	n.clamp()
	if n.Items[n.Cursor].Section == secThemeToggle {
		return n.Items[n.ActiveItem].Section
	}
	n.ActiveItem = n.Cursor
	return n.Items[n.Cursor].Section
}

func (n *NavSidebar) ActivateSection(sec int) {
	if sec < 0 || sec >= numSections {
		return
	}
	n.ActiveItem = sec
	n.Cursor = sec
}

func (n *NavSidebar) ActiveSection() int {
	if len(n.Items) == 0 {
		return secSystem
	}
	n.clamp()
	return n.Items[n.ActiveItem].Section
}

// IsOnThemeToggle reports whether the cursor is on the theme toggle item.
func (n *NavSidebar) IsOnThemeToggle() bool {
	if len(n.Items) == 0 {
		return false
	}
	n.clamp()
	return n.Items[n.Cursor].Section == secThemeToggle
}

// UpdateThemeLabel refreshes the theme icon label after a toggle.
func (n *NavSidebar) UpdateThemeLabel() {
	for i := range n.Items {
		if n.Items[i].Section == secThemeToggle {
			n.Items[i].Label = theme.ThemeIcon()
			return
		}
	}
}

// RenderRows renders the Sparrow-style vertical navigation sidebar into
// exactly h rows of width w, splitting available height evenly across sections
// above the bottom icon-only theme toggle. It returns the rendered rows along
// with the row indices containing horizontal dividers so the outer frame and
// sidebar divider can join them cleanly with ├ / ┤ / ┼ junctions.
func (n NavSidebar) RenderRows(
	w, h int, systemWarning bool,
	hits *hitMap, originX, originY int,
) ([]string, map[int]bool) {
	n.clamp()
	rows := make([]string, 0, h)
	dividers := make(map[int]bool)
	blank := strings.Repeat(" ", w)
	if h <= 0 {
		return rows, dividers
	}

	// Reserve the bottom 2 rows for the separator + icon-only theme toggle.
	toggleReserve := 0
	if h >= 2 {
		toggleReserve = 2
	}
	avail := h - toggleReserve

	// Split available rows evenly across sections with 1-row dividers between them.
	internalDivs := max(0, numSections-1)
	tileTotal := max(numSections, avail-internalDivs)
	baseH := tileTotal / numSections
	extra := tileTotal % numSections

	for si := range numSections {
		if len(rows) >= avail {
			break
		}
		item := n.Items[si]
		isActive := n.ActiveItem == si
		isCursor := n.Cursor == si && n.Focused

		tileH := baseH
		if si < extra {
			tileH++
		}
		remaining := avail - len(rows)
		if si < numSections-1 {
			remaining = max(1, remaining-(numSections-1-si)*2)
		}
		if tileH > remaining {
			tileH = remaining
		}
		if tileH < 1 {
			tileH = 1
		}

		// Option A tile fills:
		// - keyboard cursor (focused): high-contrast inverse monochrome fill
		// - active section (unfocused): subtle gray fill across the whole tile
		// - inactive section: plain background
		var fillStyle lipgloss.Style
		var labelStyle lipgloss.Style
		var dotStyle lipgloss.Style
		switch {
		case isCursor:
			fillStyle = lipgloss.NewStyle().Background(theme.ColorAccent)
			labelStyle = lipgloss.NewStyle().
				Foreground(theme.ColorAccentFg).
				Background(theme.ColorAccent).
				Bold(true)
			dotStyle = lipgloss.NewStyle().
				Foreground(theme.ColorDanger).
				Background(theme.ColorAccent).
				Bold(true)
		case isActive:
			fillStyle = lipgloss.NewStyle().Background(theme.ColorSurfaceAlt)
			labelStyle = lipgloss.NewStyle().
				Foreground(theme.ColorPrimary).
				Background(theme.ColorSurfaceAlt).
				Bold(true)
			dotStyle = lipgloss.NewStyle().
				Foreground(theme.ColorDanger).
				Background(theme.ColorSurfaceAlt).
				Bold(true)
		default:
			fillStyle = lipgloss.NewStyle()
			labelStyle = theme.NavItem
			dotStyle = theme.RedDot
		}

		startY := len(rows)
		midRow := tileH / 2
		for r := range tileH {
			if r == midRow {
				label := item.Label
				labelVisW := lipgloss.Width(label)
				hasWarn := systemWarning && item.Section == secSystem
				if hasWarn {
					labelVisW += 2 // " ●"
				}
				leftPad := max(0, (w-labelVisW)/2)
				rightPad := max(0, w-labelVisW-leftPad)
				line := fillStyle.Render(strings.Repeat(" ", leftPad)) +
					labelStyle.Render(label)
				if hasWarn {
					line += dotStyle.Render(" ●")
				}
				line += fillStyle.Render(strings.Repeat(" ", rightPad))
				rows = append(rows, clampLine(line, w))
			} else {
				rows = append(rows, fillStyle.Render(strings.Repeat(" ", w)))
			}
		}
		hits.Add(1, hitSidebarItem, si, "", originX, originY+startY, w, tileH)

		// Divider between adjacent section tiles.
		if si < numSections-1 && len(rows) < avail {
			divY := len(rows)
			dividers[divY] = true
			rows = append(rows, theme.FrameBorder.Render(strings.Repeat("─", w)))
		}
	}

	for len(rows) < avail {
		rows = append(rows, blank)
	}

	if toggleReserve == 2 {
		divY := len(rows)
		dividers[divY] = true
		rows = append(rows, theme.FrameBorder.Render(strings.Repeat("─", w)))

		toggleRowY := len(rows)
		isCursor := n.Focused && n.IsOnThemeToggle()
		icon := theme.ThemeIcon()
		var cell string
		if isCursor {
			cell = theme.NavActive.Width(w).Align(lipgloss.Center).Render(icon)
		} else {
			cell = lipgloss.NewStyle().
				Foreground(theme.ColorDim).
				Width(w).
				Align(lipgloss.Center).
				Render(icon)
		}
		rows = append(rows, clampLine(cell, w))
		hits.Add(1, hitThemeToggle, secThemeToggle, "", originX, originY+toggleRowY, w, 1)
	}

	for len(rows) < h {
		rows = append(rows, blank)
	}
	return rows[:h], dividers
}

// ── String helpers ───────────────────────────────────────

func pad(s string, w int) string {
	vis := lipgloss.Width(s)
	if vis >= w {
		return s
	}
	return s + strings.Repeat(" ", w-vis)
}

func centerPad(s string, w int) string {
	vis := lipgloss.Width(s)
	if vis >= w {
		return s
	}
	left := (w - vis) / 2
	right := w - vis - left
	return strings.Repeat(" ", left) + s +
		strings.Repeat(" ", right)
}
