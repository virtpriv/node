package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
)

func promiseFact(promise, answer, line string, details ...string) api.PromiseFact {
	return api.PromiseFact{ID: line, Promise: promise, Answer: answer, Line: line, Details: details}
}

func promisesStatus(facts ...api.PromiseFact) *app.StatusSnapshot {
	return &app.StatusSnapshot{
		Services: map[string]app.Observation[bool]{"tor": freshStatus(true)},
		Promises: freshStatus(api.PromiseFacts{Facts: facts}),
	}
}

func plainLines(lines []string) []string {
	plain := make([]string, len(lines))
	for i, l := range lines {
		plain[i] = strings.TrimSpace(ansi.Strip(l))
	}
	return plain
}

// The card shows one fact a promise: the first that does not hold, before
// one vpn could not check. No warning means no card.
func TestPromisesCardShowsOneFactAPromise(t *testing.T) {
	status := promisesStatus(
		promiseFact(api.PromiseWayIn, api.FactHolds, ""),
		promiseFact(api.PromiseSSH, api.FactCannotTell, "ssh unknown", "words"),
		promiseFact(api.PromiseSSH, api.FactDoesNotHold, "ssh found", "words"),
		promiseFact(api.PromiseFixes, api.FactDoesNotHold, "fixes found", "words"),
		promiseFact(api.PromiseFixes, api.FactDoesNotHold, "fixes second", "words"),
		promiseFact(api.PromiseOnlySSH, api.FactCannotTell, "only unknown"),
	)
	warnings := app.PromiseWarnings(status.Promises.Value)
	for promise, want := range map[string]string{api.PromiseSSH: "ssh found", api.PromiseFixes: "fixes found", api.PromiseOnlySSH: "only unknown", api.PromiseWayIn: ""} {
		if got, _ := promiseLine(warnings, promise); got.Line != want {
			t.Errorf("%s shows %q, want %q", promise, got.Line, want)
		}
	}
	lines := plainLines(promisesLines(status))
	for _, hidden := range []string{"ssh unknown", "fixes second"} {
		if slices.Contains(lines, hidden) {
			t.Errorf("the card shows %q, a second line under its promise", hidden)
		}
	}
	if got := promisesLines(promisesStatus(promiseFact(api.PromiseSSH, api.FactHolds, ""))); len(got) != 0 {
		t.Fatalf("a card with no warning: %q", got)
	}
	// A warning sets the sidebar's dot, a read that never answered sets none.
	if !status.SystemWarning() || (&app.StatusSnapshot{}).SystemWarning() {
		t.Fatal("the sidebar's dot does not follow the warnings")
	}
}

// Check again is offered while a fact could not be checked, Details while a
// warning has more to show than its line. A warning the card does not show,
// behind another of its promise, is reached through Details too.
func TestPromisesCardButtons(t *testing.T) {
	bare := promiseFact(api.PromiseFixes, api.FactDoesNotHold, "bare")
	for _, tc := range []struct {
		name  string
		facts []api.PromiseFact
		want  []promiseBtn
	}{
		{"holds", []api.PromiseFact{promiseFact(api.PromiseSSH, api.FactHolds, "")}, nil},
		{"the line says it all", []api.PromiseFact{bare}, nil},
		{"a finding", []api.PromiseFact{promiseFact(api.PromiseFixes, api.FactDoesNotHold, "found", "words")}, []promiseBtn{promiseBtnDetails}},
		{"could not check", []api.PromiseFact{promiseFact(api.PromiseFixes, api.FactCannotTell, "unknown", "words")}, []promiseBtn{promiseBtnCheckAgain, promiseBtnDetails}},
		{"a second warning of one promise", []api.PromiseFact{bare, promiseFact(api.PromiseFixes, api.FactDoesNotHold, "bare too")}, []promiseBtn{promiseBtnDetails}},
	} {
		if got := promiseButtons(promisesStatus(tc.facts...)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: buttons %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The card names Check again only while asking again can change an answer.
// One that stands until someone acts names Details, and keeps the button for
// after.
func TestPromisesCardNamesTheButtonThatHelps(t *testing.T) {
	stands := promiseFact(api.PromiseSSH, api.FactCannotTell, "stands", "words")
	stands.Stands = true
	passing := promiseFact(api.PromiseFixes, api.FactCannotTell, "passing", "words")
	last := func(facts ...api.PromiseFact) string {
		lines := plainLines(promisesLines(promisesStatus(facts...)))
		return lines[len(lines)-1]
	}
	if last(stands) == last(passing) || last(stands, passing) != last(passing) {
		t.Fatalf("sentences %q, %q and %q", last(stands), last(passing), last(stands, passing))
	}
	if got := promiseButtons(promisesStatus(stands)); !slices.Contains(got, promiseBtnCheckAgain) {
		t.Fatalf("buttons %v", got)
	}
}

func systemHomeFixture(t *testing.T, status *app.StatusSnapshot) (Model, *SystemHomeScreen) {
	t.Helper()
	m, _ := statusModelFixture(t)
	m.nav.ActiveItem = secSystem
	m.focusContent()
	m.screenCtx.Status = status
	s := NewSystemHomeScreen(m.screenCtx)
	m.sectionScreens[secSystem] = s
	return m, s
}

func press(m *Model, code rune) tea.Cmd {
	return statusUpdate(m, tea.KeyPressMsg{Code: code})
}

// Down goes the screen's way: the top row, Services, then the card's
// buttons. Up goes back the same way. A card that goes away under the focus
// leaves it on the top row.
func TestSystemKeysReachTheCardsButtons(t *testing.T) {
	warning := promisesStatus(promiseFact(api.PromiseSSH, api.FactCannotTell, "unknown", "words"))
	m, s := systemHomeFixture(t, warning)
	var zones []int
	for _, k := range []rune{tea.KeyDown, tea.KeyDown, tea.KeyUp, tea.KeyUp} {
		press(&m, k)
		zones = append(zones, s.focusZone)
	}
	if !slices.Equal(zones, []int{sysHomeZoneServices, sysHomeZoneCard, sysHomeZoneServices, sysHomeZoneButtons}) {
		t.Fatalf("zones %v", zones)
	}

	press(&m, tea.KeyDown)
	press(&m, tea.KeyDown)
	if msg := press(&m, tea.KeyEnter)(); msg != (refreshPromisesMsg{}) {
		t.Fatalf("Check again sent %T", msg)
	}
	press(&m, tea.KeyRight)
	open, ok := press(&m, tea.KeyEnter)().(openTabMsg)
	if _, details := open.Screen.(*PromiseDetailsScreen); !ok || !details || open.Kind != tabPromiseDetails {
		t.Fatalf("Details opened %+v", open)
	}

	// The next read holds. The card and its buttons are gone, and the focus
	// is on the top row.
	m.screenCtx.Status = promisesStatus(promiseFact(api.PromiseSSH, api.FactHolds, ""))
	if s.zone() != sysHomeZoneButtons {
		t.Fatalf("the focus stayed on a card that is gone: zone %d", s.zone())
	}
	press(&m, tea.KeyDown)
	press(&m, tea.KeyDown)
	if s.focusZone != sysHomeZoneServices {
		t.Fatalf("down without a card left Services for zone %d", s.focusZone)
	}
}

// One read of the promise facts runs at a time. A read that began before a
// change ended is not shown, and a failed read keeps the last answer with
// its time.
func TestPromisesReadGate(t *testing.T) {
	m, reader := statusModelFixture(t)
	reader.promises = make(chan app.Observation[api.PromiseFacts], 4)
	first := statusUpdate(&m, refreshPromisesMsg{})
	if first == nil || !m.screenCtx.PromisesAsking {
		t.Fatal("the read did not start")
	}
	if statusUpdate(&m, refreshPromisesMsg{}) != nil {
		t.Fatal("a second read started beside the first")
	}
	answer := freshStatus(api.PromiseFacts{Restart: api.Restart{Late: true}})
	reader.promises <- answer
	// The second ask is kept as one read after the first.
	second := statusUpdate(&m, first())
	if second == nil || !m.screenCtx.Status.Promises.Value.Restart.Late {
		t.Fatalf("answer not shown or the waiting ask dropped: %+v", m.screenCtx.Status)
	}
	// The minute's read of services, disk and memory keeps the answer.
	call, done := startStatusCommand(t, statusUpdate(&m, refreshStatusMsg{}), reader)
	call.result <- diskStatus(1)
	statusUpdate(&m, <-done)
	if !m.screenCtx.Status.Promises.Value.Restart.Late {
		t.Fatal("a status read dropped the promise facts")
	}

	// A change ends while the second read runs: its answer is from before.
	m.invalidateHostStatus(errors.New("a change"))
	reader.promises <- freshStatus(api.PromiseFacts{})
	third := statusUpdate(&m, second())
	if third == nil || !m.screenCtx.Status.Promises.Value.Restart.Late || m.screenCtx.Status.Promises.Fresh() {
		t.Fatalf("a read from before the change was shown: %+v", m.screenCtx.Status.Promises)
	}

	// A failed read keeps the last answer and its time.
	reader.promises <- app.Observation[api.PromiseFacts]{Err: errors.New("no answer from vpnd")}
	if statusUpdate(&m, third()) != nil || m.screenCtx.PromisesAsking {
		t.Fatal("the read did not end")
	}
	if p := m.screenCtx.Status.Promises; !p.Value.Restart.Late || !p.ObservedAt.Equal(answer.ObservedAt) || p.Fresh() {
		t.Fatalf("a failed read lost the last answer: %+v", p)
	}
}
