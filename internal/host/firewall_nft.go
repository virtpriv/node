package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/virtpriv/node/internal/paths"
)

const (
	nftBin               = "/usr/sbin/nft"
	nftTableFamily       = "inet"
	nftTableName         = "vpn_firewall"
	fail2banNFTTableName = "f2b-table"

	nftablesUnit = "nftables.service"

	firewallUnitProperties = "Id,LoadState,UnitFileState,ActiveState,DropInPaths,NeedDaemonReload,ExecStart,ExecReload,ExecStop"
)

var competingFirewallUnits = []string{
	"ufw.service",
	"firewalld.service",
	"netfilter-persistent.service",
}

var (
	askNFTRuleset = func() (string, error) {
		return askTool(questionTimeout, nftBin, "-j", "list", "ruleset")
	}
	askFirewallUnits = func() (string, error) {
		units := append([]string{nftablesUnit}, competingFirewallUnits...)
		return askTool(questionTimeout, "systemctl", append([]string{"show", "--property=" + firewallUnitProperties}, units...)...)
	}
)

type nftTableKey struct {
	Family string
	Name   string
}

func (k nftTableKey) String() string {
	return k.Family + " " + k.Name
}

type nftTable struct {
	Family string `json:"family"`
	Name   string `json:"name"`
}

type nftChain struct {
	Family string `json:"family"`
	Table  string `json:"table"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Hook   string `json:"hook"`
	Prio   *int   `json:"prio"`
	Policy string `json:"policy"`
}

type nftRule struct {
	Family string            `json:"family"`
	Table  string            `json:"table"`
	Chain  string            `json:"chain"`
	Expr   []json.RawMessage `json:"expr"`
}

type nftNamedObj struct {
	Family string `json:"family"`
	Table  string `json:"table"`
	Name   string `json:"name"`
}

type parsedNFTRuleset struct {
	tables   map[nftTableKey]bool
	tableOrd []nftTableKey
	chains   map[nftTableKey][]nftChain
	rules    map[nftTableKey]map[string][]nftRule
	extras   map[nftTableKey][]string
}

func readNFTRuleset() (parsedNFTRuleset, error) {
	raw, err := askNFTRuleset()
	if err != nil {
		return parsedNFTRuleset{}, fmt.Errorf("cannot read the firewall's rules: %w", err)
	}
	rs, err := parseNFTRuleset(raw)
	if err != nil {
		return parsedNFTRuleset{}, cannotRead("nft", fmt.Errorf("cannot parse the firewall's rules: %w", err))
	}
	return rs, nil
}

// parseNFTRuleset decodes `nft -j list ruleset` output into tables, chains,
// rules, and any other named objects (sets, maps, flowtables, counters, etc.).
func parseNFTRuleset(raw string) (parsedNFTRuleset, error) {
	var doc struct {
		NFTables []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return parsedNFTRuleset{}, err
	}
	if doc.NFTables == nil {
		return parsedNFTRuleset{}, errors.New("missing nftables array in nft JSON output")
	}
	rs := parsedNFTRuleset{
		tables: make(map[nftTableKey]bool),
		chains: make(map[nftTableKey][]nftChain),
		rules:  make(map[nftTableKey]map[string][]nftRule),
		extras: make(map[nftTableKey][]string),
	}
	addTable := func(k nftTableKey) {
		if !rs.tables[k] {
			rs.tables[k] = true
			rs.tableOrd = append(rs.tableOrd, k)
		}
	}
	for _, entry := range doc.NFTables {
		for kind, payload := range entry {
			switch kind {
			case "metainfo":
				continue
			case "table":
				var t nftTable
				if err := json.Unmarshal(payload, &t); err != nil {
					return parsedNFTRuleset{}, fmt.Errorf("decode table: %w", err)
				}
				if t.Family == "" || t.Name == "" {
					return parsedNFTRuleset{}, errors.New("table missing family or name")
				}
				addTable(nftTableKey(t))
			case "chain":
				var c nftChain
				if err := json.Unmarshal(payload, &c); err != nil {
					return parsedNFTRuleset{}, fmt.Errorf("decode chain: %w", err)
				}
				k := nftTableKey{Family: c.Family, Name: c.Table}
				addTable(k)
				rs.chains[k] = append(rs.chains[k], c)
			case "rule":
				var r nftRule
				if err := json.Unmarshal(payload, &r); err != nil {
					return parsedNFTRuleset{}, fmt.Errorf("decode rule: %w", err)
				}
				k := nftTableKey{Family: r.Family, Name: r.Table}
				addTable(k)
				if rs.rules[k] == nil {
					rs.rules[k] = make(map[string][]nftRule)
				}
				rs.rules[k][r.Chain] = append(rs.rules[k][r.Chain], r)
			default:
				var obj nftNamedObj
				if err := json.Unmarshal(payload, &obj); err != nil {
					return parsedNFTRuleset{}, fmt.Errorf("decode %s: %w", kind, err)
				}
				k := nftTableKey{Family: obj.Family, Name: obj.Table}
				if k.Family != "" && k.Name != "" {
					addTable(k)
					label := kind
					if obj.Name != "" {
						label = kind + " " + obj.Name
					}
					rs.extras[k] = append(rs.extras[k], label)
				}
			}
		}
	}
	return rs, nil
}

// isStrictlyEmptyIPTable reports whether key is an ip or ip6 table with zero
// rules, zero sets/maps/other objects, and every hooked chain set to policy
// accept.
func isStrictlyEmptyIPTable(rs parsedNFTRuleset, key nftTableKey) bool {
	if key.Family != "ip" && key.Family != "ip6" {
		return false
	}
	if !rs.tables[key] || len(rs.extras[key]) > 0 {
		return false
	}
	for _, rules := range rs.rules[key] {
		if len(rules) > 0 {
			return false
		}
	}
	for _, c := range rs.chains[key] {
		if c.Hook != "" && c.Policy != "accept" {
			return false
		}
	}
	return true
}

// isRemovableLegacyIPTable reports whether key is a harmless leftover ip or ip6
// table that ufw-to-nftables can safely delete after disabling UFW. It accepts:
//   - any strictly empty ip/ip6 table with policy accept on all hooked chains,
//   - a disabled-UFW ip/ip6 filter table whose hooked chains all have policy
//     accept, zero sets/maps/other objects, only empty ufw-* helper chains, and
//     only no-op rules (jumps to empty ufw-* chains, or bare loopback accept
//     rules left in ip6 filter when v0.8.0 set IPV6=no in /etc/default/ufw).
//
// Any custom chain, non-empty ufw-* chain, non-accept hook policy, or
// non-loopback rule returns false so owner-configured rules are never deleted.
func isRemovableLegacyIPTable(rs parsedNFTRuleset, key nftTableKey) bool {
	if isStrictlyEmptyIPTable(rs, key) {
		return true
	}
	if (key.Family != "ip" && key.Family != "ip6") || key.Name != "filter" {
		return false
	}
	if !rs.tables[key] || len(rs.extras[key]) > 0 {
		return false
	}
	rulesByChain := rs.rules[key]
	chainsByName := make(map[string]nftChain, len(rs.chains[key]))
	for _, c := range rs.chains[key] {
		if _, dup := chainsByName[c.Name]; dup {
			return false
		}
		chainsByName[c.Name] = c
		if c.Hook != "" {
			if c.Policy != "accept" {
				return false
			}
			continue
		}
		if !strings.HasPrefix(c.Name, "ufw-") || len(rulesByChain[c.Name]) > 0 {
			return false
		}
	}
	for chain, rules := range rulesByChain {
		if _, ok := chainsByName[chain]; !ok {
			return false
		}
		for _, r := range rules {
			if !isDisabledUFWJumpRule(r, chainsByName, rulesByChain) && !isLegacyLoopbackAcceptRule(r) {
				return false
			}
		}
	}
	return true
}

func isCounterStmt(raw json.RawMessage) bool {
	k, _, ok := decodeSingleKey(raw)
	return ok && k == "counter"
}

func decodeJumpTarget(raw json.RawMessage) (string, bool) {
	k, v, ok := decodeSingleKey(raw)
	if !ok || k != "jump" {
		return "", false
	}
	ik, iv, ok := decodeSingleKey(v)
	if !ok || ik != "target" {
		return "", false
	}
	return decodeJSONString(iv)
}

func isDisabledUFWJumpRule(r nftRule, chainsByName map[string]nftChain, rulesByChain map[string][]nftRule) bool {
	c, ok := chainsByName[r.Chain]
	if !ok || c.Hook == "" {
		return false
	}
	expr := r.Expr
	if len(expr) == 2 && isCounterStmt(expr[0]) {
		expr = expr[1:]
	}
	if len(expr) != 1 {
		return false
	}
	target, ok := decodeJumpTarget(expr[0])
	if !ok || !strings.HasPrefix(target, "ufw-") {
		return false
	}
	tc, ok := chainsByName[target]
	return ok && tc.Hook == "" && len(rulesByChain[target]) == 0
}

func isLegacyLoopbackAcceptRule(r nftRule) bool {
	var okMeta bool
	var matchStmt nftMatchStmt
	if len(r.Expr) < 2 || len(r.Expr) > 3 {
		return false
	}
	matchStmt, ok := decodeMatchStmt(r.Expr[0])
	if !ok || matchStmt.Op != "==" {
		return false
	}
	iface, ok := decodeJSONString(matchStmt.Right)
	if !ok || iface != "lo" {
		return false
	}
	switch r.Chain {
	case "INPUT":
		okMeta = isMetaLeft(matchStmt.Left, "iifname") || isMetaLeft(matchStmt.Left, "iif")
	case "OUTPUT":
		okMeta = isMetaLeft(matchStmt.Left, "oifname") || isMetaLeft(matchStmt.Left, "oif")
	default:
		return false
	}
	if !okMeta {
		return false
	}
	if len(r.Expr) == 3 {
		return isCounterStmt(r.Expr[1]) && isVerdictStmt(r.Expr[2], "accept")
	}
	return isVerdictStmt(r.Expr[1], "accept")
}

// CheckOnlySSHAnswers is the fact "only SSH answers from outside the machine".
// It verifies the live nftables ruleset enforces vpn's drop-by-default table
// inet vpn_firewall, permits only loopback, established/related flows, DHCPv4
// lease renewals, and SSH on sshd's observed ports, drops non-loopback IPv6 in
// both directions, and contains no unexpected netfilter tables.
func CheckOnlySSHAnswers() error {
	return checkOnlySSHAnswers(observeSSHForFirewall, readNFTRuleset)
}

func checkOnlySSHAnswers(
	observeSSH func() (SSHObservation, error),
	readRS func() (parsedNFTRuleset, error),
) error {
	obs, err := observeSSH()
	if err != nil {
		return fmt.Errorf("observe SSH ports: %w", err)
	}
	rs, err := readRS()
	if err != nil {
		return err
	}
	return verifyLiveFirewall(rs, obs.Ports, false)
}

// verifyLiveFirewall checks the full kernel nftables ruleset:
//   - only table inet vpn_firewall (and optionally fail2ban's table inet f2b-table)
//     may exist,
//   - table inet vpn_firewall must exist and enforce vpn's exact baseline rules,
//   - when exactPorts is true, input's SSH rules must match ports exactly;
//     when exactPorts is false, every open TCP port in input must belong to ports.
func verifyLiveFirewall(rs parsedNFTRuleset, ports []int, exactPorts bool) error {
	var f findings
	for _, k := range rs.tableOrd {
		if k == (nftTableKey{nftTableFamily, nftTableName}) || k == (nftTableKey{nftTableFamily, fail2banNFTTableName}) {
			continue
		}
		f.addLine(
			fmt.Sprintf("Unexpected nftables table: %s.", k),
			"found unexpected nftables table %s, which vpn did not set", k,
		)
	}
	checkVPNFirewallTable(&f, rs, ports, exactPorts)
	return f.err("Undo", "so only SSH reaches the machine")
}

func verifyVPNFirewallTable(rs parsedNFTRuleset, ports []int, exactPorts bool) error {
	var f findings
	checkVPNFirewallTable(&f, rs, ports, exactPorts)
	return f.err("Undo", "so only SSH reaches the machine")
}

func checkVPNFirewallTable(f *findings, rs parsedNFTRuleset, ports []int, exactPorts bool) {
	key := nftTableKey{nftTableFamily, nftTableName}
	if !rs.tables[key] {
		f.addLine(
			"The firewall is not loaded in the kernel.",
			"found no nftables table %s in the kernel, so incoming traffic is not blocked by vpn", key,
		)
		return
	}
	for _, extra := range rs.extras[key] {
		f.add("found unexpected %s in nftables table %s", extra, key)
	}

	chainsByName := make(map[string]nftChain, len(rs.chains[key]))
	for _, c := range rs.chains[key] {
		if _, dup := chainsByName[c.Name]; dup {
			f.add("found duplicate chain %s in nftables table %s", c.Name, key)
			continue
		}
		chainsByName[c.Name] = c
	}

	type wantChain struct {
		name, hook, policy string
	}
	expectedChains := []wantChain{
		{"input", "input", "drop"},
		{"forward", "forward", "drop"},
		{"output", "output", "accept"},
	}
	for _, want := range expectedChains {
		c, ok := chainsByName[want.name]
		if !ok {
			f.add("found chain %s missing from nftables table %s", want.name, key)
			continue
		}
		if c.Type != "filter" || c.Hook != want.hook || c.Prio == nil || *c.Prio != 0 || c.Policy != want.policy {
			f.add("found chain %s in nftables table %s with type=%s hook=%s policy=%s (expected filter/%s/prio 0/%s)",
				want.name, key, c.Type, c.Hook, c.Policy, want.hook, want.policy)
		}
	}
	for _, c := range rs.chains[key] {
		if c.Name != "input" && c.Name != "forward" && c.Name != "output" {
			f.add("found unexpected chain %s in nftables table %s", c.Name, key)
		}
	}

	// forward must have zero rules.
	if fwd := rs.rules[key]["forward"]; len(fwd) > 0 {
		f.add("found %d unexpected rule(s) in nftables %s forward chain", len(fwd), key)
	}

	// output must have exactly the non-loopback IPv6 drop rule.
	outRules := rs.rules[key]["output"]
	if len(outRules) != 1 || !isOutputDropIPv6Rule(outRules[0]) {
		f.add("found nftables %s output chain rules changed (expected only: oif != \"lo\" meta nfproto ipv6 drop)", key)
	}

	// input must start with the five baseline rules in exact order, followed
	// only by IPv4 TCP dport accept rules for SSH ports.
	inRules := rs.rules[key]["input"]
	baseline := []struct {
		desc  string
		match func(nftRule) bool
	}{
		{`iif "lo" accept`, isInputLoopbackRule},
		{"ct state established,related accept", isInputEstablishedRelatedRule},
		{"ct state invalid drop", isInputInvalidDropRule},
		{"meta nfproto ipv6 drop", isInputDropIPv6Rule},
		{"meta nfproto ipv4 udp sport 67 udp dport 68 accept", isInputDHCPv4Rule},
	}
	if len(inRules) < len(baseline) {
		f.add("found nftables %s input chain missing baseline rules", key)
		return
	}
	for i, b := range baseline {
		if !b.match(inRules[i]) {
			f.add("found nftables %s input chain rule %d changed (expected: %s)", key, i+1, b.desc)
		}
	}

	seenPorts := make(map[int]bool)
	var openedPorts []int
	for _, r := range inRules[len(baseline):] {
		port, ok := matchInputIPv4TCPPortAccept(r)
		if !ok {
			f.add("found an unexpected rule in nftables %s input chain", key)
			continue
		}
		if seenPorts[port] {
			f.add("found duplicate TCP port %d rule in nftables %s input chain", port, key)
			continue
		}
		seenPorts[port] = true
		openedPorts = append(openedPorts, port)
		if !slices.Contains(ports, port) {
			f.addLine(
				fmt.Sprintf("A firewall rule lets in TCP port %d.", port),
				"found TCP port %d allowed in nftables %s, which vpn did not open", port, key,
			)
		}
	}
	if exactPorts {
		for _, want := range ports {
			if !seenPorts[want] {
				f.add("found SSH TCP port %d missing from nftables %s input chain", want, key)
			}
		}
		if len(openedPorts) == len(ports) && !slices.Equal(openedPorts, ports) {
			f.add("found SSH port rules in nftables %s in another order than the install set them", key)
		}
	}
}

// ── nft JSON rule matchers ───────────────────────────────

type nftMatchStmt struct {
	Op    string          `json:"op"`
	Left  json.RawMessage `json:"left"`
	Right json.RawMessage `json:"right"`
}

func decodeSingleKey(raw json.RawMessage) (string, json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || len(m) != 1 {
		return "", nil, false
	}
	for k, v := range m {
		return k, v, true
	}
	return "", nil, false
}

func decodeMatchStmt(raw json.RawMessage) (nftMatchStmt, bool) {
	k, v, ok := decodeSingleKey(raw)
	if !ok || k != "match" {
		return nftMatchStmt{}, false
	}
	var ms nftMatchStmt
	if err := json.Unmarshal(v, &ms); err != nil {
		return nftMatchStmt{}, false
	}
	return ms, true
}

func isVerdictStmt(raw json.RawMessage, verdict string) bool {
	k, v, ok := decodeSingleKey(raw)
	return ok && k == verdict && bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}

func isMetaLeft(raw json.RawMessage, key string) bool {
	k, v, ok := decodeSingleKey(raw)
	if !ok || k != "meta" {
		return false
	}
	ik, iv, ok := decodeSingleKey(v)
	if !ok || ik != "key" {
		return false
	}
	var got string
	return json.Unmarshal(iv, &got) == nil && got == key
}

func isCTLeft(raw json.RawMessage, key string) bool {
	k, v, ok := decodeSingleKey(raw)
	if !ok || k != "ct" {
		return false
	}
	ik, iv, ok := decodeSingleKey(v)
	if !ok || ik != "key" {
		return false
	}
	var got string
	return json.Unmarshal(iv, &got) == nil && got == key
}

func isPayloadLeft(raw json.RawMessage, proto, field string) bool {
	k, v, ok := decodeSingleKey(raw)
	if !ok || k != "payload" {
		return false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(v, &m); err != nil || len(m) != 2 {
		return false
	}
	var gotProto, gotField string
	if json.Unmarshal(m["protocol"], &gotProto) != nil || json.Unmarshal(m["field"], &gotField) != nil {
		return false
	}
	return gotProto == proto && gotField == field
}

func decodeJSONString(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func decodeJSONStringSet(raw json.RawMessage) ([]string, bool) {
	if s, ok := decodeJSONString(raw); ok {
		return []string{s}, true
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		return nil, false
	}
	return list, true
}

func decodeJSONPort(raw json.RawMessage) (int, bool) {
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false
	}
	// Reject floats like 22.5 by checking exact integer text.
	if strings.TrimSpace(string(raw)) != strconv.Itoa(n) {
		return 0, false
	}
	if n < 1 || n > 65535 {
		return 0, false
	}
	return n, true
}

func isInputLoopbackRule(r nftRule) bool {
	if len(r.Expr) != 2 || !isVerdictStmt(r.Expr[1], "accept") {
		return false
	}
	m, ok := decodeMatchStmt(r.Expr[0])
	if !ok || m.Op != "==" || !isMetaLeft(m.Left, "iif") {
		return false
	}
	s, ok := decodeJSONString(m.Right)
	return ok && s == "lo"
}

func isInputEstablishedRelatedRule(r nftRule) bool {
	if len(r.Expr) != 2 || !isVerdictStmt(r.Expr[1], "accept") {
		return false
	}
	m, ok := decodeMatchStmt(r.Expr[0])
	if !ok || m.Op != "in" || !isCTLeft(m.Left, "state") {
		return false
	}
	vals, ok := decodeJSONStringSet(m.Right)
	return ok && len(vals) == 2 && slices.Contains(vals, "established") && slices.Contains(vals, "related")
}

func isInputInvalidDropRule(r nftRule) bool {
	if len(r.Expr) != 2 || !isVerdictStmt(r.Expr[1], "drop") {
		return false
	}
	m, ok := decodeMatchStmt(r.Expr[0])
	if !ok || (m.Op != "in" && m.Op != "==") || !isCTLeft(m.Left, "state") {
		return false
	}
	vals, ok := decodeJSONStringSet(m.Right)
	return ok && len(vals) == 1 && vals[0] == "invalid"
}

func isInputDropIPv6Rule(r nftRule) bool {
	if len(r.Expr) != 2 || !isVerdictStmt(r.Expr[1], "drop") {
		return false
	}
	m, ok := decodeMatchStmt(r.Expr[0])
	if !ok || m.Op != "==" || !isMetaLeft(m.Left, "nfproto") {
		return false
	}
	s, ok := decodeJSONString(m.Right)
	return ok && s == "ipv6"
}

func isInputDHCPv4Rule(r nftRule) bool {
	if len(r.Expr) != 4 || !isVerdictStmt(r.Expr[3], "accept") {
		return false
	}
	m0, ok := decodeMatchStmt(r.Expr[0])
	if !ok || m0.Op != "==" || !isMetaLeft(m0.Left, "nfproto") {
		return false
	}
	if proto, ok := decodeJSONString(m0.Right); !ok || proto != "ipv4" {
		return false
	}
	m1, ok := decodeMatchStmt(r.Expr[1])
	if !ok || m1.Op != "==" || !isPayloadLeft(m1.Left, "udp", "sport") {
		return false
	}
	if sport, ok := decodeJSONPort(m1.Right); !ok || sport != 67 {
		return false
	}
	m2, ok := decodeMatchStmt(r.Expr[2])
	if !ok || m2.Op != "==" || !isPayloadLeft(m2.Left, "udp", "dport") {
		return false
	}
	dport, ok := decodeJSONPort(m2.Right)
	return ok && dport == 68
}

func matchInputIPv4TCPPortAccept(r nftRule) (int, bool) {
	if len(r.Expr) != 3 || !isVerdictStmt(r.Expr[2], "accept") {
		return 0, false
	}
	m0, ok := decodeMatchStmt(r.Expr[0])
	if !ok || m0.Op != "==" || !isMetaLeft(m0.Left, "nfproto") {
		return 0, false
	}
	if proto, ok := decodeJSONString(m0.Right); !ok || proto != "ipv4" {
		return 0, false
	}
	m1, ok := decodeMatchStmt(r.Expr[1])
	if !ok || m1.Op != "==" || !isPayloadLeft(m1.Left, "tcp", "dport") {
		return 0, false
	}
	return decodeJSONPort(m1.Right)
}

func isOutputDropIPv6Rule(r nftRule) bool {
	if len(r.Expr) != 3 || !isVerdictStmt(r.Expr[2], "drop") {
		return false
	}
	m0, ok := decodeMatchStmt(r.Expr[0])
	if !ok || m0.Op != "!=" || !isMetaLeft(m0.Left, "oif") {
		return false
	}
	if iface, ok := decodeJSONString(m0.Right); !ok || iface != "lo" {
		return false
	}
	m1, ok := decodeMatchStmt(r.Expr[1])
	if !ok || m1.Op != "==" || !isMetaLeft(m1.Left, "nfproto") {
		return false
	}
	proto, ok := decodeJSONString(m1.Right)
	return ok && proto == "ipv6"
}

// ── Systemd firewall unit inspection ─────────────────────

type firewallUnitInfo struct {
	LoadState        string
	UnitFileState    string
	ActiveState      string
	DropInPaths      []string
	NeedDaemonReload string
	ExecStart        []string
	ExecReload       []string
	ExecStop         []string
}

func readFirewallUnits() (map[string]firewallUnitInfo, error) {
	out, err := askFirewallUnits()
	if err != nil {
		return nil, fmt.Errorf("cannot read firewall service state: %w", err)
	}
	return parseFirewallUnits(out), nil
}

// parseFirewallUnits parses `systemctl show` output for the firewall units,
// preserving multiple ExecStart/ExecReload/ExecStop lines if a foreign drop-in
// appends a command without clearing first.
func parseFirewallUnits(out string) map[string]firewallUnitInfo {
	units := make(map[string]firewallUnitInfo)
	for block := range strings.SplitSeq(strings.TrimSpace(out), "\n\n") {
		var id string
		var info firewallUnitInfo
		for line := range strings.SplitSeq(block, "\n") {
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			switch key {
			case "Id":
				id = value
			case "LoadState":
				info.LoadState = value
			case "UnitFileState":
				info.UnitFileState = value
			case "ActiveState":
				info.ActiveState = value
			case "DropInPaths":
				info.DropInPaths = strings.Fields(value)
			case "NeedDaemonReload":
				info.NeedDaemonReload = value
			case "ExecStart":
				if value != "" {
					info.ExecStart = append(info.ExecStart, value)
				}
			case "ExecReload":
				if value != "" {
					info.ExecReload = append(info.ExecReload, value)
				}
			case "ExecStop":
				if value != "" {
					info.ExecStop = append(info.ExecStop, value)
				}
			}
		}
		if id != "" {
			units[id] = info
		}
	}
	return units
}

func unitIsEnabled(u firewallUnitInfo) bool {
	switch u.UnitFileState {
	case "enabled", "enabled-runtime", "linked", "linked-runtime", "alias":
		return true
	default:
		return false
	}
}

func unitIsActive(u firewallUnitInfo) bool {
	switch u.ActiveState {
	case "active", "activating", "reloading", "refreshing":
		return true
	default:
		return false
	}
}

func execListMatches(lines []string, wantArgv string) bool {
	if len(lines) != 1 {
		return false
	}
	return strings.HasPrefix(lines[0], "{ path="+nftBin+" ; argv[]="+wantArgv+" ;")
}

func checkNFTablesUnit(f *findings, units map[string]firewallUnitInfo) {
	u, ok := units[nftablesUnit]
	if !ok || u.LoadState != "loaded" {
		f.add("found %s not loaded (LoadState=%q)", nftablesUnit, u.LoadState)
		return
	}
	if u.UnitFileState != "enabled" {
		f.addLine(
			"The firewall is not enabled at boot.",
			"found %s is %s instead of enabled", nftablesUnit, u.UnitFileState,
		)
	}
	if u.ActiveState != "active" {
		f.addLine(
			"The firewall service is not running.",
			"found %s is %s instead of active", nftablesUnit, u.ActiveState,
		)
	}
	if u.NeedDaemonReload == "yes" {
		f.add("found systemd has not reloaded %s since its drop-in changed", nftablesUnit)
	}
	if !slices.Contains(u.DropInPaths, paths.NFTablesDropIn) {
		f.add("found %s is not using vpn's drop-in %s", nftablesUnit, paths.NFTablesDropIn)
	}
	wantLoad := fmt.Sprintf("%s -f %s", nftBin, paths.FirewallConfig)
	wantStop := fmt.Sprintf("%s delete table %s %s", nftBin, nftTableFamily, nftTableName)
	if !execListMatches(u.ExecStart, wantLoad) {
		f.add("found %s ExecStart does not load %s alone", nftablesUnit, paths.FirewallConfig)
	}
	if !execListMatches(u.ExecReload, wantLoad) {
		f.add("found %s ExecReload does not load %s alone", nftablesUnit, paths.FirewallConfig)
	}
	if !execListMatches(u.ExecStop, wantStop) {
		f.add("found %s ExecStop does not delete only %s %s", nftablesUnit, nftTableFamily, nftTableName)
	}
}

func nftablesUnitHealthy(units map[string]firewallUnitInfo) bool {
	var f findings
	checkNFTablesUnit(&f, units)
	return len(f.texts) == 0
}

func checkCompetingFirewallUnits(f *findings, units map[string]firewallUnitInfo, includeNFTables bool) {
	names := competingFirewallUnits
	if includeNFTables {
		names = append([]string{nftablesUnit}, competingFirewallUnits...)
	}
	for _, name := range names {
		u, ok := units[name]
		if !ok {
			continue
		}
		active := unitIsActive(u)
		enabled := unitIsEnabled(u)
		switch {
		case active && enabled:
			f.addLine(
				fmt.Sprintf("Another firewall (%s) is enabled and running.", name),
				"found %s enabled and active, which conflicts with vpn's firewall", name,
			)
		case active:
			f.addLine(
				fmt.Sprintf("Another firewall (%s) is running.", name),
				"found %s active, which conflicts with vpn's firewall", name,
			)
		case enabled:
			f.addLine(
				fmt.Sprintf("Another firewall (%s) is enabled at boot.", name),
				"found %s enabled, which conflicts with vpn's firewall", name,
			)
		}
	}
}

func anyCompetingFirewallUnit(units map[string]firewallUnitInfo) bool {
	for _, name := range competingFirewallUnits {
		if u, ok := units[name]; ok && (unitIsActive(u) || unitIsEnabled(u)) {
			return true
		}
	}
	return false
}
