package tui

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/virtpriv/node/internal/theme"
)

// overlayViewportArrows decorates a rendered viewport string with subtle
// top/bottom scroll arrows when content overflows.
func overlayViewportArrows(vpView string, w int, hasAbove, hasBelow bool) string {
	vpLines := strings.Split(vpView, "\n")
	if hasAbove && len(vpLines) > 0 {
		line := vpLines[0]
		lineW := lipgloss.Width(line)
		arrow := theme.Dim.Render(" ▲")
		if lineW > w-2 {
			r := []rune(line)
			for lipgloss.Width(string(r)) > w-2 && len(r) > 0 {
				r = r[:len(r)-1]
			}
			line = string(r)
			lineW = lipgloss.Width(line)
		}
		pad := max(w-2-lineW, 0)
		vpLines[0] = line + strings.Repeat(" ", pad) + arrow
	}
	if hasBelow && len(vpLines) > 0 {
		idx := len(vpLines) - 1
		line := vpLines[idx]
		lineW := lipgloss.Width(line)
		arrow := theme.Dim.Render(" ▼")
		if lineW > w-2 {
			r := []rune(line)
			for lipgloss.Width(string(r)) > w-2 && len(r) > 0 {
				r = r[:len(r)-1]
			}
			line = string(r)
			lineW = lipgloss.Width(line)
		}
		pad := max(w-2-lineW, 0)
		vpLines[idx] = line + strings.Repeat(" ", pad) + arrow
	}
	return strings.Join(vpLines, "\n")
}

// renderViewport renders content inside a viewport, optionally auto-scrolling
// to keep cursorLine visible, and overlays scroll indicators.
func renderViewport(
	content string, w, vpH, cursorLine int,
	totalLines int, active bool,
) string {
	vp := viewport.New(
		viewport.WithWidth(w),
		viewport.WithHeight(vpH),
	)
	vp.FillHeight = true
	vp.SetContent(content)

	if active && totalLines > vpH {
		offset := vp.YOffset()
		if cursorLine < offset {
			vp.SetYOffset(cursorLine)
		}
		if cursorLine >= offset+vpH {
			vp.SetYOffset(cursorLine - vpH + 1)
		}
	}

	hasAbove := vp.YOffset() > 0
	hasBelow := vp.YOffset()+vpH < totalLines
	return overlayViewportArrows(vp.View(), w, hasAbove, hasBelow)
}

// renderPersistentViewport renders content using a screen-owned viewport.Model
// so mouse wheel and keyboard scroll offsets persist across frames. Returns
// the rendered string and the effective YOffset used so hit regions inside the
// viewport can map screen rows accurately.
func renderPersistentViewport(
	vp *viewport.Model, content string, w, vpH, totalLines int,
	cursorLine int, followCursor bool,
) (string, int) {
	vp.FillHeight = true
	vp.MouseWheelEnabled = true
	if vp.MouseWheelDelta == 0 {
		vp.MouseWheelDelta = 3
	}
	if vp.Width() != w {
		vp.SetWidth(w)
	}
	if vp.Height() != vpH {
		vp.SetHeight(vpH)
	}
	prevOffset := vp.YOffset()
	vp.SetContent(content)
	maxOffset := max(0, totalLines-vpH)
	offset := min(max(prevOffset, 0), maxOffset)
	if followCursor && totalLines > vpH && cursorLine >= 0 {
		if cursorLine < offset {
			offset = cursorLine
		} else if cursorLine >= offset+vpH {
			offset = cursorLine - vpH + 1
		}
	}
	vp.SetYOffset(offset)
	hasAbove := offset > 0
	hasBelow := offset+vpH < totalLines
	return overlayViewportArrows(vp.View(), w, hasAbove, hasBelow), offset
}

// showJournal opens the in-TUI scrollable journal viewer tab for unit.
func showJournal(ctx *ScreenContext, unit string, parent tabKind, back tea.Msg) tea.Cmd {
	return openJournalCmd(ctx, unit, parent, back)
}
