package tui

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/virtpriv/node/internal/accountaccess"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/theme"
)

type accountAccess interface {
	List() (accountaccess.Inventory, error)
	Inspect(accountaccess.Ref) (app.AccountDetails, error)
	Import(app.AccountKeyImport) error
	Close()
}

func (c *ScreenContext) accountAccess() accountAccess {
	if c.AccountAccess == nil {
		c.AccountAccess = app.NewAccountAccess(c.sshAccess())
	}
	return c.AccountAccess
}

type accountsMsg struct {
	owner     *AccountsScreen
	request   uint64
	inventory accountaccess.Inventory
	err       error
}
type accountDetailMsg struct {
	owner   Screen
	request uint64
	detail  app.AccountDetails
	err     error
}
type accountImportMsg struct {
	owner   *AccountsScreen
	attempt uint64
	err     error
}

// AccountsScreen keeps a review fixed until canceled or submitted. Reads and
// mutations return to this exact screen even when another section is visible.
type AccountsScreen struct {
	ctx                                   *ScreenContext
	accounts                              []accountaccess.Account
	access                                map[string]accountaccess.SystemAccess
	cursor                                int
	account                               *accountaccess.Account
	detail                                *app.AccountDetails
	keyCursor                             int
	request, attempt                      uint64
	loading, loaded, working, resultReady bool
	err                                   error
	review                                *app.AccountKeyImport
	resultErr                             error
	scroll, maxScroll                     int
	focusZone, btnIdx, confirmIdx         int
	information                           bool
	configured                            bool
}

func NewAccountsScreen(ctx *ScreenContext) *AccountsScreen {
	return &AccountsScreen{ctx: ctx, focusZone: sshZoneKeys}
}
func (s *AccountsScreen) Init() tea.Cmd { return s.refresh() }

func openAccountsCmd(ctx *ScreenContext) tea.Cmd {
	return func() tea.Msg {
		return openTabMsg{Kind: tabAccounts, Label: "Accounts", Screen: NewAccountsScreen(ctx), Parent: tabSettings}
	}
}

func (s *AccountsScreen) refresh() tea.Cmd {
	if s.loading || s.working || s.review != nil || s.resultReady {
		return nil
	}
	s.request++
	s.loading, s.err = true, nil
	request, access := s.request, s.ctx.accountAccess()
	if s.account != nil {
		ref := s.account.Ref()
		return func() tea.Msg {
			detail, err := access.Inspect(ref)
			return accountDetailMsg{owner: s, request: request, detail: detail, err: err}
		}
	}
	return func() tea.Msg {
		inventory, err := access.List()
		return accountsMsg{owner: s, request: request, inventory: inventory, err: err}
	}
}

func (s *AccountsScreen) HandleMsg(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case tabActivatedMsg:
		return s, s.refresh()
	case accountsMsg:
		if msg.owner != s || msg.request != s.request || s.account != nil || !s.loading {
			return s, nil
		}
		s.loading, s.loaded, s.err = false, true, msg.err
		if msg.err == nil {
			var selected accountaccess.Ref
			visible := s.visibleAccounts()
			if s.cursor < len(visible) {
				selected = visible[s.cursor].Ref()
			}
			s.accounts, s.access, s.cursor = msg.inventory.Accounts, msg.inventory.Access, 0
			for i, a := range s.visibleAccounts() {
				if a.Ref() == selected {
					s.cursor = i
					break
				}
			}
		}
	case accountDetailMsg:
		if msg.owner != s || msg.request != s.request || !s.loading || s.review != nil || s.working || s.account == nil {
			return s, nil
		}
		s.loading, s.err = false, msg.err
		if msg.err == nil {
			if msg.detail.Account.Ref() != s.account.Ref() {
				s.err = errors.New("account observation changed, refresh before continuing")
				return s, nil
			}
			fingerprint := ""
			if s.detail != nil && s.keyCursor < len(s.detail.Source.Keys) {
				fingerprint = s.detail.Source.Keys[s.keyCursor].Fingerprint
			}
			s.detail, s.keyCursor = &msg.detail, 0
			for i, k := range s.detail.Source.Keys {
				if k.Fingerprint == fingerprint {
					s.keyCursor = i
					break
				}
			}
		}
	case accountImportMsg:
		if msg.owner != s || msg.attempt != s.attempt || !s.working {
			return s, nil
		}
		s.working, s.resultReady, s.resultErr, s.scroll = false, true, msg.err, 0
		return s, refreshSSHKeysCmd
	}
	return s, nil
}

func (s *AccountsScreen) visibleAccounts() []accountaccess.Account {
	var visible []accountaccess.Account
	for _, a := range s.accounts {
		if a.KeyDiscoverySupported() {
			visible = append(visible, a)
		}
	}
	return visible
}

func (s *AccountsScreen) buttons() []string {
	labels := []string{"Back"}
	if s.account != nil {
		labels = append(labels, "Account information")
	}
	retry := s.err != nil || (s.detail != nil && (s.detail.Source.Problem != "" || s.detail.OwnerKeysProblem != ""))
	if s.account == nil && s.loaded && !s.loading {
		for _, a := range s.visibleAccounts() {
			retry = retry || s.access[a.Name] == accountaccess.AccessUnavailable
		}
	}
	if retry {
		labels = append(labels, "Retry")
	} else if s.account == nil {
		labels = append(labels, "Refresh")
	}
	return labels
}

func (s *AccountsScreen) listLen() int {
	if s.account == nil {
		return len(s.visibleAccounts())
	}
	if s.detail != nil {
		return len(s.detail.Source.Keys)
	}
	return 0
}

func (s *AccountsScreen) effectiveZone() int {
	if s.listLen() == 0 {
		return sshZoneButtons
	}
	return s.focusZone
}

func (s *AccountsScreen) back() tea.Cmd {
	s.scroll, s.btnIdx, s.focusZone = 0, 0, sshZoneKeys
	s.information = false
	if s.account == nil {
		return emitFocusParent
	}
	s.request++ // Retire any outstanding detail read.
	s.account, s.detail, s.err, s.loading = nil, nil, nil, false
	return s.refresh()
}

func (s *AccountsScreen) HandleKey(k string, _ tea.KeyPressMsg) (Screen, tea.Cmd) {
	s.btnIdx = min(s.btnIdx, len(s.buttons())-1)
	if k == "ctrl+c" {
		return s, tea.Quit
	}
	if s.working || s.resultReady {
		switch k {
		case "left", "backspace":
			return s, emitFocusSidebar
		case "shift+tab":
			return s, emitFocusTabBar
		case "up":
			s.scroll = max(0, s.scroll-1)
		case "down":
			s.scroll++
		}
		if s.working {
			return s, nil
		}
	}
	if s.resultReady {
		switch k {
		case "enter":
			s.resultReady, s.review, s.detail = false, nil, nil
			s.focusZone, s.btnIdx, s.scroll = sshZoneKeys, 0, 0
			return s, s.refresh()
		}
		return s, nil
	}
	if s.review != nil {
		switch k {
		case "down":
			s.scroll++
		case "up":
			s.scroll = max(0, s.scroll-1)
		case "left":
			if s.confirmIdx == 0 {
				return s, emitFocusSidebar
			}
			s.confirmIdx = 0
		case "right":
			if !s.configured {
				s.confirmIdx = 1
			}
		case "shift+tab":
			return s, emitFocusTabBar
		case "backspace":
			s.review, s.scroll = nil, 0
		case "enter":
			if s.confirmIdx == 0 {
				s.review, s.scroll = nil, 0
				return s, nil
			}
			s.working = true
			s.attempt++
			attempt, review, access := s.attempt, *s.review, s.ctx.accountAccess()
			return s, func() tea.Msg { return accountImportMsg{owner: s, attempt: attempt, err: access.Import(review)} }
		}
		return s, nil
	}
	s.focusZone = s.effectiveZone()
	cursor := &s.cursor
	if s.account != nil {
		cursor = &s.keyCursor
	}
	switch k {
	case "left":
		if s.focusZone == sshZoneButtons && s.btnIdx > 0 {
			s.btnIdx--
			return s, nil
		}
		return s, emitFocusSidebar
	case "right":
		if s.focusZone == sshZoneButtons {
			s.btnIdx = min(len(s.buttons())-1, s.btnIdx+1)
		}
	case "up", "shift+tab":
		if k == "up" && s.scroll > 0 {
			s.scroll--
			return s, nil
		}
		s.scroll = 0
		if s.focusZone == sshZoneButtons {
			if s.listLen() > 0 {
				s.focusZone = sshZoneKeys
				if k == "up" {
					*cursor = s.listLen() - 1
				}
				return s, nil
			}
			if s.ctx.HasTabs {
				return s, emitFocusTabBar
			}
			return s, nil
		}
		if k == "shift+tab" || *cursor == 0 {
			if s.ctx.HasTabs {
				return s, emitFocusTabBar
			}
			return s, nil
		}
		*cursor--
	case "down":
		if s.focusZone == sshZoneKeys {
			if *cursor < s.listLen()-1 {
				s.scroll = 0
				*cursor++
				return s, nil
			}
			if s.information && (s.maxScroll == 0 || s.scroll < s.maxScroll) {
				s.scroll++
				return s, nil
			}
			s.focusZone, s.btnIdx = sshZoneButtons, 0
			return s, nil
		}
		if s.information && (s.maxScroll == 0 || s.scroll < s.maxScroll) {
			s.scroll++
		}
	case "tab":
		s.scroll = 0
		if s.focusZone == sshZoneKeys {
			s.focusZone, s.btnIdx = sshZoneButtons, 0
			return s, nil
		}
		if s.btnIdx+1 < len(s.buttons()) {
			s.btnIdx++
		}
	case "backspace":
		return s, s.back()
	case "r":
		return s, s.refresh()
	case "enter":
		if s.focusZone == sshZoneButtons {
			if s.btnIdx == 0 {
				return s, s.back()
			}
			if s.account != nil && s.btnIdx == 1 {
				s.information, s.scroll = !s.information, 0
				return s, nil
			}
			return s, s.refresh()
		}
		if s.loading || s.err != nil {
			return s, nil
		}
		if s.account == nil {
			visible := s.visibleAccounts()
			if s.cursor < len(visible) {
				a := visible[s.cursor]
				if a.Name == "vpn" {
					return s, func() tea.Msg {
						screen := NewSSHKeysScreen(s.ctx)
						screen.accountRef = a.Ref()
						return openTabMsg{Kind: tabSSHKeys, Label: "vpn", Screen: screen, Parent: tabAccounts}
					}
				}
				s.account, s.scroll, s.focusZone, s.btnIdx, s.keyCursor = &a, 0, sshZoneKeys, 0, 0
				return s, s.refresh()
			}
		} else if s.detail != nil && s.detail.Source.Problem == "" && s.detail.OwnerKeysProblem == "" &&
			s.detail.Account.Name != "vpn" && s.keyCursor < len(s.detail.Source.Keys) {
			key := s.detail.Source.Keys[s.keyCursor]
			s.configured = s.detail.Authorized[key.Fingerprint]
			s.review = &app.AccountKeyImport{Account: s.detail.Account, Key: key}
			s.scroll, s.confirmIdx = 0, 0
		}
	}
	return s, nil
}

func (s *AccountsScreen) HandleWheel(delta int) (Screen, tea.Cmd) {
	s.scroll = max(0, s.scroll+delta)
	return s, nil
}

func (s *AccountsScreen) HandleClick(hit hitRegion) (Screen, tea.Cmd) {
	if s.working {
		return s, nil
	}
	if s.resultReady {
		if hit.Kind == hitButton {
			return s.HandleKey("enter", tea.KeyPressMsg{})
		}
		return s, nil
	}
	if s.review != nil {
		if hit.Kind == hitButton {
			s.confirmIdx = hit.Idx
			return s.HandleKey("enter", tea.KeyPressMsg{})
		}
		return s, nil
	}
	switch hit.Kind {
	case hitButton:
		buttons := s.buttons()
		if hit.Idx >= 0 && hit.Idx < len(buttons) {
			s.focusZone = sshZoneButtons
			s.btnIdx = hit.Idx
			return s.HandleKey("enter", tea.KeyPressMsg{})
		}
	case hitListRow:
		if hit.Idx >= 0 && hit.Idx < s.listLen() {
			s.focusZone = sshZoneKeys
			if s.account == nil {
				s.cursor = hit.Idx
			} else {
				s.keyCursor = hit.Idx
			}
			return s.HandleKey("enter", tea.KeyPressMsg{})
		}
	}
	return s, nil
}

// Keep header and bottom action buttons visible while account and key rows follow the cursor.
func (s *AccountsScreen) renderBody(
	header, body *paneBuilder, w, h, cursor int, rowHits []deferredHit,
	buttons []string, btnFocused bool,
) string {
	head := header.render()
	headH := strings.Count(head, "\n") + 1
	btnSample := renderButtons(buttons, s.btnIdx, btnFocused, w)
	btnH := lipgloss.Height(btnSample)
	spacer := 1
	if h-headH-btnH-spacer < 1 {
		spacer = 0
	}
	vpH := max(1, h-headH-btnH-spacer)
	rendered, yOff, maxScroll := renderAccountViewportOffset(body.render(), w, vpH, cursor, &s.scroll)
	s.maxScroll = maxScroll
	for _, dh := range rowHits {
		visY := dh.y - yOff
		if visY >= 0 && visY < vpH {
			s.ctx.addContentHit(dh.z, dh.kind, dh.idx, dh.arg, dh.x, headH+visY, dh.w, dh.h)
		}
	}
	btnRowY := headH + vpH + spacer
	btnLine := renderButtonsWithHits(s.ctx, btnRowY, hitButton, "", buttons, s.btnIdx, btnFocused, w)
	return head + "\n" + rendered + strings.Repeat("\n", spacer+1) + btnLine
}

// Row navigation follows the selected row. Extra arrow presses scroll through
// expanded information below it. Both account views use the shared viewport.
func renderAccountViewportOffset(text string, w, h, cursor int, scroll *int) (string, int, int) {
	lines := strings.Count(text, "\n") + 1
	base := max(0, cursor-h+1)
	maxScroll := max(0, lines-h-base)
	*scroll = min(*scroll, maxScroll)
	effectiveCursor := cursor
	if *scroll > 0 {
		effectiveCursor = base + *scroll + h - 1
	}
	offset := 0
	if lines > h {
		if effectiveCursor >= h {
			offset = min(effectiveCursor-h+1, lines-h)
		}
	}
	return renderViewport(text, w, h, effectiveCursor, lines, true), offset, maxScroll
}

func accountText(p *paneBuilder, style lipgloss.Style, text string) {
	wrapped := style.Width(max(1, p.w-2)).Render(theme.PlainText(text))
	for _, line := range strings.Split(wrapped, "\n") {
		p.line(" " + line)
	}
}

func (s *AccountsScreen) View(w, h int) string {
	w, h = max(1, w), max(1, h)
	if s.review != nil || s.resultReady {
		return s.viewImport(w, h)
	}
	header, body := newPaneCtx(s.ctx, w), newPane(w)
	buttons := s.buttons()
	s.btnIdx = min(s.btnIdx, len(buttons)-1)
	zone := s.effectiveZone()
	title := "Accounts"
	subtitle := "Import SSH keys from other local accounts into vpn"
	if s.account != nil {
		title = theme.PlainText(s.account.Name)
		subtitle = "Review local account SSH keys for import into vpn"
	}
	header.screenHeader(title, subtitle)
	cursor := 0
	var rowHits []deferredHit
	switch {
	case s.err != nil:
		body.warn("Observation unavailable")
		accountText(body, theme.Warning, s.err.Error())
		body.blank().dim("Choose Retry to try again.")
	case s.account == nil:
		body.valueWrap("Use an SSH key from another account to connect as vpn.").blank()
		if s.loading {
			body.dim("Refreshing accounts...").blank()
		}
		visible := s.visibleAccounts()
		if s.loaded && len(visible) == 0 {
			body.dim("No local accounts to show.")
		} else if len(visible) > 0 {
			rows := make([][]string, len(visible))
			for i, a := range visible {
				rows[i] = []string{a.Name, accountAccessLabel(s.access[a.Name])}
			}
			tableFocused := s.ctx.ContentFocused && zone == sshZoneKeys
			baseY := len(body.lines)
			tLines, ranges := renderStyledTable([]string{"Account", "System access"}, rows, w, s.cursor, tableFocused)
			body.lines = append(body.lines, tLines...)
			for i, r := range ranges {
				for ry := r[0]; ry < r[1]; ry++ {
					rowHits = append(rowHits, deferredHit{z: 1, kind: hitListRow, idx: i, x: 1, y: baseY + ry, w: max(1, w-2), h: 1})
				}
				if zone == sshZoneKeys && s.cursor == i {
					cursor = baseY + r[1] - 1
				}
			}
		}

	case s.detail == nil:
		body.dim("Reading account access...")
	default:
		d := s.detail
		if s.loading {
			body.dim("Refreshing key status...").blank()
		}
		switch {
		case !d.Account.KeyDiscoverySupported():
			body.valueWrap("Key import is not offered for this service or non-login account.")
		case d.Source.Problem != "":
			body.warn("Key discovery unavailable")
			accountText(body, theme.Warning, d.Source.Problem)
		case d.OwnerKeysProblem != "":
			body.warn("vpn key status unavailable").valueWrap("We could not check which keys vpn already has. Choose Retry before importing.")
		case len(d.Source.Keys) == 0:
			body.valueWrap("No supported keys found in this account's standard SSH key file.")
		default:
			available := 0
			for _, k := range d.Source.Keys {
				if !d.Authorized[k.Fingerprint] {
					available++
				}
			}
			if available == 0 {
				body.success("No import needed").valueWrap("All keys shown below are already configured for vpn.")
			} else {
				body.valueWrap("Select a key to review before adding it to vpn. Use a key only if you recognize its owner.")
			}
		}
		if d.Source.Excluded > 0 {
			body.blank().valueWrap(fmt.Sprintf("%d restricted or unsupported key entries cannot be imported.", d.Source.Excluded))
		}
		if len(d.Source.Keys) > 0 {
			body.blank()
			rows := make([][]string, len(d.Source.Keys))
			for i, k := range d.Source.Keys {
				label := k.Comment
				if label == "" {
					label = "SSH key"
				}
				status := "Available to import"
				if d.Authorized[k.Fingerprint] {
					status = "Configured for vpn"
				}
				if d.Source.Problem != "" || d.OwnerKeysProblem != "" {
					status = "Unavailable"
				}
				rows[i] = []string{label, k.Type, status}
			}
			tableFocused := s.ctx.ContentFocused && zone == sshZoneKeys
			baseY := len(body.lines)
			tLines, ranges := renderStyledTable([]string{"Name", "Type", "Status"}, rows, w, s.keyCursor, tableFocused)
			body.lines = append(body.lines, tLines...)
			for i, r := range ranges {
				for ry := r[0]; ry < r[1]; ry++ {
					rowHits = append(rowHits, deferredHit{z: 1, kind: hitListRow, idx: i, x: 1, y: baseY + ry, w: max(1, w-2), h: 1})
				}
				if zone == sshZoneKeys && s.keyCursor == i {
					cursor = baseY + r[1] - 1
				}
			}
		}
		if s.information {
			renderAccountInformation(body, d)
		}
	}
	return s.renderBody(header, body, w, h, cursor, rowHits, buttons, s.ctx.ContentFocused && zone == sshZoneButtons)
}

func renderAccountInformation(p *paneBuilder, d *app.AccountDetails) {
	innerW := max(p.w-4, 20)
	var rows []string
	rows = append(rows, kvGrid([][2]string{
		{"UID", fmt.Sprint(d.Account.UID)},
		{"GID", fmt.Sprint(d.Account.GID)},
	}, innerW)...)
	rows = append(rows, wrapCardLines(theme.Value, "Home: "+d.Account.Home, innerW)...)
	rows = append(rows, wrapCardLines(theme.Value, "Shell: "+d.Account.Shell, innerW)...)
	if d.GroupsProblem != "" {
		rows = append(rows, wrapCardLines(theme.Warning, d.GroupsProblem, innerW)...)
	} else {
		rows = append(rows, wrapCardLines(theme.Value, "Unix groups: "+strings.Join(d.Groups, ", "), innerW)...)
	}
	rows = append(rows, wrapCardLines(theme.Value, "Key file: "+d.Source.Path, innerW)...)
	p.blank()
	p.infoCard("Account Information", "", rows, theme.CardBorder)
}

func accountAccessLabel(access accountaccess.SystemAccess) string {
	switch access {
	case accountaccess.AccessRoot:
		return "Root account"
	case accountaccess.AccessPassword:
		return "Full sudo access • password required"
	case accountaccess.AccessPasswordless:
		return "Full sudo access • no password required"
	case accountaccess.AccessReview:
		return "Needs review"
	default:
		return "Unavailable"
	}
}

func (s *AccountsScreen) viewImport(w, h int) string {
	p := newPane(w)
	labels, active, focused := []string{"Go Back", "Import Key"}, s.confirmIdx, s.ctx.ContentFocused
	if s.configured {
		labels, active = []string{"Back"}, 0
	}
	if s.resultReady {
		labels, active = []string{"Return"}, 0
		if s.resultErr != nil {
			p.title(theme.Warning, "Import not confirmed")
			accountText(p, theme.Warning, s.resultErr.Error())
			p.blank().valueWrap("Return to read the current key status before retrying.")
		} else {
			p.title(theme.Success, "Key imported")
			p.valueWrap("Keep this session open and test a new SSH connection as vpn using this key.")
		}
	} else {
		if s.configured {
			p.title(theme.Header, "SSH key")
		} else {
			p.title(theme.Header, "Import key into vpn")
		}
		p.field("From: ", theme.PlainText(s.review.Account.Name))
		accountText(p, theme.Value, theme.PlainText(s.review.Key.Comment))
		p.labelLine("Fingerprint:").monoWrap(s.review.Key.Fingerprint).blank()
		if s.configured {
			p.success("Already configured for vpn")
		} else {
			p.warnWrapWords("The holder of this key will gain vpn SSH and node access.")
			p.blank().valueWrap("The source account and key are kept. Sudo policy stays the same.")
		}
		if s.working {
			labels, active, focused = []string{"Importing..."}, 0, false
		}
	}
	// Keep the action reachable on short terminals while the explanation scrolls.
	btnSample := renderButtons(labels, active, focused, w)
	vpH := max(1, h-strings.Count(btnSample, "\n")-2)
	text := p.render()
	lines := strings.Count(text, "\n") + 1
	s.scroll = min(s.scroll, max(0, lines-vpH))
	content := renderViewport(text, w, vpH, min(lines-1, s.scroll+vpH-1), lines, true)
	btnRowY := vpH + 1
	buttons := renderButtonsWithHits(s.ctx, btnRowY, hitButton, "", labels, active, focused, w)
	return content + "\n\n" + buttons
}

func (s *AccountsScreen) HelpBindings() []key.Binding {
	if s.working {
		return []key.Binding{bind(theme.KeyUp+theme.KeyDown, "scroll", "up", "down"), bind(theme.KeyShiftTab, "tabs", "shift+tab"), kSidebar, kQuit}
	}
	if s.resultReady || s.review != nil {
		return []key.Binding{bind(theme.KeyLeft+theme.KeyRight, "buttons", "left", "right"), bind(theme.KeyUp+theme.KeyDown, "scroll", "up", "down"), bind(theme.KeyEnter, "select", "enter"), bind(theme.KeyShiftTab, "tabs", "shift+tab"), kQuit}
	}
	list := "accounts"
	if s.account != nil {
		list = "keys"
	}
	if s.effectiveZone() == sshZoneButtons {
		return []key.Binding{
			bind(theme.KeyLeft+theme.KeyRight, "buttons", "left", "right"),
			bind(theme.KeyUp, list, "up"),
			kEnter, kBack, kQuit,
		}
	}
	return []key.Binding{bind(theme.KeyUp+theme.KeyDown, list, "up", "down"), bind(theme.KeyEnter, "open", "enter"), kTabButtons, kBack, kSidebar, kQuit}
}
