package host

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A question that hangs answers "cannot tell" at its limit, in words that
// name the program.
func TestAskToolStopsAtItsLimit(t *testing.T) {
	start := time.Now()
	_, err := askTool(time.Second, "sleep", "10")
	if err == nil {
		t.Fatal("a hung question passed")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not stop at its limit")
	}
}

// Live nftables ruleset verification for "only SSH answers from outside":
// accepts vpn's drop-by-default table with sshd's observed ports, and refuses
// extra open TCP ports or foreign tables.
func TestOnlySSHAnswers(t *testing.T) {
	obs := func() (SSHObservation, error) { return SSHObservation{Ports: []int{22}}, nil }
	goodRS, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkOnlySSHAnswers(obs, func() (parsedNFTRuleset, error) { return goodRS, nil }); err != nil {
		t.Fatalf("refused vpn's nftables ruleset: %v", err)
	}
	extraPortRS, err := parseNFTRuleset(nftJSONFixture(t, []int{22, 8080}, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkOnlySSHAnswers(obs, func() (parsedNFTRuleset, error) { return extraPortRS, nil }); err == nil || !strings.Contains(err.Error(), "8080") {
		t.Fatalf("extra open port: %v", err)
	}
}

// Persistent and live firewall verification against saved install ports.
func TestFirewallRules(t *testing.T) {
	withInitialFirewallTestDeps(t)
	wantCfg, err := renderFirewallNFT([]int{22})
	if err != nil {
		t.Fatal(err)
	}
	readFirewallPortsFile = func() ([]byte, error) { return []byte("22\n"), nil }
	readFirewallConfigFile = func() ([]byte, error) { return []byte(wantCfg), nil }
	readFirewallDropInFile = func() ([]byte, error) { return []byte(nftablesDropIn), nil }
	units := func() (map[string]firewallUnitInfo, error) { return healthyFirewallUnits(), nil }

	goodRS, err := parseNFTRuleset(nftJSONFixture(t, []int{22}, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkFirewallRules(func() (parsedNFTRuleset, error) { return goodRS, nil }, units); err != nil {
		t.Fatal(err)
	}
	addedRS, err := parseNFTRuleset(nftJSONFixture(t, []int{22, 8080}, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkFirewallRules(func() (parsedNFTRuleset, error) { return addedRS, nil }, units); err == nil || !strings.Contains(err.Error(), "8080") {
		t.Fatalf("added rule: %v", err)
	}
	goneRS, err := parseNFTRuleset(nftJSONFixture(t, nil, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkFirewallRules(func() (parsedNFTRuleset, error) { return goneRS, nil }, units); err == nil || !strings.Contains(err.Error(), "22") {
		t.Fatalf("removed rule: %v", err)
	}
}

// fail2ban's server answers as Debian 13.8's did for vpn's jail (a booted
// VM), and with the jail turned off by another file.
func TestFail2banJail(t *testing.T) {
	answers := map[string]string{
		"status":                        "Status\n|- Number of jail:\t1\n`- Jail list:\tsshd",
		"get sshd maxretry":             "5",
		"get sshd findtime":             "600",
		"get sshd bantime":              "600",
		"get sshd actions":              "The jail sshd has the following actions:\nnftables",
		"get sshd action nftables port": "22",
	}
	defer func(old func(...string) (string, error)) { askFail2ban = old }(askFail2ban)
	for _, tc := range []struct {
		name    string
		changed map[string]string
		fail    error
		want    string
	}{
		{"vpn's jail", nil, nil, ""},
		{"another maxretry", map[string]string{"get sshd maxretry": "50"}, nil, "maxretry 50"},
		{"another port", map[string]string{"get sshd action nftables port": "2222"}, nil, "port 2222"},
		{"another action", map[string]string{"get sshd actions": "The jail sshd has the following actions:\niptables"}, nil, "iptables"},
		{"no jail", map[string]string{"status": "Status\n|- Number of jail:\t0\n`- Jail list:\t"}, nil, "without its sshd jail"},
		{"no answer", nil, errors.New("fail2ban-client did not answer within 30 seconds"), "cannot read"},
	} {
		askFail2ban = func(args ...string) (string, error) {
			if tc.fail != nil {
				return "", tc.fail
			}
			key := strings.Join(args, " ")
			if v, ok := tc.changed[key]; ok {
				return v, nil
			}
			return answers[key], nil
		}
		got := fail2banVerdict([]int{22})
		if (got == nil) != (tc.want == "") || (got != nil && !strings.Contains(got.Error(), tc.want)) {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
}
