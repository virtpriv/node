package update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/update/files"
	"github.com/virtpriv/node/internal/update/protocol"
)

// The worker runs only the plan of its own release, with its pinned Monero
// version and archive hash, and no host step it does not implement.
func TestWorkerRejectsPlanForDifferentBuild(t *testing.T) {
	m := workflowFixture().Review.Manifest
	if err := ValidateBuild(m, "0.7.1"); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*protocol.Manifest){
		"another version":     func(m *protocol.Manifest) { m.Version = "0.7.2" },
		"another Monero":      func(m *protocol.Manifest) { m.Monero.Version = "0.18.9.0" },
		"another Monero hash": func(m *protocol.Manifest) { m.Monero.SHA256 = strings.Repeat("b", 64) },
		"a host step":         func(m *protocol.Manifest) { m.HostSteps = []string{"unsupported-host-change"} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := m
			change(&changed)
			if err := changed.Validate(); err != nil {
				t.Fatal("fixture must pass general plan validation", err)
			}
			if ValidateBuild(changed, "0.7.1") == nil {
				t.Fatal("worker accepted a plan it cannot execute")
			}
		})
	}
}

// The installed side may understand less of a plan than the worker must.
// The worker therefore reads the approved plan bytes itself, in full.
func TestWorkerReadsApprovedPlanInFull(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rewrite func(map[string]any)
		rehash  bool
		refused string
	}{
		{name: "approved plan"},
		{name: "plan changed after approval", rewrite: func(m map[string]any) { m["minimum_free_mib"] = 1024 }, refused: "integrity"},
		{name: "plan needs a newer worker", rewrite: func(m map[string]any) { m["snapshots"] = true }, rehash: true, refused: "unknown field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := workflowFixture()
			root, _ := workerFiles(t, j)
			path := filepath.Join(j.dir(root), "update.json")
			if tc.rewrite != nil {
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var m map[string]any
				if err := json.Unmarshal(b, &m); err != nil {
					t.Fatal(err)
				}
				tc.rewrite(m)
				if b, err = json.Marshal(m); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, b, 0600); err != nil {
					t.Fatal(err)
				}
				if tc.rehash {
					if j.PlanHash, err = files.Hash(path); err != nil {
						t.Fatal(err)
					}
				}
			}
			m, err := loadPlan(root, j)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("wrong refusal: %v", err)
				}
				return
			}
			if err != nil || m.Version != j.Review.Manifest.Version {
				t.Fatal("approved plan was not read:", err)
			}
		})
	}
}

// Real files exercise retained-byte verification and atomic VPN publication.
func workerFiles(t *testing.T, j *job) (string, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(j.dir(root), 0700); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(j.dir(root), "vpn")
	if err := os.WriteFile(worker, []byte("new VPN"), 0700); err != nil {
		t.Fatal(err)
	}
	j.WorkerHash, err = files.Hash(worker)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := json.Marshal(j.Review.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(j.dir(root), "update.json"), plan, 0600); err != nil {
		t.Fatal(err)
	}
	j.PlanHash, err = files.Hash(filepath.Join(j.dir(root), "update.json"))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "installed-vpn")
	if err := os.WriteFile(binary, []byte("old VPN"), 0755); err != nil {
		t.Fatal(err)
	}
	return root, binary
}

// The program is replaced only after affected processes pass their final check
// and verified bytes are copied, and service guards stay until publication.
func TestCommitRequiresLiveComponentsAndVerifiedBytes(t *testing.T) {
	for _, failure := range []string{"", "monero", "worker", "destination", "guards"} {
		t.Run("failure="+failure, func(t *testing.T) {
			j := moneroWorkflowFixture()
			root, binary := workerFiles(t, j)
			if failure == "worker" {
				if err := os.WriteFile(filepath.Join(j.dir(root), "vpn"), []byte("changed"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "destination" {
				if err := os.Chmod(binary, 0666); err != nil {
					t.Fatal(err)
				}
			}
			injected := errors.New("injected boundary failure")
			var checked []protocol.Component
			released := false
			err := commitJob(root, binary, j, func(c protocol.Component) error {
				data, err := os.ReadFile(binary)
				if err != nil || string(data) != "old VPN" {
					t.Fatal("published before all process checks", err)
				}
				checked = append(checked, c)
				if string(c) == failure {
					return injected
				}
				return nil
			}, func(components []protocol.Component) error {
				if err := verifyHash(binary, j.WorkerHash); err != nil {
					t.Fatal("released guards before verified publication", err)
				}
				if !slices.Equal(checked, j.Affected) || !slices.Equal(components, j.Affected) {
					t.Fatal("omitted affected service")
				}
				released = true
				if failure == "guards" {
					return injected
				}
				return nil
			})
			if (err != nil) != (failure != "") {
				t.Fatalf("wrong outcome: %v", err)
			}
			if slices.Contains([]string{"monero", "guards"}, failure) && !errors.Is(err, injected) {
				t.Fatalf("lost boundary failure: %v", err)
			}
			if failure == "worker" && !strings.Contains(err.Error(), "integrity") {
				t.Fatalf("wrong refusal: %v", err)
			}
			if failure == "destination" && !strings.Contains(err.Error(), "unsafe update path") {
				t.Fatalf("wrong refusal: %v", err)
			}
			published := failure == "" || failure == "guards"
			want := "old VPN"
			if published {
				want = "new VPN"
			}
			data, readErr := os.ReadFile(binary)
			if readErr != nil || string(data) != want || released != published {
				t.Fatalf("wrong publication state: %q, guards=%v, err=%v", data, released, readErr)
			}
		})
	}
}

func TestSpaceNeedsAreCombinedPerFilesystem(t *testing.T) {
	const mib = 1 << 20
	needs := []spaceNeed{
		{path: "/staging", floor: 2048 * mib},
		{path: "/data", floor: 2048 * mib},
		{path: "/bin", floor: 1024 * mib, write: 200 * mib},
	}
	type fs struct{ dev, avail uint64 }
	for _, tc := range []struct {
		name    string
		mounts  map[string]fs
		refused string
	}{
		{"one disk short by one MiB", map[string]fs{"/staging": {1, 2247 * mib}, "/data": {1, 2247 * mib}, "/bin": {1, 2247 * mib}}, "/staging"},
		{"one disk exact", map[string]fs{"/staging": {1, 2248 * mib}, "/data": {1, 2248 * mib}, "/bin": {1, 2248 * mib}}, ""},
		{"separate disks exact", map[string]fs{"/staging": {1, 2048 * mib}, "/data": {2, 2048 * mib}, "/bin": {3, 1224 * mib}}, ""},
		{"only the install disk is short", map[string]fs{"/staging": {1, 9000 * mib}, "/data": {2, 9000 * mib}, "/bin": {3, 1223 * mib}}, "/bin"},
		{"unreadable filesystem", map[string]fs{"/staging": {1, 9000 * mib}, "/bin": {3, 9000 * mib}}, "/data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkSpaceNeeds(needs, func(path string) (uint64, uint64, error) {
				m, ok := tc.mounts[path]
				if !ok {
					return 0, 0, errors.New("cannot read " + path)
				}
				return m.dev, m.avail, nil
			})
			if (err != nil) != (tc.refused != "") || (err != nil && !strings.Contains(err.Error(), tc.refused)) {
				t.Fatalf("wrong outcome: %v", err)
			}
		})
	}
}

func TestSpaceNeedsIncludeMoneroDataDirOnlyWhenAffected(t *testing.T) {
	base := workflowFixture()
	baseRoot, baseBin := workerFiles(t, base)
	baseNeeds, err := spaceNeeds(baseRoot, baseBin, base)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range baseNeeds {
		if n.path == dataDir(protocol.Monero) {
			t.Fatalf("base-only update checked Monero data dir: %+v", baseNeeds)
		}
	}

	mon := moneroWorkflowFixture()
	monRoot, monBin := workerFiles(t, mon)
	binDir := filepath.Join(mon.dir(monRoot), string(protocol.Monero), "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "monerod"), make([]byte, 4096), 0700); err != nil {
		t.Fatal(err)
	}
	mon.BinaryHashes["monerod"] = component.MoneroArchiveSHA256
	monNeeds, err := spaceNeeds(monRoot, monBin, mon)
	if err != nil {
		t.Fatal(err)
	}
	sawData, sawWrite := false, false
	for _, n := range monNeeds {
		if n.path == dataDir(protocol.Monero) {
			sawData = true
		}
		if n.path == installDir && n.write == 4096 {
			sawWrite = true
		}
	}
	if !sawData || !sawWrite {
		t.Fatalf("Monero space needs missing data dir or staged binary write: %+v", monNeeds)
	}
}

// The update's first step refuses a node whose settings are not the ones the
// owner reviewed the update for, or cannot be read.
func TestNodeCheckRefusesChangedOrUnreadableSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"schema": 2}`), 0640); err != nil {
		t.Fatal(err)
	}
	j := workflowFixture()
	var err error
	if j.ConfigHash, err = files.Hash(path); err != nil {
		t.Fatal(err)
	}
	loads := func() error { return nil }
	if err := checkConfig(j, loads, path); err != nil {
		t.Fatal("the reviewed settings were refused:", err)
	}
	unreadable := errors.New("config file: mode is 0600, want 0640")
	if err := checkConfig(j, func() error { return unreadable }, path); !errors.Is(err, unreadable) {
		t.Fatalf("settings that cannot be read: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"schema": 2, "later": true}`), 0640); err != nil {
		t.Fatal(err)
	}
	if err := checkConfig(j, loads, path); err == nil || !strings.Contains(err.Error(), "configuration changed") {
		t.Fatalf("settings changed since the review: %v", err)
	}
}

func TestWorkerAcceptsImplementedHostStep(t *testing.T) {
	m := workflowFixture().Review.Manifest
	m.HostSteps = []string{"fail2ban-ssh-normal-mode", "ufw-to-nftables"}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest failed validation: %v", err)
	}
	if err := ValidateBuild(m, "0.7.1"); err != nil {
		t.Fatalf("worker rejected implemented host step: %v", err)
	}
}

func TestValidateHostStepsEnforcesDeclaredServices(t *testing.T) {
	registry := map[string]hostStepSpec{
		"monero-config": {
			id:       "monero-config",
			title:    "Update Monero settings",
			services: []protocol.Component{protocol.Monero},
			run:      func() error { return nil },
		},
	}
	m := workflowFixture().Review.Manifest
	m.HostSteps = []string{"monero-config"}
	if err := validateHostStepsWith(m, registry); err == nil || !strings.Contains(err.Error(), "host_services") {
		t.Fatalf("expected missing host_services refusal, got %v", err)
	}
	m.HostServices = []protocol.Component{protocol.Monero}
	if err := validateHostStepsWith(m, registry); err != nil {
		t.Fatalf("rejected host step with declared service: %v", err)
	}
}

func TestBinaryUpdatesSkipsHostServicesOnlyComponents(t *testing.T) {
	// Same Monero version, affected only via host_services -> no binary download/install.
	j := moneroWorkflowFixture()
	j.Review.Source.Monero = component.MoneroVersion
	j.Review.Manifest.Sources = []protocol.Versions{j.Review.Source}
	j.Review.Manifest.HostServices = []protocol.Component{protocol.Monero}
	j.Affected = j.Review.Manifest.Affected(j.Review.Source)
	if !slices.Equal(j.Affected, []protocol.Component{protocol.Monero}) {
		t.Fatalf("host_services did not mark Monero affected: %v", j.Affected)
	}
	if got := binaryUpdates(j); len(got) != 0 {
		t.Fatalf("host_services-only update requested binary updates: %v", got)
	}
	root, binary := workerFiles(t, j)
	needs, err := spaceNeeds(root, binary, j)
	if err != nil {
		t.Fatal(err)
	}
	sawData := false
	for _, n := range needs {
		if n.path == dataDir(protocol.Monero) {
			sawData = true
		}
		if n.path == installDir {
			t.Fatalf("host_services-only update checked installDir %s: %+v", installDir, needs)
		}
	}
	if !sawData {
		t.Fatalf("host_services-only update omitted Monero data dir: %+v", needs)
	}

	// Version change -> binary update required.
	upgrading := moneroWorkflowFixture()
	if got := binaryUpdates(upgrading); !slices.Equal(got, []protocol.Component{protocol.Monero}) {
		t.Fatalf("version change missed binary update: %v", got)
	}

	// Repair job -> always re-installs affected binaries even if version matches.
	j.Previous = strings.Repeat("b", 64)
	if got := binaryUpdates(j); !slices.Equal(got, []protocol.Component{protocol.Monero}) {
		t.Fatalf("repair job skipped binary update: %v", got)
	}
}
