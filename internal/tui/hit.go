package tui

import (
	"fmt"
	"image"
	"strings"
	"time"
	"unicode/utf8"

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

// maxOSC52RawBytes caps clipboard payloads so the base64-encoded OSC 52
// sequence stays comfortably under the 100 KB buffer limit enforced by xterm,
// tmux, and other supporting terminals (72 KiB raw encodes to 98,304 bytes).
const maxOSC52RawBytes = 72 * 1024

// trimForOSC52 returns value unchanged when it fits inside maxOSC52RawBytes.
// Larger payloads (such as verbose service logs) are trimmed from the top on a
// newline boundary so the newest lines fit without being silently dropped.
func trimForOSC52(value string) (trimmed string, keptLines int, wasTrimmed bool) {
	if len(value) <= maxOSC52RawBytes {
		return value, 0, false
	}
	start := len(value) - maxOSC52RawBytes
	tail := value[start:]
	if value[start-1] != '\n' {
		if nl := strings.IndexByte(tail, '\n'); nl >= 0 && nl+1 < len(tail) {
			tail = tail[nl+1:]
		} else {
			// Single line longer than the limit: align to the next valid UTF-8 rune.
			for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
				tail = tail[1:]
			}
		}
	}
	if tail == "" {
		return "", 0, true
	}
	lines := strings.Count(tail, "\n") + 1
	if strings.HasSuffix(tail, "\n") {
		lines--
	}
	return tail, lines, true
}

// copyToClipboardCmd sends value to the terminal via OSC 52 (which works over
// SSH in supporting terminals) and displays an honest toast reflecting that
// OSC 52 is write-only with no delivery confirmation.
func copyToClipboardCmd(label, value string) tea.Cmd {
	if value == "" {
		return nil
	}
	payload, keptLines, trimmed := trimForOSC52(value)
	if payload == "" {
		return nil
	}
	text := "Sent to clipboard (OSC 52)"
	switch {
	case trimmed && keptLines > 1:
		text = fmt.Sprintf("Sent last %d lines (OSC 52)", keptLines)
	case trimmed:
		text = "Sent tail (OSC 52)"
	case label != "":
		text = "Sent " + label + " (OSC 52)"
	}
	return tea.Batch(
		tea.SetClipboard(payload),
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
