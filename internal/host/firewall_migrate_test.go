package host

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/paths"
)

func emptyIPTableEntries(family, name string) []map[string]any {
	return []map[string]any{
		{"table": map[string]any{"family": family, "name": name}},
		{"chain": map[string]any{"family": family, "table": name, "name": "INPUT", "type": "filter", "hook": "input", "prio": 0, "policy": "accept"}},
		{"chain": map[string]any{"family": family, "table": name, "name": "FORWARD", "type": "filter", "hook": "forward", "prio": 0, "policy": "accept"}},
		{"chain": map[string]any{"family": family, "table": name, "name": "OUTPUT", "type": "filter", "hook": "output", "prio": 0, "policy": "accept"}},
	}
}

func v080UFWRuleset(t *testing.T) parsedNFTRuleset {
	t.Helper()
	entries := []map[string]any{
		{"metainfo": map[string]any{"version": "1.0.9", "json_schema_version": 1}},
		{"table": map[string]any{"family": "inet", "name": "f2b-table"}},
		{"chain": map[string]any{"family": "inet", "table": "f2b-table", "name": "f2b-chain", "type": "filter", "hook": "input", "prio": -1, "policy": "accept"}},
		{"table": map[string]any{"family": "ip", "name": "filter"}},
		{"chain": map[string]any{"family": "ip", "table": "filter", "name": "INPUT", "type": "filter", "hook": "input", "prio": 0, "policy": "drop"}},
		{"rule": map[string]any{"family": "ip", "table": "filter", "chain": "INPUT", "expr": []any{map[string]any{"accept": nil}}}},
	}
	data, err := json.Marshal(map[string]any{"nftables": entries})
	if err != nil {
		t.Fatal(err)
	}
	rs, err := parseNFTRuleset(string(data))
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestCheckUFWToNFTablesMigrationRefusals(t *testing.T) {
	baseDeps := func(t *testing.T) firewallMigrationDeps {
		t.Helper()
		return firewallMigrationDeps{
			observeSSH: func() (SSHObservation, error) { return SSHObservation{Ports: []int{22}}, nil },
			hasNFT:     func() bool { return true },
			hasUFW:     func() bool { return true },
			fileExists: func(string) (bool, error) { return false, nil },
			readUnits: func() (map[string]firewallUnitInfo, error) {
				return map[string]firewallUnitInfo{
					nftablesUnit:                   {LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"},
					"ufw.service":                  {LoadState: "loaded", UnitFileState: "enabled", ActiveState: "active"},
					"firewalld.service":            {LoadState: "not-found", ActiveState: "inactive"},
					"netfilter-persistent.service": {LoadState: "not-found", ActiveState: "inactive"},
				}, nil
			},
			readRuleset: func() (parsedNFTRuleset, error) { return v080UFWRuleset(t), nil },
			askUFWAdded: func() (string, error) {
				return "Added user rules (see 'ufw status' for running firewall):\nufw allow 22/tcp", nil
			},
		}
	}

	t.Run("valid v0.8.0 node passes", func(t *testing.T) {
		if err := checkUFWToNFTablesMigration(baseDeps(t)); err != nil {
			t.Fatalf("valid v0.8.0 node refused: %v", err)
		}
	})

	t.Run("SSH observation failure refuses", func(t *testing.T) {
		d := baseDeps(t)
		d.observeSSH = func() (SSHObservation, error) { return SSHObservation{}, errors.New("sshd broken") }
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), "sshd broken") {
			t.Fatalf("expected SSH error, got: %v", err)
		}
	})

	t.Run("missing nft refuses", func(t *testing.T) {
		d := baseDeps(t)
		d.hasNFT = func() bool { return false }
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), "not installed") {
			t.Fatalf("expected missing nft refusal, got: %v", err)
		}
	})

	t.Run("active firewalld refuses", func(t *testing.T) {
		d := baseDeps(t)
		old := d.readUnits
		d.readUnits = func() (map[string]firewallUnitInfo, error) {
			u, _ := old()
			u["firewalld.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "enabled", ActiveState: "active"}
			return u, nil
		}
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), "firewalld.service") {
			t.Fatalf("expected firewalld refusal, got: %v", err)
		}
	})

	t.Run("enabled nftables without vpn drop-in refuses", func(t *testing.T) {
		d := baseDeps(t)
		old := d.readUnits
		d.readUnits = func() (map[string]firewallUnitInfo, error) {
			u, _ := old()
			u[nftablesUnit] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "enabled", ActiveState: "active"}
			return u, nil
		}
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), paths.NFTablesDropIn) {
			t.Fatalf("expected nftables drop-in refusal, got: %v", err)
		}
	})

	t.Run("custom owner ufw rule refuses", func(t *testing.T) {
		d := baseDeps(t)
		d.askUFWAdded = func() (string, error) {
			return "Added user rules (see 'ufw status' for running firewall):\nufw allow 22/tcp\nufw allow 8080/tcp", nil
		}
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), "8080/tcp") {
			t.Fatalf("expected custom ufw rule refusal, got: %v", err)
		}
	})

	t.Run("foreign inet table refuses", func(t *testing.T) {
		d := baseDeps(t)
		d.readRuleset = func() (parsedNFTRuleset, error) {
			return parseNFTRuleset(`{"nftables": [{"table": {"family": "inet", "name": "custom"}}]}`)
		}
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), "inet custom") {
			t.Fatalf("expected foreign table refusal, got: %v", err)
		}
	})

	t.Run("non-empty ip nat refuses even when ufw is active", func(t *testing.T) {
		d := baseDeps(t)
		d.readRuleset = func() (parsedNFTRuleset, error) {
			return parseNFTRuleset(`{"nftables": [
				{"table": {"family": "ip", "name": "nat"}},
				{"chain": {"family": "ip", "table": "nat", "name": "POSTROUTING", "type": "nat", "hook": "postrouting", "prio": 100, "policy": "accept"}},
				{"rule": {"family": "ip", "table": "nat", "chain": "POSTROUTING", "expr": [{"accept": null}]}}
			]}`)
		}
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), "ip nat") {
			t.Fatalf("expected non-empty ip nat refusal, got: %v", err)
		}
	})

	t.Run("non-empty ip filter when ufw already disabled refuses", func(t *testing.T) {
		d := baseDeps(t)
		old := d.readUnits
		d.readUnits = func() (map[string]firewallUnitInfo, error) {
			u, _ := old()
			u["ufw.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"}
			return u, nil
		}
		if err := checkUFWToNFTablesMigration(d); err == nil || !strings.Contains(err.Error(), "ip filter") {
			t.Fatalf("expected non-empty ip filter refusal, got: %v", err)
		}
	})
}

func TestMigrateUFWToNFTablesOrderAndCleanup(t *testing.T) {
	var trace []string
	var ufwDefault = "# /etc/default/ufw\n# IPV6=no comment stays\nIPV6=no\nDEFAULT_INPUT_POLICY=\"DROP\"\n"
	legacyPresent := true
	dropInPresent := false
	ufwDisabled := false
	emptyTablesDeleted := map[string]bool{}

	currentRS := func() parsedNFTRuleset {
		if !dropInPresent {
			return v080UFWRuleset(t)
		}
		var extras []map[string]any
		if !ufwDisabled {
			extras = append(extras,
				map[string]any{"table": map[string]any{"family": "ip", "name": "filter"}},
				map[string]any{"chain": map[string]any{"family": "ip", "table": "filter", "name": "INPUT", "type": "filter", "hook": "input", "prio": 0, "policy": "drop"}},
			)
		} else {
			if !emptyTablesDeleted["ip filter"] {
				extras = append(extras, emptyIPTableEntries("ip", "filter")...)
			}
			if !emptyTablesDeleted["ip6 filter"] {
				extras = append(extras, emptyIPTableEntries("ip6", "filter")...)
			}
		}
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22, 2222}, true, extras...))
		if err != nil {
			t.Fatal(err)
		}
		return rs
	}

	d := firewallMigrationDeps{
		observeSSH: func() (SSHObservation, error) { return SSHObservation{Ports: []int{22, 2222}}, nil },
		hasNFT:     func() bool { return true },
		hasUFW:     func() bool { return true },
		fileExists: func(p string) (bool, error) {
			switch p {
			case paths.NFTablesDropIn:
				return dropInPresent, nil
			case paths.LegacyFirewallRules:
				return legacyPresent, nil
			default:
				return false, nil
			}
		},
		readUnits: func() (map[string]firewallUnitInfo, error) {
			u := healthyFirewallUnits()
			if !dropInPresent {
				u[nftablesUnit] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"}
			}
			if !ufwDisabled {
				u["ufw.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "enabled", ActiveState: "active"}
			} else {
				u["ufw.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"}
			}
			return u, nil
		},
		readRuleset: func() (parsedNFTRuleset, error) { return currentRS(), nil },
		askUFWAdded: func() (string, error) {
			return "Added user rules:\nufw allow 22/tcp\nufw allow 2222/tcp", nil
		},
		askUFWStatus: func() (string, error) {
			if ufwDisabled {
				return "Status: inactive", nil
			}
			return "Status: active", nil
		},
		applyFirewall: func(ports []int, recordPorts bool) error {
			if !slices.Equal(ports, []int{22, 2222}) || !recordPorts {
				t.Fatalf("applyFirewall(%v, %v)", ports, recordPorts)
			}
			trace = append(trace, "apply-firewall")
			dropInPresent = true
			return nil
		},
		runRoot: func(args ...string) error {
			cmd := strings.Join(args, " ")
			trace = append(trace, cmd)
			switch cmd {
			case "ufw --force disable":
				if !dropInPresent {
					t.Fatal("ufw disabled before nftables firewall was loaded")
				}
				ufwDisabled = true
			case "systemctl disable --now ufw.service":
				ufwDisabled = true
			case nftBin + " delete table ip filter":
				emptyTablesDeleted["ip filter"] = true
			case nftBin + " delete table ip6 filter":
				emptyTablesDeleted["ip6 filter"] = true
			default:
				t.Fatalf("unexpected command: %s", cmd)
			}
			return nil
		},
		readUFWDefault: func() ([]byte, error) { return []byte(ufwDefault), nil },
		writeUFWDefault: func(data []byte) error {
			trace = append(trace, "restore-ufw-default")
			ufwDefault = string(data)
			return nil
		},
		removeLegacyFile: func() error {
			trace = append(trace, "remove-legacy-rules")
			legacyPresent = false
			return nil
		},
		verifyOnlySSH: func() error {
			return verifyLiveFirewall(currentRS(), []int{22, 2222}, false)
		},
		verifyRules: func() error {
			return verifyLiveFirewall(currentRS(), []int{22, 2222}, true)
		},
	}

	if err := migrateUFWToNFTables(d); err != nil {
		t.Fatalf("migration failed: %v", err)
	}

	wantTrace := []string{
		"apply-firewall",
		"ufw --force disable",
		"systemctl disable --now ufw.service",
		"restore-ufw-default",
		nftBin + " delete table ip filter",
		nftBin + " delete table ip6 filter",
		"remove-legacy-rules",
	}
	if !slices.Equal(trace, wantTrace) {
		t.Fatalf("trace\n got: %#v\nwant: %#v", trace, wantTrace)
	}
	if !strings.Contains(ufwDefault, "\nIPV6=yes\n") || !strings.Contains(ufwDefault, "# IPV6=no comment stays") {
		t.Fatalf("unexpected /etc/default/ufw content:\n%s", ufwDefault)
	}

	// Second run must be an exact no-op.
	trace = nil
	if err := migrateUFWToNFTables(d); err != nil {
		t.Fatalf("idempotent retry failed: %v", err)
	}
	if len(trace) != 0 {
		t.Fatalf("second run mutated host: %#v", trace)
	}
}

func TestMigrateUFWToNFTablesDoesNotDisableUFWIfNFTTableNotLive(t *testing.T) {
	ufwDisabled := false
	d := firewallMigrationDeps{
		observeSSH: func() (SSHObservation, error) { return SSHObservation{Ports: []int{22}}, nil },
		hasNFT:     func() bool { return true },
		hasUFW:     func() bool { return true },
		fileExists: func(string) (bool, error) { return false, nil },
		readUnits: func() (map[string]firewallUnitInfo, error) {
			return map[string]firewallUnitInfo{
				nftablesUnit:  {LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"},
				"ufw.service": {LoadState: "loaded", UnitFileState: "enabled", ActiveState: "active"},
			}, nil
		},
		// Ruleset never gains table inet vpn_firewall.
		readRuleset:   func() (parsedNFTRuleset, error) { return v080UFWRuleset(t), nil },
		askUFWAdded:   func() (string, error) { return "Added user rules:\nufw allow 22/tcp", nil },
		applyFirewall: func([]int, bool) error { return nil },
		runRoot: func(args ...string) error {
			if args[0] == "ufw" {
				ufwDisabled = true
			}
			return nil
		},
		readUFWDefault: func() ([]byte, error) { return nil, fs.ErrNotExist },
		verifyOnlySSH:  func() error { return errors.New("not migrated") },
		verifyRules:    func() error { return errors.New("not migrated") },
	}
	if err := migrateUFWToNFTables(d); err == nil {
		t.Fatal("expected failure when vpn_firewall did not appear in kernel")
	}
	if ufwDisabled {
		t.Fatal("ufw was disabled despite vpn_firewall not being live")
	}
}

func TestMigrateUFWToNFTablesRetryAfterInterruption(t *testing.T) {
	// Simulates a crash after vpn_firewall was loaded and ufw was disabled,
	// leaving an empty ip filter table and legacy firewall-rules file.
	legacyPresent := true
	deletedEmpty := false
	currentRS := func() parsedNFTRuleset {
		var extras []map[string]any
		if !deletedEmpty {
			extras = emptyIPTableEntries("ip", "filter")
		}
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true, extras...))
		if err != nil {
			t.Fatal(err)
		}
		return rs
	}
	d := firewallMigrationDeps{
		observeSSH: func() (SSHObservation, error) { return SSHObservation{Ports: []int{22}}, nil },
		hasNFT:     func() bool { return true },
		hasUFW:     func() bool { return true },
		fileExists: func(p string) (bool, error) {
			if p == paths.NFTablesDropIn {
				return true, nil
			}
			if p == paths.LegacyFirewallRules {
				return legacyPresent, nil
			}
			return false, nil
		},
		readUnits: func() (map[string]firewallUnitInfo, error) {
			u := healthyFirewallUnits()
			u["ufw.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"}
			return u, nil
		},
		readRuleset:   func() (parsedNFTRuleset, error) { return currentRS(), nil },
		askUFWStatus:  func() (string, error) { return "Status: inactive", nil },
		applyFirewall: func([]int, bool) error { return nil },
		runRoot: func(args ...string) error {
			if strings.Join(args, " ") == nftBin+" delete table ip filter" {
				deletedEmpty = true
				return nil
			}
			return errors.New("unexpected command: " + strings.Join(args, " "))
		},
		readUFWDefault:   func() ([]byte, error) { return []byte("IPV6=yes\n"), nil },
		writeUFWDefault:  func([]byte) error { t.Fatal("should not rewrite IPV6=yes"); return nil },
		removeLegacyFile: func() error { legacyPresent = false; return nil },
		verifyOnlySSH:    func() error { return verifyLiveFirewall(currentRS(), []int{22}, false) },
		verifyRules:      func() error { return verifyLiveFirewall(currentRS(), []int{22}, true) },
	}
	if err := migrateUFWToNFTables(d); err != nil {
		t.Fatalf("retry after interruption failed: %v", err)
	}
	if !deletedEmpty || legacyPresent {
		t.Fatalf("cleanup incomplete: deletedEmpty=%v legacyPresent=%v", deletedEmpty, legacyPresent)
	}
}

func disabledUFWDebian13IPFilterEntries() []map[string]any {
	ufwChains := []string{
		"ufw-before-logging-input", "ufw-before-logging-output", "ufw-before-logging-forward",
		"ufw-before-input", "ufw-before-output", "ufw-before-forward",
		"ufw-after-input", "ufw-after-output", "ufw-after-forward",
		"ufw-after-logging-input", "ufw-after-logging-output", "ufw-after-logging-forward",
		"ufw-reject-input", "ufw-reject-output", "ufw-reject-forward",
		"ufw-track-input", "ufw-track-output", "ufw-track-forward",
	}
	entries := []map[string]any{
		{"table": map[string]any{"family": "ip", "name": "filter"}},
	}
	for _, name := range ufwChains {
		entries = append(entries, map[string]any{
			"chain": map[string]any{"family": "ip", "table": "filter", "name": name},
		})
	}
	entries = append(entries,
		map[string]any{"chain": map[string]any{"family": "ip", "table": "filter", "name": "INPUT", "type": "filter", "hook": "input", "prio": 0, "policy": "accept"}},
		map[string]any{"chain": map[string]any{"family": "ip", "table": "filter", "name": "OUTPUT", "type": "filter", "hook": "output", "prio": 0, "policy": "accept"}},
		map[string]any{"chain": map[string]any{"family": "ip", "table": "filter", "name": "FORWARD", "type": "filter", "hook": "forward", "prio": 0, "policy": "accept"}},
	)
	for _, pair := range []struct {
		chain  string
		suffix string
	}{
		{"INPUT", "-input"},
		{"OUTPUT", "-output"},
		{"FORWARD", "-forward"},
	} {
		for _, prefix := range []string{
			"ufw-before-logging", "ufw-before", "ufw-after", "ufw-after-logging", "ufw-reject", "ufw-track",
		} {
			entries = append(entries, map[string]any{
				"rule": map[string]any{
					"family": "ip", "table": "filter", "chain": pair.chain,
					"expr": []any{
						map[string]any{"counter": map[string]any{"packets": 42, "bytes": 4200}},
						map[string]any{"jump": map[string]any{"target": prefix + pair.suffix}},
					},
				},
			})
		}
	}
	return entries
}

func v080Debian13IP6FilterEntries() []map[string]any {
	return []map[string]any{
		{"table": map[string]any{"family": "ip6", "name": "filter"}},
		{"chain": map[string]any{"family": "ip6", "table": "filter", "name": "INPUT", "type": "filter", "hook": "input", "prio": 0, "policy": "accept"}},
		{"chain": map[string]any{"family": "ip6", "table": "filter", "name": "FORWARD", "type": "filter", "hook": "forward", "prio": 0, "policy": "accept"}},
		{"chain": map[string]any{"family": "ip6", "table": "filter", "name": "OUTPUT", "type": "filter", "hook": "output", "prio": 0, "policy": "accept"}},
		{"rule": map[string]any{
			"family": "ip6", "table": "filter", "chain": "INPUT",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "iifname"}}, "right": "lo"}},
				map[string]any{"counter": map[string]any{"packets": 0, "bytes": 0}},
				map[string]any{"accept": nil},
			},
		}},
		{"rule": map[string]any{
			"family": "ip6", "table": "filter", "chain": "OUTPUT",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "oifname"}}, "right": "lo"}},
				map[string]any{"counter": map[string]any{"packets": 0, "bytes": 0}},
				map[string]any{"accept": nil},
			},
		}},
	}
}

func TestIsRemovableLegacyIPTable(t *testing.T) {
	marshalRS := func(t *testing.T, entries []map[string]any) parsedNFTRuleset {
		t.Helper()
		data, err := json.Marshal(map[string]any{"nftables": entries})
		if err != nil {
			t.Fatal(err)
		}
		rs, err := parseNFTRuleset(string(data))
		if err != nil {
			t.Fatal(err)
		}
		return rs
	}

	t.Run("accepts Debian 13 disabled UFW ip filter residue", func(t *testing.T) {
		rs := marshalRS(t, disabledUFWDebian13IPFilterEntries())
		if !isRemovableLegacyIPTable(rs, nftTableKey{"ip", "filter"}) {
			t.Fatal("expected disabled UFW ip filter table to be removable")
		}
	})

	t.Run("accepts Debian 13 v0.8.0 loopback-only ip6 filter residue", func(t *testing.T) {
		rs := marshalRS(t, v080Debian13IP6FilterEntries())
		if !isRemovableLegacyIPTable(rs, nftTableKey{"ip6", "filter"}) {
			t.Fatal("expected loopback-only ip6 filter table to be removable")
		}
	})

	t.Run("refuses non-empty ufw chain", func(t *testing.T) {
		entries := append(disabledUFWDebian13IPFilterEntries(), map[string]any{
			"rule": map[string]any{
				"family": "ip", "table": "filter", "chain": "ufw-before-input",
				"expr": []any{map[string]any{"drop": nil}},
			},
		})
		rs := marshalRS(t, entries)
		if isRemovableLegacyIPTable(rs, nftTableKey{"ip", "filter"}) {
			t.Fatal("must refuse ip filter when a ufw-* chain still has rules")
		}
	})

	t.Run("refuses custom non-ufw chain", func(t *testing.T) {
		entries := append(disabledUFWDebian13IPFilterEntries(), map[string]any{
			"chain": map[string]any{"family": "ip", "table": "filter", "name": "owner-custom"},
		})
		rs := marshalRS(t, entries)
		if isRemovableLegacyIPTable(rs, nftTableKey{"ip", "filter"}) {
			t.Fatal("must refuse ip filter containing a non-ufw chain")
		}
	})

	t.Run("refuses non-accept hook policy", func(t *testing.T) {
		entries := v080Debian13IP6FilterEntries()
		entries[1] = map[string]any{"chain": map[string]any{"family": "ip6", "table": "filter", "name": "INPUT", "type": "filter", "hook": "input", "prio": 0, "policy": "drop"}}
		rs := marshalRS(t, entries)
		if isRemovableLegacyIPTable(rs, nftTableKey{"ip6", "filter"}) {
			t.Fatal("must refuse ip6 filter with policy drop")
		}
	})

	t.Run("refuses non-loopback accept rule in ip6 filter", func(t *testing.T) {
		entries := append(v080Debian13IP6FilterEntries(), map[string]any{
			"rule": map[string]any{
				"family": "ip6", "table": "filter", "chain": "INPUT",
				"expr": []any{
					map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "iifname"}}, "right": "eth0"}},
					map[string]any{"accept": nil},
				},
			},
		})
		rs := marshalRS(t, entries)
		if isRemovableLegacyIPTable(rs, nftTableKey{"ip6", "filter"}) {
			t.Fatal("must refuse ip6 filter with non-loopback accept rule")
		}
	})

	t.Run("refuses non-filter ip table with rules", func(t *testing.T) {
		entries := []map[string]any{
			{"table": map[string]any{"family": "ip", "name": "nat"}},
			{"chain": map[string]any{"family": "ip", "table": "nat", "name": "INPUT", "type": "filter", "hook": "input", "prio": 0, "policy": "accept"}},
			{"rule": map[string]any{
				"family": "ip", "table": "nat", "chain": "INPUT",
				"expr": []any{
					map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "iifname"}}, "right": "lo"}},
					map[string]any{"accept": nil},
				},
			}},
		}
		rs := marshalRS(t, entries)
		if isRemovableLegacyIPTable(rs, nftTableKey{"ip", "nat"}) {
			t.Fatal("must refuse non-filter ip table with rules")
		}
	})
}

func TestMigrateUFWToNFTablesCleansDebian13UFWResidue(t *testing.T) {
	// Simulates both fresh completion and recovery after ufw --force disable on
	// Debian 13 left disabled UFW jump stubs in ip filter and loopback-only
	// rules in ip6 filter while ufw.service is already disabled.
	deleted := map[string]bool{}
	currentRS := func() parsedNFTRuleset {
		var extras []map[string]any
		if !deleted["ip filter"] {
			extras = append(extras, disabledUFWDebian13IPFilterEntries()...)
		}
		if !deleted["ip6 filter"] {
			extras = append(extras, v080Debian13IP6FilterEntries()...)
		}
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true, extras...))
		if err != nil {
			t.Fatal(err)
		}
		return rs
	}
	d := firewallMigrationDeps{
		observeSSH: func() (SSHObservation, error) { return SSHObservation{Ports: []int{22}}, nil },
		hasNFT:     func() bool { return true },
		hasUFW:     func() bool { return true },
		fileExists: func(p string) (bool, error) {
			return p == paths.NFTablesDropIn, nil
		},
		readUnits: func() (map[string]firewallUnitInfo, error) {
			u := healthyFirewallUnits()
			u["ufw.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"}
			return u, nil
		},
		readRuleset:   func() (parsedNFTRuleset, error) { return currentRS(), nil },
		askUFWStatus:  func() (string, error) { return "Status: inactive", nil },
		applyFirewall: func([]int, bool) error { return nil },
		runRoot: func(args ...string) error {
			switch strings.Join(args, " ") {
			case nftBin + " delete table ip filter":
				deleted["ip filter"] = true
				return nil
			case nftBin + " delete table ip6 filter":
				deleted["ip6 filter"] = true
				return nil
			default:
				return errors.New("unexpected command: " + strings.Join(args, " "))
			}
		},
		readUFWDefault:   func() ([]byte, error) { return []byte("IPV6=yes\n"), nil },
		writeUFWDefault:  func([]byte) error { t.Fatal("should not rewrite IPV6=yes"); return nil },
		removeLegacyFile: func() error { return nil },
		verifyOnlySSH:    func() error { return verifyLiveFirewall(currentRS(), []int{22}, false) },
		verifyRules:      func() error { return verifyLiveFirewall(currentRS(), []int{22}, true) },
	}
	if err := migrateUFWToNFTables(d); err != nil {
		t.Fatalf("Debian 13 residue cleanup failed: %v", err)
	}
	if !deleted["ip filter"] || !deleted["ip6 filter"] {
		t.Fatalf("expected both residue tables deleted, got: %#v", deleted)
	}
}
