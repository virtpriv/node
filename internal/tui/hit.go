package tui

import (
	"image"
	"time"

	tea "charm.land/bubbletea/v2"
)

type hitKind int

const (
	hitNone hitKind = iota
	hitThemeToggle
	hitSidebarItem
	hitTabSelect
	hitTabClose
	hitContentArea
	hitButton
	hitServiceRow
	hitServiceAction
	hitPromiseButton
	hitCardButton
	hitListRow
	hitCopy
	hitModalBackdrop
	hitModalCancel
	hitModalConfirm
)

type hitRegion struct {
	Kind hitKind
	Idx  int
	Arg  string
	Z    int
	Rect image.Rectangle
}

// hitMap collects clickable rectangles during a single View() render. It is
// captured immutably by tea.View.OnMouse so mouse events map back to the exact
// elements drawn on screen without mutating Model inside View().
type hitMap struct {
	regions     []hitRegion
	contentRect image.Rectangle
}

func (h *hitMap) Add(z int, kind hitKind, idx int, arg string, x, y, w, height int) {
	if h == nil || w <= 0 || height <= 0 {
		return
	}
	h.regions = append(h.regions, hitRegion{
		Kind: kind,
		Idx:  idx,
		Arg:  arg,
		Z:    z,
		Rect: image.Rect(x, y, x+w, y+height),
	})
}

func (h *hitMap) Hit(x, y int) (hitRegion, bool) {
	if h == nil {
		return hitRegion{}, false
	}
	pt := image.Pt(x, y)
	bestIdx := -1
	for i, r := range h.regions {
		if pt.In(r.Rect) {
			if bestIdx == -1 || r.Z >= h.regions[bestIdx].Z {
				bestIdx = i
			}
		}
	}
	if bestIdx == -1 {
		return hitRegion{}, false
	}
	return h.regions[bestIdx], true
}

func (h *hitMap) InContent(x, y int) bool {
	if h == nil {
		return false
	}
	return image.Pt(x, y).In(h.contentRect)
}

// uiClickMsg is emitted by tea.View.OnMouse when the user left-clicks a hit region.
type uiClickMsg struct {
	Hit hitRegion
	X   int
	Y   int
}

// uiWheelMsg is emitted by tea.View.OnMouse when the user scrolls the mouse wheel.
type uiWheelMsg struct {
	Delta int // negative = scroll up, positive = scroll down
	X     int
	Y     int
}

// toastMsg displays a short status pill in the top header bar.
type toastMsg struct {
	Text string
}

type toastClearMsg struct {
	ID uint64
}

const toastDuration = 2500 * time.Millisecond

func clearToastCmd(id uint64) tea.Cmd {
	return tea.Tick(toastDuration, func(time.Time) tea.Msg {
		return toastClearMsg{ID: id}
	})
}

// copyToClipboardCmd copies value to the terminal's system clipboard via OSC 52
// (which works over SSH) and displays a confirmation toast.
func copyToClipboardCmd(label, value string) tea.Cmd {
	if value == "" {
		return nil
	}
	text := "Copied to clipboard"
	if label != "" {
		text = "Copied " + label
	}
	return tea.Batch(
		tea.SetClipboard(value),
		func() tea.Msg { return toastMsg{Text: text} },
	)
}

// Optional screen interfaces for mouse interaction and terminal progress reporting.
type clickHandler interface {
	HandleClick(hit hitRegion) (Screen, tea.Cmd)
}

type wheelHandler interface {
	HandleWheel(delta int) (Screen, tea.Cmd)
}

type progressReporter interface {
	ProgressBar() *tea.ProgressBar
}
