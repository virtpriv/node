package tui

import (
	"charm.land/bubbles/v2/key"

	"github.com/virtpriv/node/internal/theme"
)

func (m Model) renderHelpBar(maxW int) string {
	bindings := m.currentBindings()
	return renderBindings(bindings, maxW)
}

func renderBindings(
	bindings []key.Binding, maxW int,
) string {
	var pairs []string
	for _, b := range bindings {
		if b.Enabled() {
			h := b.Help()
			pairs = append(pairs, h.Key, h.Desc)
		}
	}
	return theme.HelpLine(maxW, pairs...)
}

func (m Model) currentBindings() []key.Binding {
	if m.activeModal() != nil {
		return modalBindings()
	}
	hasTabs := m.hasDetailTabs()

	var binds []key.Binding
	switch {
	case m.nav.Focused:
		binds = sidebarBindings()
	case m.tabFocused:
		binds = tabBarBindings(m.activeTab > 0)
	default:
		tabs := m.effectiveTabs()
		if m.activeTab > 0 && m.activeTab < len(tabs) && tabs[m.activeTab].Screen != nil {
			m.screenCtx.HasTabs = hasTabs
			m.screenCtx.ContentFocused = m.contentFocused
			binds = tabs[m.activeTab].Screen.HelpBindings()
		} else {
			sec := m.nav.ActiveSection()
			if sec >= 0 && sec < numSections && m.sectionScreens[sec] != nil {
				m.screenCtx.HasTabs = hasTabs
				m.screenCtx.ContentFocused = m.contentFocused
				binds = m.sectionScreens[sec].HelpBindings()
			} else {
				binds = []key.Binding{kQuit}
			}
		}
	}
	// Append global mouse-capture toggle at the end so narrow terminals drop it
	// before screen-specific bindings and kQuit.
	out := make([]key.Binding, len(binds), len(binds)+1)
	copy(out, binds)
	out = append(out, kMouse)
	return out
}
