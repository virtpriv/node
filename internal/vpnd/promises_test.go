package vpnd

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/logger"
)

func standInWatch(t *testing.T, w host.Watch) {
	t.Helper()
	oldWatch, oldSeen := watchFacts, seenFile
	watchFacts = func(time.Duration) host.Watch { return w }
	// macOS keeps its temporary folders behind a link, which the writer of
	// the seen file refuses.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seenFile = filepath.Join(dir, "run", "seen.json")
	t.Cleanup(func() { watchFacts, seenFile = oldWatch, oldSeen })
	last.began = time.Time{}
}

// The read hands every fact to the TUI in the API's own words. Each answer
// and promise is one the TUI knows, and an answer that is not "holds" has
// its line. Parameters are refused.
func TestReadPromiseFactsAnswer(t *testing.T) {
	since := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	standInWatch(t, host.Watch{
		Facts: []host.FactAnswer{
			{ID: "a", Name: "a holds", Promise: host.PromiseFixes, Answer: host.Holds},
			{ID: "b", Name: "b fails", Promise: host.PromiseSSH, Answer: host.DoesNotHold, Line: "line b", Details: []string{"one", "two"}, Err: errors.New("one\n\ntwo"),
				PutBack: []host.Repair{{ID: "x", What: "do x"}, {ID: "y", What: "do y"}}},
			{ID: "c", Name: "c unknown", Promise: host.PromiseOnlySSH, Answer: host.CannotTell, Line: "line c", Details: []string{"three"}, Stands: true, Err: errors.New("three")},
			{ID: host.FactNightlyRan, Name: "d", Promise: host.PromiseWayIn, Answer: host.DoesNotHold, Line: "line d", Err: errors.New("bare")},
			{ID: host.FactRestartDone, Name: "e", Promise: host.PromiseFixes, Answer: host.Holds},
		},
		Restart: host.Restart{Late: true, Automatic: since},
	})
	if _, err := readPromiseFacts(nil, json.RawMessage(`{"fact":"a"}`)); !errors.Is(err, errNothingChanged) {
		t.Fatalf("parameters were not refused: %v", err)
	}
	result, err := readPromiseFacts(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := result.(api.PromiseFacts)
	answers := []string{api.FactHolds, api.FactDoesNotHold, api.FactCannotTell, api.FactDoesNotHold, api.FactHolds}
	promises := []string{api.PromiseFixes, api.PromiseSSH, api.PromiseOnlySSH, api.PromiseWayIn, api.PromiseFixes}
	if len(got.Facts) != len(answers) {
		t.Fatalf("%d facts", len(got.Facts))
	}
	for i, f := range got.Facts {
		if f.Answer != answers[i] || f.Promise != promises[i] || (f.Answer == api.FactHolds) != (f.Line == "") {
			t.Errorf("fact %d: %+v", i, f)
		}
	}
	if len(got.Facts[1].Details) != 2 || len(got.Facts[3].Details) != 0 || got.Facts[1].Stands || !got.Facts[2].Stands {
		t.Errorf("details %+v and %+v", got.Facts[1].Details, got.Facts[3].Details)
	}
	if got.Facts[3].ID != api.FactNightlyRan || got.Facts[4].ID != api.FactRestartDone {
		t.Errorf("the facts System has a control for are named %q and %q", got.Facts[3].ID, got.Facts[4].ID)
	}
	// What Put back would do goes with its fact, and only with it.
	if want := []api.PutBackStep{{ID: "x", What: "do x"}, {ID: "y", What: "do y"}}; !slices.Equal(got.Facts[1].PutBack, want) || len(got.Facts[2].PutBack) != 0 {
		t.Errorf("put back %+v and %+v", got.Facts[1].PutBack, got.Facts[2].PutBack)
	}
	if !got.Restart.Late || !got.Restart.Automatic.Equal(since) {
		t.Errorf("restart %+v", got.Restart)
	}
}

// An answer is one line the client reads up to a megabyte of. Findings
// without end, a hundred paragraphs or a program's megabytes of words, still
// give an answer the client can read, with every fact, its answer and line.
func TestPromiseFactsAnswerFitsTheClientsLine(t *testing.T) {
	long := strings.Repeat("é\x1b\n", 40_000)
	var facts []host.FactAnswer
	for i := range 20 {
		details := make([]string, 100)
		for j := range details {
			details[j] = long
		}
		facts = append(facts, host.FactAnswer{ID: strconv.Itoa(i), Promise: host.PromiseFixes, Answer: host.DoesNotHold, Line: "line", Details: details, Err: errors.New("x")})
	}
	standInWatch(t, host.Watch{Facts: facts})
	result, err := readPromiseFacts(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(api.Answer{OK: true, Result: mustJSON(t, result)})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) >= 1<<20 {
		t.Fatalf("the answer is %d bytes", len(raw))
	}
	got := result.(api.PromiseFacts)
	for _, f := range got.Facts {
		if f.Line != "line" || f.Answer != api.FactDoesNotHold || len(f.Details) == 0 {
			t.Fatalf("a fact lost its answer: %+v", f)
		}
	}
	// A few long findings are cut, not dropped.
	standInWatch(t, host.Watch{Facts: []host.FactAnswer{{ID: "a", Answer: host.DoesNotHold, Line: "line", Details: []string{"short", long}, Err: errors.New("x")}}})
	result, _ = readPromiseFacts(nil, nil)
	if d := result.(api.PromiseFacts).Facts[0].Details; len(d) != 2 || d[0] != "short" || len(d[1]) > maxDetailBytes+100 || !utf8.ValidString(d[1]) {
		t.Fatalf("details %d", len(d))
	}
	// So are many short ones.
	standInWatch(t, host.Watch{Facts: []host.FactAnswer{{ID: "a", Answer: host.DoesNotHold, Line: "line", Details: make([]string, 3*maxDetails), Err: errors.New("x")}}})
	result, _ = readPromiseFacts(nil, nil)
	if d := result.(api.PromiseFacts).Facts[0].Details; len(d) != maxDetails+1 {
		t.Fatalf("%d details", len(d))
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// One read runs at a time. A caller that arrives during a read gets a read
// that began after it arrived, and callers that waited together share it.
func TestPromiseFactsOneReadAtATime(t *testing.T) {
	standInWatch(t, host.Watch{})
	var mu sync.Mutex
	running, most, reads := 0, 0, 0
	release := make(chan struct{})
	watchFacts = func(time.Duration) host.Watch {
		mu.Lock()
		running++
		reads++
		most = max(most, running)
		mu.Unlock()
		<-release
		mu.Lock()
		running--
		mu.Unlock()
		return host.Watch{}
	}
	var wg sync.WaitGroup
	ask := func() {
		wg.Go(func() {
			if _, err := readPromiseFacts(nil, nil); err != nil {
				t.Error(err)
			}
		})
	}
	started := func(n int) {
		t.Helper()
		for range 500 {
			mu.Lock()
			got := reads
			mu.Unlock()
			if got == n {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("read %d did not start", n)
	}
	ask()
	started(1)
	for range 5 {
		ask()
	}
	time.Sleep(20 * time.Millisecond)
	release <- struct{}{}
	started(2)
	release <- struct{}{}
	wg.Wait()
	if most != 1 || reads != 2 {
		t.Fatalf("%d reads ran, %d at once", reads, most)
	}
}

// vpn.log gets a fact's finding when its answer changes and not at every
// read, so it shows when a promise stopped holding and the log stays small
// while a warning stands.
func TestPromiseFactsAreLoggedWhenTheyChange(t *testing.T) {
	var log bytes.Buffer
	t.Cleanup(func() { logger.SetOutput(nil) })
	logger.SetOutput(&log)
	fact := func(answer host.Answer, text string) host.Watch {
		f := host.FactAnswer{ID: "b", Name: "the b fact", Promise: host.PromiseSSH, Answer: answer}
		if text != "" {
			f.Err = errors.New(text)
		}
		return host.Watch{Facts: []host.FactAnswer{{ID: "a", Name: "the a fact", Answer: host.Holds}, f}}
	}
	lines := func(w host.Watch) int {
		t.Helper()
		log.Reset()
		watchFacts = func(time.Duration) host.Watch { return w }
		last.began = time.Time{}
		if _, err := readPromiseFacts(nil, nil); err != nil {
			t.Fatal(err)
		}
		return strings.Count(log.String(), "\n")
	}
	standInWatch(t, host.Watch{})
	for i, step := range []struct {
		w    host.Watch
		want int
	}{
		{fact(host.Holds, ""), 0},
		{fact(host.DoesNotHold, "found x\n\nundo it"), 1},
		{fact(host.DoesNotHold, "found x\n\nundo it"), 0},
		{fact(host.DoesNotHold, "found y"), 1},
		{fact(host.CannotTell, "cannot read z"), 1},
		{fact(host.Holds, ""), 1},
		{fact(host.Holds, ""), 0},
	} {
		if got := lines(step.w); got != step.want {
			t.Errorf("read %d logged %d lines, want %d: %s", i, got, step.want, log.String())
		}
	}
}
