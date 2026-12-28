package host

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/system"
)

type firewallMigrationDeps struct {
	observeSSH       func() (SSHObservation, error)
	hasNFT           func() bool
	hasUFW           func() bool
	fileExists       func(string) (bool, error)
	readUnits        func() (map[string]firewallUnitInfo, error)
	readRuleset      func() (parsedNFTRuleset, error)
	askUFWAdded      func() (string, error)
	askUFWStatus     func() (string, error)
	applyFirewall    func(ports []int, recordPorts bool) error
	runRoot          func(args ...string) error
	readUFWDefault   func() ([]byte, error)
	writeUFWDefault  func([]byte) error
	removeLegacyFile func() error
	verifyOnlySSH    func() error
	verifyRules      func() error
}

func productionFirewallMigrationDeps() firewallMigrationDeps {
	return firewallMigrationDeps{
		observeSSH: observeSSHForFirewall,
		hasNFT:     nftInstalled,
		hasUFW: func() bool {
			_, ok := lookUpSystemTool("ufw")
			return ok
		},
		fileExists: func(p string) (bool, error) {
			_, err := os.Lstat(p)
			if err == nil {
				return true, nil
			}
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return false, err
		},
		readUnits:   readFirewallUnits,
		readRuleset: readNFTRuleset,
		askUFWAdded: func() (string, error) {
			bin, ok := lookUpSystemTool("ufw")
			if !ok {
				bin = "ufw"
			}
			return askTool(questionTimeout, bin, "show", "added")
		},
		askUFWStatus: func() (string, error) {
			bin, ok := lookUpSystemTool("ufw")
			if !ok {
				bin = "ufw"
			}
			return askTool(questionTimeout, bin, "status")
		},
		applyFirewall: applyFirewall,
		runRoot: func(args ...string) error {
			return system.RunRoot(args[0], args[1:]...)
		},
		readUFWDefault: func() ([]byte, error) {
			return system.ReadFileRoot(paths.UFWDefault)
		},
		writeUFWDefault: func(data []byte) error {
			return system.WriteFileRoot(paths.UFWDefault, data, 0o644)
		},
		removeLegacyFile: func() error {
			err := os.Remove(paths.LegacyFirewallRules)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		},
		verifyOnlySSH: CheckOnlySSHAnswers,
		verifyRules:   CheckFirewallRules,
	}
}

// CheckUFWToNFTablesMigration is the read-only precondition check for the
// ufw-to-nftables update host step. It runs before any host mutation so a
// refusal leaves Cancel available.
func CheckUFWToNFTablesMigration() error {
	return checkUFWToNFTablesMigration(productionFirewallMigrationDeps())
}

// MigrateUFWToNFTables migrates a v0.8.0 node from UFW to vpn's native
// nftables firewall in an SSH-safe, idempotent sequence:
//  1. Load table inet vpn_firewall and enable nftables.service first, while
//     UFW is still up, so there is never an unprotected gap and established or
//     new SSH connections on sshd's observed ports stay open.
//  2. Disable UFW (`ufw --force disable` and `systemctl disable --now ufw.service`).
//  3. Restore Debian's IPV6=yes in /etc/default/ufw if v0.8.0 changed it.
//  4. Delete empty or disabled-UFW no-op ip/ip6 iptables-nft tables left by UFW disable.
//  5. Remove v0.8.0's legacy /var/lib/vpn/private/firewall-rules snapshot.
//  6. Verify firewall.answers, firewall.rules, and fail2ban's table inet f2b-table.
func MigrateUFWToNFTables() error {
	return migrateUFWToNFTables(productionFirewallMigrationDeps())
}

func checkUFWToNFTablesMigration(d firewallMigrationDeps) error {
	obs, err := d.observeSSH()
	if err != nil {
		return fmt.Errorf("observe SSH ports before firewall migration: %w", err)
	}
	if !d.hasNFT() {
		return fmt.Errorf("nftables (%s) is not installed", nftBin)
	}
	units, err := d.readUnits()
	if err != nil {
		return err
	}
	if u := units[nftablesUnit]; u.LoadState != "loaded" {
		return fmt.Errorf("%s is not loaded (LoadState=%q)", nftablesUnit, u.LoadState)
	}
	for _, name := range []string{"firewalld.service", "netfilter-persistent.service"} {
		if u, ok := units[name]; ok && (unitIsActive(u) || unitIsEnabled(u)) {
			return fmt.Errorf("%s is active or enabled and conflicts with vpn's nftables firewall", name)
		}
	}

	hasDropIn, err := d.fileExists(paths.NFTablesDropIn)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", paths.NFTablesDropIn, err)
	}
	if !hasDropIn {
		if u := units[nftablesUnit]; unitIsActive(u) || unitIsEnabled(u) {
			return fmt.Errorf("%s is already active or enabled without %s; refusing to overwrite existing nftables configuration", nftablesUnit, paths.NFTablesDropIn)
		}
	}

	ufwUnit := units["ufw.service"]
	ufwManaged := unitIsActive(ufwUnit) || unitIsEnabled(ufwUnit)
	if ufwManaged && d.hasUFW() {
		added, err := d.askUFWAdded()
		if err != nil {
			return fmt.Errorf("cannot read existing ufw rules: %w", err)
		}
		if err := ufwAddedRulesVerdict(added, obs.Ports); err != nil {
			return fmt.Errorf("refusing to migrate ufw rules vpn did not set: %w", err)
		}
	}

	rs, err := d.readRuleset()
	if err != nil {
		return err
	}
	for _, k := range rs.tableOrd {
		if k == (nftTableKey{nftTableFamily, fail2banNFTTableName}) {
			continue
		}
		if k == (nftTableKey{nftTableFamily, nftTableName}) {
			if hasDropIn {
				continue
			}
			return fmt.Errorf("unexpected existing nftables table %s without %s", k, paths.NFTablesDropIn)
		}
		if k.Family == "ip" || k.Family == "ip6" {
			if isRemovableLegacyIPTable(rs, k) || (ufwManaged && k.Name == "filter") {
				continue
			}
			return fmt.Errorf("existing non-empty nftables table %s conflicts with vpn's firewall", k)
		}
		return fmt.Errorf("existing nftables table %s conflicts with vpn's firewall", k)
	}
	return nil
}

func migrateUFWToNFTables(d firewallMigrationDeps) error {
	if err := checkUFWToNFTablesMigration(d); err != nil {
		return err
	}
	obs, err := d.observeSSH()
	if err != nil {
		return fmt.Errorf("observe SSH ports before firewall migration: %w", err)
	}
	rsBefore, err := d.readRuleset()
	if err != nil {
		return err
	}
	hadF2B := rsBefore.tables[nftTableKey{nftTableFamily, fail2banNFTTableName}]

	// Fast-path idempotency: if already fully migrated and clean, do nothing.
	legacyPresent, err := d.fileExists(paths.LegacyFirewallRules)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", paths.LegacyFirewallRules, err)
	}
	ufwDefaultNeedsRestore := false
	if data, err := d.readUFWDefault(); err == nil {
		_, ufwDefaultNeedsRestore = restoreUFWDefaultIPv6(string(data))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", paths.UFWDefault, err)
	}
	if !legacyPresent && !ufwDefaultNeedsRestore && d.verifyOnlySSH() == nil && d.verifyRules() == nil {
		return nil
	}

	// Step 1: Load table inet vpn_firewall and enable nftables.service BEFORE
	// disabling UFW so the node is never unprotected and SSH stays open.
	if err := d.applyFirewall(obs.Ports, true); err != nil {
		return fmt.Errorf("load nftables firewall: %w", err)
	}
	rs, err := d.readRuleset()
	if err != nil {
		return err
	}
	if err := verifyVPNFirewallTable(rs, obs.Ports, true); err != nil {
		return fmt.Errorf("nftables firewall did not load cleanly before disabling ufw: %w", err)
	}

	// Step 2: Disable UFW and stop ufw.service.
	units, err := d.readUnits()
	if err != nil {
		return err
	}
	ufwUnit := units["ufw.service"]
	ufwActiveOrEnabled := unitIsActive(ufwUnit) || unitIsEnabled(ufwUnit)
	if d.hasUFW() {
		shouldDisable := ufwActiveOrEnabled
		if !shouldDisable {
			if status, err := d.askUFWStatus(); err == nil && strings.HasPrefix(strings.TrimSpace(status), "Status: active") {
				shouldDisable = true
			}
		}
		if shouldDisable {
			if err := d.runRoot("ufw", "--force", "disable"); err != nil {
				return fmt.Errorf("disable ufw: %w", err)
			}
		}
	}
	if ufwUnit.LoadState == "loaded" && ufwActiveOrEnabled {
		if err := d.runRoot("systemctl", "disable", "--now", "ufw.service"); err != nil {
			return fmt.Errorf("disable ufw.service: %w", err)
		}
	}

	// Step 3: Restore Debian's IPV6=yes in /etc/default/ufw if v0.8.0 changed it.
	if data, err := d.readUFWDefault(); err == nil {
		if restored, changed := restoreUFWDefaultIPv6(string(data)); changed {
			if err := d.writeUFWDefault([]byte(restored)); err != nil {
				return fmt.Errorf("restore %s: %w", paths.UFWDefault, err)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", paths.UFWDefault, err)
	}

	// Step 4: Delete empty or disabled-UFW no-op leftover ip/ip6 iptables-nft tables.
	rs, err = d.readRuleset()
	if err != nil {
		return err
	}
	for _, k := range rs.tableOrd {
		if isRemovableLegacyIPTable(rs, k) {
			if err := d.runRoot(nftBin, "delete", "table", k.Family, k.Name); err != nil {
				return fmt.Errorf("delete leftover table %s: %w", k, err)
			}
		}
	}

	// Step 5: Remove v0.8.0's legacy iptables-save snapshot.
	if err := d.removeLegacyFile(); err != nil {
		return fmt.Errorf("remove %s: %w", paths.LegacyFirewallRules, err)
	}

	// Step 6: Verify live and persisted firewall state, and confirm fail2ban's
	// table inet f2b-table stayed intact if it existed before migration.
	if err := d.verifyOnlySSH(); err != nil {
		return err
	}
	if err := d.verifyRules(); err != nil {
		return err
	}
	if hadF2B {
		rs, err := d.readRuleset()
		if err != nil {
			return err
		}
		if !rs.tables[nftTableKey{nftTableFamily, fail2banNFTTableName}] {
			return fmt.Errorf("nftables table %s %s disappeared during firewall migration", nftTableFamily, fail2banNFTTableName)
		}
	}
	return nil
}

// ufwAddedRulesVerdict parses `ufw show added` output during migration
// preflight and refuses any rule other than vpn's SSH allow rules.
func ufwAddedRulesVerdict(out string, sshPorts []int) error {
	lines := strings.Split(out, "\n")
	if len(lines) == 0 {
		return nil
	}
	var extra []string
	for _, rule := range lines[1:] {
		rule = strings.TrimSpace(rule)
		if rule == "" || rule == "(None)" {
			continue
		}
		vpns := slices.ContainsFunc(sshPorts, func(p int) bool {
			return rule == fmt.Sprintf("ufw allow %d/tcp", p)
		})
		if !vpns {
			extra = append(extra, rule)
		}
	}
	if len(extra) > 0 {
		return fmt.Errorf("found custom ufw rule(s): %s", strings.Join(extra, ", "))
	}
	return nil
}

// restoreUFWDefaultIPv6 changes an uncommented IPV6=no setting back to
// IPV6=yes, undoing v0.8.0's single Debian file edit.
func restoreUFWDefaultIPv6(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	changed := false
	for i, line := range lines {
		if strings.TrimSpace(line) == "IPV6=no" {
			lines[i] = strings.Replace(line, "IPV6=no", "IPV6=yes", 1)
			changed = true
		}
	}
	if !changed {
		return content, false
	}
	return strings.Join(lines, "\n"), true
}
