package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/accountaccess"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/theme"
)

// ── SSHKeysScreen ──────────────────────────────────────
// Pure list/management screen. Add and per-key detail
// are opened as their own tabs (tabSSHKeyAdd,
// tabSSHKeyDetail).
// ── Focus zones ────────────────────────────────────────

const (
	sshZoneButtons = 0
	sshZoneKeys    = 1
	sshZoneAuth    = 2
)

// ── Messages ───────────────────────────────────────────

// Read and mutation results belong to a screen instance and request number.
type sshKeysListMsg struct {
	owner   *SSHKeysScreen
	request uint64
	keys    []app.SSHKey
	err     error
}
type sshKeyAddMsg struct {
	owner   *SSHKeyAddScreen
	attempt uint64
	err     error
}
type sshKeyRemoveMsg struct {
	owner   *SSHKeyDetailScreen
	attempt uint64
	err     error
}
type refreshSSHKeysMsg struct{}
type closeSSHScreenMsg struct{ screen Screen }

func refreshSSHKeysCmd() tea.Msg { return refreshSSHKeysMsg{} }
func closeSSHScreenCmd(screen Screen) tea.Cmd {
	return func() tea.Msg { return closeSSHScreenMsg{screen: screen} }
}

func (s *SSHKeysScreen) refresh() tea.Cmd {
	s.request++
	request, access := s.request, s.ctx.sshAccess()
	return func() tea.Msg {
		keys, err := access.ListKeys()
		return sshKeysListMsg{owner: s, request: request, keys: keys, err: err}
	}
}

func (s *SSHKeyAddScreen) addCommand(line string) tea.Cmd {
	s.attempt++
	attempt, access := s.attempt, s.ctx.sshAccess()
	return func() tea.Msg { return sshKeyAddMsg{owner: s, attempt: attempt, err: access.AddKey(line)} }
}
func (s *SSHKeyDetailScreen) removeCommand() tea.Cmd {
	s.attempt++
	attempt, fingerprint, access := s.attempt, s.keyInfo.Fingerprint, s.ctx.sshAccess()
	return func() tea.Msg { return sshKeyRemoveMsg{owner: s, attempt: attempt, err: access.RemoveKey(fingerprint)} }
}

// ── Screen ─────────────────────────────────────────────

type SSHKeysScreen struct {
	ctx     *ScreenContext
	request uint64

	keys          []app.SSHKey
	keyCursor     int
	loadErr       error
	loaded        bool
	focusZone     int
	authChipIdx   int // 0=Password Auth, 1=Change Password
	btnIdx        int // 0=Add Key, 1=Account information
	information   bool
	detail        *app.AccountDetails
	detailErr     error
	detailRequest uint64
	accountRef    accountaccess.Ref
	scroll        int
	maxScroll     int
}

func NewSSHKeysScreen(
	ctx *ScreenContext,
) *SSHKeysScreen {
	return &SSHKeysScreen{ctx: ctx, focusZone: sshZoneAuth}
}

func (s *SSHKeysScreen) Init() tea.Cmd {
	return tea.Batch(s.refresh(), fetchSSHPasswordAuthCmd())
}

func (s *SSHKeysScreen) HandleWheel(delta int) (Screen, tea.Cmd) {
	s.scroll = max(0, s.scroll+delta)
	return s, nil
}

func (s *SSHKeysScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	s.clampCursor()
	switch hit.Kind {
	case hitCardButton:
		if hit.Idx == 0 || hit.Idx == 1 {
			s.focusZone = sshZoneAuth
			s.authChipIdx = hit.Idx
			return s.HandleKey("enter", tea.KeyPressMsg{})
		}
	case hitButton:
		if hit.Idx == 0 || hit.Idx == 1 {
			s.focusZone = sshZoneButtons
			s.btnIdx = hit.Idx
			return s.HandleKey("enter", tea.KeyPressMsg{})
		}
	case hitListRow:
		if hit.Idx >= 0 && hit.Idx < len(s.keys) {
			s.focusZone = sshZoneKeys
			s.keyCursor = hit.Idx
			return s.openDetailTab()
		}
	}
	return s, nil
}

func (s *SSHKeysScreen) HandleKey(
	keyStr string, msg tea.KeyPressMsg,
) (Screen, tea.Cmd) {
	s.clampCursor()

	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit

	case "left":
		if s.focusZone == sshZoneAuth && s.authChipIdx > 0 {
			s.authChipIdx--
			return s, nil
		}
		if s.focusZone == sshZoneButtons && s.btnIdx > 0 {
			s.btnIdx--
			return s, nil
		}
		return s, emitFocusSidebar

	case "right":
		if s.focusZone == sshZoneAuth && s.authChipIdx < 1 {
			s.authChipIdx++
			return s, nil
		}
		if s.focusZone == sshZoneButtons && s.btnIdx < 1 {
			s.btnIdx++
		}
		return s, nil

	case "up":
		if s.scroll > 0 {
			s.scroll--
			return s, nil
		}
		switch s.focusZone {
		case sshZoneButtons:
			if len(s.keys) > 0 {
				s.focusZone = sshZoneKeys
				s.keyCursor = len(s.keys) - 1
			} else {
				s.focusZone = sshZoneAuth
			}
			return s, nil
		case sshZoneKeys:
			if s.keyCursor > 0 {
				s.keyCursor--
			} else {
				s.focusZone = sshZoneAuth
			}
			return s, nil
		case sshZoneAuth:
			if s.ctx.HasTabs {
				return s, emitFocusTabBar
			}
		}
		return s, nil

	case "down":
		switch s.focusZone {
		case sshZoneAuth:
			s.scroll = 0
			if len(s.keys) > 0 {
				s.focusZone = sshZoneKeys
				s.keyCursor = 0
			} else if s.information && (s.maxScroll == 0 || s.scroll < s.maxScroll) {
				s.scroll++
			} else {
				s.focusZone = sshZoneButtons
				s.btnIdx = 0
			}
			return s, nil
		case sshZoneKeys:
			if s.keyCursor < len(s.keys)-1 {
				s.scroll = 0
				s.keyCursor++
				return s, nil
			}
			if s.information && (s.maxScroll == 0 || s.scroll < s.maxScroll) {
				s.scroll++
				return s, nil
			}
			s.focusZone = sshZoneButtons
			s.btnIdx = 0
			return s, nil
		case sshZoneButtons:
			if s.information && (s.maxScroll == 0 || s.scroll < s.maxScroll) {
				s.scroll++
			}
		}
		return s, nil

	case "tab":
		s.scroll = 0
		switch s.focusZone {
		case sshZoneAuth:
			if len(s.keys) > 0 {
				s.focusZone = sshZoneKeys
				s.keyCursor = 0
			} else {
				s.focusZone = sshZoneButtons
				s.btnIdx = 0
			}
		case sshZoneKeys:
			s.focusZone = sshZoneButtons
			s.btnIdx = 0
		case sshZoneButtons:
			if s.btnIdx < 1 {
				s.btnIdx++
			}
		}
		return s, nil

	case "shift+tab":
		s.scroll = 0
		switch s.focusZone {
		case sshZoneButtons:
			if len(s.keys) > 0 {
				s.focusZone = sshZoneKeys
			} else {
				s.focusZone = sshZoneAuth
			}
			return s, nil
		case sshZoneKeys:
			s.focusZone = sshZoneAuth
			return s, nil
		case sshZoneAuth:
			if s.ctx.HasTabs {
				return s, emitFocusTabBar
			}
		}
		return s, nil

	case "backspace":
		return s, emitFocusParent

	case "enter":
		switch s.focusZone {
		case sshZoneAuth:
			if s.authChipIdx == 0 {
				return s.openPasswordAuthTab()
			}
			return s.openChangePasswordTab()
		case sshZoneButtons:
			if s.btnIdx == 0 {
				return s.openAddTab()
			}
			s.information, s.scroll = !s.information, 0
			if s.information {
				return s, s.readInformation()
			}
			return s, nil
		case sshZoneKeys:
			return s.openDetailTab()
		}
	}
	return s, nil
}

func (s *SSHKeysScreen) HandleMsg(
	msg tea.Msg,
) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tabActivatedMsg:
		var info tea.Cmd
		if s.information {
			info = s.readInformation()
		}
		return s, tea.Batch(s.refresh(), fetchSSHPasswordAuthCmd(), info)
	case accountDetailMsg:
		if msg.owner != s || msg.request != s.detailRequest {
			return s, nil
		}
		s.detailErr = msg.err
		if msg.err == nil {
			s.detail = &msg.detail
		}
		return s, nil
	case sshKeysListMsg:
		if msg.owner != s || msg.request != s.request {
			return s, nil
		}
		selected := ""
		if s.keyCursor >= 0 && s.keyCursor < len(s.keys) {
			selected = s.keys[s.keyCursor].Fingerprint
		}
		s.loaded = true
		s.loadErr = msg.err
		if msg.err != nil {
			return s, nil
		}
		s.keys = msg.keys
		s.keyCursor = 0
		found := false
		for i, key := range s.keys {
			if key.Fingerprint == selected {
				s.keyCursor = i
				found = true
				break
			}
		}
		if !found {
			s.focusZone = sshZoneButtons
		}
		s.clampCursor()
		return s, nil
	}
	return s, nil
}

func (s *SSHKeysScreen) readInformation() tea.Cmd {
	s.detailRequest++
	request, access, ref := s.detailRequest, s.ctx.accountAccess(), s.accountRef
	s.detail, s.detailErr = nil, nil
	return func() tea.Msg {
		detail, err := access.Inspect(ref)
		return accountDetailMsg{owner: s, request: request, detail: detail, err: err}
	}
}

func (s *SSHKeysScreen) View(w, h int) string {
	return s.viewList(w, h)
}

func (s *SSHKeysScreen) HelpBindings() []key.Binding {
	switch s.focusZone {
	case sshZoneAuth:
		binds := []key.Binding{
			bind(theme.KeyLeft+theme.KeyRight, "actions", "left", "right"),
			kEnter,
			bind(theme.KeyDown, "keys", "down"),
		}
		if s.ctx.HasTabs {
			binds = append(binds, kUpTabBar)
		}
		return append(binds, kBack, kQuit)
	case sshZoneKeys:
		return []key.Binding{
			bind(theme.KeyUp+theme.KeyDown, "keys", "up", "down"),
			bind(theme.KeyEnter, "open", "enter"),
			kTabButtons, kBack, kSidebar, kQuit,
		}
	default:
		upLabel := "auth"
		if len(s.keys) > 0 {
			upLabel = "keys"
		}
		return []key.Binding{
			bind(theme.KeyLeft+theme.KeyRight, "buttons", "left", "right"),
			bind(theme.KeyUp, upLabel, "up"),
			kEnter, kBack, kQuit,
		}
	}
}

// ── Tab openers ────────────────────────────────────────

func (s *SSHKeysScreen) openAddTab() (Screen, tea.Cmd) {
	screen := NewSSHKeyAddScreen(s.ctx)
	return s, func() tea.Msg {
		return openTabMsg{
			Kind:   tabSSHKeyAdd,
			Label:  "Add Key",
			Screen: screen,
			Parent: tabSSHKeys,
		}
	}
}

func (s *SSHKeysScreen) openPasswordAuthTab() (
	Screen, tea.Cmd,
) {
	screen := NewSSHPasswordAuthScreen(s.ctx)
	return s, func() tea.Msg {
		return openTabMsg{
			Kind:   tabSSHPasswordAuth,
			Label:  "Password Auth",
			Screen: screen,
			Parent: tabSSHKeys,
		}
	}
}

func (s *SSHKeysScreen) openChangePasswordTab() (
	Screen, tea.Cmd,
) {
	screen := NewChangePasswordScreen(s.ctx)
	return s, func() tea.Msg {
		return openTabMsg{
			Kind:   tabSSHChangePassword,
			Label:  "Change Password",
			Screen: screen,
			Parent: tabSSHKeys,
		}
	}
}

func (s *SSHKeysScreen) openDetailTab() (Screen, tea.Cmd) {
	if s.loadErr != nil || s.keyCursor < 0 || s.keyCursor >= len(s.keys) {
		return s, nil
	}
	k := s.keys[s.keyCursor]
	label := theme.PlainText(k.Comment)
	if label == "" {
		label = k.Type
	}
	if len(label) > 17 {
		label = label[:17] + "..."
	}
	screen := NewSSHKeyDetailScreen(
		s.ctx, k)
	return s, func() tea.Msg {
		return openTabMsg{
			Kind:   tabSSHKeyDetail,
			Label:  label,
			Key:    k.Fingerprint,
			Screen: screen,
			Parent: tabSSHKeys,
		}
	}
}

// ── View ──────────────────────────────────────────────

func (s *SSHKeysScreen) viewList(w, h int) string {
	s.clampCursor()
	isFocused := s.ctx.ContentFocused
	onAuth := isFocused && s.focusZone == sshZoneAuth
	onButtons := isFocused && s.focusZone == sshZoneButtons

	// ── Fixed header: title + rule ──────────────
	headerPane := newPane(w)
	headerPane.screenHeader("vpn", "SSH authorized keys and login authentication")
	header := headerPane.render()
	headerH := strings.Count(header, "\n") + 1

	// ── Scrollable body: auth card + keys table + optional account info ──
	cursorLine := 0
	var midLines []string
	var rowHits []deferredHit

	// Authentication card with inline Password Auth & Change Password chips.
	pwAuthLabel := theme.Success.Render("enabled")
	pwBadge := theme.BadgeSuccess.Render("● Enabled")
	if !s.ctx.State.SSHPasswordAuthKnown {
		pwAuthLabel = theme.Warning.Render("unavailable")
		pwBadge = theme.BadgeWarn.Render("? Unavailable")
	} else if s.ctx.State.SSHPasswordAuthDisabled {
		pwAuthLabel = theme.Warning.Render("disabled")
		pwBadge = theme.BadgeWarn.Render("● Disabled")
	}

	chipLabels := []string{"Password Auth", "Change Password"}
	var chipParts []string
	type chipSpan struct {
		idx int
		x   int
		w   int
	}
	var chipSpans []chipSpan
	chipX := 1 // leading space inside card inner row
	for i, lbl := range chipLabels {
		if i > 0 {
			chipParts = append(chipParts, "  ")
			chipX += 2
		}
		st := theme.ChipNormal
		if onAuth && s.authChipIdx == i {
			st = theme.ChipAccent
		}
		renderedChip := st.Render(lbl)
		cw := lipgloss.Width(renderedChip)
		chipSpans = append(chipSpans, chipSpan{idx: i, x: chipX, w: cw})
		chipParts = append(chipParts, renderedChip)
		chipX += cw
	}
	authBorder := theme.CardBorder
	if onAuth {
		authBorder = theme.CardBorderFocus
	}
	authRows := []string{
		" " + theme.Label.Render("Effective Password Auth: ") + pwAuthLabel,
		" " + strings.Join(chipParts, ""),
	}
	authCardPane := newPane(w)
	authCardPane.lines = nil
	authCardPane.infoCard("Authentication", pwBadge, authRows, authBorder)
	// Card lines: 0=top border, 1=title, 2=Effective Password Auth, 3=chips, 4=bottom border
	chipLineY := len(midLines) + 3
	for _, sp := range chipSpans {
		// Card has 1-col left margin (" ") + 1-col left border ("│") = +2 X offset.
		rowHits = append(rowHits, deferredHit{
			z: 2, kind: hitCardButton, idx: sp.idx,
			x: 2 + sp.x, y: chipLineY, w: sp.w, h: 1,
		})
	}
	midLines = append(midLines, authCardPane.lines...)
	midLines = append(midLines, "")

	if !s.loaded {
		midLines = append(midLines, " "+theme.Dim.Render("Loading authorized keys..."))
	} else if s.loadErr != nil {
		midLines = append(midLines, " "+theme.Warning.Render(s.loadErr.Error()))
	} else if len(s.keys) == 0 {
		midLines = append(midLines, " "+theme.Dim.Render("No authorized keys found"))
		midLines = append(midLines, "")
		midLines = append(midLines, " "+theme.Dim.Render("Select Add Key below to add an SSH key."))
	} else {
		rows := make([][]string, len(s.keys))
		for i, k := range s.keys {
			name := k.Comment
			if name == "" {
				name = "SSH key"
			}
			rows[i] = []string{name, k.Type, "Configured"}
		}
		baseY := len(midLines)
		tLines, ranges := renderStyledTable(
			[]string{"Name", "Type", "Status"},
			rows, w, s.keyCursor, isFocused && s.focusZone == sshZoneKeys,
		)
		midLines = append(midLines, tLines...)
		for i, r := range ranges {
			for ry := r[0]; ry < r[1]; ry++ {
				rowHits = append(rowHits, deferredHit{
					z: 1, kind: hitListRow, idx: i,
					x: 1, y: baseY + ry, w: max(1, w-2), h: 1,
				})
			}
			if s.focusZone == sshZoneKeys && s.keyCursor == i {
				cursorLine = baseY + r[1] - 1
			}
		}
	}
	if s.information {
		body := newPane(w)
		if s.detailErr != nil {
			accountText(body, theme.Warning, s.detailErr.Error())
		} else if s.detail == nil {
			body.dim("Reading account information...")
		} else {
			renderAccountInformation(body, s.detail)
		}
		midLines = append(midLines, body.lines...)
	}

	midContent := strings.Join(midLines, "\n")

	// ── Viewport + Fixed Bottom Buttons ────────
	btnLabels := []string{"Add Key", "Account information"}
	btnSample := renderButtons(btnLabels, s.btnIdx, onButtons, w)
	btnH := lipgloss.Height(btnSample)
	spacer := 1
	if h-headerH-btnH-spacer < 1 {
		spacer = 0
	}
	vpH := max(h-headerH-btnH-spacer, 1)

	vpRendered, yOff, maxScroll := renderAccountViewportOffset(midContent, w, vpH, cursorLine, &s.scroll)
	s.maxScroll = maxScroll
	for _, dh := range rowHits {
		visY := dh.y - yOff
		if visY >= 0 && visY < vpH {
			s.ctx.addContentHit(dh.z, dh.kind, dh.idx, dh.arg, dh.x, headerH+visY, dh.w, dh.h)
		}
	}

	btnRowY := headerH + vpH + spacer
	btnLine := renderButtonsWithHits(s.ctx, btnRowY, hitButton, "", btnLabels, s.btnIdx, onButtons, w)
	return header + "\n" + vpRendered + strings.Repeat("\n", spacer+1) + btnLine
}

// ── Helpers ───────────────────────────────────────────

func (s *SSHKeysScreen) clampCursor() {
	if s.keyCursor >= len(s.keys) {
		s.keyCursor = len(s.keys) - 1
	}
	if s.keyCursor < 0 {
		s.keyCursor = 0
	}
	if len(s.keys) == 0 &&
		s.focusZone == sshZoneKeys {
		s.focusZone = sshZoneButtons
		s.btnIdx = 0
	}
}

func sshAccessBusy(screen Screen) bool {
	switch s := screen.(type) {
	case *AccountsScreen:
		return s.working
	case *ChangePasswordScreen:
		return s.step == changePwStepWorking
	case *SSHKeyAddScreen:
		return s.step == sshAddStepWorking
	case *SSHKeyDetailScreen:
		return s.step == sshKeyDetailStepWorking
	case *SSHPasswordAuthScreen:
		return s.step == sshPwAuthStepWorking
	}
	return false
}

// SSH results reach only their originating screen, including across sections.
func (m Model) routeSSHResult(owner Screen, msg tea.Msg) (tea.Model, tea.Cmd) {
	for i, tab := range m.tabs {
		if tab.Screen == owner {
			screen, cmd := tab.Screen.HandleMsg(msg)
			m.tabs[i].Screen = screen
			return m, cmd
		}
	}
	return m, nil
}
