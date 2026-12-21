package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/monero"
)

func TestMoneroHomeShowsInstallOrStatusDirectly(t *testing.T) {
	ctx := &ScreenContext{Cfg: config.Default(), State: &RuntimeState{}, ContentFocused: true}
	home := NewMoneroHomeScreen(ctx)

	if view := ansi.Strip(home.View(67, 31)); !strings.Contains(view, "Monero") || !strings.Contains(view, "Not installed") || !strings.Contains(view, "Install Monero") {
		t.Fatalf("disabled view missing expected install prompt:\n%s", view)
	}

	ctx.Cfg.MoneroEnabled = true
	if view := ansi.Strip(home.View(67, 31)); !strings.Contains(view, "Monero") || !strings.Contains(view, "Wallet Connection") {
		t.Fatalf("enabled view missing expected status screen:\n%s", view)
	}
	_, cmd := home.HandleKey("enter", tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter on Wallet Connection returned no command")
	}
	msg, ok := cmd().(openTabMsg)
	if !ok || msg.Kind != tabMoneroWallet {
		t.Fatalf("got %#v, want tabMoneroWallet", msg)
	}
}

func TestMoneroInstallStartsJobAndCompletes(t *testing.T) {
	fake := &fakeJobs{}
	ctx := &ScreenContext{Cfg: config.Default(), Jobs: fake, State: &RuntimeState{}, ContentFocused: true}
	screen := NewMoneroInstallScreen(ctx)

	// Default focus is Proceed; pressing Enter starts the monero-install job.
	_, cmd := screen.HandleKey("enter", tea.KeyPressMsg{Code: tea.KeyEnter})
	if fake.calls != 1 || fake.kinds[0] != api.KindMoneroInstall {
		t.Fatalf("expected monero-install job start, got calls=%d kinds=%v", fake.calls, fake.kinds)
	}
	fake.results <- app.JobUpdate{
		Job:     api.Job{ID: "j1", Kind: api.KindMoneroInstall, State: api.JobDone, Steps: []string{"Getting Monero", "Starting Monero"}, StepNumber: 2},
		Outcome: app.JobCompleted,
		Final:   true,
	}
	if cmd == nil {
		t.Fatal("expected watch command")
	}
	_, _ = screen.HandleMsg(cmd())
	if !screen.done || !ctx.Cfg.MoneroEnabled {
		t.Fatalf("install completion did not enable Monero: done=%v enabled=%v", screen.done, ctx.Cfg.MoneroEnabled)
	}
	view := ansi.Strip(screen.View(67, 31))
	if !strings.Contains(view, "Monero installed and started.") {
		t.Fatalf("missing completion banner:\n%s", view)
	}
}

func TestMoneroWalletScreenMasksAndRevealsPassword(t *testing.T) {
	ctx := &ScreenContext{Cfg: &config.AppConfig{Schema: config.SystemSchema, MoneroEnabled: true}, ContentFocused: true}
	s := NewMoneroWalletScreen(ctx)
	host := strings.Repeat("b", 56) + ".onion"
	s.readInfo = func() monero.ConnectionInfo {
		return monero.ConnectionInfo{OnionHost: host, Username: "vpn", Password: "supersecretpassword", Port: 18089}
	}
	_, _ = s.HandleMsg(s.Init()())

	masked := ansi.Strip(s.View(67, 31))
	if !strings.Contains(masked, host) || !strings.Contains(masked, "18089") || strings.Contains(masked, "supersecretpassword") {
		t.Fatalf("masked view leaked password or missed host:\n%s", masked)
	}
	// Press Enter on Show Password (button 0).
	_, _ = s.HandleKey("enter", tea.KeyPressMsg{Code: tea.KeyEnter})
	revealed := ansi.Strip(s.View(67, 31))
	if !strings.Contains(revealed, "supersecretpassword") {
		t.Fatalf("revealed view did not show password:\n%s", revealed)
	}
}
