package host

// The list of facts behind vpn's promises to owners, and the moments that
// ask it. The install's start and end ask their facts one after another and
// refuse a fact that does not hold as one vpn cannot tell. vpnd asks every
// fact side by side for System, which shows the two apart and changes
// nothing.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/servicecontrol"
	"github.com/virtpriv/node/internal/system"
)

type Answer string

const (
	Holds       Answer = "holds"
	DoesNotHold Answer = "does-not-hold"
	// CannotTell is a question vpn could not ask or whose answer it could
	// not read.
	CannotTell Answer = "cannot-tell"
)

// Promise is what a fact stands for on System, in the order System shows
// them.
type Promise string

const (
	// PromiseFixes: Debian's security fixes arrive every night.
	PromiseFixes Promise = "fixes"
	// PromiseSSH: root cannot log in over SSH, and logins are rate limited.
	PromiseSSH Promise = "ssh"
	// PromiseOnlySSH: nothing reaches the machine from outside except SSH.
	PromiseOnlySSH Promise = "only-ssh"
	// PromiseWayIn: the owner can still log in and become root.
	PromiseWayIn Promise = "way-in"
)

type Moment int

const (
	// AtStart is before the install changes anything.
	AtStart Moment = 1 << iota
	// AtEnd is when the install finishes.
	AtEnd
	// AtWatch is afterwards, for System.
	AtWatch
)

// The facts System has a control of its own for, which it knows by name.
const (
	FactNightlyRan  = "nightly.ran"
	FactRestartDone = "restart.done"
)

// FactAnswer is one fact as a moment found it.
type FactAnswer struct {
	ID      string
	Name    string
	Promise Promise
	Answer  Answer
	// Line is System's line for an answer that is not Holds.
	Line string
	// Details are the findings in the install's own words, one paragraph
	// each, with the file and the fix. Empty when the line says it all.
	Details []string
	// Stands is an answer vpn cannot tell that asking again does not
	// change until someone acts on the machine.
	Stands bool
	// Err is the answer as the install reports it, nil when it holds.
	Err error
	// PutBack is what Put back would do for it. Empty when it holds, and
	// when no file or state of vpn's own is changed.
	PutBack []Repair
}

// round is one asking of the list. It holds what several facts and Put back's
// offer checks share, so each underlying tool runs once per read.
type round struct {
	moment Moment
	now    time.Time

	aptHost        aptHost
	apt            func() AptBaseline
	sshObs         func() (SSHObservation, error)
	sshContexts    func() ([]sshContextAnswer, error)
	sshLoaded      func() error
	sshPolicy      func() error
	sshOwner       func() error
	nftRuleset     func() (parsedNFTRuleset, error)
	firewallUnits  func() (map[string]firewallUnitInfo, error)
	journalStorage func() error
	journalOnDisk  func() error
	// flag is the restart flag, read once for the fact and for Restart.
	flag func() (system.RebootFlag, error)
}

func newRound(m Moment) *round {
	ah := productionAptHost().withCache()
	sshCtx := sync.OnceValues(readSSHContexts)
	return &round{
		moment:         m,
		now:            time.Now(),
		aptHost:        ah,
		apt:            sync.OnceValue(ah.baseline),
		sshObs:         sync.OnceValues(ObserveInitialSSHState),
		sshContexts:    sshCtx,
		sshLoaded:      sync.OnceValue(checkSSHLoaded),
		sshPolicy:      sync.OnceValue(func() error { return checkSSHKeepsVPNSettings(sshCtx) }),
		sshOwner:       sync.OnceValue(func() error { return checkSSHOwnerWayIn(sshCtx) }),
		nftRuleset:     sync.OnceValues(readNFTRuleset),
		firewallUnits:  sync.OnceValues(readFirewallUnits),
		journalStorage: sync.OnceValue(CheckJournalStorage),
		journalOnDisk:  sync.OnceValue(CheckJournalOnDisk),
		flag:           sync.OnceValues(system.ReadRebootFlag),
	}
}

// fact is one fact with its question. name is its label in the install's
// report, line what System says when it does not hold and no finding names
// a line of its own.
type fact struct {
	id      string
	name    string
	promise Promise
	at      Moment
	line    string
	ask     func(*round) error
}

// facts is the one list, in the order the install reports it. The three apt
// facts share one reading of apt's settings.
var facts = []fact{
	{"apt.sources", "software comes only from Debian", PromiseFixes, AtStart | AtEnd | AtWatch,
		"apt can take software from outside Debian.",
		func(r *round) error { return r.apt().Sources }},
	{"apt.updates", "every package gets Debian's security updates", PromiseFixes, AtStart | AtEnd | AtWatch,
		"Something stops or narrows the nightly updates.",
		func(r *round) error { return r.apt().Updates }},
	{"apt.proxy", "apt uses no proxy", PromiseFixes, AtStart | AtEnd | AtWatch,
		"apt is set to use a proxy.",
		func(r *round) error { return r.apt().Proxy }},
	{"journal.settings", "system logs can be kept on disk", PromiseSSH, AtStart | AtEnd | AtWatch,
		"A file keeps the system's logs in memory.",
		func(r *round) error { return r.journalStorage() }},
	{"tor.settings", "Tor's settings are Debian's own", PromiseOnlySSH, AtStart | AtEnd | AtWatch,
		"Tor's settings file holds settings of its own.",
		func(r *round) error { return torSettings(r.moment == AtStart) }},
	{"ssh.state", "ssh daemon state is observable", PromiseSSH, AtStart | AtEnd | AtWatch,
		"sshd's settings cannot be read.",
		func(r *round) error { _, err := r.sshObs(); return err }},
	// sshd's order and the vpn account's way in are part of "sshd keeps
	// vpn's SSH settings" at the install's end, so the end does not ask
	// them alone. System asks the way in alone, since it stands for
	// another promise.
	{"ssh.order", "sshd reads vpn's SSH settings first", PromiseSSH, AtStart,
		"", func(*round) error { return CheckSSHReadsVPNFirst() }},
	{"ssh.owner", "sshd lets the vpn account log in", PromiseWayIn, AtStart | AtWatch,
		"An sshd setting can keep the vpn account out.",
		func(r *round) error {
			if r.moment == AtStart {
				return CheckSSHLetsOwnerIn()
			}
			return r.sshOwner()
		}},
	{"firewall.answers", "only SSH answers from outside the machine", PromiseOnlySSH, AtEnd | AtWatch,
		"The firewall does not block incoming traffic as vpn set it.",
		func(r *round) error { return checkOnlySSHAnswers(r.sshObs, r.nftRuleset) }},
	{"firewall.rules", "the firewall's rules are as the install set them", PromiseOnlySSH, AtEnd | AtWatch,
		"The firewall's rules are not as the install set them.",
		func(r *round) error { return checkFirewallRules(r.nftRuleset, r.firewallUnits) }},
	{"ipv6.disabled", "IPv6 is turned off", PromiseOnlySSH, AtEnd | AtWatch,
		"IPv6 is turned on.",
		func(*round) error { return CheckIPv6Disabled() }},
	{"fail2ban.jail", "fail2ban's SSH jail is on as vpn set it", PromiseSSH, AtEnd | AtWatch,
		"fail2ban's SSH jail is not as vpn set it.",
		func(r *round) error {
			if r.moment == AtWatch {
				return watchFail2banJail(r.sshObs)
			}
			return checkFail2banJail(questionTimeout, r.sshObs)
		}},
	{"journal.disk", "system logs are kept on disk", PromiseSSH, AtEnd | AtWatch,
		"The system's logs are kept in memory.",
		func(r *round) error { return r.journalOnDisk() }},
	{"apt.tor", "apt reaches Debian through Tor only", PromiseFixes, AtEnd | AtWatch,
		"apt would not reach Debian through Tor.",
		func(r *round) error { return r.aptHost.verifyAptTor() }},
	{"apt.nightly", "Debian's nightly job runs with vpn's values", PromiseFixes, AtEnd | AtWatch,
		"The nightly update's settings are not vpn's.",
		func(r *round) error { return r.aptHost.checkNightlyValues() }},
	{"sudo", "the vpn account has sudo with its password", PromiseWayIn, AtEnd | AtWatch,
		"A sudo rule stops the vpn account from becoming root.",
		func(*round) error { return VerifyOperatorSudo() }},
	// The install's end asks with password login on, as it set it. System
	// asks with the setting vpn's own file holds, or every owner who turned
	// password login off would see a warning for good.
	{"ssh.policy", "sshd keeps vpn's SSH settings", PromiseSSH, AtEnd | AtWatch,
		"sshd's settings are not the ones vpn set.",
		func(r *round) error {
			if r.moment == AtEnd {
				return VerifyInitialOwnerSSH()
			}
			return r.sshPolicy()
		}},
	{"ssh.loaded", "sshd has loaded its settings files as they are", PromiseSSH, AtWatch,
		"sshd has not loaded its settings since they changed.",
		func(r *round) error { return r.sshLoaded() }},
	{"tor.runs", "Tor runs", PromiseFixes, AtWatch,
		"Tor is stopped. Start it in Services above.",
		func(*round) error { return checkTorRuns() }},
	{FactNightlyRan, "Debian's nightly job ran in the last two days", PromiseFixes, AtWatch,
		"The nightly update did not run.",
		func(r *round) error { return checkNightlyRan(r.now) }},
	{FactRestartDone, "a restart the updates need is not late", PromiseFixes, AtWatch,
		"Reboot required. The node did not reboot by itself.",
		func(r *round) error { return checkRestartDone(r) }},
}

// answer reads a question's error as one of the three answers.
func (f fact) answer(err error) FactAnswer {
	a := FactAnswer{ID: f.id, Name: f.name, Promise: f.promise, Answer: Holds, Err: err}
	if err == nil {
		return a
	}
	a.Answer, a.Line = DoesNotHold, f.line
	a.Details = strings.Split(err.Error(), "\n\n")
	if s, ok := errors.AsType[shown](err); ok {
		a.Line = s.line
		if s.bare {
			a.Details = nil
		}
	} else if u, ok := errors.AsType[unread](err); ok {
		a.Answer, a.Stands = CannotTell, u.stands
		switch {
		case u.line != "":
			a.Line = u.line
		case u.who != "":
			a.Line = fmt.Sprintf("vpn could not check this: %s did not answer.", u.who)
		default:
			a.Line = "vpn could not check this: a file could not be read."
		}
	}
	return a
}

// AskFacts asks a moment's facts one after another, in the list's order,
// for the install's report.
func AskFacts(m Moment) []FactAnswer { return askInOrder(facts, m) }

func askInOrder(list []fact, m Moment) []FactAnswer {
	r := newRound(m)
	var answers []FactAnswer
	for _, f := range list {
		if f.at&m != 0 {
			answers = append(answers, f.answer(f.ask(r)))
		}
	}
	return answers
}

// askSideBySide asks the round's facts at once and waits for limit at most.
// A question still open then answers "cannot tell". It is not stopped: a
// question is several programs in a row, each of which ends at its own
// limit, so it runs on for a while after the answer left.
func askSideBySide(list []fact, r *round, limit time.Duration) []FactAnswer {
	asked := slices.DeleteFunc(slices.Clone(list), func(f fact) bool { return f.at&r.moment == 0 })
	type answered struct {
		i int
		a FactAnswer
	}
	done := make(chan answered, len(asked))
	for i, f := range asked {
		go func() { done <- answered{i, f.answer(f.ask(r))} }()
	}
	answers := make([]FactAnswer, len(asked))
	timeout := time.After(limit)
wait:
	for range asked {
		select {
		case d := <-done:
			answers[d.i] = d.a
		case <-timeout:
			break wait
		}
	}
	for i, f := range asked {
		if answers[i].ID == "" {
			answers[i] = f.answer(unread{line: "vpn could not check this in time.",
				err: fmt.Errorf("the check did not finish within %d seconds", int(limit.Seconds()))})
		}
	}
	return answers
}

// Restart is what System shows of a standing restart flag beside the facts.
type Restart struct {
	// Late is a flag that has stood longer than a nightly run takes to act
	// on it.
	Late bool
	// Automatic is when the nightly run that restarts the machine starts
	// next, zero when unknown.
	Automatic time.Time
}

// Watch is one read of every fact for System.
type Watch struct {
	Facts   []FactAnswer
	Restart Restart
}

// WatchFacts asks every fact side by side and reads the restart flag beside
// them. Under a fact that does not hold it says what Put back would do. It
// changes nothing on the machine.
func WatchFacts(limit time.Duration) Watch {
	r := newRound(AtWatch)
	restart := make(chan Restart, 1)
	go func() { restart <- readRestart(r) }()
	answers := askSideBySide(facts, r, limit)
	offerPutBack(repairs, answers, r, offerWait)
	return Watch{Facts: answers, Restart: <-restart}
}

// readRestart reads the restart flag and, while it stands, when the nightly
// run starts next. Its readers limit themselves to seconds.
func readRestart(r *round) Restart {
	flag, err := r.flag()
	if err != nil || !flag.Required {
		return Restart{}
	}
	restart := Restart{Late: restartLate(flag, r.now)}
	if timers, err := system.ReadAptTimers(context.Background()); err == nil {
		for _, t := range timers {
			if t.Name == "apt-daily-upgrade.timer" && t.State == system.AptTimerRunning {
				restart.Automatic = t.Next
			}
		}
	}
	return restart
}

// checkTorRuns is the fact "Tor runs". apt reaches Debian through Tor only,
// so no fix arrives while Tor is stopped. Services starts it.
func checkTorRuns() error {
	active, err := system.ReadServiceActive(context.Background(), servicecontrol.Unit("tor"))
	if err != nil {
		return cannotRead("systemctl", fmt.Errorf("cannot read whether Tor runs: %w", err))
	}
	if !active {
		return shown{line: "Tor is stopped. Start it in Services above.", bare: true,
			err: errors.New("found Tor stopped, so apt cannot reach Debian")}
	}
	return nil
}

// nightlyRunLateAfter allows for Debian's timing: apt-daily.timer fires at
// 6:00 and 18:00 with up to 12 hours of random delay, and a run counts once
// per calendar day, so two successful runs can be about 42 hours apart on a
// healthy node.
const nightlyRunLateAfter = 48 * time.Hour

// nightlyRunLate judges the recorded runs at now. The time returned is the
// last successful run, or the install of the settings when none has run
// since.
func nightlyRunLate(u system.SecurityUpdates, now time.Time) (bool, time.Time) {
	since := u.LastRun
	// A provider image can hold stamps from before vpn's install. Only a run
	// after vpn wrote its settings counts.
	if u.LastRun.IsZero() || u.LastRun.Before(u.Configured) {
		since = u.Configured
	}
	return now.Sub(since) > nightlyRunLateAfter, since
}

// checkNightlyRan is the fact "Debian's nightly job ran in the last two
// days", read from apt's own stamps. Update Packages installs the updates
// at once.
func checkNightlyRan(now time.Time) error {
	u, err := system.ReadSecurityUpdates(paths.AptNightly)
	if err != nil {
		return cannotRead("", fmt.Errorf("cannot read when the nightly update last ran: %w", unwrapPath(err)))
	}
	if late, since := nightlyRunLate(u, now); late {
		return shown{line: fmt.Sprintf("No updates for %d days", int(now.Sub(since)/(24*time.Hour))), bare: true,
			err: fmt.Errorf("found no finished nightly update since %s", since.UTC().Format("2006-01-02 15:04 UTC"))}
	}
	return nil
}

// restartLateAfter is when a standing restart flag is late. The nightly run
// restarts the machine right after it, and Debian's timer starts the run once
// a day at 6:00 with up to an hour's random delay. So the longest normal wait
// is about 25 hours, plus the run itself through Tor.
const restartLateAfter = 30 * time.Hour

func restartLate(f system.RebootFlag, now time.Time) bool {
	return f.Required && now.Sub(f.Since) > restartLateAfter
}

// checkRestartDone is the fact "a restart the updates need is not late". A
// restart that waits for the next night leaves the owner nothing to do.
// Reboot does a late one.
func checkRestartDone(r *round) error {
	flag, err := r.flag()
	if err != nil {
		return cannotRead("", fmt.Errorf("cannot read %s: %w", system.RebootRequiredFlag, unwrapPath(err)))
	}
	if restartLate(flag, r.now) {
		return shown{line: "Reboot required. The node did not reboot by itself.", bare: true,
			err: fmt.Errorf("found the restart flag standing since %s", flag.Since.UTC().Format("2006-01-02 15:04 UTC"))}
	}
	return nil
}
