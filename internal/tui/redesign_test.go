package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/monero"
	"github.com/virtpriv/node/internal/system"
	"github.com/virtpriv/node/internal/theme"
)

func TestComputeLayoutResponsiveBounds(t *testing.T) {
	small := computeLayout(80, 24, false)
	if small.frameW != 80 || small.frameH != 23 {
		t.Fatalf("80x24 layout got %dx%d, want 80x23", small.frameW, small.frameH)
	}
	if small.offsetX != 0 || small.offsetY != 0 {
		t.Fatalf("80x24 expected zero offsets, got (%d,%d)", small.offsetX, small.offsetY)
	}

	wide := computeLayout(180, 60, true)
	if wide.frameW != theme.MaxFrameWidth || wide.frameH != theme.MaxFrameHeight {
		t.Fatalf("wide layout got %dx%d, want %dx%d", wide.frameW, wide.frameH, theme.MaxFrameWidth, theme.MaxFrameHeight)
	}
	if wide.offsetX <= 0 || wide.offsetY <= 0 {
		t.Fatalf("wide layout should center frame, got offsets (%d,%d)", wide.offsetX, wide.offsetY)
	}
	if wide.contentH != wide.bodyH {
		t.Fatalf("top tab bar should keep contentH equal to bodyH (%d), got contentH=%d", wide.bodyH, wide.contentH)
	}
}

func TestMouseThemeToggleSidebarAndTabs(t *testing.T) {
	theme.Init(true)
	cfg := &config.AppConfig{Schema: config.SystemSchema, MoneroEnabled: true}
	prefs := config.DefaultPreferences()
	m := NewModel(cfg, prefs, &RuntimeState{}, "0.8.0")
	m.previewMode = true
	m.width, m.height = 100, 34
	m.screenCtx.Status = &statusSnapshot{
		Services: map[string]app.Observation[bool]{
			"ssh":      {Value: true, ObservedAt: time.Now()},
			"tor":      {Value: true, ObservedAt: time.Now()},
			"fail2ban": {Value: true, ObservedAt: time.Now()},
			"monerod":  {Value: true, ObservedAt: time.Now()},
		},
	}

	// 1. Click bottom-of-sidebar icon-only theme toggle via View.OnMouse
	// (no theme toggle should exist in the top header bar).
	v := m.View()
	if v.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("expected MouseModeCellMotion, got %v", v.MouseMode)
	}
	if v.OnMouse == nil {
		t.Fatal("expected View.OnMouse handler")
	}
	lay := computeLayout(m.width, m.height, false)
	headerRowY := lay.offsetY + 1
	for x := lay.offsetX + 1; x < lay.offsetX+lay.frameW-1; x++ {
		if cmd := v.OnMouse(tea.MouseClickMsg{X: x, Y: headerRowY, Button: tea.MouseLeft}); cmd != nil {
			if msg, ok := cmd().(uiClickMsg); ok && msg.Hit.Kind == hitThemeToggle {
				t.Fatalf("unexpected header theme toggle hit at (%d,%d)", x, headerRowY)
			}
		}
	}

	toggleX := lay.offsetX + 1 + lay.sidebarW/2
	toggleY := lay.offsetY + 3 + lay.bodyH - 1
	clickCmd := v.OnMouse(tea.MouseClickMsg{X: toggleX, Y: toggleY, Button: tea.MouseLeft})
	if clickCmd == nil {
		t.Fatalf("click at (%d,%d) missed sidebar theme toggle", toggleX, toggleY)
	}
	wasDark := theme.IsDark()
	statusUpdate(&m, clickCmd())
	if theme.IsDark() == wasDark {
		t.Fatal("clicking sidebar theme toggle did not flip theme")
	}
	// Restore dark mode for remaining tests.
	theme.Init(true)

	// 2. Click "Monero" tile in sidebar, then click "Wallet Connection" button
	// to open Wallet RPC as a single-level detail tab.
	v = m.View()
	sidebarX := lay.offsetX + 1 + lay.sidebarW/2
	var moneroCmd tea.Cmd
	for y := lay.offsetY + 3; y < lay.offsetY+3+lay.bodyH-2; y++ {
		if cmd := v.OnMouse(tea.MouseClickMsg{X: sidebarX, Y: y, Button: tea.MouseLeft}); cmd != nil {
			if msg, ok := cmd().(uiClickMsg); ok && msg.Hit.Kind == hitSidebarItem && msg.Hit.Idx == secMonero {
				moneroCmd = func() tea.Msg { return msg }
				break
			}
		}
	}
	if moneroCmd == nil {
		t.Fatal("could not locate Monero sidebar tile hit region")
	}
	statusUpdate(&m, moneroCmd())
	if m.nav.ActiveSection() != secMonero {
		t.Fatalf("expected active section secMonero, got %d", m.nav.ActiveSection())
	}

	// Click "Wallet Connection" button (hitButton idx 0) inside MoneroHomeScreen.
	v = m.View()
	var walletBtnCmd tea.Cmd
	for y := lay.contentY; y < lay.contentY+lay.contentH && walletBtnCmd == nil; y++ {
		for x := lay.contentX; x < lay.contentX+lay.contentW; x++ {
			if cmd := v.OnMouse(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}); cmd != nil {
				if msg, ok := cmd().(uiClickMsg); ok && msg.Hit.Kind == hitButton && msg.Hit.Idx == 0 {
					walletBtnCmd = func() tea.Msg { return msg }
					break
				}
			}
		}
	}
	if walletBtnCmd == nil {
		t.Fatal("could not locate Wallet Connection button on Monero home")
	}
	openCmd := statusUpdate(&m, walletBtnCmd())
	if openCmd == nil {
		t.Fatal("clicking Wallet Connection did not return openTabMsg cmd")
	}
	statusUpdate(&m, openCmd())
	if !m.hasDetailTabs() || m.activeTab != 1 {
		t.Fatalf("expected Wallet RPC detail tab to open, hasTabs=%v activeTab=%d", m.hasDetailTabs(), m.activeTab)
	}

	// 3. Click inline × on the Wallet RPC detail tab in the top frame bar to close it.
	v = m.View()
	tabLay := computeLayout(m.width, m.height, true)
	tabRowY := tabLay.offsetY + 1
	var closeCmd tea.Cmd
	for x := tabLay.offsetX + 1; x < tabLay.offsetX+1+tabLay.insideW; x++ {
		if cmd := v.OnMouse(tea.MouseClickMsg{X: x, Y: tabRowY, Button: tea.MouseLeft}); cmd != nil {
			if msg, ok := cmd().(uiClickMsg); ok && msg.Hit.Kind == hitTabClose {
				closeCmd = func() tea.Msg { return msg }
				break
			}
		}
	}
	if closeCmd == nil {
		t.Fatal("could not locate inline × close hit target on tab bar")
	}
	statusUpdate(&m, closeCmd())
	if m.hasDetailTabs() {
		t.Fatal("clicking inline × did not close the detail tab")
	}
}

func TestFloatingModalAndJournalViewerFlow(t *testing.T) {
	theme.Init(true)
	cfg := &config.AppConfig{Schema: config.SystemSchema}
	prefs := config.DefaultPreferences()
	m := NewModel(cfg, prefs, &RuntimeState{}, "0.8.0")
	m.previewMode = true
	m.width, m.height = 104, 34
	fake := &fakeJobs{}
	m.screenCtx.Jobs = fake
	m.screenCtx.ReadJournal = func(unit string) (string, error) {
		return "Dec 21 12:00:00 node sshd[1]: Started " + unit + "\nDec 21 12:00:01 node sshd[1]: Ready", nil
	}
	m.screenCtx.Status = &statusSnapshot{
		Services: map[string]app.Observation[bool]{
			"ssh":      {Value: true, ObservedAt: time.Now()},
			"tor":      {Value: true, ObservedAt: time.Now()},
			"fail2ban": {Value: true, ObservedAt: time.Now()},
		},
		Disk: app.Observation[system.DiskInfo]{
			Value:      system.DiskInfo{UsedBytes: 40_000_000_000, TotalBytes: 100_000_000_000, Percent: "40%"},
			ObservedAt: time.Now(),
		},
		Memory: app.Observation[system.MemInfo]{
			Value:      system.MemInfo{UsedBytes: 1_000_000_000, TotalBytes: 4_000_000_000, Percent: "25%"},
			ObservedAt: time.Now(),
		},
	}

	// Before selecting a service row, inline action chips should not be shown.
	v := m.View()
	var row0Msg uiClickMsg
	for y := 0; y < m.height; y++ {
		for x := 0; x < m.width; x++ {
			if cmd := v.OnMouse(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}); cmd != nil {
				if click, ok := cmd().(uiClickMsg); ok {
					if click.Hit.Kind == hitServiceAction {
						t.Fatalf("unexpected service action chip before row selection: %+v", click.Hit)
					}
					if click.Hit.Kind == hitServiceRow && click.Hit.Idx == 0 && row0Msg.Hit.Kind == hitNone {
						row0Msg = click
					}
				}
			}
		}
	}
	if row0Msg.Hit.Kind == hitNone {
		t.Fatal("missing clickable hit region for first service row")
	}
	// Click the first service row to select it and reveal its inline action chips.
	statusUpdate(&m, row0Msg)

	// Render and find the "Restart" and "Logs" chip hits on the selected row (0),
	// verifying unselected rows still have no action chips.
	v = m.View()
	var restartMsg uiClickMsg
	var logsMsg uiClickMsg
	for y := 0; y < m.height; y++ {
		for x := 0; x < m.width; x++ {
			if cmd := v.OnMouse(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}); cmd != nil {
				if click, ok := cmd().(uiClickMsg); ok && click.Hit.Kind == hitServiceAction {
					if click.Hit.Idx != 0 {
						t.Fatalf("unexpected action chip on unselected service row %d", click.Hit.Idx)
					}
					if click.Hit.Arg == "restart" && restartMsg.Hit.Kind == hitNone {
						restartMsg = click
					}
					if click.Hit.Arg == "logs" && logsMsg.Hit.Kind == hitNone {
						logsMsg = click
					}
				}
			}
		}
	}
	if restartMsg.Hit.Kind == hitNone {
		t.Fatal("missing clickable Restart chip on selected service row")
	}
	if logsMsg.Hit.Kind == hitNone {
		t.Fatal("missing clickable Logs chip on selected service row")
	}

	// Click Restart chip -> floating modal opens.
	statusUpdate(&m, restartMsg)
	if m.activeModal() == nil {
		t.Fatal("clicking Restart chip did not open floating confirm modal")
	}
	modalView := ansi.Strip(m.View().Content)
	if !strings.Contains(modalView, "Restart tor?") || !strings.Contains(modalView, "Cancel") {
		t.Fatalf("floating modal missing title/buttons:\n%s", modalView)
	}

	// Click Cancel inside floating modal.
	v = m.View()
	var cancelModal uiClickMsg
	for y := 0; y < m.height; y++ {
		for x := 0; x < m.width; x++ {
			if cmd := v.OnMouse(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}); cmd != nil {
				if click, ok := cmd().(uiClickMsg); ok && click.Hit.Kind == hitModalCancel {
					cancelModal = click
					break
				}
			}
		}
	}
	if cancelModal.Hit.Kind == hitNone {
		t.Fatal("floating modal Cancel button hit region not registered")
	}
	statusUpdate(&m, cancelModal)
	if m.activeModal() != nil {
		t.Fatal("clicking modal Cancel did not dismiss modal")
	}

	// Click Logs chip -> opens in-TUI JournalScreen tab and loads logs.
	openLogCmd := statusUpdate(&m, logsMsg)
	if openLogCmd == nil {
		t.Fatal("clicking Logs chip did not return openTabMsg cmd")
	}
	loadCmd := statusUpdate(&m, openLogCmd())
	if loadCmd == nil {
		t.Fatal("JournalScreen Init did not return load cmd")
	}
	statusUpdate(&m, loadCmd())
	journalView := ansi.Strip(m.View().Content)
	if !strings.Contains(journalView, "Service Logs: tor@default.service") || !strings.Contains(journalView, "Started tor@default.service") {
		t.Fatalf("JournalScreen did not display expected log output:\n%s", journalView)
	}
	if !strings.Contains(journalView, "╰───") {
		t.Fatalf("JournalScreen bottom border clipped:\n%s", journalView)
	}

	// Wheel scroll inside JournalScreen works without error.
	v = m.View()
	lay := computeLayout(m.width, m.height, true)
	wheelCmd := v.OnMouse(tea.MouseWheelMsg{X: lay.contentX + 5, Y: lay.contentY + 6, Button: tea.MouseWheelUp})
	if wheelCmd == nil {
		t.Fatal("mouse wheel over content pane returned nil")
	}
	statusUpdate(&m, wheelCmd())
}

func TestMoneroWalletCopyAndSyncProgress(t *testing.T) {
	theme.Init(true)
	ctx := &ScreenContext{
		Cfg:            &config.AppConfig{Schema: config.SystemSchema, MoneroEnabled: true},
		ContentFocused: true,
		Status: &statusSnapshot{
			Services: map[string]app.Observation[bool]{
				"monerod": {Value: true, ObservedAt: time.Now()},
			},
			Monero: app.Observation[monero.Info]{
				Value: monero.Info{
					Height:        3_000_000,
					TargetHeight:  3_400_000,
					Synchronized:  false,
					OutgoingPeers: 8,
				},
				ObservedAt: time.Now(),
			},
		},
	}

	detail := NewMoneroDetailScreen(ctx)
	detailView := ansi.Strip(detail.View(76, 30))
	if !strings.Contains(detailView, "Syncing") || !strings.Contains(detailView, "█") {
		t.Fatalf("MoneroDetailScreen missing thick solid sync progress bar:\n%s", detailView)
	}

	host := strings.Repeat("a", 56) + ".onion"
	ctx.ReadMoneroWallet = func() monero.ConnectionInfo {
		return monero.ConnectionInfo{OnionHost: host, Port: 18089, Username: "vpn", Password: "secret"}
	}
	wallet := NewMoneroWalletScreen(ctx)
	_, _ = wallet.HandleMsg(wallet.Init()())

	// Pressing 'c' and 'p' trigger OSC 52 copy + toast batch.
	_, cmd := wallet.HandleKey("c", tea.KeyPressMsg{Code: 'c'})
	if cmd == nil {
		t.Fatal("pressing c on MoneroWalletScreen did not emit clipboard copy cmd")
	}
	_, passCmd := wallet.HandleKey("p", tea.KeyPressMsg{Code: 'p'})
	if passCmd == nil {
		t.Fatal("pressing p on MoneroWalletScreen did not emit clipboard copy cmd")
	}
	if got := wallet.buttons(); len(got) != 2 || got[0] != "Show Password" || got[1] != "Refresh" {
		t.Fatalf("expected 2 bottom buttons [Show Password Refresh], got %v", got)
	}
	hits := &hitMap{}
	ctx.Hits = hits
	view := ansi.Strip(wallet.View(76, 30))
	ctx.Hits = nil
	if !strings.Contains(view, "Copy Onion") || !strings.Contains(view, "Copy Password") {
		t.Fatalf("MoneroWalletScreen missing inline copy chips:\n%s", view)
	}
	var foundOnionChip, foundPassChip bool
	for _, h := range hits.regions {
		if h.Kind == hitCardButton && h.Idx == walletChipCopyOnion {
			foundOnionChip = true
		}
		if h.Kind == hitCardButton && h.Idx == walletChipCopyPassword {
			foundPassChip = true
		}
	}
	if !foundOnionChip || !foundPassChip {
		t.Fatalf("expected clickable card copy chips, foundOnion=%v foundPass=%v", foundOnionChip, foundPassChip)
	}
}

func TestTopTabBarSettingsAccountsAndSSHAuthCard(t *testing.T) {
	theme.Init(true)
	cfg := &config.AppConfig{Schema: config.SystemSchema}
	prefs := config.DefaultPreferences()
	m := NewModel(cfg, prefs, &RuntimeState{SSHPasswordAuthKnown: true}, "0.8.0")
	m.previewMode = true
	m.width, m.height = 104, 34
	m.screenCtx.AccountAccess = &accountScreenAccess{}
	m.screenCtx.Status = &statusSnapshot{
		Services: map[string]app.Observation[bool]{
			"tor": {Value: true, ObservedAt: time.Now()},
		},
	}

	// Top bar shows section home tab + right-aligned toast, while SystemHomeScreen
	// renders the app title, version, and live node status badge.
	statusUpdate(&m, toastMsg{Text: "Copied onion host"})
	view := ansi.Strip(m.View().Content)
	lines := strings.Split(view, "\n")
	if len(lines) < 5 {
		t.Fatalf("unexpected short view:\n%s", view)
	}
	topBar := lines[1]
	if !strings.Contains(topBar, "System") || !strings.Contains(topBar, "Copied onion host") {
		t.Fatalf("top bar should hold System tab and toast, got: %q", topBar)
	}
	if strings.Contains(topBar, "Virtual Private Node") {
		t.Fatalf("app title should live in SystemHomeScreen, not top bar: %q", topBar)
	}
	if !strings.Contains(view, "Virtual Private Node") || !strings.Contains(view, "v0.8.0") || !strings.Contains(view, "Online") {
		t.Fatalf("SystemHomeScreen missing title/version/status badge:\n%s", view)
	}

	// Settings opens Accounts as a child tab (Parent: tabSettings) and closing
	// Settings closes Accounts as well.
	settings := &SettingsScreen{ctx: m.screenCtx}
	openSettings := openTabMsg{Kind: tabSettings, Label: "Settings", Screen: settings}
	statusUpdate(&m, openSettings)
	if m.activeTab != 1 {
		t.Fatalf("expected Settings on tab 1, got %d", m.activeTab)
	}
	cmd := statusUpdate(&m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("Enter on Settings button 0 (Accounts) did not open Accounts")
	}
	opened, ok := cmd().(openTabMsg)
	if !ok || opened.Kind != tabAccounts || opened.Parent != tabSettings {
		t.Fatalf("expected Accounts child of Settings, got %+v", opened)
	}
	statusUpdate(&m, opened)
	if len(m.tabs) != 2 {
		t.Fatalf("expected 2 open tabs (Settings, Accounts), got %d", len(m.tabs))
	}
	next, _ := m.closeTab(1) // close Settings
	m = next.(Model)
	if len(m.tabs) != 0 {
		t.Fatalf("closing Settings should close child Accounts tab, left %d tabs", len(m.tabs))
	}

	// SSHKeysScreen renders the interactive Authentication card with clickable
	// Password Auth & Change Password chips, a rounded Charm table for keys,
	// and 2 bottom buttons (Add Key, Account information).
	ctx, _ := sshScreenContext(t)
	a, _ := app.ParseSSHKey(screenKeyA + " laptop")
	ssh := NewSSHKeysScreen(ctx)
	ssh.loaded = true
	ssh.keys = []app.SSHKey{a}
	hits := &hitMap{}
	ctx.Hits = hits
	sshView := ansi.Strip(ssh.View(76, 30))
	ctx.Hits = nil
	if !strings.Contains(sshView, "Authentication") || !strings.Contains(sshView, "Password Auth") || !strings.Contains(sshView, "Change Password") {
		t.Fatalf("SSHKeysScreen missing Authentication card chips:\n%s", sshView)
	}
	if !strings.Contains(sshView, "Add Key") || !strings.Contains(sshView, "Account information") {
		t.Fatalf("SSHKeysScreen missing bottom buttons:\n%s", sshView)
	}
	if !strings.Contains(sshView, "laptop") || !strings.Contains(sshView, "├") {
		t.Fatalf("SSHKeysScreen missing Charm table output:\n%s", sshView)
	}
	var cardChips, bottomBtns, rowHits int
	for _, h := range hits.regions {
		switch h.Kind {
		case hitCardButton:
			cardChips++
		case hitButton:
			bottomBtns++
		case hitListRow:
			rowHits++
		}
	}
	if cardChips != 2 || bottomBtns != 2 || rowHits == 0 {
		t.Fatalf("SSHKeysScreen hit counts got cardChips=%d bottomBtns=%d rowHits=%d, want 2, 2, >0", cardChips, bottomBtns, rowHits)
	}
}

func extractToastFromBatch(t *testing.T, cmd tea.Cmd) (string, int) {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected non-nil clipboard cmd")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatalf("expected tea.BatchMsg, got %T", cmd())
	}
	var toast string
	nonToast := 0
	for _, c := range batch {
		if c == nil {
			continue
		}
		if tm, ok := c().(toastMsg); ok {
			toast = tm.Text
		} else {
			nonToast++
		}
	}
	return toast, nonToast
}

func TestCopyToClipboardOSC52AndTrimming(t *testing.T) {
	if cmd := copyToClipboardCmd("empty", ""); cmd != nil {
		t.Fatal("empty clipboard copy should return nil")
	}

	toast, nonToast := extractToastFromBatch(t, copyToClipboardCmd("onion host", "abc.onion"))
	if nonToast != 1 || toast != "Sent onion host (OSC 52)" {
		t.Fatalf("short copy got toast=%q nonToast=%d, want %q and 1", toast, nonToast, "Sent onion host (OSC 52)")
	}

	// Build a multi-line journal larger than maxOSC52RawBytes.
	var lines []string
	for i := range 1200 {
		lines = append(lines, fmt.Sprintf("Dec 28 12:00:%02d node tor[1]: line %04d %s", i%60, i, strings.Repeat("x", 60)))
	}
	bigLog := strings.Join(lines, "\n")
	if len(bigLog) <= maxOSC52RawBytes {
		t.Fatalf("fixture should exceed %d bytes, got %d", maxOSC52RawBytes, len(bigLog))
	}
	trimmed, kept, wasTrimmed := trimForOSC52(bigLog)
	if !wasTrimmed {
		t.Fatal("expected large log to be trimmed")
	}
	if len(trimmed) > maxOSC52RawBytes {
		t.Fatalf("trimmed payload exceeds limit: %d > %d", len(trimmed), maxOSC52RawBytes)
	}
	if !strings.HasPrefix(trimmed, "Dec 28 ") {
		t.Fatalf("trimmed payload started mid-line: %q", trimmed[:min(40, len(trimmed))])
	}
	if !strings.HasSuffix(trimmed, lines[len(lines)-1]) {
		t.Fatal("trimmed payload did not preserve newest log line")
	}
	if gotLines := strings.Count(trimmed, "\n") + 1; gotLines != kept {
		t.Fatalf("kept line count mismatch: got %d, want %d", kept, gotLines)
	}

	toast, nonToast = extractToastFromBatch(t, copyToClipboardCmd("logs", bigLog))
	wantToast := fmt.Sprintf("Sent last %d lines (OSC 52)", kept)
	if nonToast != 1 || toast != wantToast {
		t.Fatalf("trimmed copy got toast=%q nonToast=%d, want %q and 1", toast, nonToast, wantToast)
	}

	// Oversized single line with multi-byte UTF-8 stays valid UTF-8.
	giantUTF8 := strings.Repeat("é", maxOSC52RawBytes)
	trimmedUTF8, keptUTF8, wasTrimmedUTF8 := trimForOSC52(giantUTF8)
	if !wasTrimmedUTF8 || keptUTF8 != 1 || len(trimmedUTF8) > maxOSC52RawBytes || !utf8.ValidString(trimmedUTF8) {
		t.Fatalf("oversized UTF-8 line trim invalid: trimmed=%v kept=%d len=%d valid=%v",
			wasTrimmedUTF8, keptUTF8, len(trimmedUTF8), utf8.ValidString(trimmedUTF8))
	}
	toast, _ = extractToastFromBatch(t, copyToClipboardCmd("logs", giantUTF8))
	if toast != "Sent tail (OSC 52)" {
		t.Fatalf("single-line trimmed toast got %q, want %q", toast, "Sent tail (OSC 52)")
	}

	// JournalScreen 'c' shortcut uses the compact "logs" label.
	ctx := &ScreenContext{ContentFocused: true}
	js := NewJournalScreen(ctx, "tor@default.service", nil)
	js.content = "line 1\nline 2"
	_, jCmd := js.HandleKey("c", tea.KeyPressMsg{Code: 'c'})
	jToast, _ := extractToastFromBatch(t, jCmd)
	if jToast != "Sent logs (OSC 52)" {
		t.Fatalf("journal copy toast got %q, want %q", jToast, "Sent logs (OSC 52)")
	}
}

func TestMouseCaptureToggleShortcutAndSettings(t *testing.T) {
	theme.Init(true)
	cfg := &config.AppConfig{Schema: config.SystemSchema}
	prefs := config.DefaultPreferences()
	m := NewModel(cfg, prefs, &RuntimeState{}, "0.9.1")
	m.previewMode = true
	m.width, m.height = 100, 34

	// Enabled by default.
	v := m.View()
	if v.MouseMode != tea.MouseModeCellMotion || v.OnMouse == nil {
		t.Fatalf("expected mouse capture enabled by default, mode=%v onMouse=%v", v.MouseMode, v.OnMouse != nil)
	}
	if strings.Contains(ansi.Strip(v.Content), "Mouse off") {
		t.Fatal("unexpected Mouse off indicator when mouse capture is enabled")
	}

	// Open SSHKeyAddScreen (which focuses its textinput) and press Ctrl+G.
	ctx, _ := sshScreenContext(t)
	ctx.MouseDisabled = m.screenCtx.MouseDisabled
	add := NewSSHKeyAddScreen(m.screenCtx)
	statusUpdate(&m, openTabMsg{Kind: tabSSHKeyAdd, Label: "Add Key", Screen: add})
	toastCmd := statusUpdate(&m, tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if toastCmd == nil {
		t.Fatal("Ctrl+G did not return toast cmd")
	}
	if m.prefs.Mouse || !m.screenCtx.MouseDisabled {
		t.Fatalf("Ctrl+G did not disable mouse capture: prefs.Mouse=%v ctx.MouseDisabled=%v", m.prefs.Mouse, m.screenCtx.MouseDisabled)
	}
	if add.keyInput.Value() != "" {
		t.Fatalf("Ctrl+G leaked into focused textinput: %q", add.keyInput.Value())
	}
	statusUpdate(&m, toastCmd())

	// View disables mouse reporting and suppresses OnMouse while off.
	v = m.View()
	if v.MouseMode != tea.MouseModeNone || v.OnMouse != nil {
		t.Fatalf("expected MouseModeNone and nil OnMouse when off, mode=%v onMouse=%v", v.MouseMode, v.OnMouse != nil)
	}
	// Initial width==0 loading view also respects mouse preference.
	zeroModel := m
	zeroModel.width = 0
	if zv := zeroModel.View(); zv.MouseMode != tea.MouseModeNone {
		t.Fatalf("loading view ignored disabled mouse preference: %v", zv.MouseMode)
	}

	// Clearing the transient toast reveals the subtle top-bar Mouse off pill.
	statusUpdate(&m, toastClearMsg{ID: m.toastID})
	topBar := strings.Split(ansi.Strip(m.View().Content), "\n")[1]
	if !strings.Contains(topBar, "Mouse off") {
		t.Fatalf("expected top-bar Mouse off indicator after toast cleared, got: %q", topBar)
	}

	// SettingsScreen renders all 3 cards cleanly even at minimum 74x22 pane size (59x18).
	settings := &SettingsScreen{ctx: m.screenCtx}
	statusUpdate(&m, openTabMsg{Kind: tabSettings, Label: "Settings", Screen: settings})
	compactView := ansi.Strip(settings.View(59, 18))
	for _, want := range []string{"Accounts", "Test Release", "Mouse Capture", "Disabled", "Enable Mouse"} {
		if !strings.Contains(compactView, want) {
			t.Fatalf("compact SettingsScreen missing %q:\n%s", want, compactView)
		}
	}

	// Toggle mouse back on via Settings button 2 (keyboard navigation works while mouse is off).
	statusUpdate(&m, tea.KeyPressMsg{Code: tea.KeyRight}) // 1 = Test release
	statusUpdate(&m, tea.KeyPressMsg{Code: tea.KeyRight}) // 2 = Enable Mouse
	toggleCmd := statusUpdate(&m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if toggleCmd == nil {
		t.Fatal("Enter on Enable Mouse button returned nil cmd")
	}
	statusUpdate(&m, toggleCmd())
	if !m.prefs.Mouse || m.screenCtx.MouseDisabled {
		t.Fatalf("Settings toggle did not re-enable mouse capture: prefs.Mouse=%v ctx.MouseDisabled=%v", m.prefs.Mouse, m.screenCtx.MouseDisabled)
	}
	v = m.View()
	if v.MouseMode != tea.MouseModeCellMotion || v.OnMouse == nil {
		t.Fatalf("expected MouseModeCellMotion restored, mode=%v onMouse=%v", v.MouseMode, v.OnMouse != nil)
	}
}

func TestSSHKeyCopyChipsAndBranding(t *testing.T) {
	theme.Init(true)
	ctx, _ := sshScreenContext(t)

	// 1. SSHKeyAddScreen uses ~/.ssh/vpn_key branding and exposes two clickable Copy chips.
	add := NewSSHKeyAddScreen(ctx)
	hits := &hitMap{}
	ctx.Hits = hits
	compactAdd := ansi.Strip(add.View(59, 18))
	ctx.Hits = nil
	if strings.Contains(compactAdd, "virtual-private-node") {
		t.Fatalf("stale virtual-private-node branding still rendered:\n%s", compactAdd)
	}
	for _, want := range []string{sshKeyGenCmd, sshKeyCatCmd, "Copy", "Public Key:"} {
		if !strings.Contains(compactAdd, want) {
			t.Fatalf("compact SSHKeyAddScreen missing %q:\n%s", want, compactAdd)
		}
	}
	var foundKeygenChip, foundCatChip bool
	for _, h := range hits.regions {
		if h.Kind == hitCardButton && h.Idx == sshAddChipCopyKeygen {
			foundKeygenChip = true
		}
		if h.Kind == hitCardButton && h.Idx == sshAddChipCopyCat {
			foundCatChip = true
		}
	}
	if !foundKeygenChip || !foundCatChip {
		t.Fatalf("expected both command copy chips, keygen=%v cat=%v", foundKeygenChip, foundCatChip)
	}

	// Clicking a chip while input is focused copies without blurring the input.
	_, cmd := add.HandleClick(hitRegion{Kind: hitCardButton, Idx: sshAddChipCopyKeygen})
	toast, _ := extractToastFromBatch(t, cmd)
	if toast != "Sent ssh-keygen cmd (OSC 52)" || add.focusZone != sshAddZoneInput {
		t.Fatalf("keygen chip click got toast=%q zone=%d", toast, add.focusZone)
	}
	_, cmd = add.HandleClick(hitRegion{Kind: hitCardButton, Idx: sshAddChipCopyCat})
	toast, _ = extractToastFromBatch(t, cmd)
	if toast != "Sent cat key cmd (OSC 52)" {
		t.Fatalf("cat chip click got toast=%q", toast)
	}

	// Pressing '1' while input is focused types into input, while '1'/'2' on buttons copy.
	add.HandleKey("1", tea.KeyPressMsg{Code: '1', Text: "1"})
	if add.keyInput.Value() != "1" {
		t.Fatalf("expected '1' to type into focused input, got %q", add.keyInput.Value())
	}
	add.HandleKey("tab", tea.KeyPressMsg{Code: tea.KeyTab})
	if btnView := ansi.Strip(add.View(76, 30)); !strings.Contains(btnView, "1 Copy") || !strings.Contains(btnView, "2 Copy") {
		t.Fatalf("expected numbered copy chips when buttons focused:\n%s", btnView)
	}
	_, cmd = add.HandleKey("1", tea.KeyPressMsg{Code: '1'})
	toast, _ = extractToastFromBatch(t, cmd)
	if toast != "Sent ssh-keygen cmd (OSC 52)" {
		t.Fatalf("key '1' on buttons got toast=%q", toast)
	}
	_, cmd = add.HandleKey("2", tea.KeyPressMsg{Code: '2'})
	toast, _ = extractToastFromBatch(t, cmd)
	if toast != "Sent cat key cmd (OSC 52)" {
		t.Fatalf("key '2' on buttons got toast=%q", toast)
	}

	// 2. SSHKeyDetailScreen exposes a clickable c Copy Fingerprint chip and help binding.
	parsed, err := app.ParseSSHKey(screenKeyA + " laptop")
	if err != nil {
		t.Fatal(err)
	}
	detail := NewSSHKeyDetailScreen(ctx, parsed)
	hits = &hitMap{}
	ctx.Hits = hits
	detailView := ansi.Strip(detail.View(76, 30))
	ctx.Hits = nil
	if !strings.Contains(detailView, "c Copy Fingerprint") {
		t.Fatalf("SSHKeyDetailScreen missing clickable Copy Fingerprint chip:\n%s", detailView)
	}
	foundFPChip := false
	for _, h := range hits.regions {
		if h.Kind == hitCardButton && h.Idx == sshDetailChipCopyFingerprint {
			foundFPChip = true
		}
	}
	if !foundFPChip {
		t.Fatal("SSHKeyDetailScreen did not register fingerprint copy chip hit region")
	}
	_, cmd = detail.HandleClick(hitRegion{Kind: hitCardButton, Idx: sshDetailChipCopyFingerprint})
	toast, _ = extractToastFromBatch(t, cmd)
	if toast != "Sent fingerprint (OSC 52)" {
		t.Fatalf("fingerprint chip click got toast=%q", toast)
	}
	hasCopyBind := false
	for _, b := range detail.HelpBindings() {
		if b.Help().Key == "c" {
			hasCopyBind = true
		}
	}
	if !hasCopyBind {
		t.Fatal("SSHKeyDetailScreen HelpBindings missing 'c' copy binding")
	}
}
