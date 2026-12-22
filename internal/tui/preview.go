package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/virtpriv/node/internal/accountaccess"
	"github.com/virtpriv/node/internal/api"
	"github.com/virtpriv/node/internal/app"
	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/monero"
	"github.com/virtpriv/node/internal/servicecontrol"
	"github.com/virtpriv/node/internal/sshkeys"
	"github.com/virtpriv/node/internal/system"
	"github.com/virtpriv/node/internal/update/protocol"
)

// PreviewOptions configures the local interactive TUI preview mode.
type PreviewOptions struct {
	Light          bool
	MoneroDisabled bool
	WithWarnings   bool
}

// RunPreview launches the full TUI locally using in-memory mock data for
// services, promises, resources, Monero, accounts, SSH keys, updates, and
// journalctl logs. No system files, sockets, or user preferences are modified.
func RunPreview(opts PreviewOptions) error {
	tmpDir, err := os.MkdirTemp("", "vpn-tui-preview-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	keyA := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEB laptop@workstation"
	keyB := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgIC yubikey-backup"
	keyC := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMD debian-provisioner"

	authKeysPath := filepath.Join(tmpDir, "authorized_keys")
	if err := os.WriteFile(authKeysPath, []byte(keyA+"\n"+keyB+"\n"), 0o600); err != nil {
		return err
	}

	cfg := config.Default()
	cfg.MoneroEnabled = !opts.MoneroDisabled

	prefs := config.DefaultPreferences()
	if opts.Light {
		prefs.Theme = "light"
	} else {
		prefs.Theme = "dark"
	}

	authMock := &previewSSHAuth{enabled: false}
	sshAccess := &app.SSHAccess{
		Keys: sshkeys.Store{Path: authKeysPath},
		Auth: authMock,
	}

	state := &RuntimeState{
		SSHPasswordAuthKnown:    true,
		SSHPasswordAuthDisabled: !authMock.enabled,
	}

	status := newPreviewStatus(opts, cfg)
	jobs := &previewJobs{status: status, cfg: cfg}
	accounts := newPreviewAccounts(sshAccess, keyA, keyB, keyC)

	m := NewModel(cfg, prefs, state, "0.8.0")
	m.previewMode = true
	m.statusCollector = status
	m.screenCtx.Jobs = jobs
	m.screenCtx.SSHAccess = sshAccess
	m.screenCtx.AccountAccess = accounts
	m.screenCtx.NodeUpdates = &previewNodeUpdates{withUpdate: opts.WithWarnings}
	m.screenCtx.LatestChecked = true
	if opts.WithWarnings {
		m.screenCtx.LatestVersion = "0.8.1"
	} else {
		m.screenCtx.LatestVersion = "0.8.0"
	}
	m.screenCtx.ReadJournal = previewReadJournal
	m.screenCtx.ReadMoneroWallet = func() monero.ConnectionInfo {
		return monero.ConnectionInfo{
			OnionHost: "v3preview7x2k9q4m8n5p1r6t0w3y8z2a4c6e8g0i2k4m6o8q0s2u4ad.onion",
			Port:      18089,
			Username:  "vpn",
			Password:  "preview-tor-rpc-secret-9xK2mP7qR4vW",
		}
	}

	p := tea.NewProgram(m)
	_, err = p.Run()
	return err
}

// ── Preview mocks ───────────────────────────────────────

type previewSSHAuth struct {
	mu      sync.Mutex
	enabled bool
}

func (a *previewSSHAuth) PasswordAuth() (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.enabled, nil
}

func (a *previewSSHAuth) SetPasswordAuthDisabled(disabled bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.enabled = !disabled
	return nil
}

type previewStatus struct {
	mu           sync.Mutex
	cfg          *config.AppConfig
	withWarnings bool
	services     map[string]bool
	rebootReq    bool
	moneroHeight uint64
}

func newPreviewStatus(opts PreviewOptions, cfg *config.AppConfig) *previewStatus {
	return &previewStatus{
		cfg:          cfg,
		withWarnings: opts.WithWarnings,
		services: map[string]bool{
			"ssh":      true,
			"tor":      true,
			"fail2ban": true,
			"monerod":  true,
		},
		rebootReq:    opts.WithWarnings,
		moneroHeight: 3_248_910,
	}
}

func (p *previewStatus) setService(name string, running bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.services[name] = running
}

func (p *previewStatus) Collect() app.StatusSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := time.Now()
	svcs := make(map[string]app.Observation[bool], len(p.services))
	for name, running := range p.services {
		svcs[name] = app.Observation[bool]{Value: running, ObservedAt: now}
	}

	// Slowly advance preview Monero height on each refresh so sync feels alive.
	if p.moneroHeight < 3_412_000 {
		p.moneroHeight += 120
	}

	snap := app.StatusSnapshot{
		Services: svcs,
		Disk: app.Observation[system.DiskInfo]{
			Value: system.DiskInfo{
				UsedBytes:  118_400_000_000,
				TotalBytes: 240_000_000_000,
				Percent:    "49%",
			},
			ObservedAt: now,
		},
		Memory: app.Observation[system.MemInfo]{
			Value: system.MemInfo{
				UsedBytes:  2_920_000_000,
				TotalBytes: 4_194_304_000,
				Percent:    "70%",
			},
			ObservedAt: now,
		},
		Reboot: app.Observation[system.RebootFlag]{
			Value:      system.RebootFlag{Required: p.rebootReq},
			ObservedAt: now,
		},
	}

	if p.cfg.MoneroEnabled {
		snap.MoneroEnabled = true
		snap.Monero = app.Observation[monero.Info]{
			Value: monero.Info{
				Height:        p.moneroHeight,
				TargetHeight:  3_412_000,
				Synchronized:  p.moneroHeight >= 3_412_000,
				OutgoingPeers: 8,
				IncomingPeers: 3,
				DatabaseSize:  94_800_000_000,
				TxPoolSize:    19,
				Version:       "0.18.5.5-release",
			},
			ObservedAt: now,
		}
	}
	return snap
}

func (p *previewStatus) Promises() app.Observation[api.PromiseFacts] {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if !p.withWarnings {
		return app.Observation[api.PromiseFacts]{
			Value:      api.PromiseFacts{},
			ObservedAt: now,
		}
	}
	return app.Observation[api.PromiseFacts]{
		Value: api.PromiseFacts{
			Restart: api.Restart{
				Automatic: now.Add(4 * time.Hour),
			},
			Facts: []api.PromiseFact{
				{
					ID:      api.FactNightlyRan,
					Promise: api.PromiseFixes,
					Answer:  api.FactDoesNotHold,
					Line:    "Unattended security updates have not completed in the last 36 hours.",
					Details: []string{
						"/var/log/unattended-upgrades/unattended-upgrades.log: last successful run was 41h ago.",
						"apt-daily-upgrade.timer reports next run in 3h 14m.",
					},
				},
			},
		},
		ObservedAt: now,
	}
}

func (*previewStatus) Close() {}

type previewJobs struct {
	status *previewStatus
	cfg    *config.AppConfig
}

func (j *previewJobs) Start(kind string, params any) <-chan app.JobUpdate {
	ch := make(chan app.JobUpdate, 8)
	go func() {
		defer close(ch)
		switch kind {
		case api.KindServiceAction:
			p, _ := params.(api.ServiceActionParams)
			time.Sleep(350 * time.Millisecond)
			req, err := servicecontrol.New(p.Unit, p.Action)
			if err != nil {
				ch <- app.JobUpdate{Outcome: app.JobFailed, Final: true, Err: err}
				return
			}
			running := p.Action != "stop"
			j.status.setService(req.Service(), running)
			state := "active"
			if !running {
				state = "inactive"
			}
			raw, _ := json.Marshal(servicecontrol.Completion{Unit: req.Unit(), Action: p.Action, State: state})
			ch <- app.JobUpdate{
				Job:     api.Job{ID: "preview-svc", Kind: kind, State: api.JobDone, Result: raw},
				Outcome: app.JobCompleted,
				Final:   true,
			}

		case api.KindPackageUpdate:
			steps := []string{"Updating package lists", "Upgrading Debian packages", "Cleaning up"}
			for i := range steps {
				ch <- app.JobUpdate{
					Job: api.Job{
						ID:         "preview-pkg",
						Kind:       kind,
						State:      api.JobStarted,
						Steps:      steps,
						StepNumber: i + 1,
					},
					Outcome: app.JobRunning,
				}
				time.Sleep(500 * time.Millisecond)
			}
			ch <- app.JobUpdate{
				Job:     api.Job{ID: "preview-pkg", Kind: kind, State: api.JobDone, Steps: steps, StepNumber: len(steps)},
				Outcome: app.JobCompleted,
				Final:   true,
			}

		case api.KindMoneroInstall:
			steps := []string{
				"Checking disk space",
				"Downloading Monero over Tor",
				"Verifying SHA-256 signature",
				"Configuring Tor hidden service",
				"Starting monerod",
			}
			starts := make([]time.Time, 0, len(steps))
			ends := make([]time.Time, 0, len(steps))
			for i := range steps {
				starts = append(starts, time.Now())
				ch <- app.JobUpdate{
					Job: api.Job{
						ID:         "preview-monero-install",
						Kind:       kind,
						State:      api.JobStarted,
						Steps:      steps,
						StepNumber: i + 1,
						StepStarts: append([]time.Time(nil), starts...),
						StepEnds:   append([]time.Time(nil), ends...),
					},
					Outcome: app.JobRunning,
				}
				time.Sleep(450 * time.Millisecond)
				ends = append(ends, time.Now())
			}
			j.cfg.MoneroEnabled = true
			ch <- app.JobUpdate{
				Job: api.Job{
					ID:         "preview-monero-install",
					Kind:       kind,
					State:      api.JobDone,
					Steps:      steps,
					StepNumber: len(steps),
					StepStarts: starts,
					StepEnds:   ends,
				},
				Outcome: app.JobCompleted,
				Final:   true,
			}

		case api.KindReboot:
			time.Sleep(300 * time.Millisecond)
			ch <- app.JobUpdate{
				Job:     api.Job{ID: "preview-reboot", Kind: kind, State: api.JobDone},
				Outcome: app.JobCompleted,
				Final:   true,
			}

		default:
			time.Sleep(300 * time.Millisecond)
			ch <- app.JobUpdate{
				Job:     api.Job{ID: "preview-job", Kind: kind, State: api.JobDone},
				Outcome: app.JobCompleted,
				Final:   true,
			}
		}
	}()
	return ch
}

func (j *previewJobs) Watch(id string) <-chan app.JobUpdate {
	ch := make(chan app.JobUpdate)
	close(ch)
	return ch
}

func (j *previewJobs) Latest(kind string) (api.Job, bool, error) {
	return api.Job{}, false, nil
}

func (*previewJobs) Close() {}

type previewAccounts struct {
	ssh       *app.SSHAccess
	accounts  []accountaccess.Account
	access    map[string]accountaccess.SystemAccess
	sourceKey map[string][]app.SSHKey
}

func newPreviewAccounts(ssh *app.SSHAccess, keyA, keyB, keyC string) *previewAccounts {
	parsedA, _ := app.ParseSSHKey(keyA)
	parsedB, _ := app.ParseSSHKey(keyB)
	parsedC, _ := app.ParseSSHKey(keyC)
	return &previewAccounts{
		ssh: ssh,
		accounts: []accountaccess.Account{
			{Name: "vpn", UID: 1001, GID: 1001, Home: "/home/vpn", Shell: "/bin/bash"},
			{Name: "debian", UID: 1000, GID: 1000, Home: "/home/debian", Shell: "/bin/bash"},
			{Name: "root", UID: 0, GID: 0, Home: "/root", Shell: "/bin/bash"},
		},
		access: map[string]accountaccess.SystemAccess{
			"vpn":    accountaccess.AccessPassword,
			"debian": accountaccess.AccessPasswordless,
			"root":   accountaccess.AccessRoot,
		},
		sourceKey: map[string][]app.SSHKey{
			"vpn":    {parsedA, parsedB},
			"debian": {parsedA, parsedC},
			"root":   {parsedC},
		},
	}
}

func (p *previewAccounts) List() (accountaccess.Inventory, error) {
	return accountaccess.Inventory{Accounts: p.accounts, Access: p.access}, nil
}

func (p *previewAccounts) Inspect(ref accountaccess.Ref) (app.AccountDetails, error) {
	var acct accountaccess.Account
	for _, a := range p.accounts {
		if a.Ref() == ref {
			acct = a
			break
		}
	}
	ownerKeys, _ := p.ssh.ListKeys()
	auth := map[string]bool{}
	for _, k := range ownerKeys {
		auth[k.Fingerprint] = true
	}
	return app.AccountDetails{
		Detail: accountaccess.Detail{
			Account: acct,
			Groups:  []string{acct.Name, "sudo", "systemd-journal"},
			Source: sshkeys.Source{
				Path: filepath.Join(acct.Home, ".ssh", "authorized_keys"),
				Keys: p.sourceKey[acct.Name],
			},
		},
		Authorized: auth,
	}, nil
}

func (p *previewAccounts) Import(req app.AccountKeyImport) error {
	return p.ssh.AddKey(req.Key.RawLine)
}

func (*previewAccounts) Close() {}

type previewNodeUpdates struct {
	withUpdate bool
}

func (u *previewNodeUpdates) Prepare(version string) (protocol.Review, error) {
	return protocol.Review{
		Source: protocol.Versions{VPN: "0.8.0"},
		Manifest: protocol.Manifest{
			Version: version,
			Summary: "Preview release with TUI redesign, mouse navigation, floating modals, and scrollable in-TUI service logs.",
		},
	}, nil
}

func (u *previewNodeUpdates) LastPrepare() (app.PrepareJob, bool, error) {
	return app.PrepareJob{}, false, nil
}

func (u *previewNodeUpdates) AwaitPrepare(id string) (protocol.Review, error) {
	return u.Prepare("0.8.1")
}

func (u *previewNodeUpdates) Start(version string) (protocol.Status, error) {
	return protocol.Status{
		ID:         "preview-update",
		Version:    version,
		Phase:      "complete",
		Steps:      []string{"Verify archive", "Stage binary", "Reload vpnd"},
		StepNumber: 3,
	}, nil
}

func (u *previewNodeUpdates) Status() (protocol.Status, error) {
	return protocol.Status{}, nil
}

func (u *previewNodeUpdates) Resume(id string) (protocol.Status, error) {
	return protocol.Status{}, nil
}

func (u *previewNodeUpdates) Cancel(id string) (protocol.Status, error) {
	return protocol.Status{}, nil
}

func previewReadJournal(unit string) (string, error) {
	base := time.Now().Add(-45 * time.Minute)
	var b strings.Builder
	messages := map[string][]string{
		"ssh.service": {
			"Server listening on 0.0.0.0 port 22.",
			"Accepted publickey for vpn from 198.51.100.14 port 54128 ssh2: ED25519 SHA256:previewKeyA",
			"pam_unix(sshd:session): session opened for user vpn(uid=1001) by (uid=0)",
			"Received disconnect from 203.0.113.42 port 49201:11: Bye Bye [preauth]",
			"Connection closed by authenticating user root 203.0.113.42 port 49201 [preauth]",
			"Accepted publickey for vpn from 198.51.100.14 port 55002 ssh2: ED25519 SHA256:previewKeyB",
		},
		"tor.service": {
			"Tor 0.4.8.16 running on Linux with Libevent 2.1.12-stable, OpenSSL 3.5.0, Zlib 1.3.1.",
			"Opening Socks listener on 127.0.0.1:9050",
			"Opening Control listener on /run/tor/control",
			"Bootstrapped 50% (loading_descriptors): Loading relay descriptors",
			"Bootstrapped 85% (finishing_handshake): Finishing handshake with first hop",
			"Bootstrapped 100% (done): Done",
			"Hidden service /var/lib/tor/monero-rpc published descriptor to HSDir.",
		},
		"tor@default.service": {
			"Tor 0.4.8.16 running on Linux with Libevent 2.1.12-stable, OpenSSL 3.5.0, Zlib 1.3.1.",
			"Opening Socks listener on 127.0.0.1:9050",
			"Opening Control listener on /run/tor/control",
			"Bootstrapped 50% (loading_descriptors): Loading relay descriptors",
			"Bootstrapped 85% (finishing_handshake): Finishing handshake with first hop",
			"Bootstrapped 100% (done): Done",
			"Hidden service /var/lib/tor/monero-rpc published descriptor to HSDir.",
		},
		"fail2ban.service": {
			"Changed logging target to SYSLOG for Fail2ban v1.1.0",
			"Jail 'sshd' started (backend=systemd, bantime=1h, maxretry=5)",
			"[sshd] Found 203.0.113.42 - authentication failure",
			"[sshd] Ban 203.0.113.42",
			"[sshd] Unban 192.0.2.88",
		},
		"monerod.service": {
			"Monero 'Fluorine Fermi' (v0.18.5.5-release) starting on mainnet (pruned)",
			"Binding P2P on 127.0.0.1:18080 (anonymous inbound via Tor)",
			"Binding restricted RPC on 127.0.0.1:18089 with digest auth",
			"Synced 3248700/3412000 (95.2%, 163300 left)",
			"Synced 3248820/3412000 (95.2%, 163180 left)",
			"Synced 3248910/3412000 (95.2%, 163090 left)",
		},
	}
	sample := messages[unit]
	if len(sample) == 0 {
		sample = []string{
			"Started " + unit + ".",
			"Health check passed.",
			"Reloaded configuration cleanly.",
		}
	}
	for i := range 60 {
		ts := base.Add(time.Duration(i*45) * time.Second).Format("Dec 21 15:04:05")
		msg := sample[i%len(sample)]
		fmt.Fprintf(&b, "%s node %s[1042]: %s\n", ts, strings.TrimSuffix(unit, ".service"), msg)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
