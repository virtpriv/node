package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/bytesize"
	"github.com/virtpriv/node/internal/release"
	"github.com/virtpriv/node/internal/servicecontrol"
	"github.com/virtpriv/node/internal/theme"
)

// ── SystemHomeScreen ──────────────────────────────────
// Section home for System. Three focus zones: the buttons, the Promises
// card's buttons while it shows any, and the scrollable service list with
// hotkey actions.
//
// Buttons are dynamic and only actionable ones appear. Updates,
// Accounts and Settings always show, and Reboot shows when required.
// Updates opens Node Updates, which stays reachable for a saved
// update, and Update Packages.
//
// The screen owns its confirms. svcConfirm and sysConfirm live
// here. When active, they intercept all keys and show a y/n
// prompt in the view and helpbar. It also owns the package
// update the Updates tab starts, so the update and its result
// outlive that tab.

const (
	sysHomeZoneButtons  = 0
	sysHomeZoneServices = 1
	sysHomeZoneCard     = 2
)

// sysHomeZoneOrder is the way down the screen: the top row, Services, then
// the Promises card's buttons. Up goes back the same way.
var sysHomeZoneOrder = []int{sysHomeZoneButtons, sysHomeZoneServices, sysHomeZoneCard}

// sysBtn identifies a logical button action independent
// of its position in the dynamic button bar.
type sysBtn int

const (
	sysBtnUpdates sysBtn = iota
	sysBtnAccounts
	sysBtnSettings
	sysBtnReboot
)

type SystemHomeScreen struct {
	ctx       *ScreenContext
	btnIdx    int
	focusZone int
	svcCursor int
	// cardBtn is the focused button of the Promises card. The focus is kept
	// by button, not by its place in the row, since a read can put Put back
	// before it.
	cardBtn promiseBtn

	// Confirmed service identity is independent of the cursor.
	svcConfirm *servicecontrol.Request
	sysConfirm string // "Reboot"

	// Background service action in progress
	svcPending *serviceAttempt
	svcResult  string
	// The package update the Updates tab started and shows.
	pkgPending *packageAttempt
	pkgResult  string
	// pkgLog is the service of a package update that failed or ended
	// without a result. Its journal says more than the screen does, and the
	// Updates tab offers the l key for it.
	pkgLog         string
	rebootPending  *rebootAttempt
	rebootResult   string
	rebootAccepted bool
	putBackPending *putBackAttempt
	putBackResult  string
}

func NewSystemHomeScreen(
	ctx *ScreenContext,
) *SystemHomeScreen {
	return &SystemHomeScreen{ctx: ctx}
}

// ── Screen interface ────────────────────────────────────

func (s *SystemHomeScreen) Init() tea.Cmd {
	return nil
}

func (s *SystemHomeScreen) HandleKey(
	keyStr string, msg tea.KeyPressMsg,
) (Screen, tea.Cmd) {
	// Confirm dialogs intercept all keys
	if s.svcConfirm != nil {
		return s.handleSvcConfirm(keyStr)
	}
	if s.sysConfirm != "" {
		return s.handleSysConfirm(keyStr)
	}

	// Block service actions while one is pending
	if s.svcPending != nil {
		switch keyStr {
		case "r", "s", "a":
			return s, nil
		}
	}

	actions := s.buttonActions()
	maxBtn := len(actions) - 1
	if s.btnIdx > maxBtn {
		s.btnIdx = maxBtn
	}
	card := promiseButtons(s.ctx.Status)
	s.focusZone = s.zone()
	cardIdx, _ := s.cardButton(card)
	if s.focusZone == sysHomeZoneCard {
		s.cardBtn = card[cardIdx]
	}

	switch keyStr {
	case "ctrl+c":
		return s, tea.Quit
	case "left":
		if s.focusZone == sysHomeZoneButtons &&
			s.btnIdx > 0 {
			s.btnIdx--
			return s, nil
		}
		if s.focusZone == sysHomeZoneCard && cardIdx > 0 {
			s.cardBtn = card[cardIdx-1]
			return s, nil
		}
		return s, emitFocusSidebar
	case "right":
		if s.focusZone == sysHomeZoneButtons &&
			s.btnIdx < maxBtn {
			s.btnIdx++
		}
		if s.focusZone == sysHomeZoneCard && cardIdx < len(card)-1 {
			s.cardBtn = card[cardIdx+1]
		}
		return s, nil
	case "up":
		if s.focusZone == sysHomeZoneServices && s.svcCursor > 0 {
			s.svcCursor--
			return s, nil
		}
		if !s.moveZone(-1) && s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil
	case "down", "tab":
		if s.focusZone == sysHomeZoneServices && s.svcCursor < s.svcCount()-1 {
			s.svcCursor++
			return s, nil
		}
		s.moveZone(1)
		return s, nil
	case "shift+tab":
		if !s.moveZone(-1) && s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		return s, nil
	case "r":
		if s.focusZone == sysHomeZoneServices {
			request, err := servicecontrol.New(s.svcName(s.svcCursor), "restart")
			if err == nil {
				s.svcConfirm = &request
			}
		}
		return s, nil
	case "s":
		if s.focusZone == sysHomeZoneServices {
			request, err := servicecontrol.New(s.svcName(s.svcCursor), "stop")
			if err == nil {
				s.svcConfirm = &request
			}
		}
		return s, nil
	case "a":
		if s.focusZone == sysHomeZoneServices {
			request, err := servicecontrol.New(s.svcName(s.svcCursor), "start")
			if err == nil {
				s.svcConfirm = &request
			}
		}
		return s, nil
	case "l":
		if s.focusZone == sysHomeZoneServices {
			svc := servicecontrol.Unit(s.svcName(s.svcCursor))
			if svc == "" {
				return s, nil
			}
			return s, showJournal(svc, systemRefreshMsg{})
		}
		return s, nil
	case "backspace":
		return s, emitFocusSidebar
	case "enter":
		if s.focusZone == sysHomeZoneCard {
			switch card[cardIdx] {
			case promiseBtnPutBack:
				return s, s.startPutBack()
			case promiseBtnCheckAgain:
				if !s.ctx.PromisesAsking {
					return s, requestPromisesCmd
				}
			case promiseBtnDetails:
				return s, openPromiseDetailsCmd(s.ctx)
			}
			return s, nil
		}
		if s.focusZone == sysHomeZoneButtons &&
			s.btnIdx < len(actions) {
			switch actions[s.btnIdx] {
			case sysBtnUpdates:
				return s, openUpdatesCmd(s)
			case sysBtnAccounts:
				return s, openAccountsCmd(s.ctx)
			case sysBtnSettings:
				return s, openSettingsCmd(s.ctx)
			case sysBtnReboot:
				if s.rebootPending == nil && !s.rebootAccepted {
					s.sysConfirm = "Reboot"
				}
			}
		}
		return s, nil
	}
	return s, nil
}

// zone is the zone that has the focus. The card's buttons come and go with
// the answers, and a card that has no button left for the focus leaves it on
// the top row.
func (s *SystemHomeScreen) zone() int {
	if s.focusZone == sysHomeZoneCard {
		if _, ok := s.cardButton(promiseButtons(s.ctx.Status)); !ok {
			return sysHomeZoneButtons
		}
	}
	return s.focusZone
}

// cardButton is the place in the row of the card's focused button. When
// that button went away under the focus, the focus goes to one that writes
// nothing, never to Put back: Enter must not start a change the owner did
// not move to. With no such button the card has no focus.
func (s *SystemHomeScreen) cardButton(card []promiseBtn) (int, bool) {
	if i := slices.Index(card, s.cardBtn); i >= 0 {
		return i, true
	}
	i := slices.IndexFunc(card, func(b promiseBtn) bool { return b != promiseBtnPutBack })
	return max(i, 0), i >= 0
}

// moveZone moves the focus one zone down (1) or up (-1) the screen's order,
// past a zone that has nothing to focus. It reports whether it moved.
func (s *SystemHomeScreen) moveZone(step int) bool {
	at := slices.Index(sysHomeZoneOrder, s.focusZone)
	for i := at + step; i >= 0 && i < len(sysHomeZoneOrder); i += step {
		zone := sysHomeZoneOrder[i]
		if zone == sysHomeZoneCard && len(promiseButtons(s.ctx.Status)) == 0 ||
			zone == sysHomeZoneServices && s.svcCount() == 0 {
			continue
		}
		s.focusZone = zone
		switch zone {
		case sysHomeZoneButtons:
			s.btnIdx = 0
		case sysHomeZoneCard:
			// Moving to the card is the owner's own choice of its first
			// button.
			s.cardBtn = promiseButtons(s.ctx.Status)[0]
		case sysHomeZoneServices:
			// Coming up from the card lands on the last service.
			s.svcCursor = 0
			if step < 0 {
				s.svcCursor = s.svcCount() - 1
			}
		}
		return true
	}
	return false
}

// ── Confirm handlers ────────────────────────────────────

func (s *SystemHomeScreen) handleSvcConfirm(
	keyStr string,
) (Screen, tea.Cmd) {
	request := s.svcConfirm
	s.svcConfirm = nil
	if keyStr == "y" && request != nil {
		attempt := &serviceAttempt{request: *request}
		s.svcPending, s.svcResult = attempt, ""
		return s, func() tea.Msg { return serviceActionRequestMsg{owner: s, attempt: attempt} }
	}
	return s, nil
}

func (s *SystemHomeScreen) handleSysConfirm(
	keyStr string,
) (Screen, tea.Cmd) {
	action := s.sysConfirm
	s.sysConfirm = ""
	if keyStr == "y" && action == "Reboot" {
		if s.rebootPending != nil || s.rebootAccepted {
			return s, nil
		}
		attempt := &rebootAttempt{}
		s.rebootPending, s.rebootResult = attempt, ""
		return s, func() tea.Msg { return rebootRequestMsg{owner: s, attempt: attempt} }
	}
	return s, nil
}

func (s *SystemHomeScreen) HandleMsg(
	msg tea.Msg,
) (Screen, tea.Cmd) {
	return s, nil
}

// ── View ────────────────────────────────────────────────

func (s *SystemHomeScreen) View(
	w, h int,
) string {
	isFocused := s.ctx.ContentFocused
	status := s.ctx.Status

	boxW := w - 4
	if boxW < 30 {
		boxW = 30
	}

	border := theme.CardBorder
	titleStyle := lipgloss.NewStyle().
		Foreground(theme.ColorPrimary).
		Bold(true)

	// ── Fixed header (version + buttons) ─────────
	var headerLines []string
	headerLines = append(headerLines, "")

	// A development build's version is not a release number, so it gets no
	// "v" in front.
	verText := "Virtual Private Node " + s.ctx.Version
	if release.ValidVersion(s.ctx.Version) {
		verText = "Virtual Private Node v" + s.ctx.Version
	}
	headerLines = append(headerLines,
		centerPad(theme.Action.Render(verText), w))

	if s.hasUpdate() {
		updateText := "Update available: v" +
			s.ctx.offeredRelease()
		headerLines = append(headerLines,
			centerPad(
				lipgloss.NewStyle().
					Foreground(theme.ColorUpdate).
					Render(updateText), w))
	}

	// A restart that waits for the night is news, not a broken promise, so
	// it stands under the version. The TUI reads the flag itself. When the
	// nightly run starts next and whether the restart is late are vpnd's
	// answers, and without them the line says only that a restart is
	// required.
	if status != nil {
		restart := status.Promises.Value.Restart
		if r := status.Reboot; r.Known() && r.Value.Required && !restart.Late {
			line := "Reboot required"
			if !restart.Automatic.IsZero() {
				line += ", automatic " + inHours(time.Until(restart.Automatic))
			}
			headerLines = append(headerLines, centerPad(theme.Value.Render(observationText(r, line)), w))
		}
	}

	headerLines = append(headerLines, "")

	btnLabels := s.buttonLabels()

	headerLines = append(headerLines,
		renderButtons(
			btnLabels, s.btnIdx,
			isFocused &&
				s.zone() == sysHomeZoneButtons, w))
	headerLines = append(headerLines, "")

	if s.sysConfirm != "" {
		headerLines = append(headerLines,
			" "+theme.Warning.Render(
				fmt.Sprintf("%s? [y/n]",
					s.sysConfirm)))
		headerLines = append(headerLines, "")
	}

	if s.svcResult != "" {
		result := lipgloss.NewStyle().Width(max(1, w-4)).Render(s.svcResult)
		headerLines = append(headerLines, strings.Split(result, "\n")...)
		headerLines = append(headerLines, "")
	}
	rebootText := s.rebootResult
	if s.rebootPending != nil {
		rebootText = "Requesting reboot..."
	}
	if rebootText != "" {
		result := lipgloss.NewStyle().Width(max(1, w-4)).Render(rebootText)
		headerLines = append(headerLines, strings.Split(result, "\n")...)
		headerLines = append(headerLines, "")
	}
	// A running put back shows on its button. Without the button, as in a
	// second TUI whose read offers nothing by then, a line says so.
	putBackText := s.putBackResult
	if s.putBackPending != nil {
		putBackText = ""
		if !slices.Contains(promiseButtons(status), promiseBtnPutBack) {
			putBackText = "Putting back..."
		}
	}
	if putBackText != "" {
		result := lipgloss.NewStyle().Width(max(1, w-5)).Render(theme.PlainText(putBackText))
		for _, line := range strings.Split(result, "\n") {
			headerLines = append(headerLines, " "+line)
		}
		headerLines = append(headerLines, "")
	}
	header := strings.Join(headerLines, "\n")
	headerH := strings.Count(header, "\n") + 1

	// ── Scrollable middle (all cards) ────────────
	var midLines []string

	// Services card
	midLines = append(midLines,
		"  "+border.Render(
			"┌"+strings.Repeat("─", boxW-2)+"┐"))

	svcTitle := " Services"
	svcTitlePad := boxW - 2 - len(svcTitle)
	if svcTitlePad < 0 {
		svcTitlePad = 0
	}
	midLines = append(midLines,
		"  "+border.Render("│")+
			titleStyle.Render(svcTitle)+
			strings.Repeat(" ", svcTitlePad)+
			border.Render("│"))

	names := app.StatusServices(s.ctx.moneroEnabled())
	for i, name := range names {
		dot := theme.Dim.Render("?")
		stateText := "unavailable"
		if status != nil {
			observation := status.Services[name]
			if observation.Known() {
				stateText = ""
				dot = theme.RedDot.Render("●")
				if observation.Value {
					dot = theme.GreenDot.Render("●")
				}
				if !observation.Fresh() {
					dot = theme.Dim.Render("?")
					stateText = "stale"
				}
			}
		}

		isSelected := isFocused &&
			s.focusZone == sysHomeZoneServices &&
			s.svcCursor == i

		prefix := " "
		style := theme.Value
		if isSelected {
			prefix = theme.NavActive.Render("▸")
			style = theme.NavActive
		}

		svcLine := prefix + " " + dot + " " +
			style.Render(name)
		if stateText != "" {
			svcLine += " " + theme.Dim.Render(stateText)
		}
		if s.svcPending != nil && s.svcPending.request.Service() == name {
			svcLine += "  " +
				theme.Dim.Render(servicePendingText(s.svcPending.request))
		}

		svcVis := lipgloss.Width(svcLine)
		svcPad := boxW - 2 - svcVis
		if svcPad < 0 {
			svcPad = 0
		}
		midLines = append(midLines,
			"  "+border.Render("│")+
				svcLine+
				strings.Repeat(" ", svcPad)+
				border.Render("│"))
	}

	if s.svcConfirm != nil {
		svc := s.svcConfirm.Service()
		confirmLine := " " + theme.Warning.Render(
			fmt.Sprintf(" %s %s? [y/n]",
				s.svcConfirm.Action(), svc))
		confirmVis := lipgloss.Width(confirmLine)
		confirmPad := boxW - 2 - confirmVis
		if confirmPad < 0 {
			confirmPad = 0
		}
		midLines = append(midLines,
			"  "+border.Render("│")+
				confirmLine+
				strings.Repeat(" ", confirmPad)+
				border.Render("│"))
	}

	midLines = append(midLines,
		"  "+border.Render(
			"└"+strings.Repeat("─", boxW-2)+"┘"))

	midLines = append(midLines, "")

	// Promises card, shown only while it has something to say.
	if status != nil {
		if lines := promisesLines(status, boxW-3); len(lines) > 0 {
			midLines = append(midLines,
				"  "+border.Render("┌"+strings.Repeat("─", boxW-2)+"┐"),
				"  "+border.Render("│")+pad(titleStyle.Render(" Promises"), boxW-2)+border.Render("│"))
			for _, line := range lines {
				midLines = append(midLines, "  "+border.Render("│")+pad(clampLine(" "+line, boxW-2), boxW-2)+border.Render("│"))
			}
			if buttons := promiseButtons(status); len(buttons) > 0 {
				at, _ := s.cardButton(buttons)
				row := renderLabelButtons(s.promiseButtonLabels(buttons), at, isFocused && s.zone() == sysHomeZoneCard)
				for _, r := range strings.Split(row, "\n") {
					midLines = append(midLines, "  "+border.Render("│")+pad(clampLine(r, boxW-2), boxW-2)+border.Render("│"))
				}
			}
			midLines = append(midLines,
				"  "+border.Render("└"+strings.Repeat("─", boxW-2)+"┘"),
				"")
		}
	}

	// Resources card
	midLines = append(midLines,
		"  "+border.Render(
			"┌"+strings.Repeat("─", boxW-2)+"┐"))

	resTitle := " Resources"
	resTitlePad := boxW - 2 - len(resTitle)
	if resTitlePad < 0 {
		resTitlePad = 0
	}
	midLines = append(midLines,
		"  "+border.Render("│")+
			titleStyle.Render(resTitle)+
			strings.Repeat(" ", resTitlePad)+
			border.Render("│"))

	if status != nil {
		resRows := []string{
			" " + theme.Label.Render("Disk: ") +
				theme.Value.Render(
					observationText(status.Disk, fmt.Sprintf("%s / %s (%s)",
						bytesize.Format(status.Disk.Value.UsedBytes),
						bytesize.Format(status.Disk.Value.TotalBytes),
						status.Disk.Value.Percent))),
			" " + theme.Label.Render("RAM:  ") +
				theme.Value.Render(
					observationText(status.Memory, fmt.Sprintf("%s / %s (%s)",
						bytesize.Format(status.Memory.Value.UsedBytes),
						bytesize.Format(status.Memory.Value.TotalBytes),
						status.Memory.Value.Percent))),
		}

		for _, rl := range resRows {
			rlVis := lipgloss.Width(rl)
			rlPad := boxW - 2 - rlVis
			if rlPad < 0 {
				rlPad = 0
			}
			midLines = append(midLines,
				"  "+border.Render("│")+
					rl+
					strings.Repeat(" ", rlPad)+
					border.Render("│"))
		}
	} else {
		loadLine := " " +
			theme.Dim.Render(" Loading...")
		loadVis := lipgloss.Width(loadLine)
		loadPad := boxW - 2 - loadVis
		if loadPad < 0 {
			loadPad = 0
		}
		midLines = append(midLines,
			"  "+border.Render("│")+
				loadLine+
				strings.Repeat(" ", loadPad)+
				border.Render("│"))
	}

	midLines = append(midLines,
		"  "+border.Render(
			"└"+strings.Repeat("─", boxW-2)+"┘"))

	midContent := strings.Join(midLines, "\n")

	// ── Viewport ─────────────────────────────────
	vpH := h - headerH
	if vpH < 1 {
		vpH = 1
	}

	// Services start at line 2 (top border + title)
	cursorLine := 2 + s.svcCursor

	vpRendered := renderViewport(
		midContent, w, vpH, cursorLine,
		len(midLines),
		s.focusZone == sysHomeZoneServices &&
			len(names) > 0)

	// ── Assemble output ──────────────────────────
	return header + "\n" + vpRendered
}

// ── HelpBindings ────────────────────────────────────────

func (s *SystemHomeScreen) HelpBindings() []key.Binding {
	if s.svcConfirm != nil || s.sysConfirm != "" {
		return confirmDialogBindings()
	}
	if s.focusZone == sysHomeZoneServices {
		return s.serviceBindings()
	}
	withoutEnter := func(bindings []key.Binding) []key.Binding {
		return slices.DeleteFunc(bindings, func(b key.Binding) bool { return slices.Contains(b.Keys(), "enter") })
	}
	if s.zone() == sysHomeZoneCard {
		card := promiseButtons(s.ctx.Status)
		i, _ := s.cardButton(card)
		bindings := append(buttonNav(i), bind(theme.KeyUp, "services", "up"), kEnter, kQuit)
		if card[i] == promiseBtnCheckAgain && s.ctx.PromisesAsking ||
			card[i] == promiseBtnPutBack && s.putBackPending != nil {
			return withoutEnter(bindings)
		}
		return bindings
	}
	bindings := homeButtonBindings("services", s.btnIdx, s.ctx.HasTabs)
	actions := s.buttonActions()
	blocked := s.btnIdx < len(actions) &&
		actions[s.btnIdx] == sysBtnReboot && (s.rebootPending != nil || s.rebootAccepted)
	if blocked {
		return withoutEnter(bindings)
	}
	return bindings
}

func (s *SystemHomeScreen) serviceBindings() []key.Binding {
	if s.svcPending != nil {
		return []key.Binding{bind(theme.KeyUp+theme.KeyDown, "services", "up", "down"), bind("l", "logs", "l"), kShiftTabButtons, kSidebar, kBack, kQuit}
	}

	binds := []key.Binding{
		bind(theme.KeyUp+theme.KeyDown, "services", "up", "down"),
		bind("r", "restart", "r"),
		bind("s", "stop", "s"),
		bind("a", "start", "a"),
		bind("l", "logs", "l"),
	}
	binds = append(binds, kShiftTabButtons, kSidebar, kBack, kQuit)
	return binds
}

// ── Helpers ─────────────────────────────────────────────

// hasUpdate counts a release in the releases folder too, so the owner sees
// it where updates are announced.
func (s *SystemHomeScreen) hasUpdate() bool {
	return s.ctx.offeredRelease() != ""
}

func (s *SystemHomeScreen) buttonActions() []sysBtn {
	// Saved updates must remain reachable without release discovery, including
	// after a reboot, failed startup, or a completed VPN binary replacement.
	actions := []sysBtn{sysBtnUpdates, sysBtnAccounts, sysBtnSettings}
	if s.rebootPending != nil || s.rebootAccepted ||
		(s.ctx.Status != nil && s.ctx.Status.Reboot.Value.Required) {
		actions = append(actions, sysBtnReboot)
	}
	return actions
}

var sysBtnLabel = map[sysBtn]string{
	sysBtnUpdates:  "Updates",
	sysBtnAccounts: "Accounts",
	sysBtnSettings: "Settings",
	sysBtnReboot:   "Reboot",
}

func (s *SystemHomeScreen) buttonLabels() []string {
	actions := s.buttonActions()
	labels := make([]string, len(actions))
	for i, a := range actions {
		labels[i] = sysBtnLabel[a]
		if a == sysBtnUpdates && s.pkgPending != nil {
			labels[i] = "Updating..."
		}
		if a == sysBtnReboot {
			if s.rebootPending != nil {
				labels[i] = "Reboot..."
			} else if s.rebootAccepted {
				labels[i] = "Requested"
			}
		}
	}
	return labels
}

func (s *SystemHomeScreen) svcCount() int {
	return len(app.StatusServices(s.ctx.moneroEnabled()))
}

func (s *SystemHomeScreen) svcName(i int) string {
	names := app.StatusServices(s.ctx.moneroEnabled())
	if i >= 0 && i < len(names) {
		return names[i]
	}
	return ""
}

// The promises' broken forms, the card's red lines, in the order System
// shows them.
var promiseHeadlines = []struct{ promise, headline string }{
	{api.PromiseFixes, "Security fixes may not arrive"},
	{api.PromiseSSH, "SSH logins may not be protected"},
	{api.PromiseOnlySSH, "Something other than SSH may reach this server"},
	{api.PromiseWayIn, "You could be locked out of your server"},
}

// promiseLine is the one fact a promise shows on the card: the first that
// does not hold, or else the first vpn could not check. Details shows the
// rest.
func promiseLine(warnings []api.PromiseFact, promise string) (api.PromiseFact, bool) {
	for _, answer := range []string{api.FactDoesNotHold, api.FactCannotTell} {
		for _, f := range warnings {
			if f.Promise == promise && f.Answer == answer {
				return f, true
			}
		}
	}
	return api.PromiseFact{}, false
}

// promisesLines are the Promises card's lines, none while every fact holds
// or before vpnd answered, when there is no fact. Each promise with a
// warning gets its broken form in red, which sets the sidebar's dot, and one
// line below. Then the sentences that name the button to press. The card
// never repeats a control System already has. A late nightly run names
// Update Packages, a late restart names Reboot, and a stopped Tor's line
// names Services. room is the width a sentence has on the card.
func promisesLines(status *statusSnapshot, room int) []string {
	warnings := app.PromiseWarnings(status.Promises.Value)
	var lines, sentences []string
	for _, p := range promiseHeadlines {
		f, ok := promiseLine(warnings, p.promise)
		if !ok {
			continue
		}
		lines = append(lines,
			theme.Warning.Render(observationText(status.Promises, p.headline)),
			theme.Value.Render("  "+theme.PlainText(f.Line)))
		// A sentence names a control only under the line it belongs to,
		// and not for a fact vpn could not check.
		switch {
		case f.Answer != api.FactDoesNotHold:
		case f.ID == api.FactNightlyRan:
			sentences = append(sentences, "Select Updates, then Update Packages, to install them now.")
		case f.ID == api.FactRestartDone:
			sentences = append(sentences, "Select Reboot to do it now.")
		}
	}
	if len(lines) == 0 {
		return nil
	}
	// Check again is named only while asking again can change an answer.
	again := slices.ContainsFunc(warnings, func(f api.PromiseFact) bool { return f.Answer == api.FactCannotTell && !f.Stands })
	steps := app.PutBackSteps(status.Promises.Value)
	switch buttons := promiseButtons(status); {
	case len(steps) > 0:
		sentences = append(sentences, putBackSentence(steps, room))
	case again:
		sentences = append(sentences, "Select Check again to ask now.")
	case slices.Contains(buttons, promiseBtnDetails):
		sentences = append(sentences, "Select Details to see what vpn found.")
	}
	if len(sentences) > 0 {
		lines = append(lines, "")
		for _, sentence := range sentences {
			lines = append(lines, theme.Value.Render(sentence))
		}
	}
	return lines
}

type promiseBtn int

const (
	promiseBtnPutBack promiseBtn = iota
	promiseBtnCheckAgain
	promiseBtnDetails
)

// promiseButtons are the card's buttons, each shown only while a warning
// offers it: Put back while a warning is a change of vpn's own files or
// states, Check again while vpn could not check a fact, Details while a
// warning has more to show than its line or stands behind another warning
// of its promise, where the card does not show it.
func promiseButtons(status *statusSnapshot) []promiseBtn {
	if status == nil {
		return nil
	}
	warnings := app.PromiseWarnings(status.Promises.Value)
	checkAgain, details, shown := false, false, 0
	for _, p := range promiseHeadlines {
		if _, ok := promiseLine(warnings, p.promise); ok {
			shown++
		}
	}
	details = len(warnings) > shown
	for _, f := range warnings {
		checkAgain = checkAgain || f.Answer == api.FactCannotTell
		details = details || len(f.Details) > 0
	}
	var buttons []promiseBtn
	if len(app.PutBackSteps(status.Promises.Value)) > 0 {
		buttons = append(buttons, promiseBtnPutBack)
	}
	if checkAgain {
		buttons = append(buttons, promiseBtnCheckAgain)
	}
	if details {
		buttons = append(buttons, promiseBtnDetails)
	}
	return buttons
}

func (s *SystemHomeScreen) promiseButtonLabels(buttons []promiseBtn) []string {
	labels := make([]string, len(buttons))
	for i, b := range buttons {
		switch b {
		case promiseBtnPutBack:
			labels[i] = "Put back"
			if s.putBackPending != nil {
				labels[i] = "Putting back..."
			}
		case promiseBtnCheckAgain:
			labels[i] = "Check again"
			if s.ctx.PromisesAsking {
				labels[i] = "Checking..."
			}
		case promiseBtnDetails:
			labels[i] = "Details"
		}
	}
	return labels
}

// renderLabelButtons draws a row of buttons, each as wide as its label.
func renderLabelButtons(labels []string, activeIdx int, focused bool) string {
	parts := make([]string, len(labels))
	for i, label := range labels {
		style := theme.BtnNormal
		if focused && activeIdx == i {
			style = theme.BtnFocused
		}
		parts[i] = style.Width(lipgloss.Width(label) + 2).AlignHorizontal(lipgloss.Center).Render(label)
		if i > 0 {
			parts[i] = lipgloss.NewStyle().PaddingLeft(2).Render(parts[i])
		}
	}
	return lipgloss.NewStyle().PaddingLeft(1).Render(lipgloss.JoinHorizontal(lipgloss.Top, parts...))
}

// inHours says how far ahead a time is, to the nearest hour.
func inHours(d time.Duration) string {
	switch h := int(d.Round(time.Hour).Hours()); {
	case d < time.Hour:
		return "in under an hour"
	case h == 1:
		return "in ~1 hour"
	default:
		return fmt.Sprintf("in ~%d hours", h)
	}
}
