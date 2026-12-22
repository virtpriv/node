package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
)

func promiseFact(promise, answer, line string, details ...string) api.PromiseFact {
	return api.PromiseFact{ID: line, Promise: promise, Answer: answer, Line: line, Details: details}
}

// ownChange is a warning vpn can put back, by the named steps.
func ownChange(f api.PromiseFact, steps ...string) api.PromiseFact {
	for _, id := range steps {
		f.PutBack = append(f.PutBack, api.PutBackStep{ID: id, What: "do " + id})
	}
	return f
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
	lines := plainLines(promisesLines(status, 59))
	for _, hidden := range []string{"ssh unknown", "fixes second"} {
		if slices.Contains(lines, hidden) {
			t.Errorf("the card shows %q, a second line under its promise", hidden)
		}
	}
	if got := promisesLines(promisesStatus(promiseFact(api.PromiseSSH, api.FactHolds, "")), 59); len(got) != 0 {
		t.Fatalf("a card with no warning: %q", got)
	}
	// A warning sets the sidebar's dot, a read that never answered sets none.
	if !status.SystemWarning() || (&app.StatusSnapshot{}).SystemWarning() {
		t.Fatal("the sidebar's dot does not follow the warnings")
	}
}

// Put back is offered while a warning is a change of vpn's own, Check again
// whenever the card shows any warning (including does-not-hold so manual fixes
// can be rechecked immediately), and Details while a warning has more to show
// than its line. A warning the card does not show, behind another of its
// promise, is reached through Details too.
func TestPromisesCardButtons(t *testing.T) {
	bare := promiseFact(api.PromiseFixes, api.FactDoesNotHold, "bare")
	for _, tc := range []struct {
		name  string
		facts []api.PromiseFact
		want  []promiseBtn
	}{
		{"holds", []api.PromiseFact{promiseFact(api.PromiseSSH, api.FactHolds, "")}, nil},
		{"the line says it all", []api.PromiseFact{bare}, []promiseBtn{promiseBtnCheckAgain}},
		{"a finding", []api.PromiseFact{promiseFact(api.PromiseFixes, api.FactDoesNotHold, "found", "words")}, []promiseBtn{promiseBtnCheckAgain, promiseBtnDetails}},
		{"could not check", []api.PromiseFact{promiseFact(api.PromiseFixes, api.FactCannotTell, "unknown", "words")}, []promiseBtn{promiseBtnCheckAgain, promiseBtnDetails}},
		{"a second warning of one promise", []api.PromiseFact{bare, promiseFact(api.PromiseFixes, api.FactDoesNotHold, "bare too")}, []promiseBtn{promiseBtnCheckAgain, promiseBtnDetails}},
		{"vpn's own change", []api.PromiseFact{ownChange(bare, "a")}, []promiseBtn{promiseBtnPutBack, promiseBtnCheckAgain}},
		{"vpn's own change beside a fact not checked", []api.PromiseFact{ownChange(bare, "a"), promiseFact(api.PromiseSSH, api.FactCannotTell, "unknown", "words")},
			[]promiseBtn{promiseBtnPutBack, promiseBtnCheckAgain, promiseBtnDetails}},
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
		lines := plainLines(promisesLines(promisesStatus(facts...), 59))
		return lines[len(lines)-1]
	}
	if last(stands) == last(passing) || last(stands, passing) != last(passing) {
		t.Fatalf("sentences %q, %q and %q", last(stands), last(passing), last(stands, passing))
	}
	if got := promiseButtons(promisesStatus(stands)); !slices.Contains(got, promiseBtnCheckAgain) {
		t.Fatalf("buttons %v", got)
	}
}

// While Put back can help, the card names it before the other buttons. It
// names what Put back does for one change and for two, and counts them when
// there are more or when the names would not fit the card's line.
func TestPromisesCardNamesPutBackFirst(t *testing.T) {
	const room = 59
	found := promiseFact(api.PromiseFixes, api.FactDoesNotHold, "found", "words")
	passing := promiseFact(api.PromiseSSH, api.FactCannotTell, "passing", "words")
	last := func(facts ...api.PromiseFact) string {
		lines := plainLines(promisesLines(promisesStatus(facts...), room))
		return lines[len(lines)-1]
	}
	one, two, three := last(ownChange(found, "a")), last(ownChange(found, "a", "b")), last(ownChange(found, "a", "b", "c"))
	if one == last(found) || one != last(ownChange(found, "a"), passing) {
		t.Fatalf("sentences %q, %q and %q", one, last(found), last(ownChange(found, "a"), passing))
	}
	if one == two || two == three || !strings.Contains(two, "do a") || !strings.Contains(two, "do b") || strings.Contains(three, "do a") {
		t.Fatalf("sentences %q, %q and %q", one, two, three)
	}
	// The same step under two facts is one change.
	if got := last(ownChange(found, "a"), ownChange(passing, "a")); got != one {
		t.Fatalf("one step under two facts reads %q, want %q", got, one)
	}
	long := strings.Repeat("a long name ", 3)
	wide := last(ownChange(found, long, long+"too"))
	if strings.Contains(wide, long) || len([]rune(wide)) > room {
		t.Fatalf("a sentence too wide for the card: %q", wide)
	}
}

// Put back opens a confirmation modal before starting one job with the steps
// the card's warnings named, each once. A second press starts nothing while it
// runs. The answers in hand are older than the change from then on, and the
// facts are read again when it ends. An outcome vpn does not know is not worded
// as any other.
func TestPutBackStartsOneJobWithWhatTheCardNames(t *testing.T) {
	status := promisesStatus(
		ownChange(promiseFact(api.PromiseFixes, api.FactDoesNotHold, "fixes", "words"), "a", "b"),
		ownChange(promiseFact(api.PromiseSSH, api.FactCannotTell, "ssh"), "b", "c"),
		promiseFact(api.PromiseWayIn, api.FactDoesNotHold, "others", "words"))
	m, s := systemHomeFixture(t, status)
	fake := &fakeJobs{}
	m.screenCtx.Jobs = fake
	press(&m, tea.KeyDown)
	if cmd := press(&m, tea.KeyEnter); cmd != nil {
		t.Fatal("Put back started without confirmation")
	}
	spec := s.ActiveModal()
	if spec == nil || spec.FocusConfirm || spec.Danger {
		t.Fatalf("modal spec = %+v, want Cancel focused and non-danger", spec)
	}
	for _, want := range []string{"do a", "do b", "do c"} {
		if !strings.Contains(spec.Body, want) {
			t.Fatalf("modal body missing %q: %q", want, spec.Body)
		}
	}
	// Cancel closes the modal and starts nothing.
	if cmd := press(&m, tea.KeyEsc); cmd != nil || s.ActiveModal() != nil || s.putBackPending != nil {
		t.Fatalf("cancel left modal=%v pending=%v", s.ActiveModal(), s.putBackPending)
	}
	// Open again and confirm with 'y'.
	press(&m, tea.KeyEnter)
	request := press(&m, 'y')
	if request == nil {
		t.Fatal("confirmed Put back sent nothing")
	}
	if press(&m, tea.KeyEnter) != nil || s.ActiveModal() != nil || fake.calls != 0 {
		t.Fatal("a second press opened a modal or queued another request before the first was sent")
	}
	msg := request()
	watch := statusUpdate(&m, msg)
	if watch == nil || fake.calls != 1 || fake.kinds[0] != api.KindPutBack {
		t.Fatalf("started %d jobs of the kinds %v", fake.calls, fake.kinds)
	}
	if got := fake.params[0].(api.PutBackParams).Steps; !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("asked to put back %q", got)
	}
	if statusUpdate(&m, msg) != nil || press(&m, tea.KeyEnter) != nil || fake.calls != 1 {
		t.Fatal("a second job started while the first runs")
	}
	for _, binding := range s.HelpBindings() {
		if slices.Contains(binding.Keys(), "enter") {
			t.Fatal("the help bar offers a key that does nothing")
		}
	}
	if m.screenCtx.Status.Promises.Fresh() {
		t.Fatal("the answers from before the change still read as fresh")
	}
	fake.results <- app.JobUpdate{}
	if watch = statusUpdate(&m, watch()); watch == nil || s.putBackPending == nil || s.putBackResult != "" {
		t.Fatalf("a step's update left pending %v and the result %q", s.putBackPending, s.putBackResult)
	}
	cause := errors.New("the same words")
	fake.results <- done(app.JobUnconfirmed, cause)
	if statusUpdate(&m, watch()) == nil || s.putBackPending != nil || s.putBackResult == "" {
		t.Fatalf("the end left pending %v and the result %q, or asked no new read", s.putBackPending, s.putBackResult)
	}
	if slices.Contains(promiseButtons(m.screenCtx.Status), promiseBtnPutBack) {
		t.Fatal("the button still offers what the job already acted on")
	}
	completed := func(steps string) app.JobUpdate {
		u := done(app.JobCompleted, nil)
		u.Job.Result = []byte(`{"done":[` + steps + `]}`)
		return u
	}
	// A put back that failed after it wrote vpn's SSH file has switched
	// password login on all the same.
	failedAfter := func(steps string) app.JobUpdate {
		u := done(app.JobFailed, errors.New("it failed"))
		u.Job.Result = []byte(`{"done":[` + steps + `]}`)
		return u
	}
	results := map[string]bool{s.putBackResult: true}
	for _, u := range []app.JobUpdate{
		completed(``), completed(`"a"`), completed(`"` + api.PutBackSSHFile + `"`), done(app.JobNotStarted, cause), done(app.JobFailed, errors.New("it failed")),
		failedAfter(`"` + api.PutBackSSHFile + `"`),
	} {
		other := NewSystemHomeScreen(m.screenCtx)
		other.applyPutBackResult(u)
		results[other.putBackResult] = true
	}
	if len(results) != 7 {
		t.Fatalf("two outcomes read the same: %v", results)
	}
}

// A read can add Put back to the card under a focus that stood on another
// button, and take that button away. The focus stays on its button or goes
// to one that writes nothing, and never slides onto Put back. Enter never
// opens or starts a put back the owner did not move to.
func TestCardFocusNeverSlidesOntoPutBack(t *testing.T) {
	unknown := promiseFact(api.PromiseSSH, api.FactCannotTell, "unknown", "words")
	own := ownChange(promiseFact(api.PromiseFixes, api.FactDoesNotHold, "found"), "a")
	m, s := systemHomeFixture(t, promisesStatus(unknown))
	fake := &fakeJobs{}
	m.screenCtx.Jobs = fake
	press(&m, tea.KeyDown)
	// The focus is on Check again. The next read offers Put back before it.
	m.screenCtx.Status = promisesStatus(unknown, own)
	if msg := press(&m, tea.KeyEnter)(); msg != (refreshPromisesMsg{}) {
		t.Fatalf("Enter on Check again sent %T after Put back joined the row", msg)
	}
	// Move focus to Details, then drop Details so only Put back and Check again remain:
	// focus falls back to Check again, never Put back.
	press(&m, tea.KeyRight)
	if open, ok := press(&m, tea.KeyEnter)().(openTabMsg); !ok || open.Kind != tabPromiseDetails {
		t.Fatalf("Enter sent %+v, want Details", open)
	}
	m.screenCtx.Status = promisesStatus(own)
	if s.zone() != sysHomeZoneCard {
		t.Fatal("focus left the card while Check again is still available")
	}
	if msg := press(&m, tea.KeyEnter)(); msg != (refreshPromisesMsg{}) || s.ActiveModal() != nil {
		t.Fatalf("Enter after Details disappeared sent %T (modal=%v), want Check again", msg, s.ActiveModal())
	}
	// Card with only Put back (defensive unit check on cardButton): focus leaves the card.
	if _, ok := s.cardButton([]promiseBtn{promiseBtnPutBack}); ok {
		t.Fatal("cardButton fell back onto Put back")
	}
	// Moving left to Put back is the owner's own choice: Enter opens confirmation, 'y' starts it.
	press(&m, tea.KeyLeft)
	if cmd := press(&m, tea.KeyEnter); cmd != nil || s.ActiveModal() == nil {
		t.Fatalf("Enter on Put back did not open confirmation modal (cmd=%v, modal=%v)", cmd, s.ActiveModal())
	}
	if cmd := press(&m, 'y'); cmd == nil || s.putBackPending == nil {
		t.Fatal("Put back did not start after confirming")
	}
}

// Put back's confirmation modal warns before rewriting vpn's SSH settings (which
// turns SSH password login back on) and runs only the steps shown in the modal
// even if a background promise poll adds another step before the owner confirms.
func TestPutBackConfirmWarnsOnSSHAndSnapshotsSteps(t *testing.T) {
	sshOwn := ownChange(promiseFact(api.PromiseSSH, api.FactDoesNotHold, "ssh changed", "words"), api.PutBackSSHFile)
	m, s := systemHomeFixture(t, promisesStatus(sshOwn))
	fake := &fakeJobs{}
	m.screenCtx.Jobs = fake

	press(&m, tea.KeyDown)
	press(&m, tea.KeyEnter)
	spec := s.ActiveModal()
	if spec == nil || !spec.Danger || !strings.Contains(spec.Body, "SSH password login back on") {
		t.Fatalf("SSH put-back modal = %+v, want Danger=true and password-login warning", spec)
	}

	// Background refresh adds a second repair while the modal is open.
	m.screenCtx.Status = promisesStatus(sshOwn, ownChange(promiseFact(api.PromiseFixes, api.FactDoesNotHold, "apt"), "apt-files"))
	// Move focus from Cancel to Put back and confirm with Enter.
	press(&m, tea.KeyRight)
	req := press(&m, tea.KeyEnter)
	if req == nil {
		t.Fatal("Enter on Confirm did not start Put back")
	}
	statusUpdate(&m, req())
	if fake.calls != 1 {
		t.Fatalf("started %d jobs, want 1", fake.calls)
	}
	if got := fake.params[0].(api.PutBackParams).Steps; !slices.Equal(got, []string{api.PutBackSSHFile}) {
		t.Fatalf("confirmed steps %q, want only snapshotted [%s]", got, api.PutBackSSHFile)
	}
}

// PromiseDetailsScreen shows when the promises were last checked, along with
// stale and in-flight checking states.
func TestPromiseDetailsShowsLastCheckTimestamp(t *testing.T) {
	when := time.Date(2026, 12, 21, 15, 4, 0, 0, time.UTC)

	check := func(name string, ctx *ScreenContext, want string) {
		t.Helper()
		scr := &PromiseDetailsScreen{ctx: ctx}
		out := ansi.Strip(scr.View(80, 24))
		if !strings.Contains(out, want) {
			t.Errorf("%s: view did not contain %q\n%s", name, want, out)
		}
	}

	check("unknown idle", &ScreenContext{Status: &app.StatusSnapshot{}}, "No check completed yet")
	check("unknown checking", &ScreenContext{Status: &app.StatusSnapshot{}, PromisesAsking: true}, "Checking security and configuration promises...")

	fresh := &app.StatusSnapshot{
		Promises: app.Observation[api.PromiseFacts]{
			Value:      api.PromiseFacts{Facts: []api.PromiseFact{promiseFact(api.PromiseSSH, api.FactDoesNotHold, "bad", "detail")}},
			ObservedAt: when,
		},
	}
	check("fresh", &ScreenContext{Status: fresh}, "Last checked 2026-12-21 15:04 UTC")

	stale := &app.StatusSnapshot{
		Promises: app.Observation[api.PromiseFacts]{
			Value:      fresh.Promises.Value,
			ObservedAt: when,
			Err:        errors.New("vpnd offline"),
		},
	}
	check("stale", &ScreenContext{Status: stale}, "Last checked 2026-12-21 15:04 UTC (stale)")
	check("stale checking", &ScreenContext{Status: stale, PromisesAsking: true}, "Last checked 2026-12-21 15:04 UTC (stale) — checking...")
}

// A TUI opened while a Put back runs watches it. A finished one is not put
// on the screen again: the card says what stands now.
func TestARunningPutBackIsRestoredAtStart(t *testing.T) {
	m, s := systemHomeFixture(t, promisesStatus())
	fake := &fakeJobs{}
	m.screenCtx.Jobs = fake
	running := api.Job{ID: "j1", Kind: api.KindPutBack, State: api.JobStarted}
	if cmd := m.restoreSystemJobs(restoredJobsMsg{jobs: map[string]api.Job{api.KindPutBack: running}}); cmd == nil || s.putBackPending == nil || !slices.Equal(fake.watched, []string{"j1"}) {
		t.Fatalf("a running job left pending %v and watched %v", s.putBackPending, fake.watched)
	}
	_, s = systemHomeFixture(t, promisesStatus())
	failed := api.Job{ID: "j2", Kind: api.KindPutBack, State: api.JobFailed, Error: "it failed"}
	m.sectionScreens[secSystem] = s
	m.restoreSystemJobs(restoredJobsMsg{jobs: map[string]api.Job{api.KindPutBack: failed}})
	if s.putBackPending != nil || s.putBackResult != "" {
		t.Fatalf("a finished job is back on the screen: %q", s.putBackResult)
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

// Down goes the screen's way: Services, the card's buttons, then the bottom
// row. Up goes back the same way. A card that goes away under the focus
// leaves it on Services.
func TestSystemKeysReachTheCardsButtons(t *testing.T) {
	warning := promisesStatus(promiseFact(api.PromiseSSH, api.FactCannotTell, "unknown", "words"))
	m, s := systemHomeFixture(t, warning)
	var zones []int
	for _, k := range []rune{tea.KeyDown, tea.KeyDown, tea.KeyUp, tea.KeyUp} {
		press(&m, k)
		zones = append(zones, s.focusZone)
	}
	if !slices.Equal(zones, []int{sysHomeZoneCard, sysHomeZoneButtons, sysHomeZoneCard, sysHomeZoneServices}) {
		t.Fatalf("zones %v", zones)
	}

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
	// is on Services.
	m.screenCtx.Status = promisesStatus(promiseFact(api.PromiseSSH, api.FactHolds, ""))
	if s.zone() != sysHomeZoneServices {
		t.Fatalf("the focus stayed on a card that is gone: zone %d", s.zone())
	}
	press(&m, tea.KeyDown)
	if s.focusZone != sysHomeZoneButtons {
		t.Fatalf("down without a card did not reach Buttons, got zone %d", s.focusZone)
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
