package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/virtpriv/node/internal/system"
)

// A fact has three answers. A program that fails or hangs, and a file that
// cannot be read, are "cannot tell", never "does not hold". A finding beside
// an answer that could not be read is "does not hold".
func TestFactAnswers(t *testing.T) {
	f := fact{id: "x", name: "x", line: "own"}
	mixed := func(read, unreadable int) error {
		var fs findings
		for i := range read {
			fs.add("found %d", i)
		}
		for i := range unreadable {
			fs.add("cannot read %d: %v", i, cannotRead("tool", errors.New("no")))
		}
		return fs.err("undo", "so it holds")
	}
	var lined findings
	lined.addLine("first", "found one")
	lined.addLine("second", "found two")

	_, failed := askTool(time.Second, "false")
	_, hung := askTool(200*time.Millisecond, "sleep", "10")
	_, missing := os.ReadFile(filepath.Join(t.TempDir(), "none"))

	for _, tc := range []struct {
		name    string
		err     error
		want    Answer
		line    string
		details int
	}{
		{"holds", nil, Holds, "", 0},
		{"a finding", errors.New("found it"), DoesNotHold, "own", 1},
		{"a program that fails", fmt.Errorf("cannot read the rules: %w", failed), CannotTell, "", 1},
		{"a program at its limit", hung, CannotTell, "", 1},
		{"a file that cannot be read", cannotRead("", missing), CannotTell, "", 1},
		{"findings none of which was read", mixed(0, 2), CannotTell, "", 2},
		{"a finding beside one not read", mixed(1, 1), DoesNotHold, "own", 3},
		{"a finding with its own line", lined.err("undo", "so it holds"), DoesNotHold, "first", 3},
		{"a bare finding", shown{line: "bare", bare: true, err: errors.New("found it")}, DoesNotHold, "bare", 0},
		{"a checker that refuses the files", refused("refuses", fmt.Errorf("cannot confirm: %w", failed)), DoesNotHold, "refuses", 1},
		{"a checker at its limit", refused("refuses", hung), CannotTell, "", 1},
	} {
		got := f.answer(tc.err)
		if got.Answer != tc.want || len(got.Details) != tc.details {
			t.Errorf("%s: answer %q with %d details, want %q with %d", tc.name, got.Answer, len(got.Details), tc.want, tc.details)
		}
		if tc.line != "" && got.Line != tc.line {
			t.Errorf("%s: line %q, want %q", tc.name, got.Line, tc.line)
		}
		if (got.Answer == Holds) != (got.Line == "") {
			t.Errorf("%s: answer %q with the line %q", tc.name, got.Answer, got.Line)
		}
	}
	// The line of an answer that could not be read names what did not
	// answer, the program or a file.
	if program, file := f.answer(hung).Line, f.answer(cannotRead("", missing)).Line; !strings.Contains(program, "sleep") || program == file {
		t.Errorf("lines %q and %q", program, file)
	}
}

// One question that hangs past the read's limit answers "cannot tell" and
// holds up no other fact.
func TestWatchStopsAtItsLimit(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	list := []fact{
		{id: "quick", name: "quick", line: "l", at: AtWatch, ask: func(*round) error { return nil }},
		{id: "hung", name: "hung", line: "l", at: AtWatch, ask: func(*round) error { <-release; return nil }},
		{id: "found", name: "found", line: "l", at: AtWatch, ask: func(*round) error { return errors.New("found it") }},
		{id: "start", name: "start", line: "l", at: AtStart, ask: func(*round) error { return errors.New("not asked") }},
	}
	answered := make(chan []FactAnswer, 1)
	go func() { answered <- askSideBySide(list, newRound(AtWatch), 300*time.Millisecond) }()
	var got []FactAnswer
	select {
	case got = <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("waited for the hung question")
	}
	if len(got) != 3 || got[0].Answer != Holds || got[1].Answer != CannotTell || got[2].Answer != DoesNotHold {
		t.Fatalf("answers %+v", got)
	}
}

// The install refuses to start or to finish on these facts, in the order of
// its report. A fact that leaves a moment is a promise the install no longer
// checks, so the two lists are written out here. System asks every fact the
// install's end asks.
func TestInstallMomentsAskTheirFacts(t *testing.T) {
	ids := func(m Moment) []string {
		var got []string
		for _, f := range facts {
			if f.at&m != 0 {
				got = append(got, f.id)
			}
		}
		return got
	}
	start := []string{"apt.sources", "apt.updates", "apt.proxy", "journal.settings", "tor.settings", "ssh.state", "ssh.order", "ssh.owner"}
	end := []string{"apt.sources", "apt.updates", "apt.proxy", "journal.settings", "tor.settings", "ssh.state",
		"firewall.answers", "firewall.rules", "ipv6.disabled", "fail2ban.jail", "journal.disk", "apt.tor", "apt.nightly", "sudo", "ssh.policy"}
	if got := ids(AtStart); !slices.Equal(got, start) {
		t.Errorf("the start asks %v", got)
	}
	if got := ids(AtEnd); !slices.Equal(got, end) {
		t.Errorf("the end asks %v", got)
	}
	watched := ids(AtWatch)
	for _, id := range end {
		if !slices.Contains(watched, id) {
			t.Errorf("System does not ask %s, which the install's end asks", id)
		}
	}
}

// Every fact has an identifier of its own and a line for System.
func TestFactsListIsWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range facts {
		if f.id == "" || f.name == "" || f.promise == "" || f.at == 0 || f.ask == nil || seen[f.id] {
			t.Errorf("fact %q is not whole or stands twice", f.id)
		}
		seen[f.id] = true
		if f.at&AtWatch != 0 && f.line == "" {
			t.Errorf("fact %q has no line for System", f.id)
		}
	}
}

// A settings file made for one of the nightly job's four units can stop the
// job while every other answer of systemd stays Debian's (ExecCondition, a
// yearly timer, seen on a booted VM). One for every service or every timer is
// not counted.
func TestAptUpdatesRefusesAUnitsOwnSettingsFile(t *testing.T) {
	for unit, file := range map[string]string{
		"apt-daily-upgrade.service": "/etc/systemd/system/apt-daily-upgrade.service.d/zz.conf",
		"apt-daily.timer":           "/run/systemd/system/apt-daily.timer.d/zz.conf",
		"apt-daily.service":         "/etc/systemd/system/apt-.service.d/zz.conf",
	} {
		m := newFakeApt(t)
		m.debianImage()
		m.dropIns[unit] = file
		err := m.baseline().Updates
		wantRefused(t, err, unit, file)
		if _, ok := errors.AsType[shown](err); !ok {
			t.Errorf("%s: no line for System", unit)
		}
	}
	m := newFakeApt(t)
	m.debianImage()
	m.dropIns["apt-daily.service"] = "/etc/systemd/system/service.d/50-all.conf"
	m.dropIns["apt-daily-upgrade.service"] = "/etc/systemd/system/service.d/50-all.conf"
	m.dropIns["apt-daily.timer"] = "/etc/systemd/system/timer.d/50-all.conf"
	if err := m.baseline().Updates; err != nil {
		t.Fatalf("refused a settings file for every service or timer: %v", err)
	}
}

// A unit whose files changed since systemd loaded them does not answer for
// its files.
func TestAptUpdatesRefusesAUnitSystemdHasNotLoaded(t *testing.T) {
	m := newFakeApt(t)
	m.debianImage()
	m.reload = map[string]string{"apt-daily-upgrade.service": "yes"}
	wantRefused(t, m.baseline().Updates, "apt-daily-upgrade.service")
}

// A whole unit file in another folder takes the place of Debian's and can
// stop the job or move its time with no settings file beside it and no
// reload asked, as a copy of the upgrade timer set to yearly did on a booted
// VM. A masked unit is such a file too, and gets the one finding that says it
// is switched off.
func TestAptUpdatesRefusesAUnitFileThatReplacesDebians(t *testing.T) {
	for _, unit := range []string{"apt-daily-upgrade.timer", "apt-daily.service"} {
		m := newFakeApt(t)
		m.debianImage()
		m.unit = map[string]string{unit: "/etc/systemd/system/" + unit}
		err := m.baseline().Updates
		wantRefused(t, err, unit, "/etc/systemd/system/"+unit)
		if _, ok := errors.AsType[shown](err); !ok {
			t.Errorf("%s: no line for System", unit)
		}
	}
	// A service file with another command is named by its file too.
	m := newFakeApt(t)
	m.debianImage()
	m.unit = map[string]string{"apt-daily.service": "/etc/systemd/system/apt-daily.service"}
	m.starts["apt-daily.service"] = []string{execStart("/bin/true", "/bin/true")}
	wantRefused(t, m.baseline().Updates, "/etc/systemd/system/apt-daily.service")
	for _, unit := range []string{"apt-daily.timer", "apt-daily-upgrade.service"} {
		m := newFakeApt(t)
		m.debianImage()
		m.timers[unit] = "masked"
		m.unit = map[string]string{unit: "/etc/systemd/system/" + unit}
		err := m.baseline().Updates
		wantRefused(t, err, unit)
		// One finding and its fix are two paragraphs.
		if n := strings.Count(err.Error(), "\n\n"); n != 1 {
			t.Errorf("a masked %s has %d findings, want the one that says it is switched off:\n%v", unit, n, err)
		}
		if strings.Contains(err.Error(), "systemctl enable") {
			t.Errorf("a masked %s is told to be switched on by a command that systemd refuses:\n%v", unit, err)
		}
	}
}

// vpn's SSH file as this release writes it gives the password setting to
// compare sshd's answer with, so an owner who turned password login off sees
// no warning. A changed or missing file does not hold.
func TestVPNSSHPasswordSetting(t *testing.T) {
	file := filepath.Join(t.TempDir(), "00-vpn-hardening.conf")
	for _, tc := range []struct {
		name, content, want string
		write               bool
		answer              Answer
	}{
		{"password login on", buildHardeningDropIn("yes"), "yes", true, Holds},
		{"password login off", buildHardeningDropIn("no"), "no", true, Holds},
		{"changed", buildHardeningDropIn("no") + "PermitRootLogin yes\n", "", true, DoesNotHold},
		{"missing", "", "", false, DoesNotHold},
	} {
		os.Remove(file)
		if tc.write {
			if err := os.WriteFile(file, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got, err := vpnSSHPasswordSetting(file)
		if a := (fact{line: "own"}).answer(err); got != tc.want || a.Answer != tc.answer {
			t.Errorf("%s: setting %q, answer %q (%v)", tc.name, got, a.Answer, err)
		}
	}
	// sshd's answer with password login off holds against the file's "no".
	owner := "passwordauthentication no\nkbdinteractiveauthentication no\nx11forwarding no\npubkeyauthentication yes\n"
	if _, err := verifySSHSettings("no", owner, "permitrootlogin no\n"); err != nil {
		t.Errorf("refused password login off: %v", err)
	}
	if _, err := verifySSHSettings("yes", owner, "permitrootlogin no\n"); err == nil {
		t.Error("passed an answer that is not the file's")
	}
}

// sshd reads its files when it starts and at a reload that worked. systemd's
// record of a unit's last state change moves at every reload, a failed one
// too, so after a failed reload only the start counts. A record systemd did
// not give is not a stopped sshd.
func TestSSHLoadedItsFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sshd_config.d")
	main := filepath.Join(filepath.Dir(dir), "sshd_config")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{main, filepath.Join(dir, "00-vpn-hardening.conf"), filepath.Join(dir, ".hidden.conf"), filepath.Join(dir, "notes.txt")} {
		if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The files were changed just now.
	now := time.Now().Unix()
	unit := func(active, reload string, change, start int64) map[string]string {
		return map[string]string{"ActiveState": active, "ReloadResult": reload,
			"StateChangeTimestamp": fmt.Sprintf("@%d", change), "ExecMainStartTimestamp": fmt.Sprintf("@%d", start)}
	}
	for _, tc := range []struct {
		name string
		unit map[string]string
		want Answer
	}{
		{"loaded after the last change", unit("active", "success", now+5, now-100), Holds},
		{"changed after the load", unit("active", "success", now-5, now-100), CannotTell},
		{"a failed reload does not count", unit("active", "exit-code", now+5, now-100), CannotTell},
		{"a failed reload after an unchanged start", unit("active", "exit-code", now+9, now+5), Holds},
		{"not running", unit("inactive", "success", now-5, now-100), Holds},
		{"a time systemd did not give", map[string]string{"ActiveState": "active", "ReloadResult": "success", "StateChangeTimestamp": ""}, CannotTell},
		{"no record of the unit", nil, CannotTell},
	} {
		if got := (fact{line: "own"}).answer(sshLoaded(tc.unit, main, dir)).Answer; got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// A file that is not one sshd reads does not count, a later *.conf does.
	loaded := unit("active", "success", now+5, now-100)
	later := filepath.Join(dir, "50-later.conf")
	if err := os.WriteFile(later, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded["StateChangeTimestamp"] = fmt.Sprintf("@%d", now-5)
	err := sshLoaded(loaded, main, dir)
	if a := (fact{line: "own"}).answer(err); a.Answer != CannotTell || !a.Stands {
		t.Fatalf("a file changed after the load: %+v", a)
	}
}

// Debian checks once a day at a random time, so two good runs can be about 42
// hours apart. Only a gap past 48 hours, or no run 48 hours after install,
// is a warning.
func TestNightlyRunLateOnlyAfterTwoDays(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	installed := now.Add(-30 * 24 * time.Hour)
	for _, tc := range []struct {
		name  string
		in    system.SecurityUpdates
		late  bool
		since time.Time
	}{
		{"healthy gap", system.SecurityUpdates{LastRun: now.Add(-42 * time.Hour), Configured: installed}, false, now.Add(-42 * time.Hour)},
		{"run overdue", system.SecurityUpdates{LastRun: now.Add(-49 * time.Hour), Configured: installed}, true, now.Add(-49 * time.Hour)},
		{"fresh install", system.SecurityUpdates{Configured: now.Add(-20 * time.Hour)}, false, now.Add(-20 * time.Hour)},
		{"never ran", system.SecurityUpdates{Configured: now.Add(-49 * time.Hour)}, true, now.Add(-49 * time.Hour)},
		{"stamps older than the install", system.SecurityUpdates{LastRun: now.Add(-90 * 24 * time.Hour), Configured: now.Add(-20 * time.Hour)}, false, now.Add(-20 * time.Hour)},
		{"no run since an old install", system.SecurityUpdates{LastRun: now.Add(-90 * 24 * time.Hour), Configured: now.Add(-49 * time.Hour)}, true, now.Add(-49 * time.Hour)},
	} {
		if late, since := nightlyRunLate(tc.in, now); late != tc.late || !since.Equal(tc.since) {
			t.Errorf("%s: late %v since %v, want %v since %v", tc.name, late, since, tc.late, tc.since)
		}
	}
}
