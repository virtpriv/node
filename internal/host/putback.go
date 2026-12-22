package host

// Put back: what vpn writes or switches back when the owner asks for it on
// System. vpn puts back only its own files and states. Each is compared with
// what this release leaves on a machine. One that is as vpn left it under a
// fact that does not hold is another's change, which vpn never touches and
// only shows.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/virtpriv/node/internal/failure"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/steps"
	"github.com/virtpriv/node/internal/system"
)

// Repair is what Put back would do for a fact, as a read names it. What ends
// the card's sentence "Select Put back to".
type Repair struct {
	ID   string
	What string
}

// repair is one of vpn's own files or states with the way to put it back.
// Put back is offered under a fact it names while that fact does not hold,
// or cannot be told until someone acts, and changed says so.
type repair struct {
	id string
	// name is the step's name in the job's record and journal.
	name  string
	facts []string
	// changed reports whether vpn's own file or state is other than this
	// release leaves it, as the words that end the card's sentence, "" when
	// it is not. It receives the current round so offer checks can reuse
	// answers the round's facts already read.
	changed func(*round) (string, error)
	// undo writes the file or switches the state back, by the install's own
	// function for it where one exists. Three of those do more than write:
	// vpn's SSH file restarts sshd, the jail file restarts fail2ban and
	// switches it on at boot, and the journald file restarts journald.
	undo func() error
}

// repairs is everything Put back can do, in the order a job does it,
// whatever order a request names. vpn's SSH file comes before the reload of
// sshd, since its write restarts sshd.
var repairs = []repair{
	{"apt-files", "Putting back vpn's apt settings",
		[]string{"apt.sources", "apt.updates", "apt.proxy", "apt.tor", "apt.nightly"},
		func(*round) (string, error) { return filesChanged("put vpn's apt settings back", vpnAptFiles...) },
		func() error {
			h := productionAptHost()
			return writeChanged(vpnAptFiles, func(f ownFile) error { return h.putBackAptFile(system.WriteFileRoot, f) })
		}},
	{"timers", "Switching the nightly updates on", []string{"apt.updates"},
		func(*round) (string, error) {
			masked, runtime, off, err := readNightlyUnits()
			switch {
			case err != nil:
				return "", err
			case len(masked)+len(runtime) > 0:
				return "switch the nightly update on", nil
			case off:
				return "switch the timers on", nil
			}
			return "", nil
		},
		switchNightlyOn},
	// The file held whether the password logs in, and a changed or missing
	// one no longer says. Put back writes it as the install does, with
	// password login on: that never shuts out an owner whose key does not
	// work, and the owner can switch it off again.
	{"ssh-file", "Putting back vpn's SSH settings", []string{"ssh.policy"},
		func(*round) (string, error) {
			_, err := vpnSSHPasswordSetting(paths.SSHDDropIn)
			switch finding, offer := sshFileFinding(err, CheckSSHReadsVPNFirst); {
			case offer:
				return "put vpn's SSH settings back", nil
			case isUnread(finding):
				return "", finding
			}
			return "", nil
		},
		func() error { return ApplySSHHardening("yes") }},
	// Debian's reload asks sshd -t first, so a file sshd refuses fails the
	// reload and sshd runs on.
	{"ssh-reload", "Making sshd load its settings", []string{"ssh.loaded"},
		func(r *round) (string, error) {
			return sshReloadChanged(r.sshLoaded(), r.sshPolicy, r.sshOwner)
		},
		func() error { return system.RunRoot("systemctl", "reload", sshdUnit) }},
	{"fail2ban", "Starting fail2ban with vpn's settings", []string{"fail2ban.jail"},
		func(*round) (string, error) { return fail2banChanged() },
		ConfigureFail2ban},
	{"journal", "Keeping the system's logs on disk", []string{"journal.disk"},
		func(r *round) (string, error) { return journalChanged(r.journalStorage, r.journalOnDisk) },
		keepJournalOnDisk},
	{"sudo", "Putting back vpn's sudo rule", []string{"sudo"},
		func(*round) (string, error) {
			changed, err := sudoRuleChanged(paths.AdminSudoers)
			if err != nil || !changed {
				return "", err
			}
			return "put vpn's sudo rule back", nil
		},
		func() error { return putBackOperatorSudo(paths.AdminSudoers, sudoOutput) }},
	{"firewall", "Putting back the firewall as vpn set it", []string{"firewall.rules"},
		func(r *round) (string, error) {
			rules, enable, err := readFirewallPlanWith(r.sshObs, r.ufwAdded)
			switch {
			case err != nil:
				return "", err
			case enable:
				return "switch the firewall on", nil
			case len(rules) > 0:
				return "put the firewall's SSH rule back", nil
			}
			return "", nil
		},
		putBackFirewall},
	{"ipv6", "Turning IPv6 off", []string{"ipv6.disabled"},
		func(*round) (string, error) { return ipv6Changed() },
		DisableIPv6},
}

// ownFile is a file vpn writes whole, with every text this release writes
// it with.
type ownFile struct {
	path  string
	texts []string
}

// changedFiles lists the files that are missing or hold other bytes than
// this release writes.
func changedFiles(files []ownFile) ([]ownFile, error) {
	var changed []ownFile
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, cannotRead("", fmt.Errorf("cannot read %s: %w", f.path, unwrapPath(err)))
		}
		if err != nil || !slices.Contains(f.texts, string(data)) {
			changed = append(changed, f)
		}
	}
	return changed, nil
}

// filesChanged is what while one of the files is changed, "" otherwise.
func filesChanged(what string, files ...ownFile) (string, error) {
	changed, err := changedFiles(files)
	if err != nil || len(changed) == 0 {
		return "", err
	}
	return what, nil
}

// vpnAptFiles are vpn's four apt files, in the order the install writes
// them: the sources before the settings that point apt at them.
var vpnAptFiles = []ownFile{
	{paths.AptSources, vpnSourcesTexts()},
	{paths.AptTor, []string{aptTorSettings}},
	{paths.AptNightly, []string{nightlySettings()}},
	{paths.AptRebootCheck, []string{aptRebootCheckHook}},
}

// vpnSourcesTexts is vpn's sources file with each set of Debian's
// components a machine can have, since step 9 writes the ones the machine's
// own sources use.
func vpnSourcesTexts() []string {
	var texts []string
	for set := 1; set < 1<<len(debianComponents); set++ {
		var components []string
		for i, c := range debianComponents {
			if set&(1<<i) != 0 {
				components = append(components, c)
			}
		}
		texts = append(texts, vpnDebianSources(components))
	}
	return texts
}

// writeChanged writes each of the files that is changed and goes on after
// one that could not be written.
func writeChanged(files []ownFile, write func(ownFile) error) error {
	changed, err := changedFiles(files)
	if err != nil {
		return err
	}
	var failed []error
	for _, f := range changed {
		if err := write(f); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// keepTime runs a write of path and gives a file that was there before its
// earlier time back. vpn's nightly file needs it: "No updates for N days"
// counts from that file's time, and a put back must not start that count
// again while no update has run.
func keepTime(path string, write func() error) error {
	before, statErr := os.Stat(path)
	if err := write(); err != nil {
		return err
	}
	if statErr != nil {
		return nil
	}
	return os.Chtimes(path, time.Time{}, before.ModTime())
}

// putBackAptFile writes one of vpn's apt files. The sources file gets the
// components of the machine's own sources, which step 9 read and left as
// they were. apt reads vpn's folder by now, so it is asked for the
// machine's sources by name.
func (h aptHost) putBackAptFile(write func(string, []byte, os.FileMode) error, f ownFile) error {
	if f.path != paths.AptSources {
		return keepTime(f.path, func() error { return write(f.path, []byte(f.texts[0]), 0o644) })
	}
	targets, err := h.aptTargets("-o", aptKeySourcesFile+"="+aptFileSources, "-o", aptKeySourcesFolder+"="+aptFolderSources)
	if err != nil {
		return err
	}
	return h.writeVPNSources(write, debianComponentsOf(targets))
}

// nightlyUnits are Debian's two timers and the two services they start.
var nightlyUnits = append(slices.Clone(system.AptTimers), debianAptJobUnits...)

// readNightlyUnits asks systemd which of the four units are masked, for
// good or until the next boot, and whether a timer is switched off or
// stopped.
func readNightlyUnits() (masked, runtime []string, off bool, err error) {
	out, err := askTool(questionTimeout, "systemctl", append([]string{"show", "--property=" + system.AptTimerProperties}, nightlyUnits...)...)
	if err != nil {
		return nil, nil, false, fmt.Errorf("cannot read the nightly update's units: %w", err)
	}
	units := system.ParseUnitProperties(out)
	for _, unit := range nightlyUnits {
		switch units[unit]["UnitFileState"] {
		case "masked":
			masked = append(masked, unit)
		case "masked-runtime":
			runtime = append(runtime, unit)
		}
	}
	for _, timer := range system.AptTimers {
		state, err := system.JudgeAptTimer(units[timer])
		if err != nil {
			return nil, nil, false, cannotRead("systemctl", err)
		}
		off = off || state != system.AptTimerRunning
	}
	return masked, runtime, off, nil
}

// switchNightlyOn takes a mask off the nightly job's units, then switches
// both timers on and starts them. systemd takes a mask that lasts until the
// next boot off only when asked for that kind (a booted VM).
func switchNightlyOn() error {
	masked, runtime, _, err := readNightlyUnits()
	if err != nil {
		return err
	}
	if len(masked) > 0 {
		if err := system.RunRoot("systemctl", append([]string{"unmask"}, masked...)...); err != nil {
			return err
		}
	}
	if len(runtime) > 0 {
		if err := system.RunRoot("systemctl", append([]string{"unmask", "--runtime"}, runtime...)...); err != nil {
			return err
		}
	}
	return system.RunRoot("systemctl", append([]string{"enable", "--now"}, system.AptTimers...)...)
}

// sshFileFinding is the finding for vpn's SSH file that is gone or changed,
// from the answer of vpnSSHPasswordSetting, and whether Put back can write
// the file. It can only while sshd would read the file first: behind another
// file the write is never confirmed, so that file's finding joins this one,
// and it is the owner's to move.
func sshFileFinding(setting error, order func() error) (finding error, offer bool) {
	own, ok := errors.AsType[shown](setting)
	if !ok {
		return setting, false
	}
	switch behind := order(); {
	case behind == nil:
		own.err = fmt.Errorf("%w\n\nPut back writes it as the install does, with SSH password login on", own.err)
		return own, true
	case !isUnread(behind):
		own.err = fmt.Errorf("%w\n\n%w", own.err, behind)
	}
	return own, false
}

func isUnread(err error) bool {
	_, ok := errors.AsType[unread](err)
	return ok
}

// sshReloadChanged offers a reload of sshd while it is older than its files
// and those files pass vpn's own checks. A reload makes every file live in
// the running sshd, another's setting that keeps the vpn account out among
// them, so while a check fails the files are put right first.
func sshReloadChanged(loaded error, checks ...func() error) (string, error) {
	if u, ok := errors.AsType[unread](loaded); !ok || !u.stands {
		return "", loaded
	}
	for _, check := range checks {
		if err := check(); isUnread(err) {
			return "", err
		} else if err != nil {
			return "", nil
		}
	}
	return "make sshd load its settings", nil
}

// fail2banChanged compares vpn's jail file with what this release writes
// for the ports the file itself names, then asks whether fail2ban runs. A
// port sshd got after the install is the owner's change, not vpn's.
func fail2banChanged() (string, error) {
	data, err := os.ReadFile(paths.Fail2banJail)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", cannotRead("", fmt.Errorf("cannot read %s: %w", paths.Fail2banJail, unwrapPath(err)))
	}
	if err != nil || string(data) != fail2banJail(jailPorts(string(data))) {
		return "put fail2ban's settings back", nil
	}
	active, err := system.ReadServiceActive(context.Background(), "fail2ban.service")
	if err != nil {
		return "", cannotRead("systemctl", fmt.Errorf("cannot read whether fail2ban runs: %w", err))
	}
	if !active {
		return "start fail2ban", nil
	}
	return "", nil
}

// jailPorts reads the ports of a jail file's own port line, as fail2banJail
// writes it. A line it does not write gives none.
func jailPorts(jail string) []int {
	var ports []int
	for line := range strings.SplitSeq(jail, "\n") {
		list, ok := strings.CutPrefix(line, "port = ")
		if !ok {
			continue
		}
		for field := range strings.SplitSeq(list, ",") {
			p, err := strconv.Atoi(field)
			if err != nil {
				return nil
			}
			ports = append(ports, p)
		}
	}
	return ports
}

// journalChanged reports vpn's journald file changed, or the journal still
// in memory. While a file read after vpn's own sets another storage, that
// file decides and is another's, so there is nothing of vpn's to put back.
func journalChanged(checkStorage, checkOnDisk func() error) (string, error) {
	const what = "keep the system's logs on disk"
	if err := checkStorage(); isUnread(err) {
		return "", err
	} else if err != nil {
		return "", nil
	}
	if found, err := filesChanged(what, ownFile{paths.JournaldDropIn, []string{journaldSettings}}); found != "" || err != nil {
		return found, err
	}
	if err := checkOnDisk(); isUnread(err) {
		return "", err
	} else if err != nil {
		return what, nil
	}
	return "", nil
}

// vpnFirewallRule is a rule the install's firewall step adds for an SSH
// port, as ufw's list of added rules prints it and as iptables-save prints
// it in the copy the install kept.
func vpnFirewallRule(port int) (added, saved string) {
	return fmt.Sprintf("ufw allow %d/tcp", port), fmt.Sprintf("-A ufw-user-input -p tcp -m tcp --dport %d -j ACCEPT", port)
}

// firewallPlan reads ufw's answers and says what Put back does with the
// firewall. rules are the SSH ports whose rule is gone and was the
// install's, by the copy the install kept. enable is a firewall that is
// switched off. It is switched on only when every port sshd listens on then
// has its rule, or the owner's own connection could be shut out. While ufw
// holds an added rule that is not vpn's, nothing is done: the owner may have
// put a narrower rule in the place of vpn's, and switching the firewall on
// would put the owner's rules in force.
func firewallPlan(status, added, saved string, ports []int) (rules []int, enable bool) {
	kept := strings.Split(saved, "\n")
	var have []string
	// The first line is ufw's heading, "(None)" stands for no rule.
	for _, line := range strings.Split(added, "\n")[1:] {
		if line = strings.TrimSpace(line); line != "" && line != "(None)" {
			have = append(have, line)
		}
	}
	covered := true
	for _, p := range ports {
		rule, copied := vpnFirewallRule(p)
		switch i := slices.Index(have, rule); {
		case i >= 0:
			have = slices.Delete(have, i, i+1)
		case slices.Contains(kept, copied):
			rules = append(rules, p)
		default:
			covered = false
		}
	}
	if len(have) > 0 {
		return nil, false
	}
	return rules, covered && strings.HasPrefix(status, "Status: inactive")
}

func readFirewallPlan() (rules []int, enable bool, err error) {
	return readFirewallPlanWith(observeSSHForFirewall, askAddedRules)
}

func readFirewallPlanWith(observeSSH func() (SSHObservation, error), readAdded func() (string, error)) (rules []int, enable bool, err error) {
	obs, err := observeSSH()
	if err != nil {
		return nil, false, fmt.Errorf("observe SSH ports: %w", err)
	}
	status, err := askTool(questionTimeout, "ufw", "status")
	if err != nil {
		return nil, false, fmt.Errorf("cannot read whether the firewall is on: %w", err)
	}
	added, err := readAdded()
	if err != nil {
		return nil, false, fmt.Errorf("cannot read the firewall's rules: %w", err)
	}
	saved, err := os.ReadFile(paths.FirewallRules)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false, cannotRead("", fmt.Errorf("cannot read %s: %w", paths.FirewallRules, unwrapPath(err)))
	}
	rules, enable = firewallPlan(status, added, string(saved), obs.Ports)
	return rules, enable, nil
}

// putBackFirewall adds vpn's SSH rules that are gone, then switches ufw on,
// in the install's order.
func putBackFirewall() error {
	rules, enable, err := readFirewallPlan()
	if err != nil {
		return err
	}
	for _, p := range rules {
		if err := system.RunRoot("ufw", "allow", fmt.Sprintf("%d/tcp", p)); err != nil {
			return err
		}
	}
	if enable {
		return system.RunRoot("ufw", "--force", "enable")
	}
	return nil
}

// offerWait is how long a read waits for what Put back would do, once its
// facts have answered. Each thing reads files or asks one or two programs.
const offerWait = 8 * time.Second

// offerPutBack says under each answer what Put back would do: for a fact
// that does not hold, or that vpn cannot tell until someone acts, each thing
// that answers it and is changed. The things are asked side by side, each
// once. One that does not answer within wait, or cannot be compared, is not
// offered.
func offerPutBack(list []repair, answers []FactAnswer, r *round, wait time.Duration) {
	offered := func(a FactAnswer) bool { return a.Answer == DoesNotHold || a.Answer == CannotTell && a.Stands }
	type found struct {
		id, what string
	}
	asked := 0
	done := make(chan found, len(list))
	for _, p := range list {
		if !slices.ContainsFunc(answers, func(a FactAnswer) bool { return offered(a) && slices.Contains(p.facts, a.ID) }) {
			continue
		}
		asked++
		go func() {
			what, err := p.changed(r)
			if err != nil {
				what = ""
			}
			done <- found{p.id, what}
		}()
	}
	changed := map[string]string{}
	timeout := time.After(wait)
wait:
	for range asked {
		select {
		case f := <-done:
			changed[f.id] = f.what
		case <-timeout:
			break wait
		}
	}
	for i, a := range answers {
		if !offered(a) {
			continue
		}
		for _, p := range list {
			if what := changed[p.id]; what != "" && slices.Contains(p.facts, a.ID) {
				answers[i].PutBack = append(answers[i].PutBack, Repair{ID: p.id, What: what})
			}
		}
	}
}

// CheckPutBack refuses a request that names anything but things Put back
// can do, each once.
func CheckPutBack(ids []string) error { return checkPutBack(repairs, ids) }

func checkPutBack(list []repair, ids []string) error {
	if len(ids) == 0 {
		return errors.New("name what to put back")
	}
	for i, id := range ids {
		if !slices.ContainsFunc(list, func(p repair) bool { return p.id == id }) {
			return fmt.Errorf("%q is nothing vpn can put back", id)
		}
		if slices.Contains(ids[:i], id) {
			return fmt.Errorf("%q is named twice", id)
		}
	}
	return nil
}

// askAgainLimit is how long Put back waits for the facts it asks again, as
// long as System's own read waits.
const askAgainLimit = 80 * time.Second

// PutBack is the Put back job's work. It tries each named thing: where
// vpn's own file or state is still changed it writes or switches it back.
// Then it asks the facts behind what it wrote again. It returns what was put
// back and stayed, nothing when all of it was as vpn leaves it by then, and
// fails unless each of those facts then holds. each runs the steps and
// tries every one, also after one failed.
func PutBack(ids []string, each func(...steps.Step) []error) ([]string, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("put back requires root")
	}
	return putBack(repairs, ids, each, func(ids []string) []FactAnswer {
		asked := slices.DeleteFunc(slices.Clone(facts), func(f fact) bool { return !slices.Contains(ids, f.id) })
		return askSideBySide(asked, newRound(AtWatch), askAgainLimit)
	})
}

func putBack(list []repair, ids []string, each func(...steps.Step) []error, ask func([]string) []FactAnswer) ([]string, error) {
	if err := checkPutBack(list, ids); err != nil {
		return nil, nothingChanged(err)
	}
	// done is what was put back and stayed, with the facts behind it. tried
	// says that a write was begun.
	var done, facts []string
	tried := false
	var todo []steps.Step
	for _, p := range list {
		if !slices.Contains(ids, p.id) {
			continue
		}
		failed := func(cause error) error {
			logger.System("Put back, FAILED: %s: %v", p.name, cause)
			return &failure.Failure{Text: p.name + " did not work. The cause is in " + paths.LogFile + ".", Cause: cause}
		}
		todo = append(todo, steps.Step{Name: p.name, Run: func(context.Context) error {
			what, err := p.changed(newRound(AtWatch))
			if err != nil {
				return failed(err)
			}
			if what == "" {
				// Someone put it back since the read that offered it.
				return nil
			}
			tried = true
			if err := p.undo(); err != nil {
				return failed(err)
			}
			if what, err := p.changed(newRound(AtWatch)); err != nil {
				return failed(err)
			} else if what != "" {
				return failed(fmt.Errorf("found it changed again right after, so vpn would still %s", what))
			}
			logger.System("Put back, done: %s", p.name)
			done = append(done, p.id)
			for _, f := range p.facts {
				if !slices.Contains(facts, f) {
					facts = append(facts, f)
				}
			}
			return nil
		}})
	}
	// A step that failed has said so itself. The facts are asked again for
	// what was put back, where another's change can still stand.
	todo = append(todo, steps.Step{Name: "Asking the machine again", Run: func(context.Context) error {
		if len(facts) == 0 {
			return nil
		}
		var left []FactAnswer
		for _, a := range ask(facts) {
			if a.Answer != Holds {
				logger.System("Put back, after it: %s: %v", a.Name, a.Err)
				left = append(left, a)
			}
		}
		switch {
		case len(left) == 0:
			return nil
		case left[0].Answer == CannotTell:
			return &failure.Failure{Text: "Put back did its part. " + left[0].Line, Cause: left[0].Err}
		}
		return &failure.Failure{Text: "Put back did its part, but this still stands: " + left[0].Line, Cause: left[0].Err}
	}})
	// The steps that failed, as one error that keeps each cause. With
	// nothing written and no failure, everything named was as vpn leaves it
	// by now.
	failed := errors.Join(each(todo...)...)
	if failed != nil && !tried {
		failed = nothingChanged(failed)
	}
	return done, failed
}
