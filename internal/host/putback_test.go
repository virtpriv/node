package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/virtpriv/node/internal/steps"
)

// Put back is offered for a fact that does not hold only while one of vpn's
// own files or states is changed. A file as vpn wrote it under a failing
// fact is another's change, which vpn never touches. A fact vpn could not
// check gets the offer only when asking again cannot settle it.
func TestPutBackIsOfferedOnlyForVPNsOwnChange(t *testing.T) {
	fails := func(*round) error { return errors.New("found it") }
	holds := func(*round) error { return nil }
	asleep := func(*round) error { return unread{stands: true, err: errors.New("not loaded")} }
	silent := func(*round) error { return cannotRead("tool", errors.New("no answer")) }
	list := []fact{
		{id: "own", at: AtWatch, ask: fails},
		{id: "others", at: AtWatch, ask: fails},
		{id: "fine", at: AtWatch, ask: holds},
		{id: "unread", at: AtWatch, ask: fails},
		{id: "asleep", at: AtWatch, ask: asleep},
		{id: "silent", at: AtWatch, ask: silent},
	}
	// The facts are asked side by side, so two stand-ins can count at once.
	var counting sync.Mutex
	asked := map[string]int{}
	own := func(id, what string, err error, facts ...string) repair {
		return repair{id: id, facts: facts, changed: func(*round) (string, error) {
			counting.Lock()
			defer counting.Unlock()
			asked[id]++
			return what, err
		}}
	}
	repairs := []repair{
		own("a", "do a", nil, "own", "fine", "asleep"),
		own("b", "", nil, "others"),
		own("c", "do c", errors.New("cannot read it"), "unread"),
		own("d", "do d", nil, "own"),
		own("e", "do e", nil, "fine"),
		own("f", "do f", nil, "silent"),
	}
	// One that does not answer in time is not offered and holds up nothing.
	stuck := make(chan struct{})
	defer close(stuck)
	repairs = append(repairs, repair{id: "g", facts: []string{"own"}, changed: func(*round) (string, error) { <-stuck; return "do g", nil }})
	r := newRound(AtWatch)
	answers := askSideBySide(list, r, time.Minute)
	offerPutBack(repairs, answers, r, 300*time.Millisecond)
	got := map[string][]string{}
	for _, a := range answers {
		for _, p := range a.PutBack {
			got[a.ID] = append(got[a.ID], p.ID+" "+p.What)
		}
	}
	want := map[string][]string{"own": {"a do a", "d do d"}, "asleep": {"a do a"}}
	for _, f := range list {
		if !slices.Equal(got[f.id], want[f.id]) {
			t.Errorf("%s offers %q, want %q", f.id, got[f.id], want[f.id])
		}
	}
	if asked["a"] != 1 || asked["e"] != 0 || asked["f"] != 0 {
		t.Errorf("a was asked %d times, e %d and f %d, want once for two facts, and never under a fact that holds or one asking again can settle", asked["a"], asked["e"], asked["f"])
	}

}

// Whose change a finding is: vpn's own file counts as changed when it is
// missing or holds other bytes than this release writes, never when it is
// equal. A file that cannot be read is not offered. vpn's sources file is as
// vpn wrote it with any of the components a machine can have.
func TestVPNsOwnFilesChanged(t *testing.T) {
	dir := t.TempDir()
	file := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	one := []string{"as written\n"}
	sources := vpnDebianSources([]string{"main", "non-free-firmware"})
	files := []ownFile{
		{path: file("equal", "as written\n"), texts: one},
		{path: file("changed", "as written\n# and more\n"), texts: one},
		{path: filepath.Join(dir, "missing"), texts: one},
		{path: file("sources", sources), texts: vpnSourcesTexts()},
		{path: file("sources-changed", strings.Replace(sources, "trixie-security", "trixie-backports", 1)), texts: vpnSourcesTexts()},
	}
	changed, err := changedFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range changed {
		names = append(names, filepath.Base(f.path))
	}
	if want := []string{"changed", "missing", "sources-changed"}; !slices.Equal(names, want) {
		t.Fatalf("changed %q, want %q", names, want)
	}
	if _, err := changedFiles([]ownFile{{path: dir, texts: one}}); err == nil {
		t.Fatal("a file that cannot be read counts as read")
	}
}

// standInEach runs every step, as a job does, and keeps the names it got.
func standInEach(names *[]string) func(...steps.Step) []error {
	return func(list ...steps.Step) []error {
		errs := make([]error, len(list))
		for i, s := range list {
			*names = append(*names, s.Name)
			errs[i] = s.Run(context.Background())
		}
		return errs
	}
}

// standInRepair is one of vpn's own things with what its put back does.
type standInRepair struct {
	// changed is what stands before the put back, after is what stands
	// after it ran.
	changed, after string
	undoErr        error
	undone         int
}

func (s *standInRepair) repair(id string, facts ...string) repair {
	return repair{id: id, name: "step " + id, facts: facts,
		changed: func(*round) (string, error) { return s.changed, nil },
		undo: func() error {
			s.undone++
			if s.undoErr == nil {
				s.changed = s.after
			}
			return s.undoErr
		}}
}

// Every named thing is tried in the list's own order, whatever order the
// request names, and also after one failed, so a put back that cannot work
// does not stand in the way of the others. What is as vpn left
// it by then is not written, which is no failure. Done is only what was put
// back and stayed. The
// facts behind what ran are asked again, and one that still does not hold
// fails the put back.
func TestPutBackTriesEveryStepAndAsksAgain(t *testing.T) {
	boom := errors.New("boom")
	holds := func(ids []string) []FactAnswer {
		answers := make([]FactAnswer, len(ids))
		for i, id := range ids {
			answers[i] = FactAnswer{ID: id, Answer: Holds}
		}
		return answers
	}
	t.Run("one fails, one is already back, one does not stay", func(t *testing.T) {
		a, b, c, d := &standInRepair{changed: "do a"}, &standInRepair{changed: "do b", undoErr: boom}, &standInRepair{}, &standInRepair{changed: "do d", after: "do d"}
		list := []repair{a.repair("a", "fa", "shared"), b.repair("b", "fb"), c.repair("c", "fc"), d.repair("d", "shared")}
		var names, asked []string
		done, err := putBack(list, []string{"d", "c", "b", "a"}, standInEach(&names), func(ids []string) []FactAnswer {
			asked = ids
			return holds(ids)
		})
		if !slices.Equal(done, []string{"a"}) || a.undone != 1 || b.undone != 1 || c.undone != 0 || d.undone != 1 {
			t.Fatalf("done %q after %d, %d, %d and %d put backs", done, a.undone, b.undone, c.undone, d.undone)
		}
		if err == nil || !errors.Is(err, boom) || errors.Is(err, ErrNothingChanged) {
			t.Fatalf("the failure is %v, want it to keep the first cause and not say that nothing changed", err)
		}
		if len(names) != 5 || !slices.Equal(names[:4], []string{"step a", "step b", "step c", "step d"}) {
			t.Fatalf("the job's steps are %q", names)
		}
		if !slices.Equal(asked, []string{"fa", "shared"}) {
			t.Fatalf("asked %q again, want the facts behind what was put back, each once: a failed step has said its own", asked)
		}
	})
	t.Run("nothing is changed any more", func(t *testing.T) {
		a := &standInRepair{}
		done, err := putBack([]repair{a.repair("a", "fa")}, []string{"a"}, standInEach(new([]string)), func([]string) []FactAnswer {
			t.Error("asked the facts with nothing put back")
			return nil
		})
		if len(done) != 0 || err != nil || a.undone != 0 {
			t.Fatalf("done %q after %d put backs, %v, want nothing done and no failure", done, a.undone, err)
		}
	})
	t.Run("the fact still does not hold", func(t *testing.T) {
		for _, answer := range []Answer{DoesNotHold, CannotTell} {
			a := &standInRepair{changed: "do a"}
			done, err := putBack([]repair{a.repair("a", "fa")}, []string{"a"}, standInEach(new([]string)), func(ids []string) []FactAnswer {
				return []FactAnswer{{ID: "fa", Answer: answer, Line: "another's file wins", Err: boom}}
			})
			if !slices.Equal(done, []string{"a"}) || err == nil || errors.Is(err, ErrNothingChanged) {
				t.Fatalf("%s: done %q, %v, want vpn's part done and the put back failed", answer, done, err)
			}
		}
	})
	t.Run("only a failure before any write says that nothing changed", func(t *testing.T) {
		a := &standInRepair{changed: "do a", undoErr: boom}
		if _, err := putBack([]repair{a.repair("a", "fa")}, []string{"a"}, standInEach(new([]string)), holds); !errors.Is(err, boom) || errors.Is(err, ErrNothingChanged) {
			t.Fatalf("a write that failed gave %v, want its cause and no word that nothing changed", err)
		}
		unread := a.repair("a", "fa")
		unread.changed = func(*round) (string, error) { return "", boom }
		if _, err := putBack([]repair{unread}, []string{"a"}, standInEach(new([]string)), holds); !errors.Is(err, boom) || !errors.Is(err, ErrNothingChanged) || a.undone != 1 {
			t.Fatalf("a thing vpn could not read gave %v after %d writes, want its cause and that nothing changed", err, a.undone)
		}
	})
	t.Run("every fact holds", func(t *testing.T) {
		a := &standInRepair{changed: "do a"}
		if done, err := putBack([]repair{a.repair("a", "fa")}, []string{"a"}, standInEach(new([]string)), holds); err != nil || !slices.Equal(done, []string{"a"}) {
			t.Fatalf("done %q, %v", done, err)
		}
	})
}

// A request names what to put back from a closed list. Anything else is
// refused before a job exists.
func TestPutBackTakesOnlyItsOwnSteps(t *testing.T) {
	if len(repairs) == 0 {
		t.Fatal("nothing to put back")
	}
	known := repairs[0].id
	for name, ids := range map[string][]string{
		"none": nil, "unknown": {"rm -rf"}, "twice": {known, known}, "empty": {""}, "beside a known one": {known, "/etc/passwd"},
	} {
		if err := CheckPutBack(ids); err == nil {
			t.Errorf("%s: accepted %q", name, ids)
		}
	}
	var all []string
	for _, r := range repairs {
		all = append(all, r.id)
	}
	if err := CheckPutBack(all); err != nil {
		t.Fatal(err)
	}
}

// Each thing vpn can put back answers facts System asks. A name that is not
// in the list of facts would never offer its put back.
func TestPutBackAnswersFactsSystemAsks(t *testing.T) {
	for _, r := range repairs {
		if r.id == "" || r.name == "" || r.changed == nil || r.undo == nil || len(r.facts) == 0 {
			t.Errorf("%q is not whole", r.id)
		}
		for _, id := range r.facts {
			if !slices.ContainsFunc(facts, func(f fact) bool { return f.id == id && f.at&AtWatch != 0 }) {
				t.Errorf("%s answers %q, which System does not ask", r.id, id)
			}
		}
	}
}

// The firewall's put back restores vpn's own nftables config, drop-in, and
// nftables.service with the SSH ports recorded at install. It is refused when
// savedPorts would shut out a port sshd listens on, when a competing firewall
// service is active/enabled, or when every piece vpn owns already matches.
func TestFirewallPutBack(t *testing.T) {
	healthy := firewallPutBackState{
		savedPorts:       []int{22},
		sshPorts:         []int{22},
		configMatches:    true,
		dropInMatches:    true,
		serviceHealthy:   true,
		liveTablePresent: true,
		liveTableMatches: true,
	}
	for _, tc := range []struct {
		name   string
		mutate func(*firewallPutBackState)
		want   string
	}{
		{"as the install left it", func(*firewallPutBackState) {}, ""},
		{"switched off with config intact", func(s *firewallPutBackState) {
			s.serviceHealthy = false
			s.liveTablePresent = false
			s.liveTableMatches = false
		}, "switch the firewall on"},
		{"live rules modified", func(s *firewallPutBackState) {
			s.liveTableMatches = false
		}, "put vpn's firewall settings back"},
		{"firewall.nft edited", func(s *firewallPutBackState) {
			s.configMatches = false
		}, "put vpn's firewall settings back"},
		{"drop-in missing or edited", func(s *firewallPutBackState) {
			s.dropInMatches = false
		}, "put vpn's firewall settings back"},
		{"service disabled while table still loaded", func(s *firewallPutBackState) {
			s.serviceHealthy = false
		}, "put vpn's firewall settings back"},
		{"missing saved ports refuses put back", func(s *firewallPutBackState) {
			s.savedPorts = nil
			s.liveTableMatches = false
		}, ""},
		{"new sshd port not in saved ports refuses put back", func(s *firewallPutBackState) {
			s.sshPorts = []int{22, 2222}
			s.serviceHealthy = false
			s.liveTablePresent = false
			s.liveTableMatches = false
		}, ""},
		{"competing firewall service refuses put back", func(s *firewallPutBackState) {
			s.competingService = true
			s.serviceHealthy = false
			s.liveTablePresent = false
			s.liveTableMatches = false
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := healthy
			tc.mutate(&s)
			if got := firewallPutBackLabel(s); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// sshd is made to load its files only while those files pass vpn's own
// checks. A reload would otherwise make another's setting live in the
// running sshd, one that keeps the vpn account out among them.
func TestSSHReloadWaitsForFilesThatPass(t *testing.T) {
	stands := unread{stands: true, err: errors.New("changed since the load")}
	pass := func() error { return nil }
	refuse := func() error { return errors.New("AllowUsers deploy") }
	for _, tc := range []struct {
		name   string
		loaded error
		checks []func() error
		offer  bool
	}{
		{"older than its files, and the files pass", stands, []func() error{pass, pass}, true},
		{"older than its files, and a setting keeps vpn out", stands, []func() error{pass, refuse}, false},
		{"older than its files, and vpn's settings do not hold", stands, []func() error{refuse, pass}, false},
		{"loaded", nil, []func() error{pass, pass}, false},
	} {
		what, err := sshReloadChanged(tc.loaded, tc.checks...)
		if err != nil || (what != "") != tc.offer {
			t.Errorf("%s: %q, %v", tc.name, what, err)
		}
	}
	if _, err := sshReloadChanged(cannotRead("systemctl", errors.New("no answer")), pass); err == nil {
		t.Error("an answer vpn could not read counts as loaded")
	}
}

// Each changed file is written, also after one that could not be. A file
// that was there keeps its time, which is what "No updates for N days"
// counts from for vpn's nightly file. A new one gets the time of the write.
func TestWriteChangedFilesGoesOnAndKeepsTheTime(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	there := filepath.Join(dir, "there")
	if err := os.WriteFile(there, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(there, old, old); err != nil {
		t.Fatal(err)
	}
	files := []ownFile{
		{path: filepath.Join(dir, "no-folder", "first"), texts: []string{"one"}},
		{path: there, texts: []string{"two"}},
		{path: filepath.Join(dir, "new"), texts: []string{"three"}},
	}
	err := writeChanged(files, func(f ownFile) error {
		return keepTime(f.path, func() error { return os.WriteFile(f.path, []byte(f.texts[0]), 0o644) })
	})
	if err == nil {
		t.Fatal("the file that could not be written is not reported")
	}
	if changed, _ := changedFiles(files[1:]); len(changed) != 0 {
		t.Fatalf("still changed after the write: %v", changed)
	}
	if info, _ := os.Stat(there); !info.ModTime().Equal(old) {
		t.Errorf("the file that was there has the time %v, want %v", info.ModTime(), old)
	}
	if info, _ := os.Stat(files[2].path); time.Since(info.ModTime()) > time.Hour {
		t.Errorf("the new file has the time %v", info.ModTime())
	}
}

// vpn's SSH file that is gone or changed is put back only while sshd would
// read it first. While another file is read before it the write can never be
// confirmed, so that file's finding stands with it and no put back is
// offered. A file as vpn writes it, or one vpn could not read, offers none.
func TestSSHFilePutBackWaitsForItsPlace(t *testing.T) {
	changed := shown{line: "changed", err: errors.New("found it changed")}
	first := func() error { return nil }
	behind := func() error {
		return shown{line: "order", err: errors.New("found 00-aaa.conf, which sshd reads before vpn's own file")}
	}
	if finding, offer := sshFileFinding(nil, first); finding != nil || offer {
		t.Fatalf("a file as vpn writes it gives %v and the offer %v", finding, offer)
	}
	finding, offer := sshFileFinding(changed, first)
	if a := (fact{}).answer(finding); !offer || a.Answer != DoesNotHold || a.Line != "changed" {
		t.Fatalf("a changed file read first gives %q, %q and the offer %v", a.Answer, a.Line, offer)
	}
	finding, offer = sshFileFinding(changed, behind)
	if a := (fact{}).answer(finding); offer || a.Answer != DoesNotHold || a.Line != "changed" || !strings.Contains(finding.Error(), "00-aaa.conf") {
		t.Fatalf("a changed file behind another gives %q, %q, the offer %v and %v", a.Answer, a.Line, offer, finding)
	}
	finding, offer = sshFileFinding(cannotRead("", errors.New("no")), first)
	if a := (fact{}).answer(finding); offer || a.Answer != CannotTell {
		t.Fatalf("a file vpn could not read gives %q and the offer %v", a.Answer, offer)
	}
	if _, offer := sshFileFinding(changed, func() error { return cannotRead("", errors.New("no")) }); offer {
		t.Fatal("offered while vpn could not read which file sshd reads first")
	}
}

// offerPutBack reuses the round's cached SSH checks for ssh-reload instead of
// running sshd or systemctl again in the same read.
func TestOfferPutBackReusesRoundSSHChecks(t *testing.T) {
	stands := unread{stands: true, err: errors.New("changed since the load")}
	var loadedCalls, policyCalls, ownerCalls int
	r := &round{
		moment:    AtWatch,
		sshLoaded: sync.OnceValue(func() error { loadedCalls++; return stands }),
		sshPolicy: sync.OnceValue(func() error { policyCalls++; return nil }),
		sshOwner:  sync.OnceValue(func() error { ownerCalls++; return nil }),
	}
	list := []fact{
		{id: "ssh.loaded", at: AtWatch, ask: func(r *round) error { return r.sshLoaded() }},
		{id: "ssh.policy", at: AtWatch, ask: func(r *round) error { return r.sshPolicy() }},
		{id: "ssh.owner", at: AtWatch, ask: func(r *round) error { return r.sshOwner() }},
	}
	answers := askSideBySide(list, r, time.Minute)
	var reloadRepair []repair
	for _, rep := range repairs {
		if rep.id == "ssh-reload" {
			reloadRepair = append(reloadRepair, rep)
		}
	}
	offerPutBack(reloadRepair, answers, r, time.Second)
	if len(answers[0].PutBack) != 1 || answers[0].PutBack[0].ID != "ssh-reload" {
		t.Fatalf("ssh.loaded offers %+v, want ssh-reload", answers[0].PutBack)
	}
	if loadedCalls != 1 || policyCalls != 1 || ownerCalls != 1 {
		t.Fatalf("calls loaded=%d policy=%d owner=%d, want 1 each", loadedCalls, policyCalls, ownerCalls)
	}
}
