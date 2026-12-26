package host

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/paths"
)

func withInitialFirewallTestDeps(t *testing.T) {
	t.Helper()
	oldObserve := observeSSHForFirewall
	oldEnsure := ensureFirewallDir
	oldWriteCfg := writeFirewallConfigFile
	oldWriteDropIn := writeFirewallDropInFile
	oldWritePorts := writeFirewallPortsFile
	oldReadCfg := readFirewallConfigFile
	oldReadDropIn := readFirewallDropInFile
	oldReadPorts := readFirewallPortsFile
	oldRun := runInitialFirewallCmd
	oldReadUnits := readFirewallUnitsForStep
	t.Cleanup(func() {
		observeSSHForFirewall = oldObserve
		ensureFirewallDir = oldEnsure
		writeFirewallConfigFile = oldWriteCfg
		writeFirewallDropInFile = oldWriteDropIn
		writeFirewallPortsFile = oldWritePorts
		readFirewallConfigFile = oldReadCfg
		readFirewallDropInFile = oldReadDropIn
		readFirewallPortsFile = oldReadPorts
		runInitialFirewallCmd = oldRun
		readFirewallUnitsForStep = oldReadUnits
	})
}

func nftJSONFixture(t *testing.T, ports []int, includeFail2ban bool, extraEntries ...map[string]any) string {
	t.Helper()
	entries := []map[string]any{
		{"metainfo": map[string]any{"version": "1.0.9", "json_schema_version": 1}},
	}
	if includeFail2ban {
		entries = append(entries,
			map[string]any{"table": map[string]any{"family": "inet", "name": "f2b-table", "handle": 1}},
			map[string]any{"chain": map[string]any{
				"family": "inet", "table": "f2b-table", "name": "f2b-chain",
				"type": "filter", "hook": "input", "prio": -1, "policy": "accept",
			}},
		)
	}
	entries = append(entries,
		map[string]any{"table": map[string]any{"family": "inet", "name": "vpn_firewall", "handle": 2}},
		map[string]any{"chain": map[string]any{
			"family": "inet", "table": "vpn_firewall", "name": "input",
			"type": "filter", "hook": "input", "prio": 0, "policy": "drop",
		}},
		map[string]any{"chain": map[string]any{
			"family": "inet", "table": "vpn_firewall", "name": "forward",
			"type": "filter", "hook": "forward", "prio": 0, "policy": "drop",
		}},
		map[string]any{"chain": map[string]any{
			"family": "inet", "table": "vpn_firewall", "name": "output",
			"type": "filter", "hook": "output", "prio": 0, "policy": "accept",
		}},
		map[string]any{"rule": map[string]any{
			"family": "inet", "table": "vpn_firewall", "chain": "input",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "iif"}}, "right": "lo"}},
				map[string]any{"accept": nil},
			},
		}},
		map[string]any{"rule": map[string]any{
			"family": "inet", "table": "vpn_firewall", "chain": "input",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "in", "left": map[string]any{"ct": map[string]any{"key": "state"}}, "right": []string{"established", "related"}}},
				map[string]any{"accept": nil},
			},
		}},
		map[string]any{"rule": map[string]any{
			"family": "inet", "table": "vpn_firewall", "chain": "input",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "in", "left": map[string]any{"ct": map[string]any{"key": "state"}}, "right": "invalid"}},
				map[string]any{"drop": nil},
			},
		}},
		map[string]any{"rule": map[string]any{
			"family": "inet", "table": "vpn_firewall", "chain": "input",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "nfproto"}}, "right": "ipv6"}},
				map[string]any{"drop": nil},
			},
		}},
		map[string]any{"rule": map[string]any{
			"family": "inet", "table": "vpn_firewall", "chain": "input",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "nfproto"}}, "right": "ipv4"}},
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"payload": map[string]any{"protocol": "udp", "field": "sport"}}, "right": 67}},
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"payload": map[string]any{"protocol": "udp", "field": "dport"}}, "right": 68}},
				map[string]any{"accept": nil},
			},
		}},
	)
	for _, p := range ports {
		entries = append(entries, map[string]any{"rule": map[string]any{
			"family": "inet", "table": "vpn_firewall", "chain": "input",
			"expr": []any{
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "nfproto"}}, "right": "ipv4"}},
				map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"payload": map[string]any{"protocol": "tcp", "field": "dport"}}, "right": p}},
				map[string]any{"accept": nil},
			},
		}})
	}
	entries = append(entries, map[string]any{"rule": map[string]any{
		"family": "inet", "table": "vpn_firewall", "chain": "output",
		"expr": []any{
			map[string]any{"match": map[string]any{"op": "!=", "left": map[string]any{"meta": map[string]any{"key": "oif"}}, "right": "lo"}},
			map[string]any{"match": map[string]any{"op": "==", "left": map[string]any{"meta": map[string]any{"key": "nfproto"}}, "right": "ipv6"}},
			map[string]any{"drop": nil},
		},
	}})
	entries = append(entries, extraEntries...)
	data, err := json.Marshal(map[string]any{"nftables": entries})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func healthyFirewallUnits() map[string]firewallUnitInfo {
	return map[string]firewallUnitInfo{
		nftablesUnit: {
			LoadState:        "loaded",
			UnitFileState:    "enabled",
			ActiveState:      "active",
			DropInPaths:      []string{paths.NFTablesDropIn},
			NeedDaemonReload: "no",
			ExecStart:        []string{"{ path=/usr/sbin/nft ; argv[]=/usr/sbin/nft -f /etc/vpn/firewall.nft ; ignore_errors=no }"},
			ExecReload:       []string{"{ path=/usr/sbin/nft ; argv[]=/usr/sbin/nft -f /etc/vpn/firewall.nft ; ignore_errors=no }"},
			ExecStop:         []string{"{ path=/usr/sbin/nft ; argv[]=/usr/sbin/nft delete table inet vpn_firewall ; ignore_errors=yes }"},
		},
		"ufw.service":                  {LoadState: "not-found", ActiveState: "inactive"},
		"firewalld.service":            {LoadState: "not-found", ActiveState: "inactive"},
		"netfilter-persistent.service": {LoadState: "not-found", ActiveState: "inactive"},
	}
}

func TestConfigureFirewallRefusesBeforeMutationWhenSSHObservationFails(t *testing.T) {
	withInitialFirewallTestDeps(t)
	observeSSHForFirewall = func() (SSHObservation, error) {
		return SSHObservation{}, errors.New("sshd unavailable")
	}
	mutated := false
	ensureFirewallDir = func() error { mutated = true; return nil }
	writeFirewallConfigFile = func([]byte) error { mutated = true; return nil }
	writeFirewallDropInFile = func() error { mutated = true; return nil }
	writeFirewallPortsFile = func([]byte) error { mutated = true; return nil }
	runInitialFirewallCmd = func(...string) error { mutated = true; return nil }
	if err := ConfigureInitialFirewall(); err == nil {
		t.Fatal("firewall setup accepted unavailable SSH observation")
	}
	if mutated {
		t.Fatal("firewall path mutated before SSH observation succeeded")
	}
}

func TestConfigureFirewallWritesConfigDropInPortsAndLoadsAtomically(t *testing.T) {
	withInitialFirewallTestDeps(t)
	observeSSHForFirewall = func() (SSHObservation, error) {
		return SSHObservation{Ports: []int{22022, 2222}, PasswordAuth: true}, nil
	}
	var wroteCfg, wrotePorts string
	dropInWritten := false
	ensureFirewallDir = func() error { return nil }
	writeFirewallConfigFile = func(b []byte) error { wroteCfg = string(b); return nil }
	writeFirewallDropInFile = func() error { dropInWritten = true; return nil }
	writeFirewallPortsFile = func(b []byte) error { wrotePorts = string(b); return nil }
	readFirewallUnitsForStep = func() (map[string]firewallUnitInfo, error) {
		return map[string]firewallUnitInfo{
			nftablesUnit: {LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"},
		}, nil
	}
	var got [][]string
	runInitialFirewallCmd = func(args ...string) error {
		got = append(got, append([]string(nil), args...))
		return nil
	}
	if err := ConfigureInitialFirewall(); err != nil {
		t.Fatal(err)
	}
	if !dropInWritten {
		t.Fatal("drop-in was not written")
	}
	if wrotePorts != "2222\n22022\n" {
		t.Fatalf("saved ports = %q, want sorted ports", wrotePorts)
	}
	wantCfg, err := renderFirewallNFT([]int{2222, 22022})
	if err != nil {
		t.Fatal(err)
	}
	if wroteCfg != wantCfg {
		t.Fatalf("firewall.nft mismatch:\n got:\n%s\nwant:\n%s", wroteCfg, wantCfg)
	}
	if strings.Contains(wroteCfg, "flush ruleset") {
		t.Fatal("firewall.nft must never flush the global ruleset")
	}
	wantCmds := [][]string{
		{nftBin, "-c", "-f", paths.FirewallConfig},
		{"systemctl", "daemon-reload"},
		{"systemctl", "enable", nftablesUnit},
		{"systemctl", "reload-or-restart", nftablesUnit},
	}
	if !reflect.DeepEqual(got, wantCmds) {
		t.Fatalf("commands\n got: %#v\nwant: %#v", got, wantCmds)
	}
}

func TestConfigureFirewallUnmasksMaskedNFTablesService(t *testing.T) {
	withInitialFirewallTestDeps(t)
	observeSSHForFirewall = func() (SSHObservation, error) {
		return SSHObservation{Ports: []int{22}}, nil
	}
	ensureFirewallDir = func() error { return nil }
	writeFirewallConfigFile = func([]byte) error { return nil }
	writeFirewallDropInFile = func() error { return nil }
	writeFirewallPortsFile = func([]byte) error { return nil }
	readFirewallUnitsForStep = func() (map[string]firewallUnitInfo, error) {
		return map[string]firewallUnitInfo{
			nftablesUnit: {LoadState: "masked", UnitFileState: "masked", ActiveState: "inactive"},
		}, nil
	}
	var got [][]string
	runInitialFirewallCmd = func(args ...string) error {
		got = append(got, append([]string(nil), args...))
		return nil
	}
	if err := ConfigureInitialFirewall(); err != nil {
		t.Fatal(err)
	}
	wantCmds := [][]string{
		{nftBin, "-c", "-f", paths.FirewallConfig},
		{"systemctl", "unmask", nftablesUnit},
		{"systemctl", "daemon-reload"},
		{"systemctl", "enable", nftablesUnit},
		{"systemctl", "reload-or-restart", nftablesUnit},
	}
	if !reflect.DeepEqual(got, wantCmds) {
		t.Fatalf("commands\n got: %#v\nwant: %#v", got, wantCmds)
	}
}

func TestVerifyLiveFirewall(t *testing.T) {
	t.Run("valid single and multi port with fail2ban", func(t *testing.T) {
		for _, ports := range [][]int{{22}, {22, 2222}} {
			rs, err := parseNFTRuleset(nftJSONFixture(t, ports, true))
			if err != nil {
				t.Fatal(err)
			}
			if err := verifyLiveFirewall(rs, ports, true); err != nil {
				t.Fatalf("ports %v exact: %v", ports, err)
			}
			if err := verifyLiveFirewall(rs, ports, false); err != nil {
				t.Fatalf("ports %v subset: %v", ports, err)
			}
		}
	})

	t.Run("sshd adds port after install passes non-exact answers check", func(t *testing.T) {
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true))
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyLiveFirewall(rs, []int{22, 2222}, false); err != nil {
			t.Fatalf("expected non-exact check to pass when only 22 is open: %v", err)
		}
		if err := verifyLiveFirewall(rs, []int{22, 2222}, true); err == nil || !strings.Contains(err.Error(), "2222") {
			t.Fatalf("expected exact check to flag missing 2222, got: %v", err)
		}
	})

	t.Run("extra open TCP port is refused", func(t *testing.T) {
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22, 8080}, true))
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyLiveFirewall(rs, []int{22}, false); err == nil || !strings.Contains(err.Error(), "8080") {
			t.Fatalf("expected refusal for port 8080, got: %v", err)
		}
	})

	t.Run("unexpected foreign table is refused", func(t *testing.T) {
		extra := map[string]any{"table": map[string]any{"family": "ip", "name": "filter", "handle": 9}}
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true, extra))
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyLiveFirewall(rs, []int{22}, false); err == nil || !strings.Contains(err.Error(), "ip filter") {
			t.Fatalf("expected refusal for ip filter, got: %v", err)
		}
	})

	t.Run("missing vpn_firewall table is refused", func(t *testing.T) {
		rs, err := parseNFTRuleset(`{"nftables": [{"metainfo": {"json_schema_version": 1}}]}`)
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyLiveFirewall(rs, []int{22}, false); err == nil || !strings.Contains(err.Error(), "vpn_firewall") {
			t.Fatalf("expected refusal for missing table, got: %v", err)
		}
	})

	t.Run("unexpected forward rule is refused", func(t *testing.T) {
		extra := map[string]any{"rule": map[string]any{
			"family": "inet", "table": "vpn_firewall", "chain": "forward",
			"expr": []any{map[string]any{"accept": nil}},
		}}
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, false, extra))
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyLiveFirewall(rs, []int{22}, true); err == nil || !strings.Contains(err.Error(), "forward") {
			t.Fatalf("expected refusal for forward rule, got: %v", err)
		}
	})

	t.Run("unexpected set in vpn_firewall is refused", func(t *testing.T) {
		extra := map[string]any{"set": map[string]any{
			"family": "inet", "table": "vpn_firewall", "name": "extra_ports",
		}}
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, false, extra))
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyLiveFirewall(rs, []int{22}, true); err == nil || !strings.Contains(err.Error(), "extra_ports") {
			t.Fatalf("expected refusal for extra set, got: %v", err)
		}
	})
}

func TestCheckFirewallRules(t *testing.T) {
	withInitialFirewallTestDeps(t)
	wantCfg, err := renderFirewallNFT([]int{22})
	if err != nil {
		t.Fatal(err)
	}
	goodRS, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true))
	if err != nil {
		t.Fatal(err)
	}

	setupGood := func() {
		readFirewallPortsFile = func() ([]byte, error) { return []byte("22\n"), nil }
		readFirewallConfigFile = func() ([]byte, error) { return []byte(wantCfg), nil }
		readFirewallDropInFile = func() ([]byte, error) { return []byte(nftablesDropIn), nil }
	}

	t.Run("all healthy", func(t *testing.T) {
		setupGood()
		err := checkFirewallRules(
			func() (parsedNFTRuleset, error) { return goodRS, nil },
			func() (map[string]firewallUnitInfo, error) { return healthyFirewallUnits(), nil },
		)
		if err != nil {
			t.Fatalf("expected healthy firewall rules, got: %v", err)
		}
	})

	t.Run("missing firewall-ports returns standing unread", func(t *testing.T) {
		setupGood()
		readFirewallPortsFile = func() ([]byte, error) { return nil, fs.ErrNotExist }
		err := checkFirewallRules(
			func() (parsedNFTRuleset, error) { return goodRS, nil },
			func() (map[string]firewallUnitInfo, error) { return healthyFirewallUnits(), nil },
		)
		u, ok := errors.AsType[unread](err)
		if !ok || !u.stands {
			t.Fatalf("got %v, want standing unread", err)
		}
	})

	t.Run("modified firewall.nft is refused", func(t *testing.T) {
		setupGood()
		readFirewallConfigFile = func() ([]byte, error) { return []byte("# edited\n"), nil }
		err := checkFirewallRules(
			func() (parsedNFTRuleset, error) { return goodRS, nil },
			func() (map[string]firewallUnitInfo, error) { return healthyFirewallUnits(), nil },
		)
		if err == nil || !strings.Contains(err.Error(), paths.FirewallConfig) {
			t.Fatalf("expected firewall.nft finding, got: %v", err)
		}
	})

	t.Run("missing drop-in is refused", func(t *testing.T) {
		setupGood()
		readFirewallDropInFile = func() ([]byte, error) { return nil, fs.ErrNotExist }
		err := checkFirewallRules(
			func() (parsedNFTRuleset, error) { return goodRS, nil },
			func() (map[string]firewallUnitInfo, error) { return healthyFirewallUnits(), nil },
		)
		if err == nil || !strings.Contains(err.Error(), paths.NFTablesDropIn) {
			t.Fatalf("expected drop-in finding, got: %v", err)
		}
	})

	t.Run("competing ufw.service enabled is refused", func(t *testing.T) {
		setupGood()
		units := healthyFirewallUnits()
		units["ufw.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "enabled", ActiveState: "inactive"}
		err := checkFirewallRules(
			func() (parsedNFTRuleset, error) { return goodRS, nil },
			func() (map[string]firewallUnitInfo, error) { return units, nil },
		)
		if err == nil || !strings.Contains(err.Error(), "ufw.service") {
			t.Fatalf("expected ufw.service finding, got: %v", err)
		}
	})

	t.Run("disabled nftables.service is refused", func(t *testing.T) {
		setupGood()
		units := healthyFirewallUnits()
		u := units[nftablesUnit]
		u.UnitFileState = "disabled"
		units[nftablesUnit] = u
		err := checkFirewallRules(
			func() (parsedNFTRuleset, error) { return goodRS, nil },
			func() (map[string]firewallUnitInfo, error) { return units, nil },
		)
		if err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("expected disabled nftables finding, got: %v", err)
		}
	})

	t.Run("extra ExecStart line is refused", func(t *testing.T) {
		setupGood()
		units := healthyFirewallUnits()
		u := units[nftablesUnit]
		u.ExecStart = append(u.ExecStart, "{ path=/usr/sbin/nft ; argv[]=/usr/sbin/nft -f /etc/other.nft ; ignore_errors=no }")
		units[nftablesUnit] = u
		err := checkFirewallRules(
			func() (parsedNFTRuleset, error) { return goodRS, nil },
			func() (map[string]firewallUnitInfo, error) { return units, nil },
		)
		if err == nil || !strings.Contains(err.Error(), "ExecStart") {
			t.Fatalf("expected ExecStart finding, got: %v", err)
		}
	})
}

func TestCheckNoCompetingFirewall(t *testing.T) {
	emptyRS, err := parseNFTRuleset(`{"nftables": [{"metainfo": {"json_schema_version": 1}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	cleanUnits := map[string]firewallUnitInfo{
		nftablesUnit:                   {LoadState: "loaded", UnitFileState: "disabled", ActiveState: "inactive"},
		"ufw.service":                  {LoadState: "not-found", ActiveState: "inactive"},
		"firewalld.service":            {LoadState: "not-found", ActiveState: "inactive"},
		"netfilter-persistent.service": {LoadState: "not-found", ActiveState: "inactive"},
	}
	noIPTables := func(string) (string, bool, error) { return "", false, nil }

	t.Run("clean fresh machine with nft", func(t *testing.T) {
		err := checkNoCompetingFirewall(false,
			func() (map[string]firewallUnitInfo, error) { return cleanUnits, nil },
			func() bool { return true },
			func() (parsedNFTRuleset, error) { return emptyRS, nil },
			noIPTables,
		)
		if err != nil {
			t.Fatalf("clean machine refused: %v", err)
		}
	})

	t.Run("clean fresh machine without nft and empty iptables-save", func(t *testing.T) {
		err := checkNoCompetingFirewall(false,
			func() (map[string]firewallUnitInfo, error) { return cleanUnits, nil },
			func() bool { return false },
			func() (parsedNFTRuleset, error) { return emptyRS, nil },
			func(string) (string, bool, error) {
				return "*filter\n:INPUT ACCEPT [0:0]\n:FORWARD ACCEPT [0:0]\n:OUTPUT ACCEPT [0:0]\nCOMMIT\n", true, nil
			},
		)
		if err != nil {
			t.Fatalf("clean iptables-save refused: %v", err)
		}
	})

	t.Run("fresh machine with existing iptables-save DROP policy is refused", func(t *testing.T) {
		err := checkNoCompetingFirewall(false,
			func() (map[string]firewallUnitInfo, error) { return cleanUnits, nil },
			func() bool { return false },
			func() (parsedNFTRuleset, error) { return emptyRS, nil },
			func(name string) (string, bool, error) {
				if name == "iptables-save" {
					return "*filter\n:INPUT DROP [0:0]\nCOMMIT\n", true, nil
				}
				return "", false, nil
			},
		)
		if err == nil || !strings.Contains(err.Error(), "iptables-save") {
			t.Fatalf("expected iptables-save refusal, got: %v", err)
		}
	})

	t.Run("fresh machine with active nftables.service is refused", func(t *testing.T) {
		units := map[string]firewallUnitInfo{
			nftablesUnit: {LoadState: "loaded", UnitFileState: "enabled", ActiveState: "active"},
		}
		err := checkNoCompetingFirewall(false,
			func() (map[string]firewallUnitInfo, error) { return units, nil },
			func() bool { return true },
			func() (parsedNFTRuleset, error) { return emptyRS, nil },
			noIPTables,
		)
		if err == nil || !strings.Contains(err.Error(), nftablesUnit) {
			t.Fatalf("expected nftables.service refusal, got: %v", err)
		}
	})

	t.Run("resumed install allows nftables.service and vpn/f2b tables", func(t *testing.T) {
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true))
		if err != nil {
			t.Fatal(err)
		}
		err = checkNoCompetingFirewall(true,
			func() (map[string]firewallUnitInfo, error) { return healthyFirewallUnits(), nil },
			func() bool { return true },
			func() (parsedNFTRuleset, error) { return rs, nil },
			noIPTables,
		)
		if err != nil {
			t.Fatalf("resumed install refused: %v", err)
		}
	})

	t.Run("resumed install still refuses active ufw and foreign table", func(t *testing.T) {
		extra := map[string]any{"table": map[string]any{"family": "ip", "name": "nat"}}
		rs, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true, extra))
		if err != nil {
			t.Fatal(err)
		}
		units := healthyFirewallUnits()
		units["ufw.service"] = firewallUnitInfo{LoadState: "loaded", UnitFileState: "enabled", ActiveState: "active"}
		err = checkNoCompetingFirewall(true,
			func() (map[string]firewallUnitInfo, error) { return units, nil },
			func() bool { return true },
			func() (parsedNFTRuleset, error) { return rs, nil },
			noIPTables,
		)
		if err == nil || !strings.Contains(err.Error(), "ufw.service") || !strings.Contains(err.Error(), "ip nat") {
			t.Fatalf("expected ufw and ip nat refusals, got: %v", err)
		}
	})
}

func TestParseFirewallUnitsMultipleExecLines(t *testing.T) {
	raw := `Id=nftables.service
LoadState=loaded
UnitFileState=enabled
ActiveState=active
DropInPaths=/etc/systemd/system/nftables.service.d/90-vpn.conf
NeedDaemonReload=no
ExecStart={ path=/usr/sbin/nft ; argv[]=/usr/sbin/nft -f /etc/vpn/firewall.nft ; ignore_errors=no }
ExecReload={ path=/usr/sbin/nft ; argv[]=/usr/sbin/nft -f /etc/vpn/firewall.nft ; ignore_errors=no }
ExecStop={ path=/usr/sbin/nft ; argv[]=/usr/sbin/nft delete table inet vpn_firewall ; ignore_errors=yes }

Id=ufw.service
LoadState=loaded
UnitFileState=disabled
ActiveState=inactive
`
	units := parseFirewallUnits(raw)
	if !nftablesUnitHealthy(units) {
		t.Fatalf("parsed healthy unit rejected: %+v", units[nftablesUnit])
	}
	if anyCompetingFirewallUnit(units) {
		t.Fatal("disabled ufw reported as competing")
	}
}
