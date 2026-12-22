package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/theme"
)

// PromiseDetailsScreen opens from the Promises card's Details button. It
// shows every warning of the last read with its findings in full: the file,
// the setting and the program's own words, as vpn.log holds them. It reads
// the answer in hand, so a new read shows here too, and changes nothing.
type PromiseDetailsScreen struct {
	ctx *ScreenContext
	// top is the first row shown.
	top int
}

func openPromiseDetailsCmd(ctx *ScreenContext) tea.Cmd {
	return func() tea.Msg {
		return openTabMsg{Kind: tabPromiseDetails, Label: "Details", Screen: &PromiseDetailsScreen{ctx: ctx}}
	}
}

func (s *PromiseDetailsScreen) Init() tea.Cmd                       { return nil }
func (s *PromiseDetailsScreen) HandleMsg(tea.Msg) (Screen, tea.Cmd) { return s, nil }

func (s *PromiseDetailsScreen) HandleWheel(delta int) (Screen, tea.Cmd) {
	s.top = max(0, s.top+delta)
	return s, nil
}

func (s *PromiseDetailsScreen) HandleKey(k string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
	switch k {
	case "ctrl+c":
		return s, tea.Quit
	case "backspace":
		return s, emitFocusParent
	case "left":
		return s, emitFocusSidebar
	case "down":
		s.top++
	case "up":
		if s.top > 0 {
			s.top--
		} else if s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
	}
	return s, nil
}

// rows are the screen's rows below its header: one bordered card per promise
// that has warnings, listing every finding line and detail in full.
func (s *PromiseDetailsScreen) rows(w int) []string {
	p := &paneBuilder{w: w}
	innerW := max(w-4, 20)
	var warnings []api.PromiseFact
	if status := s.ctx.Status; status != nil {
		warnings = app.PromiseWarnings(status.Promises.Value)
	}
	for _, h := range promiseHeadlines {
		var cardRows []string
		for _, f := range warnings {
			if f.Promise != h.promise {
				continue
			}
			if len(cardRows) > 0 {
				cardRows = append(cardRows, "")
			}
			cardRows = append(cardRows, wrapCardLines(theme.Value, theme.PlainText(f.Line), innerW)...)
			for _, detail := range f.Details {
				cardRows = append(cardRows, "")
				cardRows = append(cardRows, wrapCardLines(theme.Dim, theme.PlainText(detail), innerW)...)
			}
		}
		if len(cardRows) > 0 {
			p.infoCard(h.headline, theme.BadgeWarn.Render("● Warning"), cardRows, theme.CardBorderWarn)
			p.blank()
		}
	}
	if len(p.lines) == 0 {
		p.infoCard(
			"All Checks Passed",
			theme.BadgeSuccess.Render("● OK"),
			[]string{" " + theme.Value.Render("Every check passed at the last read.")},
			theme.CardBorder,
		)
	}
	return p.lines
}

func (s *PromiseDetailsScreen) View(w, h int) string {
	head := newPane(w)
	head.screenHeader("Promise Details", "Full findings from the last security and configuration check")
	rows := s.rows(w)
	room := max(h-len(head.lines), 1)
	s.top = max(min(s.top, len(rows)-room), 0)
	return head.render() + "\n" + renderViewport(strings.Join(rows, "\n"), w, room, s.top+room-1, len(rows), true)
}

func (s *PromiseDetailsScreen) HelpBindings() []key.Binding {
	return []key.Binding{bind(theme.KeyUp+theme.KeyDown, "scroll", "up", "down"), kSidebar, kBack, kQuit}
}
