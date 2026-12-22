package tui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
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
// Section home for System. Three focus zones top-to-bottom: the scrollable
// service list with inline action chips & hotkeys, the Promises card's buttons
// while it shows any, and the bottom action buttons.
//
// Confirmations (svcConfirm, sysConfirm, putBackConfirm) present as centered
// floating modals composited over the screen via Lip Gloss v2 Compositor/Layer.

const (
	sysHomeZoneButtons  = 0
	sysHomeZoneServices = 1
	sysHomeZoneCard     = 2
)

// sysHomeZoneOrder is the way down the screen: Services, the Promises card's
// buttons, then the bottom row. Up goes back the same way.
var sysHomeZoneOrder = []int{sysHomeZoneServices, sysHomeZoneCard, sysHomeZoneButtons}

// sysBtn identifies a logical button action independent
// of its position in the dynamic button bar.
type sysBtn int

const (
	sysBtnUpdates sysBtn = iota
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

	// Confirmed service identity and Put back steps are snapshotted when the
	// modal opens so background refreshes cannot alter what Enter confirms.
	svcConfirm     *servicecontrol.Request
	sysConfirm     string // "Reboot"
	putBackConfirm []api.PutBackStep
	modalConfirm   bool // focused button inside the floating modal (false=Cancel, true=Confirm)

	// Background service action in progress
	svcPending *serviceAttempt
	svcResult  string
	// The package update the Updates tab started and shows.
	pkgPending *packageAttempt
	pkgResult  string
	// pkgLog is the service of a package update that failed or ended
	// without a result.
	pkgLog         string
	rebootPending  *rebootAttempt
	rebootResult   string
	rebootAccepted bool
	putBackPending *putBackAttempt
	putBackResult  string

	// Persistent viewport for mouse wheel & keyboard scrolling of cards.
	vp           viewport.Model
	followCursor bool
}

func NewSystemHomeScreen(
	ctx *ScreenContext,
) *SystemHomeScreen {
	vp := viewport.New()
	vp.FillHeight = true
	vp.MouseWheelEnabled = true
	vp.MouseWheelDelta = 3
	return &SystemHomeScreen{
		ctx:       ctx,
		focusZone: sysHomeZoneServices,
		vp:        vp,
	}
}

// ── Floating Modal Provider ─────────────────────────────

func (s *SystemHomeScreen) ActiveModal() *ModalSpec {
	if s.svcConfirm != nil {
		action := s.svcConfirm.Action()
		svc := s.svcConfirm.Service()
		capAction := strings.ToUpper(action[:1]) + action[1:]
		body := fmt.Sprintf("Are you sure you want to %s the %s service?", action, svc)
		if svc == "ssh" && (action == "stop" || action == "restart") {
			body += "\n\nModifying ssh may interrupt active remote sessions."
		}
		return &ModalSpec{
			Title:        fmt.Sprintf("%s %s?", capAction, svc),
			Body:         body,
			ConfirmLabel: capAction,
			CancelLabel:  "Cancel",
			Danger:       action == "stop" || action == "restart",
			FocusConfirm: s.modalConfirm,
		}
	}
	if s.sysConfirm == "Reboot" {
		return &ModalSpec{
			Title:        "Reboot this node?",
			Body:         "The server will restart and your SSH connection will close. Reconnect once the node comes back online.",
			ConfirmLabel: "Reboot",
			CancelLabel:  "Cancel",
			Danger:       true,
			FocusConfirm: s.modalConfirm,
		}
	}
	if len(s.putBackConfirm) > 0 {
		return &ModalSpec{
			Title:        "Put settings back?",
			Body:         putBackModalBody(s.putBackConfirm),
			ConfirmLabel: "Put back",
			CancelLabel:  "Cancel",
			Danger:       putBackIncludesSSHFile(s.putBackConfirm),
			FocusConfirm: s.modalConfirm,
		}
	}
	return nil
}

func (s *SystemHomeScreen) ToggleModalFocus(confirm bool) {
	s.modalConfirm = confirm
}

func (s *SystemHomeScreen) HandleModalAction(confirm bool) (Screen, tea.Cmd) {
	if s.svcConfirm != nil {
		if confirm {
			return s.handleSvcConfirm("y")
		}
		return s.handleSvcConfirm("n")
	}
	if s.sysConfirm != "" {
		if confirm {
			return s.handleSysConfirm("y")
		}
		return s.handleSysConfirm("n")
	}
	if len(s.putBackConfirm) > 0 {
		if confirm {
			return s.handlePutBackConfirm("y")
		}
		return s.handlePutBackConfirm("n")
	}
	return s, nil
}

// ── Screen interface ────────────────────────────────────

func (s *SystemHomeScreen) Init() tea.Cmd {
	return nil
}

func (s *SystemHomeScreen) HandleWheel(delta int) (Screen, tea.Cmd) {
	s.followCursor = false
	if delta < 0 {
		s.vp.ScrollUp(-delta)
	} else if delta > 0 {
		s.vp.ScrollDown(delta)
	}
	return s, nil
}

func (s *SystemHomeScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	switch hit.Kind {
	case hitButton:
		actions := s.buttonActions()
		if hit.Idx >= 0 && hit.Idx < len(actions) {
			s.focusZone = sysHomeZoneButtons
			s.btnIdx = hit.Idx
			return s.activateTopButton(actions[hit.Idx])
		}
	case hitServiceRow:
		if hit.Idx >= 0 && hit.Idx < s.svcCount() {
			s.focusZone = sysHomeZoneServices
			s.svcCursor = hit.Idx
			s.followCursor = true
		}
	case hitServiceAction:
		if hit.Idx >= 0 && hit.Idx < s.svcCount() {
			s.focusZone = sysHomeZoneServices
			s.svcCursor = hit.Idx
			s.followCursor = true
			return s.triggerServiceAction(hit.Idx, hit.Arg)
		}
	case hitPromiseButton:
		card := promiseButtons(s.ctx.Status)
		if hit.Idx >= 0 && hit.Idx < len(card) {
			s.focusZone = sysHomeZoneCard
			s.cardBtn = card[hit.Idx]
			return s.activatePromiseButton(card[hit.Idx])
		}
	}
	return s, nil
}

func (s *SystemHomeScreen) triggerServiceAction(idx int, action string) (Screen, tea.Cmd) {
	if action == "logs" {
		svc := servicecontrol.Unit(s.svcName(idx))
		if svc == "" {
			return s, nil
		}
		return s, showJournal(s.ctx, svc, tabMain, systemRefreshMsg{})
	}
	if s.svcPending != nil {
		return s, nil
	}
	request, err := servicecontrol.New(s.svcName(idx), action)
	if err == nil {
		s.svcConfirm = &request
		s.modalConfirm = false
	}
	return s, nil
}

func (s *SystemHomeScreen) activateTopButton(btn sysBtn) (Screen, tea.Cmd) {
	switch btn {
	case sysBtnUpdates:
		return s, openUpdatesCmd(s)
	case sysBtnSettings:
		return s, openSettingsCmd(s.ctx)
	case sysBtnReboot:
		if s.rebootPending == nil && !s.rebootAccepted {
			s.sysConfirm = "Reboot"
			s.modalConfirm = false
		}
	}
	return s, nil
}

func (s *SystemHomeScreen) activatePromiseButton(btn promiseBtn) (Screen, tea.Cmd) {
	switch btn {
	case promiseBtnPutBack:
		if s.putBackPending == nil && s.ctx.Status != nil {
			if steps := app.PutBackSteps(s.ctx.Status.Promises.Value); len(steps) > 0 {
				s.putBackConfirm = steps
				s.modalConfirm = false
			}
		}
	case promiseBtnCheckAgain:
		if !s.ctx.PromisesAsking {
			return s, requestPromisesCmd
		}
	case promiseBtnDetails:
		return s, openPromiseDetailsCmd(s.ctx)
	}
	return s, nil
}

func (s *SystemHomeScreen) HandleKey(
	keyStr string, msg tea.KeyPressMsg,
) (Screen, tea.Cmd) {
	// Confirm dialogs intercept all keys (also handled by Model modal layer,
	// kept here so unit tests calling HandleKey directly keep working).
	if s.svcConfirm != nil {
		return s.handleSvcConfirm(keyStr)
	}
	if s.sysConfirm != "" {
		return s.handleSysConfirm(keyStr)
	}
	if len(s.putBackConfirm) > 0 {
		return s.handlePutBackConfirm(keyStr)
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
			s.followCursor = true
			return s, nil
		}
		if !s.moveZone(-1) && s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		s.followCursor = true
		return s, nil
	case "down":
		if s.focusZone == sysHomeZoneServices && s.svcCursor < s.svcCount()-1 {
			s.svcCursor++
			s.followCursor = true
			return s, nil
		}
		s.moveZone(1)
		s.followCursor = true
		return s, nil
	case "tab":
		if s.focusZone == sysHomeZoneButtons && s.btnIdx < maxBtn {
			s.btnIdx++
			return s, nil
		}
		s.moveZone(1)
		s.followCursor = true
		return s, nil
	case "pgup":
		s.followCursor = false
		s.vp.PageUp()
		return s, nil
	case "pgdown":
		s.followCursor = false
		s.vp.PageDown()
		return s, nil
	case "shift+tab":
		if !s.moveZone(-1) && s.ctx.HasTabs {
			return s, emitFocusTabBar
		}
		s.followCursor = true
		return s, nil
	case "r":
		if s.focusZone == sysHomeZoneServices {
			return s.triggerServiceAction(s.svcCursor, "restart")
		}
		return s, nil
	case "s":
		if s.focusZone == sysHomeZoneServices {
			return s.triggerServiceAction(s.svcCursor, "stop")
		}
		return s, nil
	case "a":
		if s.focusZone == sysHomeZoneServices {
			return s.triggerServiceAction(s.svcCursor, "start")
		}
		return s, nil
	case "l":
		if s.focusZone == sysHomeZoneServices {
			return s.triggerServiceAction(s.svcCursor, "logs")
		}
		return s, nil
	case "backspace":
		return s, emitFocusSidebar
	case "enter":
		if s.focusZone == sysHomeZoneCard {
			return s.activatePromiseButton(card[cardIdx])
		}
		if s.focusZone == sysHomeZoneButtons && s.btnIdx < len(actions) {
			return s.activateTopButton(actions[s.btnIdx])
		}
		return s, nil
	}
	return s, nil
}

// zone is the zone that has the focus.
func (s *SystemHomeScreen) zone() int {
	if s.focusZone == sysHomeZoneCard {
		if _, ok := s.cardButton(promiseButtons(s.ctx.Status)); !ok {
			return sysHomeZoneServices
		}
	}
	return s.focusZone
}

// cardButton is the place in the row of the card's focused button.
func (s *SystemHomeScreen) cardButton(card []promiseBtn) (int, bool) {
	if i := slices.Index(card, s.cardBtn); i >= 0 {
		return i, true
	}
	i := slices.IndexFunc(card, func(b promiseBtn) bool { return b != promiseBtnPutBack })
	return max(i, 0), i >= 0
}

// moveZone moves the focus one zone down (1) or up (-1) the screen's order.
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
			s.cardBtn = promiseButtons(s.ctx.Status)[0]
		case sysHomeZoneServices:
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
	s.modalConfirm = false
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
	s.modalConfirm = false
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

func (s *SystemHomeScreen) handlePutBackConfirm(
	keyStr string,
) (Screen, tea.Cmd) {
	steps := s.putBackConfirm
	s.putBackConfirm = nil
	s.modalConfirm = false
	if keyStr == "y" {
		return s, s.startPutBack(steps)
	}
	return s, nil
}

func (s *SystemHomeScreen) HandleMsg(
	msg tea.Msg,
) (Screen, tea.Cmd) {
	return s, nil
}

// ── View ────────────────────────────────────────────────

type deferredHit struct {
	z    int
	kind hitKind
	idx  int
	arg  string
	x    int
	y    int // line index within midLines
	w    int
	h    int
}

func (s *SystemHomeScreen) View(
	w, h int,
) string {
	isFocused := s.ctx.ContentFocused
	status := s.ctx.Status

	boxW := max(w-2, 30)
	innerW := boxW - 2 // inside left/right border chars

	// ── Fixed header (app title + version + live status badge + banners) ─
	var headerLines []string
	headerLines = append(headerLines, "")

	ver := s.ctx.Version
	if release.ValidVersion(ver) {
		ver = "v" + ver
	}
	titleLeft := " " + theme.Header.Render("Virtual Private Node")
	if ver != "" {
		titleLeft += " " + theme.Dim.Render(ver)
	}
	statusBadge := ""
	badgeShowsReboot := false
	switch {
	case s.ctx.offeredRelease() != "":
		statusBadge = theme.BadgeSuccess.Render("↑ v" + s.ctx.offeredRelease() + " available")
	case status != nil && status.SystemWarning():
		statusBadge = theme.BadgeDanger.Render("● Attention needed")
	case status != nil && status.Reboot.Known() && status.Reboot.Value.Required:
		statusBadge = theme.BadgeWarn.Render("↻ Reboot required")
		badgeShowsReboot = true
	case status != nil:
		statusBadge = theme.BadgeSuccess.Render("● Online")
	}
	if statusBadge != "" {
		rightPart := statusBadge + " "
		gap := w - lipgloss.Width(titleLeft) - lipgloss.Width(rightPart)
		if gap >= 1 {
			headerLines = append(headerLines, titleLeft+strings.Repeat(" ", gap)+rightPart)
		} else {
			headerLines = append(headerLines, clampLine(titleLeft, w))
		}
	} else {
		headerLines = append(headerLines, clampLine(titleLeft, w))
	}
	headerLines = append(headerLines, " "+theme.Rule.Render(strings.Repeat("─", max(1, w-2))))

	// Compact status notices (scheduled reboot countdown when not already
	// covered by the title badge, plus action results).
	var notices []string
	if status != nil {
		restart := status.Promises.Value.Restart
		if r := status.Reboot; r.Known() && r.Value.Required && !restart.Late {
			if !badgeShowsReboot || !restart.Automatic.IsZero() || !r.Fresh() {
				line := "Reboot required"
				if !restart.Automatic.IsZero() {
					line += ", automatic " + inHours(time.Until(restart.Automatic))
				}
				notices = append(notices, " "+theme.BadgeWarn.Render("↻ "+observationText(r, line)))
			}
		}
	}
	if s.svcResult != "" {
		result := lipgloss.NewStyle().Foreground(theme.ColorText).Width(max(1, w-3)).Render(s.svcResult)
		for _, line := range strings.Split(result, "\n") {
			notices = append(notices, " "+line)
		}
	}
	rebootText := s.rebootResult
	if s.rebootPending != nil {
		rebootText = "Requesting reboot..."
	}
	if rebootText != "" {
		result := lipgloss.NewStyle().Foreground(theme.ColorText).Width(max(1, w-3)).Render(rebootText)
		for _, line := range strings.Split(result, "\n") {
			notices = append(notices, " "+line)
		}
	}
	putBackText := s.putBackResult
	if s.putBackPending != nil {
		putBackText = ""
		if !slices.Contains(promiseButtons(status), promiseBtnPutBack) {
			putBackText = "Putting back..."
		}
	}
	if putBackText != "" {
		result := lipgloss.NewStyle().Foreground(theme.ColorText).Width(max(1, w-3)).Render(theme.PlainText(putBackText))
		for _, line := range strings.Split(result, "\n") {
			notices = append(notices, " "+line)
		}
	}
	if len(notices) > 0 {
		headerLines = append(headerLines, "")
		headerLines = append(headerLines, notices...)
	}
	headerLines = append(headerLines, "")

	header := strings.Join(headerLines, "\n")
	headerH := strings.Count(header, "\n") + 1

	// ── Scrollable middle (modern rounded cards) ─────────
	var midLines []string
	var vpHits []deferredHit

	// 1. Services card
	svcFocused := isFocused && s.zone() == sysHomeZoneServices
	svcBorder := theme.CardBorder
	if svcFocused {
		svcBorder = theme.CardBorderFocus
	}

	names := app.StatusServices(s.ctx.moneroEnabled())
	runningCount := 0
	for _, name := range names {
		if status != nil {
			if obs := status.Services[name]; obs.Known() && obs.Value {
				runningCount++
			}
		}
	}
	svcHeaderRight := ""
	if status != nil {
		svcHeaderRight = theme.Dim.Render(fmt.Sprintf("%d/%d active", runningCount, len(names)))
	}
	midLines = append(midLines,
		" "+svcBorder.Render("╭"+strings.Repeat("─", innerW)+"╮"),
		" "+svcBorder.Render("│")+cardHeaderLine("Services", svcHeaderRight, innerW)+svcBorder.Render("│"),
	)

	cursorLine := 0
	for i, name := range names {
		dot := theme.Dim.Render("?")
		stateText := "unavailable"
		stateStyle := theme.Dim
		isRunning := false
		known := false
		if status != nil {
			observation := status.Services[name]
			if observation.Known() {
				known = true
				isRunning = observation.Value
				if observation.Value {
					dot = theme.GreenDot.Render("●")
					stateText = "running"
					stateStyle = theme.Success
				} else {
					dot = theme.RedDot.Render("●")
					stateText = "stopped"
					stateStyle = theme.Warning
				}
				if !observation.Fresh() {
					dot = theme.AmberDot.Render("?")
					stateText = "stale"
					stateStyle = theme.Warn
				}
			}
		}

		isSelected := svcFocused && s.svcCursor == i
		rowIdx := len(midLines)
		if isSelected {
			cursorLine = rowIdx
		}

		prefix := " "
		nameStyle := theme.Value
		if isSelected {
			prefix = theme.Accent.Render("▸")
			nameStyle = theme.Accent
		}

		leftPart := " " + prefix + " " + dot + " " + nameStyle.Render(pad(name, 10))
		if s.svcPending != nil && s.svcPending.request.Service() == name {
			leftPart += " " + theme.Warn.Render(servicePendingText(s.svcPending.request))
		} else if stateText != "" {
			leftPart += " " + stateStyle.Render(stateText)
		}

		// Inline clickable action chips appear only on the selected service row
		// so unselected rows stay calm and scannable.
		var rowInner string
		if isSelected {
			type chipSpec struct {
				label  string
				action string
				style  lipgloss.Style
			}
			var chips []chipSpec
			if s.svcPending == nil {
				if known && !isRunning {
					chips = append(chips, chipSpec{"Start", "start", theme.ChipAccent})
				} else {
					chips = append(chips,
						chipSpec{"Restart", "restart", theme.ChipAccent},
						chipSpec{"Stop", "stop", theme.ChipDanger},
					)
				}
			}
			chips = append(chips, chipSpec{"Logs", "logs", theme.ChipAccent})

			var renderedChips []string
			var chipWidths []int
			chipsTotalW := 0
			for ci, c := range chips {
				r := c.style.Render(c.label)
				rw := lipgloss.Width(r)
				renderedChips = append(renderedChips, r)
				chipWidths = append(chipWidths, rw)
				chipsTotalW += rw
				if ci > 0 {
					chipsTotalW++ // 1-space gap
				}
			}

			leftW := lipgloss.Width(leftPart)
			if leftW+2+chipsTotalW+1 <= innerW {
				gap := innerW - leftW - chipsTotalW - 1
				rowInner = leftPart + strings.Repeat(" ", gap) + strings.Join(renderedChips, " ") + " "

				// Register clickable hit box for the row (Z=1) and each chip (Z=2).
				vpHits = append(vpHits, deferredHit{
					z: 1, kind: hitServiceRow, idx: i,
					x: 2, y: rowIdx, w: innerW, h: 1,
				})
				chipX := 2 + leftW + gap
				for ci, c := range chips {
					vpHits = append(vpHits, deferredHit{
						z: 2, kind: hitServiceAction, idx: i, arg: c.action,
						x: chipX, y: rowIdx, w: chipWidths[ci], h: 1,
					})
					chipX += chipWidths[ci] + 1
				}
			} else {
				rowInner = pad(clampLine(leftPart, innerW), innerW)
				vpHits = append(vpHits, deferredHit{
					z: 1, kind: hitServiceRow, idx: i,
					x: 2, y: rowIdx, w: innerW, h: 1,
				})
			}
		} else {
			rowInner = pad(clampLine(leftPart, innerW), innerW)
			vpHits = append(vpHits, deferredHit{
				z: 1, kind: hitServiceRow, idx: i,
				x: 2, y: rowIdx, w: innerW, h: 1,
			})
		}

		midLines = append(midLines, " "+svcBorder.Render("│")+rowInner+svcBorder.Render("│"))
	}

	midLines = append(midLines,
		" "+svcBorder.Render("╰"+strings.Repeat("─", innerW)+"╯"),
		"",
	)

	// 2. Promises card, shown only while it has something to say.
	if status != nil {
		if lines := promisesLines(status, innerW-2); len(lines) > 0 {
			promBorder := lipgloss.NewStyle().Foreground(theme.ColorDanger)
			if isFocused && s.zone() == sysHomeZoneCard {
				promBorder = theme.CardBorderFocus
			}
			midLines = append(midLines,
				" "+promBorder.Render("╭"+strings.Repeat("─", innerW)+"╮"),
				" "+promBorder.Render("│")+cardHeaderLine("Promises", theme.BadgeDanger.Render("warning"), innerW)+promBorder.Render("│"),
			)
			for _, line := range lines {
				midLines = append(midLines, " "+promBorder.Render("│")+pad(clampLine(" "+line, innerW), innerW)+promBorder.Render("│"))
			}
			if buttons := promiseButtons(status); len(buttons) > 0 {
				at, _ := s.cardButton(buttons)
				labels := s.promiseButtonLabels(buttons)
				row, rects := renderLabelButtonsWithRects(labels, at, isFocused && s.zone() == sysHomeZoneCard)
				midLines = append(midLines, " "+promBorder.Render("│")+strings.Repeat(" ", innerW)+promBorder.Render("│"))
				btnY := len(midLines)
				if isFocused && s.zone() == sysHomeZoneCard {
					cursorLine = btnY
				}
				for _, r := range strings.Split(row, "\n") {
					midLines = append(midLines, " "+promBorder.Render("│")+pad(clampLine(r, innerW), innerW)+promBorder.Render("│"))
				}
				for bi, rect := range rects {
					vpHits = append(vpHits, deferredHit{
						z: 2, kind: hitPromiseButton, idx: bi,
						x: 2 + rect.x, y: btnY, w: rect.w, h: 1,
					})
				}
			}
			midLines = append(midLines,
				" "+promBorder.Render("╰"+strings.Repeat("─", innerW)+"╯"),
				"",
			)
		}
	}

	// 3. Resources card (with Bubbles v2 progress bars for Disk & RAM)
	resBorder := theme.CardBorder
	midLines = append(midLines,
		" "+resBorder.Render("╭"+strings.Repeat("─", innerW)+"╮"),
		" "+resBorder.Render("│")+cardHeaderLine("Resources", "", innerW)+resBorder.Render("│"),
	)
	if status != nil {
		diskLabel := " " + theme.Label.Render("Disk: ") +
			theme.Value.Render(
				observationText(status.Disk, fmt.Sprintf("%s / %s (%s)",
					bytesize.Format(status.Disk.Value.UsedBytes),
					bytesize.Format(status.Disk.Value.TotalBytes),
					status.Disk.Value.Percent)))
		ramLabel := " " + theme.Label.Render("RAM:  ") +
			theme.Value.Render(
				observationText(status.Memory, fmt.Sprintf("%s / %s (%s)",
					bytesize.Format(status.Memory.Value.UsedBytes),
					bytesize.Format(status.Memory.Value.TotalBytes),
					status.Memory.Value.Percent)))

		diskPct := ratioBytes(status.Disk.Value.UsedBytes, status.Disk.Value.TotalBytes)
		ramPct := ratioBytes(status.Memory.Value.UsedBytes, status.Memory.Value.TotalBytes)

		barW := max(innerW-4, 14)
		diskBar := " " + renderMetricBar(diskPct, status.Disk.Known(), barW)
		ramBar := " " + renderMetricBar(ramPct, status.Memory.Known(), barW)

		for _, rl := range []string{diskLabel, diskBar, "", ramLabel, ramBar} {
			midLines = append(midLines,
				" "+resBorder.Render("│")+pad(clampLine(rl, innerW), innerW)+resBorder.Render("│"))
		}
	} else {
		loadLine := " " + theme.Dim.Render("Loading system metrics...")
		midLines = append(midLines,
			" "+resBorder.Render("│")+pad(clampLine(loadLine, innerW), innerW)+resBorder.Render("│"))
	}
	midLines = append(midLines, " "+resBorder.Render("╰"+strings.Repeat("─", innerW)+"╯"))

	midContent := strings.Join(midLines, "\n")

	// ── Persistent Viewport + Fixed Bottom Buttons ───────
	btnLabels := s.buttonLabels()
	btnFocused := isFocused && s.zone() == sysHomeZoneButtons
	btnSample := renderButtons(btnLabels, s.btnIdx, btnFocused, w)
	btnH := lipgloss.Height(btnSample)
	spacer := 1
	if h-headerH-btnH-spacer < 1 {
		spacer = 0
	}
	vpH := max(h-headerH-btnH-spacer, 1)
	vpRendered, yOff := renderPersistentViewport(
		&s.vp, midContent, w, vpH, len(midLines),
		cursorLine, s.followCursor && (svcFocused || (isFocused && s.zone() == sysHomeZoneCard)),
	)

	// Map visible viewport hits into screen coordinates.
	for _, dh := range vpHits {
		visY := dh.y - yOff
		if visY >= 0 && visY < vpH {
			s.ctx.addContentHit(dh.z, dh.kind, dh.idx, dh.arg, dh.x, headerH+visY, dh.w, dh.h)
		}
	}

	btnRowY := headerH + vpH + spacer
	btnLine := renderButtonsWithHits(
		s.ctx, btnRowY, hitButton, "",
		btnLabels, s.btnIdx, btnFocused, w,
	)

	return header + "\n" + vpRendered + strings.Repeat("\n", spacer+1) + btnLine
}

func cardHeaderLine(title, right string, innerW int) string {
	left := " " + theme.CardTitle.Render(title)
	if right == "" {
		return pad(clampLine(left, innerW), innerW)
	}
	rightPart := right + " "
	gap := innerW - lipgloss.Width(left) - lipgloss.Width(rightPart)
	if gap < 1 {
		return pad(clampLine(left, innerW), innerW)
	}
	return left + strings.Repeat(" ", gap) + rightPart
}

func ratioBytes(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	r := float64(used) / float64(total)
	if r < 0 {
		return 0
	}
	if r > 1 {
		return 1
	}
	return r
}

func metricBarColor(pct float64) color.Color {
	switch {
	case pct >= 0.90:
		return theme.ColorDanger
	case pct >= 0.75:
		return theme.ColorWarn
	default:
		return theme.ColorBarFill
	}
}

// renderSolidBar draws a thick full-cell solid bar of width cells using
// matching foreground and background colors on █ (filled) and ░ (track) so
// color terminals render a seamless full-height bar while plain-text/stripped
// views still distinguish filled vs empty cells.
func renderSolidBar(pct float64, fillColor color.Color, width int) string {
	if width < 8 {
		width = 8
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	filled := int(pct*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	if pct > 0 && filled == 0 {
		filled = 1
	}
	empty := width - filled

	fillStyle := lipgloss.NewStyle().Foreground(fillColor).Background(fillColor)
	trackStyle := lipgloss.NewStyle().Foreground(theme.ColorBarTrack).Background(theme.ColorBarTrack)
	return fillStyle.Render(strings.Repeat("█", filled)) + trackStyle.Render(strings.Repeat("░", empty))
}

func renderMetricBar(pct float64, known bool, width int) string {
	if !known {
		return renderSolidBar(0, theme.ColorBarTrack, width)
	}
	return renderSolidBar(pct, metricBarColor(pct), width)
}

func renderSyncBar(pct float64, synchronized bool, width int) string {
	fill := theme.ColorBarFill
	if synchronized || pct >= 1.0 {
		fill = theme.ColorSuccess
		pct = 1.0
	}
	return renderSolidBar(pct, fill, width)
}

// ── HelpBindings ────────────────────────────────────────

func (s *SystemHomeScreen) HelpBindings() []key.Binding {
	if s.svcConfirm != nil || s.sysConfirm != "" || len(s.putBackConfirm) > 0 {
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
		bindings := append(buttonNav(i), bind(theme.KeyUp, "services", "up"), bind(theme.KeyDown, "buttons", "down"), kEnter, kQuit)
		if card[i] == promiseBtnCheckAgain && s.ctx.PromisesAsking ||
			card[i] == promiseBtnPutBack && s.putBackPending != nil {
			return withoutEnter(bindings)
		}
		return bindings
	}
	upLabel := "services"
	if len(promiseButtons(s.ctx.Status)) > 0 {
		upLabel = "promises"
	}
	var bindings []key.Binding
	if s.btnIdx == 0 {
		bindings = []key.Binding{
			bind(theme.KeyLeft+"/"+theme.KeyBackspace, "sidebar", "left", "backspace"),
			kRightButton,
		}
	} else {
		bindings = []key.Binding{kLeftRightButtons}
	}
	bindings = append(bindings, bind(theme.KeyUp, upLabel, "up"), kEnter)
	if s.btnIdx > 0 {
		bindings = append(bindings, kBack)
	}
	bindings = append(bindings, kQuit)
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
		binds := []key.Binding{bind(theme.KeyUp+theme.KeyDown, "services", "up", "down"), bind("l", "logs", "l"), kTabButtons, kSidebar, kBack, kQuit}
		if s.ctx.HasTabs {
			binds = append(binds, kShiftTabBar)
		}
		return binds
	}

	binds := []key.Binding{
		bind(theme.KeyUp+theme.KeyDown, "services", "up", "down"),
		bind("r", "restart", "r"),
		bind("s", "stop", "s"),
		bind("a", "start", "a"),
		bind("l", "logs", "l"),
	}
	binds = append(binds, kTabButtons, kSidebar, kBack, kQuit)
	return binds
}

// ── Helpers ─────────────────────────────────────────────

func (s *SystemHomeScreen) hasUpdate() bool {
	return s.ctx.offeredRelease() != ""
}

func (s *SystemHomeScreen) buttonActions() []sysBtn {
	actions := []sysBtn{sysBtnUpdates, sysBtnSettings}
	if s.rebootPending != nil || s.rebootAccepted ||
		(s.ctx.Status != nil && s.ctx.Status.Reboot.Value.Required) {
		actions = append(actions, sysBtnReboot)
	}
	return actions
}

var sysBtnLabel = map[sysBtn]string{
	sysBtnUpdates:  "Updates",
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

var promiseHeadlines = []struct{ promise, headline string }{
	{api.PromiseFixes, "Security fixes may not arrive"},
	{api.PromiseSSH, "SSH logins may not be protected"},
	{api.PromiseOnlySSH, "Something other than SSH may reach this server"},
	{api.PromiseWayIn, "You could be locked out of your server"},
}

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

func promiseButtons(status *statusSnapshot) []promiseBtn {
	if status == nil {
		return nil
	}
	warnings := app.PromiseWarnings(status.Promises.Value)
	shown := 0
	for _, p := range promiseHeadlines {
		if _, ok := promiseLine(warnings, p.promise); ok {
			shown++
		}
	}
	if shown == 0 {
		return nil
	}
	details := len(warnings) > shown
	for _, f := range warnings {
		details = details || len(f.Details) > 0
	}
	var buttons []promiseBtn
	if len(app.PutBackSteps(status.Promises.Value)) > 0 {
		buttons = append(buttons, promiseBtnPutBack)
	}
	buttons = append(buttons, promiseBtnCheckAgain)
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

type labelBtnRect struct {
	x int
	w int
}

func renderLabelButtonsWithRects(labels []string, activeIdx int, focused bool) (string, []labelBtnRect) {
	parts := make([]string, len(labels))
	rects := make([]labelBtnRect, len(labels))
	curX := 1 // PaddingLeft(1)
	for i, label := range labels {
		style := theme.BtnNormal
		if focused && activeIdx == i {
			style = theme.BtnFocused
		}
		rendered := style.Width(lipgloss.Width(label) + 2).AlignHorizontal(lipgloss.Center).Render(label)
		rw := lipgloss.Width(rendered)
		rects[i] = labelBtnRect{x: curX, w: rw}
		if i > 0 {
			parts[i] = lipgloss.NewStyle().PaddingLeft(2).Render(rendered)
		} else {
			parts[i] = rendered
		}
		curX += rw + 2
	}
	return lipgloss.NewStyle().PaddingLeft(1).Render(lipgloss.JoinHorizontal(lipgloss.Top, parts...)), rects
}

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
