// internal/paths/paths.go

// Package paths centralizes all filesystem paths used by vpn.
// Every hardcoded path in the project should be defined here.
package paths

// ── Configuration ────────────────────────────────────────

const (
	ConfigDir      = "/etc/vpn"
	ConfigFile     = "/etc/vpn/config.json"
	FirewallConfig = ConfigDir + "/firewall.nft"

	VarLibVPN = "/var/lib/vpn"

	// PrivateDir contains root-authoritative lifecycle and
	// security-workflow state. Every ancestor remains root
	// controlled. The vpn operator cannot replace these files.
	PrivateDir = VarLibVPN + "/private"

	// LayoutVersion records the exact supported base-install
	// generation. InstallStateFile is the bounded base-install
	// progress ledger. PasswordPendingMarker is a legacy marker from
	// older unattended installs and is refused on sight.
	LayoutVersion         = PrivateDir + "/layout-version"
	InstallStateFile      = PrivateDir + "/install-state.json"
	PasswordPendingMarker = PrivateDir + "/password-pending"
	// JobsDir holds one folder per job of the vpn API, root only.
	JobsDir = PrivateDir + "/jobs"
	// FirewallPorts holds the sorted SSH ports the install's firewall step
	// opened, one per line, so verification and Put back know what the install
	// allowed without opening ports added later.
	FirewallPorts = PrivateDir + "/firewall-ports"
	// LegacyFirewallRules is the iptables-save snapshot written by v0.8.0's
	// UFW firewall step, removed by the ufw-to-nftables update migration.
	LegacyFirewallRules = PrivateDir + "/firewall-rules"

	// MoneroRPCOnionKey and MoneroRPCOnionID hold the root-only Ed25519 v3
	// key and service ID for Monero's Tor RPC hidden service, registered via
	// Tor's control socket without touching /etc/tor/torrc.
	MoneroRPCOnionKey = PrivateDir + "/monero-rpc-onion.key"
	MoneroRPCOnionID  = PrivateDir + "/monero-rpc-onion.id"

	// StateDir is the staging board: root:vpn 0750, holding deliberately
	// staged non-root-authoritative facts and credentials the TUI reads.
	StateDir            = VarLibVPN + "/state"
	StateMoneroRPCPass  = StateDir + "/monero-rpc-pass"
	StateMoneroRPCOnion = StateDir + "/monero-rpc-onion"

	// InstallBootstrap is a short-lived, root-owned indication that
	// lifecycle authority is being published. Its name carries the layout
	// number, so an interruption before the normal private tree exists
	// remains unambiguous. It lives beside VarLibVPN because it must exist
	// before that tree is created. Any other name with the prefix is
	// refused, such as the names the Bitcoin and Lightning node used.
	InstallBootstrapPrefix = "/var/lib/vpn-install-bootstrap-"
	InstallBootstrap       = InstallBootstrapPrefix + "service-layout-2"

	// RuntimeDir, InstallLock, InstallSocket, and InstallStatus are transient
	// runtime state for the background installer worker. The stable lock is
	// deliberately separate from the atomically replaced durable ledger.
	RuntimeDir    = "/run/vpn"
	InstallLock   = RuntimeDir + "/install.lock"
	InstallSocket = RuntimeDir + "/install.sock"
	InstallStatus = RuntimeDir + "/install-status.json"
	// OperationsLock makes a change's acceptance one step, and the update
	// worker holds it for its run.
	OperationsLock = RuntimeDir + "/operations.lock"
	// PromiseFactsSeen holds the answers vpnd last gave to a read of the
	// promise facts, so vpn.log gets a line only when one changes. It is
	// gone after a restart.
	PromiseFactsSeen = RuntimeDir + "/promise-facts.json"
)

// ── Tor ──────────────────────────────────────────────────

const (
	// Torrc is Debian's own file. vpn reads it before an install and never
	// writes it.
	Torrc = "/etc/tor/torrc"

	// TorControlSocket and TorControlCookie are set by Debian's
	// tor-service-defaults-torrc. Only root and Tor's own account can use
	// them.
	TorControlSocket = "/run/tor/control"
	TorControlCookie = "/run/tor/control.authcookie"
)

// ── Systemd ──────────────────────────────────────────────

const (
	// NFTablesDropIn overrides Debian's nftables.service so it loads only
	// vpn's firewall file (/etc/vpn/firewall.nft) and removes only table inet
	// vpn_firewall on stop instead of flushing the entire ruleset (which would
	// wipe fail2ban's table inet f2b-table).
	NFTablesDropIn = "/etc/systemd/system/nftables.service.d/90-vpn.conf"

	// TorRestartDropIn makes systemd wait 30 seconds between restarts of the
	// real Tor after a crash. With systemd's defaults it gives up after five
	// quick tries.
	TorRestartDropIn = "/etc/systemd/system/tor@default.service.d/90-vpn-restart.conf"

	// TorMoneroOnionDropIn asks systemd to start vpn-monero-onion.service
	// whenever tor@default.service starts or restarts, re-registering the
	// detached hidden service without touching /etc/tor/torrc.
	TorMoneroOnionDropIn = "/etc/systemd/system/tor@default.service.d/95-vpn-monero-onion.conf"
	MoneroOnionService   = "/etc/systemd/system/vpn-monero-onion.service"
	MoneroService        = "/etc/systemd/system/monerod.service"

	// vpnd's socket-activated units. The socket node's ownership
	// and mode (root:vpn 0660, created by systemd before vpnd ever
	// runs) ARE the authentication for the vpn API. The service is
	// started by traffic and exits when idle.
	VPNDSocket         = "/run/vpnd.sock"
	VPNDSocketUnit     = "/etc/systemd/system/vpnd.socket"
	VPNDServiceUnit    = "/etc/systemd/system/vpnd.service"
	VPNDSocketUnitName = "vpnd.socket"
)

// ── Logs ─────────────────────────────────────────────────

const (
	LogFile = "/var/log/vpn.log"
	// LogRotate is vpn's file for Debian's logrotate, which keeps LogFile
	// to a fixed size.
	LogRotate = "/etc/logrotate.d/vpn"
)

// ── System ───────────────────────────────────────────────

const (
	OSRelease   = "/etc/os-release"
	SudoersFile = "/etc/sudoers"
	SudoersDir  = "/etc/sudoers.d"

	// UFWDefault is Debian's ufw defaults file. Fresh installs never touch it;
	// the ufw-to-nftables migration restores IPV6=no -> IPV6=yes on v0.8.0 nodes.
	UFWDefault = "/etc/default/ufw"
	// SSHDDropIn precedes ordinary provider drop-ins. Its Match blocks scope
	// owner authentication. Effective policy is verified before SSH restarts.
	SSHDDropIn = "/etc/ssh/sshd_config.d/00-vpn-hardening.conf"

	Fail2banJail = "/etc/fail2ban/jail.local"
	// AutoUpgrades and UnattendedUpgrades are the two settings files of
	// Debian's unattended-upgrades package. vpn reads them and never writes
	// them.
	AutoUpgrades       = "/etc/apt/apt.conf.d/20auto-upgrades"
	UnattendedUpgrades = "/etc/apt/apt.conf.d/50unattended-upgrades"
	AptTor             = "/etc/apt/apt.conf.d/99-vpn-apt-tor"
	// AptSourcesDir is vpn's own folder of apt sources. AptTor points apt at
	// it, and the machine's own source files stay as they were.
	AptSourcesDir = "/etc/apt/vpn.sources.d"
	AptSources    = AptSourcesDir + "/vpn-debian.sources"
	// AptNightly holds vpn's values for Debian's nightly job. It is read
	// after Debian's two files.
	AptNightly      = "/etc/apt/apt.conf.d/99-vpn-nightly"
	AptRebootCheck  = "/etc/apt/apt.conf.d/99-vpn-reboot-check"
	DisableIPv6Conf = "/etc/sysctl.d/99-disable-ipv6.conf"

	// JournaldDropIn keeps the system journal on disk. Its name sorts after
	// the machine's own journald files, so its setting wins.
	JournaldDropIn    = "/etc/systemd/journald.conf.d/zz-vpn-journal.conf"
	JournalDir        = "/var/log/journal"
	JournalRuntimeDir = "/run/log/journal"
	MachineID         = "/etc/machine-id"
)

// ── User ─────────────────────────────────────────────────

const (
	// AdminUser is the node's admin login, the same name as the
	// binary, so there is one name to know.
	AdminUser          = "vpn"
	AdminHome          = "/home/" + AdminUser
	AdminBashProfile   = AdminHome + "/.bash_profile"
	AuthorizedKeysFile = AdminHome + "/.ssh/authorized_keys"
	// ReleasesFolder is where the owner may put release files the node
	// would otherwise download. It belongs to the owner, so its contents
	// are untrusted. Every installed node reads this path, so it never
	// changes.
	ReleasesFolder = AdminHome + "/releases"

	// AdminSudoers is the owner grant installed after initial password creation.
	// Unmarked pre-existing policy remains a fresh-install conflict.
	AdminSudoers = "/etc/sudoers.d/" + AdminUser

	// BinaryPath is where the installer places the running
	// binary, and where a Node Update installs new ones.
	BinaryPath = "/usr/local/bin/vpn"
)

// ── Cache ────────────────────────────────────────────────

const (
	VersionCacheDir  = AdminHome + "/.cache/vpn"
	VersionCacheFile = VersionCacheDir + "/latest-version"
)

// ── Monero ───────────────────────────────────────────────

const (
	MoneroBinary     = "/usr/local/bin/monerod"
	MoneroConfigDir  = "/etc/monero"
	MoneroConfigFile = MoneroConfigDir + "/monerod.conf"
	MoneroDataDir    = "/var/lib/monero"
	MoneroLogDir     = "/var/log/monero"
	MoneroLogFile    = MoneroLogDir + "/monero.log"
)
