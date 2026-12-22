// Package installer owns initial preflight, lifecycle, sequencing and completion.
package installer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/loginpassword"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/system"
)

var appVersion = "dev"

func SetVersion(v string) { appVersion = v }

// ── Main install flow ────────────────────────────────────
//
// `vpn install` runs only because the owner asked for it, never because the
// binary inspected the machine and decided by itself. The old implicit flow
// and its configuration and service probe are gone.
//
// Installation steps execute in a background systemd service
// (`vpn-install.service`, running `vpn install-worker`) so SSH disconnects or
// Ctrl+C detach cleanly without interrupting an in-progress install.
// Re-running `sudo vpn install` re-attaches as an observer over
// /run/vpn/install.sock while the service is active.
//
// The step model, resume planner and step runner live in engine.go, the
// ledger in ledger.go, the worker and socket hub in worker.go, the client
// observer in client.go, the interactive session in interactive.go, and
// presentation in internal/tui/install.

// InstallOptions carries the `vpn install` command line.
type InstallOptions struct {
	// Unattended runs without a TUI or prompts and streams step lines to stdout.
	// SSH keys are configured by the owner after installation.
	Unattended bool
	// PasswordFile supplies the owner login password for unattended installs
	// (a file path, or "-" to read from stdin). Required when identity.access
	// has not yet been recorded.
	PasswordFile string
}

// installStartupDependencies keeps the lifecycle authorization and
// client/worker boundaries testable against isolated paths without requiring
// systemd or root.
type installStartupDependencies struct {
	runtimeDir          string
	installLock         string
	installSocket       string
	installStatus       string
	fs                  lifecycleFS
	lookup              identityLookup
	acquireRunLock      func(string, string) (*os.File, error)
	classifyLifecycle   func(lifecycleFS, identityLookup) (lifecycleState, error)
	runPreflight        func() error
	initializeLifecycle func(lifecycleFS, identityLookup) (*installLedger, error)
	// inhibitShutdown holds off restarts until the returned release runs.
	inhibitShutdown func(why string) (release func(), err error)
	// systemBusRunning reports whether anything could hold off a restart.
	systemBusRunning func() bool
	buildSteps       func(*InstallDecisions, func() error) []InstallStep
	validateSteps    bool
	complete         func(*installLedger, int) error
	startWorker      func() error
	workerAlive      func() (bool, error)
	stdin            io.Reader
	peerUID          *uint32
	startTimeout     time.Duration
}

func (d installStartupDependencies) expectedPeerUID() uint32 {
	if d.peerUID != nil {
		return *d.peerUID
	}
	return 0
}

func productionInstallStartupDependencies() installStartupDependencies {
	fs := productionLifecycleFS()
	return installStartupDependencies{
		runtimeDir:          paths.RuntimeDir,
		installLock:         paths.InstallLock,
		installSocket:       paths.InstallSocket,
		installStatus:       paths.InstallStatus,
		fs:                  fs,
		lookup:              productionIdentityLookup(),
		acquireRunLock:      acquireRunLock,
		classifyLifecycle:   classifyLifecycleState,
		runPreflight:        RunPreflight,
		initializeLifecycle: initializeLifecycle,
		inhibitShutdown: func(why string) (func(), error) {
			inhibitor, err := system.InhibitShutdown(why)
			if err != nil {
				return nil, err
			}
			return func() { inhibitor.Release() }, nil
		},
		systemBusRunning: system.SystemBusRunning,
		buildSteps:       buildInstallSteps,
		validateSteps:    true,
		complete: func(ledger *installLedger, stepCount int) error {
			if err := prepareInstallCompletion(ledger, stepCount); err != nil {
				return err
			}
			return publishTerminalLedger(ledger, fs.ledger)
		},
		startWorker: startInstallWorkerUnit,
		workerAlive: installWorkerUnitAlive,
		stdin:       os.Stdin,
	}
}

// vpnProgramStep installs the vpn command.
const vpnProgramStep = "binary.install"

// basePackagesStep installs sudo, and the system bus where a machine has
// none.
const basePackagesStep = "apt.base"

// restartHold holds off restarts from when it is taken to the run's end.
type restartHold struct {
	take func(why string) (release func(), err error)
	held func()
}

// ensure takes the hold unless it is already held.
func (h *restartHold) ensure() error {
	if h.held != nil {
		return nil
	}
	release, err := h.take("installing the node")
	if err != nil {
		return fmt.Errorf("cannot hold off a restart: %w", err)
	}
	h.held = release
	return nil
}

func (h *restartHold) release() {
	if h.held != nil {
		h.held()
	}
}

var newInstallStartupDependencies = productionInstallStartupDependencies

// RunInstall is the `sudo vpn install` entry point.
func RunInstall(opts InstallOptions, frontend InstallFrontend) (retErr error) {
	if os.Geteuid() != 0 {
		err := &StopError{
			NotStarted: true,
			StartErr:   errors.New("the installer must run as root"),
			Again:      againCommand(opts.Unattended, nil),
		}
		logEnd(err)
		return err
	}
	return runInstallWithDeps(opts, frontend, newInstallStartupDependencies())
}

func runInstallWithDeps(
	opts InstallOptions,
	frontend InstallFrontend,
	deps installStartupDependencies,
) (retErr error) {
	// Client logs pre-worker refusals; once the background worker owns the
	// run, the worker writes the terminal log line itself.
	workerOwned := false
	defer func() {
		if !workerOwned {
			logEnd(retErr)
		}
	}()

	// Re-attach automatically if an install worker is already running.
	client, attached, err := tryAttachRunningInstall(deps)
	if err != nil {
		return err
	}
	if attached {
		workerOwned = true
		if opts.Unattended {
			sigCh := make(chan os.Signal, 1)
			signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
			defer signal.Stop(sigCh)
			return observeUnattended(client, true, nil, sigCh)
		}
		if frontend == nil {
			client.close()
			return errors.New("interactive installation requires a frontend")
		}
		view := snapshotToInstallView(client.snap)
		session := newAttachedSession(client)
		_, err := finishInteractive(session, view, frontend, nil)
		return err
	}

	lifecycle, err := deps.classifyLifecycle(deps.fs, deps.lookup)
	if err != nil {
		return err
	}
	// From here the install record is known. Once it shows root's SSH login
	// turned off, every error also says how to get back in.
	ledger := lifecycle.Ledger
	defer func() {
		if stop, ok := errors.AsType[*StopError](retErr); ok && stop.Again == "" {
			stop.Again = againCommand(opts.Unattended, ledger)
		}
	}()
	defer func() { retErr = withRootLoginOff(retErr, ledger) }()

	if lifecycle.Disposition == lifecycleCompleted {
		logger.Install("already installed, no changes were made")
		fmt.Println("\n  Virtual Private Node is already installed. No changes were made.")
		return nil
	}
	if !opts.Unattended && frontend == nil {
		return errors.New("interactive installation requires a frontend")
	}

	// Verify restarts can be held off before running preflight or starting
	// the worker. The worker takes the actual hold for the duration of the run.
	hold := &restartHold{take: deps.inhibitShutdown}
	if err := hold.ensure(); err != nil {
		if deps.systemBusRunning() || (ledger != nil && ledger.done(basePackagesStep)) {
			return &StopError{NotStarted: true, StartErr: err}
		}
	} else {
		hold.release()
	}

	// Preflight is read-only and precedes every durable initialization.
	if err := deps.runPreflight(); err != nil {
		return err
	}

	needIdentity := lifecycle.Disposition != lifecycleCompletionPending &&
		(ledger == nil || !ledger.done("identity.access"))

	if opts.Unattended {
		var pw loginpassword.Password
		if needIdentity {
			pw, err = readPasswordFile(opts.PasswordFile, deps.stdin)
			if err != nil {
				return &StopError{NotStarted: true, StartErr: err}
			}
		}
		client, err := startAndConnectWorker(deps, pw, os.Getenv("SSH_CONNECTION"))
		pw = loginpassword.Password{}
		if err != nil {
			return err
		}
		workerOwned = true
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(sigCh)
		return observeUnattended(client, false, ledger, sigCh)
	}

	steps := deps.buildSteps(&InstallDecisions{}, nil)
	if deps.validateSteps {
		if err := validateBaseInstallSteps(steps); err != nil {
			return err
		}
	}
	view := launcherInstallView(steps, needIdentity, ledger)
	session := newLauncherSession(deps, needIdentity, ledger, os.Getenv("SSH_CONNECTION"))
	started, err := finishInteractive(session, view, frontend, ledger)
	workerOwned = started
	return err
}

func finishInteractive(
	session *InstallSession,
	view InstallView,
	frontend InstallFrontend,
	ledger *installLedger,
) (workerStarted bool, retErr error) {
	final, detached, started, frontendErr := runInstallInteractive(session, view, frontend)
	workerStarted = started
	if !started {
		if frontendErr != nil {
			return false, frontendErr
		}
		return false, &StopError{
			NotStarted: true,
			StartErr:   session.refusal(),
			Again:      session.againCommand(),
		}
	}
	if final != nil {
		if final.State == installStateComplete && final.CompletionErr == "" && final.Failure == "" {
			if frontendErr != nil {
				return true, frontendErr
			}
			// Both paths leave the connect command in the shell. The install terminal
			// never opens the node TUI. The owner reaches it by logging in over SSH.
			printConnectInstructions()
			return true, nil
		}
		stop := finalToStopError(final, false, ledger)
		if s, ok := errors.AsType[*StopError](stop); ok && s.Again == "" {
			s.Again = session.againCommand()
		}
		return true, stop
	}
	if detached {
		return true, &StopError{
			Detached:     true,
			RootLoginOff: session.rootLoginOff(),
			Again:        session.againCommand(),
		}
	}
	if frontendErr != nil {
		logger.Install("detached from running install (%v); install continues in the background", frontendErr)
		return true, frontendErr
	}
	if !session.lostStream() {
		logger.Install("detached from running install; install continues in the background")
		return true, &StopError{
			Detached:     true,
			RootLoginOff: session.rootLoginOff(),
			Again:        session.againCommand(),
		}
	}
	return true, &StopError{
		Err:          errors.New("install worker stopped unexpectedly"),
		RootLoginOff: session.rootLoginOff(),
		Again:        session.againCommand(),
	}
}

// withRootLoginOff adds the way back in to an install error once the install
// record shows root's SSH login turned off.
func withRootLoginOff(err error, ledger *installLedger) error {
	if err == nil || ledger == nil || !ledger.done(rootLoginOffStep) {
		return err
	}
	var stop *StopError
	if errors.As(err, &stop) {
		stop.RootLoginOff = true
		return err
	}
	return &StopError{Err: err, RootLoginOff: true}
}

// logEnd says in the log why a run ended without finishing, so the log does
// not just stop when the run returns. A failed step's own line already says why.
func logEnd(err error) {
	stop, ok := errors.AsType[*StopError](err)
	switch {
	case err == nil:
	case !ok:
		logger.Install("install FAILED: %v", err)
	case stop.Detached:
	case stop.NotStarted && stop.StartErr != nil:
		logger.Install("install did not start: %v", stop.StartErr)
	case stop.NotStarted:
		logger.Install("install did not start, run the installer again to start it")
	case stop.StepName == "":
		logger.Install("install FAILED: %v", stop.Err)
	}
}

func validateBaseInstallSteps(steps []InstallStep) error {
	if len(steps) != len(baseInstallStepKeys) {
		return fmt.Errorf("base install has %d steps, ledger schema requires %d",
			len(steps), len(baseInstallStepKeys))
	}
	for i, step := range steps {
		if step.Key != baseInstallStepKeys[i] {
			return fmt.Errorf("base install step %d is %q, ledger schema requires %q",
				i+1, step.Key, baseInstallStepKeys[i])
		}
	}
	return nil
}

func prepareInstallCompletion(ledger *installLedger, stepCount int) error {
	if !ledger.allBaseStepsDone() {
		return errors.New("cannot finalize installation before every base step is recorded")
	}
	if err := factFailures(finishFacts()); err != nil {
		return err
	}
	logger.Install("all %d install steps complete", stepCount)
	// Written once every step is recorded. It is how the TUI and the update
	// tell a finished install.
	if err := config.Save(config.Default()); err != nil {
		return fmt.Errorf("write %s: %w", config.DefaultPath, err)
	}
	if err := host.SetOperatorLogOwnership(); err != nil {
		return err
	}
	return nil
}

func publishTerminalLedger(ledger *installLedger, ledgerPath string) error {
	if err := ledger.markComplete(); err != nil {
		return err
	}
	if err := ledger.save(ledgerPath); err != nil {
		return fmt.Errorf("publish terminal install ledger: %w", err)
	}
	return nil
}

// The package upgrade step calls these through variables so that a test can
// stand in for apt and for Tor. After an upgrade only Tor's own readiness is
// asked again. The exit probe of the Tor gate is not repeated, because a
// restart of Tor does not change how curl routes through Tor's SOCKS5 proxy.
var (
	upgradeDebian         = host.UpgradeDebian
	verifyTorAfterUpgrade = func(ctx context.Context, say func(string)) error {
		say("Checking that Tor is still connected")
		return waitForTor(ctx, say)
	}
)

// thenAsk runs a step's write and then asks the facts of what it wrote. A
// fact that does not hold fails the step, so the next run does it again.
func thenAsk(write func() error, facts ...func() error) func() error {
	return func() error {
		if err := write(); err != nil {
			return err
		}
		for _, fact := range facts {
			if err := fact(); err != nil {
				return err
			}
		}
		return nil
	}
}

// buildInstallSteps returns the initial install step list. Every step
// carries a stable Key, its identity in the ledger without a version, and a
// Kind (gates run again on every pass, see engine.go).
//
// The firewall step comes right after the single apt operation outside Tor,
// so denying incoming traffic is in place before anything else. Outgoing
// traffic stays allowed so Tor can start behind it, and `ufw enable` does not
// break established SSH sessions. The base upgrade, a large download on an
// old image, waits until apt goes through Tor.
func buildInstallSteps(dec *InstallDecisions, holdRestarts func() error) []InstallStep {
	return []InstallStep{
		{Key: vpnProgramStep,
			Name: "Installing the vpn program",
			Run:  plain(host.InstallInitialBinary)},
		{Key: basePackagesStep,
			Name: "Installing Tor, the firewall, and base tools",
			Run: func(ctx context.Context, say func(string)) error {
				if err := host.InstallBasePackages(ctx, say); err != nil {
					return err
				}
				if err := host.ConfigureLogRotation(); err != nil {
					return err
				}
				// Held already, unless the machine had no system bus.
				return holdRestarts()
			}},
		{Key: "firewall", Name: "Closing every port except SSH",
			Run: plain(thenAsk(func() error {
				if err := host.ConfigureInitialFirewall(); err != nil {
					return err
				}
				return host.SaveFirewallRules()
			}, host.CheckOnlySSHAnswers))},
		{Key: "host.prep",
			Name: "Checking the host name and clock sync",
			Run:  plain(host.PrepareBaseHost)},
		{Key: "identity.access",
			Name: "Creating your " + paths.AdminUser + " user account",
			Run: plain(func() error {
				return applyIdentityAccess(dec)
			})},
		{Key: "ipv6.disable", Name: "Turning off IPv6",
			Run: plain(thenAsk(host.DisableIPv6, host.CheckIPv6Disabled))},
		{Key: "tor.configure", Name: "Setting up Tor",
			Run: plain(host.EnableAndRestartTor)},
		// Hard gate. No step below that sends apt through Tor runs unless
		// Tor routing is verified. See torgate.go. As a StepGate it is
		// checked again on every pass, resumes included, so no package comes
		// through Tor in a pass whose Tor routing was not verified in that
		// same pass. The check that curl is present runs inside this
		// step, after base packages are installed.
		{Key: "tor.gate", Name: "Verifying the Tor connection",
			Kind: StepGate, Run: verifyTorRouting},
		{Key: "apt.tor", Name: "Sending apt package downloads through Tor",
			Run: plain(host.ConfigureAptTor)},
		// Through Tor, like every later apt operation. Debian's own
		// unattended-upgrade runs with vpn's rules, the program every later
		// update runs, and its nightly job is turned on. An upgrade can
		// restart Tor, for example with a library Tor uses, so the step
		// reports done only once Tor is ready again. Later steps install
		// packages through it.
		{Key: "base.upgrade",
			Name: "Updating Debian and turning on its security updates",
			Run: func(ctx context.Context, say func(string)) error {
				if err := upgradeDebian(ctx, say); err != nil {
					return err
				}
				return verifyTorAfterUpgrade(ctx, say)
			}},
		// Before fail2ban. fail2ban reads sshd's failed logins from the
		// journal and finds the journal's folders only when it starts. Started
		// while a provider's image keeps the journal in memory, it hears
		// nothing once the journal moves to disk, until it is restarted.
		{Key: "journal.access",
			Name: "Keeping system logs on disk for your " + paths.AdminUser + " user to read",
			Run:  plain(host.SetupJournalAccess)},
		// SSH login protection as early as its package can come through
		// Tor, once the journal is on disk, on the lists the upgrade just
		// refreshed.
		{Key: "security", Name: "Turning on fail2ban login protection",
			Run: func(ctx context.Context, say func(string)) error {
				if err := host.InstallFail2ban(ctx, say); err != nil {
					return err
				}
				return thenAsk(host.ConfigureFail2ban, host.CheckFail2banJail)()
			}},
		// Debian's zram package, so it comes after apt uses Tor.
		{Key: "swap.zram", Name: "Setting up compressed swap",
			Run: host.SetUpCompressedSwap},

		// Checks the owner's sudo first, then turns root's SSH login off and
		// the owner's password login on. The root session running the
		// install stays open, so the later steps run in it.
		{Key: rootLoginOffStep,
			Name: "Turning off root login over SSH",
			Run:  plain(installSSHHardening)},
		{Key: "helper.enable",
			Name: "Starting vpnd, the node's root service",
			Run:  plain(host.InstallVPNDUnits)},
		// Last. It makes a folder in the owner's home.
		{Key: "releases.folder", Name: "Creating the releases folder",
			Run: plain(host.CreateReleasesFolder)},
	}
}
