package protocol

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func fixture() Manifest {
	h := strings.Repeat("a", 64)
	return Manifest{
		Protocol: 2, Platform: "debian-13-amd64", Version: "0.8.1",
		Summary: "Test release", MinimumFreeMiB: 2048,
		Sources: []Versions{
			{VPN: "0.8.0"},
			{VPN: "0.8.0", Monero: "0.18.5.4"},
		},
		Monero: Artifact{Version: "0.18.5.5", SHA256: h},
	}
}

func TestReleaseAdmissionUsesExactTestedSource(t *testing.T) {
	m := fixture()
	for _, source := range m.Sources {
		if err := m.Admit(source, ""); err != nil {
			t.Fatalf("admit %+v: %v", source, err)
		}
	}
	if m.Admit(Versions{VPN: "0.7.9"}, "") == nil {
		t.Fatal("accepted an untested installed version")
	}
	if m.Admit(Versions{VPN: "0.8.0", Monero: "0.18.5.3"}, "") == nil {
		t.Fatal("accepted an untested installed Monero version")
	}
	failed := strings.Repeat("b", 64)
	source := m.Sources[1]
	if m.Admit(source, failed) == nil {
		t.Fatal("ordinary update bypassed failed migration admission")
	}
	m.RecoveryFrom = []string{failed}
	if err := m.Admit(source, failed); err != nil {
		t.Fatal(err)
	}
	if m.Admit(source, strings.Repeat("c", 64)) == nil {
		t.Fatal("recovery authorization applied to a different failed release")
	}
}

func TestReleasePlanRejectsUntrustedShapesAndDowngrades(t *testing.T) {
	for name, change := range map[string]func(*Manifest){
		"later protocol":      func(m *Manifest) { m.Protocol++ },
		"earlier protocol":    func(m *Manifest) { m.Protocol-- },
		"platform":            func(m *Manifest) { m.Platform = "debian-12-amd64" },
		"VPN downgrade":       func(m *Manifest) { m.Version = "0.7.9" },
		"Monero downgrade":    func(m *Manifest) { m.Monero.Version = "0.18.5.3" },
		"Monero 3-part":       func(m *Manifest) { m.Monero.Version = "0.18.5" },
		"Monero path version": func(m *Manifest) { m.Monero.Version = "../../monerod" },
		"Monero bad digest":   func(m *Manifest) { m.Monero.SHA256 = "" },
		"source Monero shape": func(m *Manifest) { m.Sources[1].Monero = "0.18.5" },
		"no source":           func(m *Manifest) { m.Sources = nil },
		"terminal injection":  func(m *Manifest) { m.Summary = "test\x1b[2J" },
		"command step":        func(m *Manifest) { m.HostSteps = []string{"sh -c anything"} },
		"duplicate step":      func(m *Manifest) { m.HostSteps = []string{"later-step-v1", "later-step-v1"} },
		"unknown service":     func(m *Manifest) { m.HostServices = []Component{"tor"} },
		"recovery digest":     func(m *Manifest) { m.RecoveryFrom = []string{"abc"} },
	} {
		t.Run(name, func(t *testing.T) {
			m := fixture()
			change(&m)
			if m.Validate() == nil {
				t.Fatal("accepted unsafe release")
			}
		})
	}
	b, _ := json.Marshal(fixture())
	if _, err := Decode(b); err != nil {
		t.Fatal("rejected a valid release plan", err)
	}
	if _, err := Decode(append(b, []byte("{}")...)); err == nil {
		t.Fatal("accepted trailing JSON")
	}
	// The full reader refuses a field it does not implement, or an unknown
	// service name in host_services.
	for _, field := range []string{
		`"command":"anything"`,
		`"networks":["mainnet"]`,
		`"bitcoin":{"version":"31.2","sha256":"` + strings.Repeat("a", 64) + `"}`,
		`"host_services":["lnd"]`,
	} {
		with := append(append([]byte{}, b[:len(b)-1]...), []byte(","+field+"}")...)
		if _, err := Decode(with); err == nil {
			t.Fatalf("accepted the field %s", field)
		}
	}
	// A source is an object, so a later release can name a program beside
	// vpn and monero. The full reader refuses a name it does not implement.
	withProgram := strings.Replace(string(b), `{"vpn":"0.8.0"}`, `{"vpn":"0.8.0","tor":"0.5.0"}`, 1)
	if _, err := Decode([]byte(withProgram)); err == nil {
		t.Fatal("accepted a source with a program it does not implement")
	}
}

func TestTargetAndAffectedRespectOptionalMonero(t *testing.T) {
	m := fixture()
	base := Versions{VPN: "0.8.0"}
	if got := m.Target(base); got != (Versions{VPN: "0.8.1"}) {
		t.Fatalf("base Target = %+v, want VPN only", got)
	}
	if got := m.Affected(base); len(got) != 0 {
		t.Fatalf("base Affected = %v, want empty", got)
	}

	moneroUpgrade := Versions{VPN: "0.8.0", Monero: "0.18.5.4"}
	if got := m.Target(moneroUpgrade); got != (Versions{VPN: "0.8.1", Monero: "0.18.5.5"}) {
		t.Fatalf("monero upgrade Target = %+v", got)
	}
	if got := m.Affected(moneroUpgrade); !slices.Equal(got, []Component{Monero}) {
		t.Fatalf("monero upgrade Affected = %v, want [monero]", got)
	}

	moneroSame := Versions{VPN: "0.8.0", Monero: "0.18.5.5"}
	if got := m.Affected(moneroSame); len(got) != 0 {
		t.Fatalf("unchanged Monero Affected = %v, want empty", got)
	}

	m.HostServices = []Component{Monero}
	if got := m.Affected(moneroSame); !slices.Equal(got, []Component{Monero}) {
		t.Fatalf("host service Monero Affected = %v, want [monero]", got)
	}
	if got := m.Affected(base); len(got) != 0 {
		t.Fatalf("host service enabled absent add-on: %v", got)
	}
}

func TestCandidatePlansKeepExactSourceAndRecoveryAdmission(t *testing.T) {
	for _, versions := range [][2]string{
		{"0.8.0-rc.1", "0.8.0-rc.2"},
		{"0.8.0", "0.8.1-rc.1"},
		{"0.8.1-rc.2", "0.8.1"},
	} {
		t.Run(versions[0]+"_to_"+versions[1], func(t *testing.T) {
			m := fixture()
			m.Sources = []Versions{{VPN: versions[0], Monero: "0.18.5.4"}}
			m.Version = versions[1]
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			m, err = Decode(data)
			if err != nil {
				t.Fatal(err)
			}
			source := m.Sources[0]
			if err := m.Admit(source, ""); err != nil {
				t.Fatal(err)
			}
			other := source
			other.VPN = "0.7.9-rc.1"
			if m.Admit(other, "") == nil {
				t.Fatal("RC support bypassed exact source admission")
			}
			failed := strings.Repeat("b", 64)
			if m.Admit(source, failed) == nil {
				t.Fatal("RC support bypassed failed-update admission")
			}
			m.RecoveryFrom = []string{failed}
			if err := m.Admit(source, failed); err != nil {
				t.Fatal(err)
			}
			m.Version, m.Sources[0].VPN = versions[0], versions[1]
			if m.Validate() == nil {
				t.Fatal("RC support admitted a downgrade")
			}
		})
	}
}

// laterPlan is a plan as a later release might publish it: every field this
// build knows, plus fields it has never heard of.
func laterPlan(t *testing.T, change func(map[string]any)) []byte {
	t.Helper()
	b, err := json.Marshal(fixture())
	if err != nil {
		t.Fatal(err)
	}
	var plan map[string]any
	if err := json.Unmarshal(b, &plan); err != nil {
		t.Fatal(err)
	}
	plan["snapshots"] = map[string]any{"keep": 2}
	plan["programs"] = map[string]any{"tor": map[string]any{"version": "0.5.0", "sha256": strings.Repeat("a", 64)}}
	plan["sources"].([]any)[0].(map[string]any)["tor"] = "0.5.0"
	plan["host_steps"] = []any{"later-step-v1"}
	if change != nil {
		change(plan)
	}
	b, err = json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestInstalledSideAdmitsLaterPlanWithoutWeakeningAdmission(t *testing.T) {
	source := fixture().Sources[1]
	failed := strings.Repeat("b", 64)
	for _, tc := range []struct {
		name     string
		change   func(map[string]any)
		selected string
		current  string
		source   func(*Versions)
		failed   string
		first    string
		refused  string
	}{
		{name: "added fields are ignored"},
		{name: "a later service name", change: func(p map[string]any) { p["host_services"] = []any{"tor", "monero"} }},
		{name: "untested version", source: func(v *Versions) { v.VPN = "0.7.9" }, refused: "no tested transition"},
		{name: "untested Monero version", source: func(v *Versions) { v.Monero = "0.18.5.3" }, refused: "no tested transition"},
		{name: "plan for another release", selected: "0.8.2", refused: "differs from selected release"},
		{name: "known field made unsafe", change: func(p map[string]any) { p["summary"] = "x\x1b[2J" }, refused: "control characters"},
		{name: "trailing content", refused: "trailing"},
		{name: "older node is sent through the bridge", change: func(p map[string]any) { p["bridge"] = "0.8.0" },
			current: "0.7.9", source: func(v *Versions) { v.VPN = "0.7.9" }, first: "0.8.0"},
		{name: "failed update needs repair, not a bridge", change: func(p map[string]any) { p["bridge"] = "0.8.0" },
			current: "0.7.9", source: func(v *Versions) { v.VPN = "0.7.9" }, failed: failed, refused: "no tested transition"},
		{name: "later protocol still names its bridge", change: func(p map[string]any) { p["protocol"] = 3; p["bridge"] = "0.8.0"; delete(p, "sources") },
			current: "0.7.9", source: func(v *Versions) { v.VPN = "0.7.9" }, first: "0.8.0"},
		{name: "later protocol cannot route a stable release through a candidate", change: func(p map[string]any) { p["protocol"] = 3; p["bridge"] = "0.8.0-rc.1" },
			current: "0.7.9", source: func(v *Versions) { v.VPN = "0.7.9" }, refused: "newer VPN"},
		{name: "later protocol without a usable bridge", change: func(p map[string]any) { p["protocol"] = 3 }, refused: "newer VPN"},
		// The plan of a Bitcoin and Lightning release, protocol 1.
		{name: "earlier protocol", change: func(p map[string]any) {
			p["protocol"] = 1
			p["networks"] = []any{"mainnet"}
			p["sources"] = []any{map[string]any{"vpn": "0.7.0", "bitcoin": "31.2", "lnd": "0.21.8-beta", "syncthing": ""}}
		}, refused: "older VPN"},
		{name: "component version in a later format", change: func(p map[string]any) { p["monero"].(map[string]any)["version"] = "0.19.0" }},
		{name: "installed version in a later format", change: func(p map[string]any) {
			p["sources"].([]any)[1].(map[string]any)["monero"] = "0.19.0"
			p["monero"].(map[string]any)["version"] = "0.19.1"
		}, source: func(v *Versions) { v.Monero = "0.19.0" }},
		{name: "downgrade in a format this build knows", change: func(p map[string]any) { p["monero"].(map[string]any)["version"] = "0.18.5.3" }, refused: "downgrade"},
		{name: "version with control characters", change: func(p map[string]any) { p["monero"].(map[string]any)["version"] = "0.19.0\x1b[2J" }, refused: "invalid monero artifact"},
		{name: "version with a path", change: func(p map[string]any) { p["monero"].(map[string]any)["version"] = "0.19.0/../../monerod" }, refused: "invalid monero artifact"},
		{name: "version too long to show", change: func(p map[string]any) { p["monero"].(map[string]any)["version"] = "0." + strings.Repeat("9", 40) }, refused: "invalid monero artifact"},
		{name: "installed version with control characters", change: func(p map[string]any) {
			p["sources"].([]any)[1].(map[string]any)["monero"] = "0.18.5.4\x1b[2J"
		}, refused: "unsupported source"},
		{name: "bridge must be older than its release", change: func(p map[string]any) { p["bridge"] = "0.8.1" }, refused: "bridge"},
		{name: "stable release cannot route through a candidate", change: func(p map[string]any) { p["bridge"] = "0.8.1-rc.1" }, refused: "bridge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := laterPlan(t, tc.change)
			if tc.name == "trailing content" {
				data = append(data, []byte("{}")...)
			}
			selected, current, from := "0.8.1", "0.8.0", source
			if tc.selected != "" {
				selected = tc.selected
			}
			if tc.current != "" {
				current = tc.current
			}
			if tc.source != nil {
				tc.source(&from)
			}
			m, first, err := Admission(data, selected, current, from, tc.failed)
			if tc.refused != "" {
				if err == nil || first != "" || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("wrong refusal: first=%q err=%v", first, err)
				}
				return
			}
			if err != nil || first != tc.first {
				t.Fatalf("first=%q err=%v", first, err)
			}
			if first == "" && m.AdmitInstalled(from, "") != nil {
				t.Fatal("returned a plan that does not admit this node")
			}
		})
	}
	// Release authoring and the worker keep reading the whole plan strictly.
	if _, err := Decode(laterPlan(t, nil)); err == nil {
		t.Fatal("strict reader accepted fields it does not implement")
	}
}

func TestAdviseAndFailureShape(t *testing.T) {
	if name, ok := ServiceName(Monero); !ok || name != "monerod" {
		t.Fatalf("ServiceName(Monero) = (%q, %v), want (monerod, true)", name, ok)
	}
	if _, ok := ServiceName("unknown"); ok {
		t.Fatal("ServiceName accepted unknown component")
	}

	next, advice := Advise(&Failure{Code: FailureServiceNotRunning, Service: Monero}, true)
	if next != NextCancel || !strings.Contains(advice, "monerod is not running") || !strings.Contains(advice, "Cancel update") {
		t.Fatalf("not running advice = (%q, %q)", next, advice)
	}
	next, advice = Advise(&Failure{Code: FailureServiceChanged, Service: Monero}, true)
	if next != NextCancel || !strings.Contains(advice, "monerod is not running the installed version") || !strings.Contains(advice, "Cancel update") {
		t.Fatalf("changed advice = (%q, %q)", next, advice)
	}
	next, advice = Advise(&Failure{Code: FailureStartInterrupted, Service: Monero}, false)
	if next != NextContinue || !strings.Contains(advice, "Select Continue.") {
		t.Fatalf("interrupted advice = (%q, %q)", next, advice)
	}
	next, advice = Advise(&Failure{Code: FailureStopFailed, Service: Monero}, false)
	if next != NextRetry || !strings.Contains(advice, "changed this machine") {
		t.Fatalf("stop failed advice = (%q, %q)", next, advice)
	}
	next, advice = Advise(nil, true)
	if next != NextRetry || !strings.Contains(advice, "Nothing was changed.") {
		t.Fatalf("cancellable fallback advice = (%q, %q)", next, advice)
	}

	if !(Failure{Code: FailureServiceNotRunning, Service: Monero}).Readable() {
		t.Fatal("valid Failure rejected")
	}
	if (Failure{Code: "Bad_Code", Service: Monero}).Readable() {
		t.Fatal("uppercase Failure code accepted")
	}
	if (Failure{Code: FailureStopFailed, Service: "../monero"}).Readable() {
		t.Fatal("path-like Failure service accepted")
	}
}
