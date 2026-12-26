package host

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/system"
	"github.com/virtpriv/node/internal/update/files"
)

// nftablesDropIn overrides Debian's nftables.service so systemd loads only
// /etc/vpn/firewall.nft and removes only table inet vpn_firewall on stop.
// Debian's stock ExecStop runs `nft flush ruleset`, which would also wipe
// fail2ban's table inet f2b-table. Debian's unit file and /etc/nftables.conf
// remain untouched.
const nftablesDropIn = `# Virtual Private Node firewall service override.
# Loads only ` + paths.FirewallConfig + ` and removes only table ` + nftTableFamily + ` ` + nftTableName + `
# on stop, leaving fail2ban's table ` + nftTableFamily + ` ` + fail2banNFTTableName + ` untouched.
[Service]
ExecStart=
ExecStart=` + nftBin + ` -f ` + paths.FirewallConfig + `
ExecReload=
ExecReload=` + nftBin + ` -f ` + paths.FirewallConfig + `
ExecStop=
ExecStop=-` + nftBin + ` delete table ` + nftTableFamily + ` ` + nftTableName + `
`

var (
	observeSSHForFirewall    = ObserveInitialSSHState
	ensureFirewallDir        = ensureFirewallConfigDir
	writeFirewallConfigFile  = func(data []byte) error { return system.WriteFileRoot(paths.FirewallConfig, data, 0o644) }
	writeFirewallDropInFile  = writeNFTablesDropIn
	writeFirewallPortsFile   = func(data []byte) error { return system.WriteFileRoot(paths.FirewallPorts, data, 0o600) }
	readFirewallConfigFile   = func() ([]byte, error) { return os.ReadFile(paths.FirewallConfig) }
	readFirewallDropInFile   = func() ([]byte, error) { return os.ReadFile(paths.NFTablesDropIn) }
	readFirewallPortsFile    = func() ([]byte, error) { return os.ReadFile(paths.FirewallPorts) }
	runInitialFirewallCmd    = func(args ...string) error { return system.RunRoot(args[0], args[1:]...) }
	readFirewallUnitsForStep = readFirewallUnits
)

// normalizeFirewallPorts validates that ports is non-empty and every entry is
// a valid TCP port (1..65535), returning a sorted deduplicated copy.
func normalizeFirewallPorts(ports []int) ([]int, error) {
	if len(ports) == 0 {
		return nil, errors.New("at least one SSH port is required for the firewall")
	}
	out := slices.Clone(ports)
	slices.Sort(out)
	out = slices.Compact(out)
	for _, p := range out {
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("invalid SSH port %d", p)
		}
	}
	return out, nil
}

// renderFirewallNFT renders /etc/vpn/firewall.nft for the given SSH ports.
//
// The header declares and deletes table inet vpn_firewall before redefining it
// inside one atomic `nft -f` transaction. Declaring the table first ensures the
// delete succeeds even on a cold boot when the table does not exist yet, while
// never running a global `flush ruleset` that would wipe fail2ban's table inet
// f2b-table.
//
// Non-loopback IPv6 is dropped explicitly in both input and output with `drop`
// (never `reject with icmpv6`), so the ruleset loads cleanly even on kernels
// booted with ipv6.disable=1 and stays enforced if IPv6 is re-enabled later.
func renderFirewallNFT(sshPorts []int) (string, error) {
	ports, err := normalizeFirewallPorts(sshPorts)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Virtual Private Node firewall rules.\n")
	b.WriteString("# Manages only table inet vpn_firewall so fail2ban's table inet f2b-table\n")
	b.WriteString("# stays untouched across reloads.\n")
	b.WriteString("table inet vpn_firewall\n")
	b.WriteString("delete table inet vpn_firewall\n\n")
	b.WriteString("table inet vpn_firewall {\n")
	b.WriteString("\tchain input {\n")
	b.WriteString("\t\ttype filter hook input priority 0; policy drop;\n")
	b.WriteString("\t\tiif \"lo\" accept\n")
	b.WriteString("\t\tct state established,related accept\n")
	b.WriteString("\t\tct state invalid drop\n")
	b.WriteString("\t\tmeta nfproto ipv6 drop\n")
	b.WriteString("\t\tmeta nfproto ipv4 udp sport 67 udp dport 68 accept\n")
	for _, p := range ports {
		fmt.Fprintf(&b, "\t\tmeta nfproto ipv4 tcp dport %d accept\n", p)
	}
	b.WriteString("\t}\n\n")
	b.WriteString("\tchain forward {\n")
	b.WriteString("\t\ttype filter hook forward priority 0; policy drop;\n")
	b.WriteString("\t}\n\n")
	b.WriteString("\tchain output {\n")
	b.WriteString("\t\ttype filter hook output priority 0; policy accept;\n")
	b.WriteString("\t\toif != \"lo\" meta nfproto ipv6 drop\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n")
	return b.String(), nil
}

func formatFirewallPorts(ports []int) string {
	var b strings.Builder
	for _, p := range ports {
		fmt.Fprintf(&b, "%d\n", p)
	}
	return b.String()
}

func parseFirewallPorts(raw string) ([]int, error) {
	var ports []int
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		p, err := strconv.Atoi(line)
		if err != nil {
			return nil, fmt.Errorf("invalid port %q", line)
		}
		ports = append(ports, p)
	}
	return normalizeFirewallPorts(ports)
}

func readFirewallPorts() ([]int, error) {
	data, err := readFirewallPortsFile()
	if err != nil {
		return nil, unread{
			stands: errors.Is(err, fs.ErrNotExist),
			err:    fmt.Errorf("cannot read %s: %w", paths.FirewallPorts, unwrapPath(err)),
		}
	}
	ports, err := parseFirewallPorts(string(data))
	if err != nil {
		return nil, unread{
			stands: true,
			err:    fmt.Errorf("cannot parse %s: %w", paths.FirewallPorts, err),
		}
	}
	return ports, nil
}

// ensureFirewallConfigDir ensures /etc/vpn exists as a real directory with
// mode 0750. During step 3 of a fresh install the vpn group does not exist yet
// so /etc/vpn starts root:root 0750 and step 5 (CreateOperatorAccount) sets
// root:vpn 0750. When the vpn group already exists (resume, Put back, update),
// /etc/vpn gets root:vpn 0750 immediately.
func ensureFirewallConfigDir() error {
	info, err := os.Lstat(paths.ConfigDir)
	if err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is not a real directory", paths.ConfigDir)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect %s: %w", paths.ConfigDir, err)
	}
	if err := os.Mkdir(paths.ConfigDir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", paths.ConfigDir, err)
	}
	if grp, err := user.LookupGroup(paths.AdminUser); err == nil {
		if gid, err := strconv.Atoi(grp.Gid); err == nil {
			if err := os.Chown(paths.ConfigDir, 0, gid); err != nil {
				return fmt.Errorf("chown %s: %w", paths.ConfigDir, err)
			}
		}
	}
	if err := os.Chmod(paths.ConfigDir, 0o750); err != nil {
		return fmt.Errorf("chmod %s: %w", paths.ConfigDir, err)
	}
	return files.Sync(filepath.Dir(paths.ConfigDir))
}

func writeNFTablesDropIn() error {
	dir := filepath.Dir(paths.NFTablesDropIn)
	if err := os.Mkdir(dir, 0o755); err == nil {
		if err := os.Chmod(dir, 0o755); err != nil {
			return fmt.Errorf("set nftables drop-in directory mode: %w", err)
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create nftables drop-in directory: %w", err)
	}
	if info, err := os.Lstat(dir); err != nil {
		return err
	} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if err := files.Sync(filepath.Dir(dir)); err != nil {
		return err
	}
	return system.WriteFileRoot(paths.NFTablesDropIn, []byte(nftablesDropIn), 0o644)
}

// ConfigureInitialFirewall establishes the node's native nftables firewall
// baseline during initial installation. It opens only the SSH ports sshd
// currently listens on.
//
// The step observes sshd right before writing any file. Observation failure
// refuses the write. There is no cached-port or port-22 fallback. nftables
// itself comes from the base package step.
func ConfigureInitialFirewall() error {
	obs, err := observeSSHForFirewall()
	if err != nil {
		return fmt.Errorf("observe SSH ports before firewall setup: %w", err)
	}
	return applyFirewall(obs.Ports, true)
}

// applyFirewall writes /etc/vpn/firewall.nft, validates it with `nft -c -f`,
// installs the nftables.service drop-in, optionally records the install ports
// file, enables nftables.service at boot, and atomically loads the ruleset via
// `systemctl reload-or-restart nftables.service`.
func applyFirewall(sshPorts []int, recordPorts bool) error {
	ports, err := normalizeFirewallPorts(sshPorts)
	if err != nil {
		return err
	}
	rendered, err := renderFirewallNFT(ports)
	if err != nil {
		return err
	}
	if err := ensureFirewallDir(); err != nil {
		return err
	}
	if err := writeFirewallConfigFile([]byte(rendered)); err != nil {
		return err
	}
	if err := runInitialFirewallCmd(nftBin, "-c", "-f", paths.FirewallConfig); err != nil {
		return fmt.Errorf("validate %s: %w", paths.FirewallConfig, err)
	}
	if err := writeFirewallDropInFile(); err != nil {
		return err
	}
	if recordPorts {
		if err := writeFirewallPortsFile([]byte(formatFirewallPorts(ports))); err != nil {
			return err
		}
	}
	if units, err := readFirewallUnitsForStep(); err == nil {
		switch units[nftablesUnit].UnitFileState {
		case "masked":
			if err := runInitialFirewallCmd("systemctl", "unmask", nftablesUnit); err != nil {
				return err
			}
		case "masked-runtime":
			if err := runInitialFirewallCmd("systemctl", "unmask", "--runtime", nftablesUnit); err != nil {
				return err
			}
		}
	}
	if err := runInitialFirewallCmd("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := runInitialFirewallCmd("systemctl", "enable", nftablesUnit); err != nil {
		return err
	}
	return runInitialFirewallCmd("systemctl", "reload-or-restart", nftablesUnit)
}

// CheckFirewallRules is the fact "the firewall's rules are as the install set
// them": live table inet vpn_firewall, /etc/vpn/firewall.nft, the
// nftables.service drop-in, nftables.service state, and absence of competing
// firewall services, all verified against the SSH ports recorded at install.
func CheckFirewallRules() error {
	return checkFirewallRules(readNFTRuleset, readFirewallUnits)
}

func checkFirewallRules(
	readRS func() (parsedNFTRuleset, error),
	readUnits func() (map[string]firewallUnitInfo, error),
) error {
	savedPorts, err := readFirewallPorts()
	if err != nil {
		return err
	}
	wantNFT, err := renderFirewallNFT(savedPorts)
	if err != nil {
		return err
	}
	var f findings

	// 1. Live kernel ruleset must match install's exact ports with no foreign tables.
	rs, err := readRS()
	if err != nil {
		f.add("%v", err)
	} else {
		for _, k := range rs.tableOrd {
			if k == (nftTableKey{nftTableFamily, nftTableName}) || k == (nftTableKey{nftTableFamily, fail2banNFTTableName}) {
				continue
			}
			f.addLine(
				fmt.Sprintf("Unexpected nftables table: %s.", k),
				"found unexpected nftables table %s, which vpn did not set", k,
			)
		}
		checkVPNFirewallTable(&f, rs, savedPorts, true)
	}

	// 2. Persisted /etc/vpn/firewall.nft must match what install wrote.
	cfgData, err := readFirewallConfigFile()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			f.add("found %s missing, so the firewall will not load after a reboot", paths.FirewallConfig)
		} else {
			f.add("%v", cannotRead("", fmt.Errorf("cannot read %s: %w", paths.FirewallConfig, unwrapPath(err))))
		}
	} else if string(cfgData) != wantNFT {
		f.add("found %s changed from what the install wrote", paths.FirewallConfig)
	}

	// 3. Systemd drop-in must match what install wrote.
	dropInData, err := readFirewallDropInFile()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			f.add("found %s missing, so %s will not load %s", paths.NFTablesDropIn, nftablesUnit, paths.FirewallConfig)
		} else {
			f.add("%v", cannotRead("", fmt.Errorf("cannot read %s: %w", paths.NFTablesDropIn, unwrapPath(err))))
		}
	} else if string(dropInData) != nftablesDropIn {
		f.add("found %s changed from what the install wrote", paths.NFTablesDropIn)
	}

	// 4. nftables.service must be enabled, active, and loaded with vpn's drop-in;
	// competing firewall services must stay disabled and inactive.
	units, err := readUnits()
	if err != nil {
		f.add("%v", err)
	} else {
		checkNFTablesUnit(&f, units)
		checkCompetingFirewallUnits(&f, units, false)
	}

	return f.err("Undo", "so only SSH reaches the machine")
}

// ── Preflight competing-firewall check ───────────────────

func nftInstalled() bool {
	if _, err := os.Stat(nftBin); err == nil {
		return true
	}
	_, err := exec.LookPath("nft")
	return err == nil
}

func lookUpSystemTool(name string) (string, bool) {
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	p := filepath.Join("/usr/sbin", name)
	if _, err := os.Stat(p); err == nil {
		return p, true
	}
	return "", false
}

// CheckNoCompetingFirewall verifies during preflight that no pre-existing
// firewall service or netfilter ruleset conflicts with vpn's native nftables
// firewall. On a resumed install where vpn already wrote its nftables drop-in,
// nftables.service and table inet vpn_firewall (plus fail2ban's table inet
// f2b-table) are permitted while competing services and foreign tables are
// still refused.
func CheckNoCompetingFirewall() error {
	_, dropInErr := os.Lstat(paths.NFTablesDropIn)
	resumed := dropInErr == nil
	if dropInErr != nil && !errors.Is(dropInErr, fs.ErrNotExist) {
		return fmt.Errorf("cannot inspect %s: %w", paths.NFTablesDropIn, dropInErr)
	}
	return checkNoCompetingFirewall(
		resumed,
		readFirewallUnits,
		nftInstalled,
		readNFTRuleset,
		func(name string) (string, bool, error) {
			bin, ok := lookUpSystemTool(name)
			if !ok {
				return "", false, nil
			}
			out, err := askTool(questionTimeout, bin)
			return out, true, err
		},
	)
}

func checkNoCompetingFirewall(
	resumed bool,
	readUnits func() (map[string]firewallUnitInfo, error),
	hasNFT func() bool,
	readRS func() (parsedNFTRuleset, error),
	readIPTables func(string) (string, bool, error),
) error {
	var f findings
	units, err := readUnits()
	if err != nil {
		return err
	}
	checkCompetingFirewallUnits(&f, units, !resumed)

	if hasNFT() {
		rs, err := readRS()
		if err != nil {
			return err
		}
		for _, k := range rs.tableOrd {
			if resumed && (k == (nftTableKey{nftTableFamily, nftTableName}) || k == (nftTableKey{nftTableFamily, fail2banNFTTableName})) {
				continue
			}
			f.add("found existing nftables table %s on this machine", k)
		}
	} else {
		for _, tool := range []string{"iptables-save", "ip6tables-save"} {
			out, present, err := readIPTables(tool)
			if !present {
				continue
			}
			if err != nil {
				return fmt.Errorf("cannot read existing firewall rules with %s: %w", tool, err)
			}
			if iptablesSaveHasRules(out) {
				f.add("found existing firewall rules in %s on this machine", tool)
			}
		}
	}

	return f.err("Disable or clear", "before installing vpn on a clean machine")
}

// iptablesSaveHasRules reports whether iptables-save or ip6tables-save output
// contains any rule (-A) or any base chain with a policy other than ACCEPT.
func iptablesSaveHasRules(out string) bool {
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "-A ") {
			return true
		}
		if strings.HasPrefix(line, ":") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[1] != "-" && fields[1] != "ACCEPT" {
				return true
			}
		}
	}
	return false
}
