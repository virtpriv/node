package host

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/virtpriv/node/internal/bytesize"
	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/servicecontrol"
	"github.com/virtpriv/node/internal/system"
	"github.com/virtpriv/node/internal/update/files"
)

const (
	// MoneroRPCUser is the username for monerod's HTTP Digest RPC auth on both
	// local loopback (18081) and the Tor-exposed restricted port (18089).
	MoneroRPCUser = "vpn"
	// MoneroRPCPort is the loopback-only unrestricted RPC port read by the TUI.
	MoneroRPCPort = 18081
	// MoneroRestrictedRPCPort is the loopback-bound restricted RPC port
	// forwarded over the node's Tor v3 hidden service for remote wallets.
	MoneroRestrictedRPCPort = 18089
	// MoneroP2PPort is the loopback-bound P2P port (hide-my-port=1, Tor-only).
	MoneroP2PPort = 18080

	// MoneroMinFreeBytes is the minimum free disk space on /var/lib required
	// before installing the pruned Monero node add-on (150 GiB).
	MoneroMinFreeBytes uint64 = 150 * 1024 * 1024 * 1024
)

var moneroResiduePaths = []string{
	paths.MoneroBinary,
	paths.MoneroConfigDir,
	paths.MoneroDataDir,
	paths.MoneroLogDir,
	paths.MoneroService,
	paths.MoneroOnionService,
	paths.TorMoneroOnionDropIn,
	paths.MoneroRPCOnionKey,
	paths.MoneroRPCOnionID,
	paths.StateMoneroRPCPass,
	paths.StateMoneroRPCOnion,
}

// moneroResiduePresent conservatively detects known Monero add-on artifacts
// before a fresh install attempt. Any evidence causes refusal without
// mutation. Retained-state recovery is not supported.
func moneroResiduePresent() (bool, error) {
	for _, path := range moneroResiduePaths {
		if _, err := os.Lstat(path); err == nil {
			return true, nil
		} else if !os.IsNotExist(err) {
			return false, fmt.Errorf("inspect Monero residue %s: %w", path, err)
		}
	}
	if _, err := user.Lookup(moneroUser); err == nil {
		return true, nil
	} else {
		var unknown user.UnknownUserError
		if !errors.As(err, &unknown) {
			return false, fmt.Errorf("inspect Monero user: %w", err)
		}
	}
	return false, nil
}

var (
	torBinaryPresentForMonero = func() bool {
		_, err := exec.LookPath("tor")
		return err == nil
	}
	torServiceEnabledForMonero = func() bool {
		return system.RunSilent("systemctl", "is-enabled", "--quiet", "tor") == nil
	}
	torServiceActiveForMonero = func() bool {
		return system.IsServiceActive(servicecontrol.Unit("tor"))
	}
	readVarLibFreeBytes = func() (uint64, error) {
		var st syscall.Statfs_t
		if err := syscall.Statfs("/var/lib", &st); err != nil {
			return 0, fmt.Errorf("read free disk space on /var/lib: %w", err)
		}
		return st.Bavail * uint64(st.Bsize), nil
	}
)

// verifyMoneroInstallPrerequisites runs before any mutation on the node.
// Tor must already be installed, enabled and active, and /var/lib must have
// at least MoneroMinFreeBytes free for the pruned blockchain and headroom.
func verifyMoneroInstallPrerequisites() error {
	if !torBinaryPresentForMonero() {
		return errors.New("refusing Monero installation: Tor is not installed")
	}
	if !torServiceEnabledForMonero() {
		return errors.New("refusing Monero installation: Tor is not enabled")
	}
	if !torServiceActiveForMonero() {
		return errors.New("refusing Monero installation: Tor is not active")
	}
	freeBytes, err := readVarLibFreeBytes()
	if err != nil {
		return err
	}
	if freeBytes < MoneroMinFreeBytes {
		return fmt.Errorf(
			"refusing Monero installation: /var/lib has %s free, at least 150 GiB is required for a pruned node",
			bytesize.Format(freeBytes))
	}
	return nil
}

type moneroDirSpec struct {
	path  string
	owner string
	mode  os.FileMode
}

func moneroDirSpecs() []moneroDirSpec {
	owner := moneroUser + ":" + moneroUser
	return []moneroDirSpec{
		{paths.MoneroConfigDir, owner, 0o700},
		{paths.MoneroDataDir, owner, 0o700},
		{paths.MoneroLogDir, owner, 0o700},
	}
}

func createMoneroDirs() error {
	for _, d := range moneroDirSpecs() {
		if err := system.RunRoot("mkdir", "-p", d.path); err != nil {
			return err
		}
		if err := system.RunRoot("chown", d.owner, d.path); err != nil {
			return err
		}
		if err := system.RunRoot("chmod", fmt.Sprintf("%o", d.mode), d.path); err != nil {
			return err
		}
	}
	return nil
}

// renderMoneroConfig builds the complete Tor-only, pruned mainnet monerod.conf.
func renderMoneroConfig(rpcPassword string) string {
	return fmt.Sprintf(`# Virtual Private Node — Monero Daemon configuration
# Pruned mainnet node routed exclusively through Tor.

data-dir=%s
log-file=%s
log-level=0
max-log-file-size=10485760
max-log-files=3

# Storage: pruned blockchain (~105 GiB)
prune-blockchain=1
sync-pruned-blocks=1

# Network: Tor-only outbound P2P and transaction relay, no inbound clearnet P2P
proxy=127.0.0.1:9050
tx-proxy=tor,127.0.0.1:9050,16
p2p-bind-ip=127.0.0.1
p2p-bind-port=%d
hide-my-port=1
no-zmq=1
disable-dns-checkpoints=1
check-updates=disabled

# RPC: loopback only. %d is local admin (TUI); %d is restricted (wallets over Tor).
rpc-bind-ip=127.0.0.1
rpc-bind-port=%d
rpc-restricted-bind-ip=127.0.0.1
rpc-restricted-bind-port=%d
rpc-ssl=disabled
rpc-login=%s:%s
`,
		paths.MoneroDataDir,
		paths.MoneroLogFile,
		MoneroP2PPort,
		MoneroRPCPort,
		MoneroRestrictedRPCPort,
		MoneroRPCPort,
		MoneroRestrictedRPCPort,
		MoneroRPCUser,
		rpcPassword,
	)
}

func monerodVersion() (string, error) {
	return system.RunOutputWithTimeout(10*time.Second, paths.MoneroBinary, "--version")
}

// writeAndVerifyMoneroConfig writes monerod.conf and verifies both the
// installed binary version and every required Tor-only, pruned and loopback
// directive before monerod is ever started.
func writeAndVerifyMoneroConfig(rpcPassword string) error {
	rendered := renderMoneroConfig(rpcPassword)
	if err := system.WriteFileRootOwned(paths.MoneroConfigFile,
		[]byte(rendered), 0o640, moneroUser, moneroUser); err != nil {
		return err
	}
	return verifyMoneroConfig()
}

func verifyMoneroConfig() error {
	verOut, err := monerodVersion()
	if err != nil {
		return fmt.Errorf("monerod --version: %w", err)
	}
	if !strings.Contains(verOut, "v"+component.MoneroVersion) {
		return fmt.Errorf("version tripwire: installed monerod is not the pinned v%s: %q",
			component.MoneroVersion, strings.TrimSpace(verOut))
	}
	data, err := system.ReadFileRoot(paths.MoneroConfigFile)
	if err != nil {
		return fmt.Errorf("re-read %s: %w", paths.MoneroConfigFile, err)
	}
	return verifyMoneroConfigContent(string(data))
}

func verifyMoneroConfigContent(content string) error {
	required := []string{
		"prune-blockchain=1",
		"proxy=127.0.0.1:9050",
		"tx-proxy=tor,127.0.0.1:9050,16",
		"p2p-bind-ip=127.0.0.1",
		"hide-my-port=1",
		"no-zmq=1",
		"disable-dns-checkpoints=1",
		"check-updates=disabled",
		"rpc-bind-ip=127.0.0.1",
		fmt.Sprintf("rpc-bind-port=%d", MoneroRPCPort),
		"rpc-restricted-bind-ip=127.0.0.1",
		fmt.Sprintf("rpc-restricted-bind-port=%d", MoneroRestrictedRPCPort),
		"rpc-ssl=disabled",
	}
	for _, want := range required {
		if !strings.Contains(content, want) {
			return fmt.Errorf("config self-verify failed: %s missing, refusing to start monerod", want)
		}
	}
	if strings.Contains(content, "proxy-allow-dns-leaks") {
		return errors.New("config self-verify failed: proxy-allow-dns-leaks must not be set")
	}
	logger.Install("Monero config self-verify passed (pinned version, Tor-only, pruned, loopback RPC)")
	return nil
}

func moneroServiceUnit() string {
	return fmt.Sprintf(`[Unit]
Description=Monero Daemon
After=network-online.target tor@default.service
Wants=network-online.target tor@default.service

[Service]
Type=simple
User=%s
Group=%s
ExecStart=%s --config-file %s --non-interactive
Restart=on-failure
RestartSec=30
TimeoutStopSec=300
LimitNOFILE=65536

StandardOutput=journal
StandardError=journal

NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=%s %s
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
ProtectProc=invisible
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
RemoveIPC=yes
# monerod aborts at startup without AF_NETLINK
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged
CapabilityBoundingSet=
UMask=0077
# MemoryDenyWriteExecute is omitted: it breaks the RandomX JIT

[Install]
WantedBy=multi-user.target
`, moneroUser, moneroUser, paths.MoneroBinary, paths.MoneroConfigFile, paths.MoneroDataDir, paths.MoneroLogDir)
}

func moneroOnionServiceUnit() string {
	return fmt.Sprintf(`[Unit]
Description=Register Monero RPC Tor Hidden Service
After=tor@default.service
BindsTo=tor@default.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=%s register-monero-onion

[Install]
WantedBy=tor@default.service
`, paths.BinaryPath)
}

const torMoneroOnionDropIn = "# Re-register Monero's detached Tor RPC hidden service whenever Tor starts\n" +
	"[Unit]\nWants=vpn-monero-onion.service\n"

func writeMoneroServiceUnits() error {
	if err := system.WriteFileRoot(paths.MoneroService, []byte(moneroServiceUnit()), 0o644); err != nil {
		return err
	}
	if err := system.WriteFileRoot(paths.MoneroOnionService, []byte(moneroOnionServiceUnit()), 0o644); err != nil {
		return err
	}
	dir := filepath.Dir(paths.TorMoneroOnionDropIn)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create Tor drop-in directory: %w", err)
	}
	if err := files.Sync(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := system.WriteFileRoot(paths.TorMoneroOnionDropIn, []byte(torMoneroOnionDropIn), 0o644); err != nil {
		return err
	}
	return system.RunRoot("systemctl", "daemon-reload")
}

func enableMoneroOnionService() error {
	if err := system.RunRoot("systemctl", "enable", "vpn-monero-onion.service"); err != nil {
		return err
	}
	return system.RunRoot("systemctl", "start", "vpn-monero-onion.service")
}

var moneroServiceCommand = system.RunRoot

func stopMoneroFailSafe() error {
	stopErr := moneroServiceCommand("systemctl", "stop", "monerod.service")
	disableErr := moneroServiceCommand("systemctl", "disable", "monerod.service")
	return errors.Join(stopErr, disableErr)
}

func failMoneroStart(cause error) error {
	if err := stopMoneroFailSafe(); err != nil {
		return errors.Join(cause, fmt.Errorf("could not confirm monerod stop/disable, administrator action is required: %w", err))
	}
	return fmt.Errorf("monerod stopped and disabled: %w", cause)
}

func startMonero() error {
	if err := system.RunRoot("systemctl", "enable", "monerod.service"); err != nil {
		return err
	}
	if err := system.RunRoot("systemctl", "start", "monerod.service"); err != nil {
		return failMoneroStart(err)
	}
	// Confirm monerod stays active and opens its loopback RPC port.
	addr := fmt.Sprintf("127.0.0.1:%d", MoneroRPCPort)
	for i := 0; i < 30; i++ {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			if system.IsServiceActive(servicecontrol.Unit("monerod")) {
				return nil
			}
		}
		time.Sleep(time.Second)
	}
	return failMoneroStart(errors.New("monerod did not open its loopback RPC port in time"))
}
