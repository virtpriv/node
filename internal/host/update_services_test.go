package host

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/update/protocol"
)

func TestComponentVersionReadsReleasedAndLaterFormats(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    protocol.Component
		out  string
		want string
	}{
		{"Monero 0.18.5.5 live format", protocol.Monero, "Monero 'Fluorine Fermi' (v0.18.5.5-release)\n", "0.18.5.5"},
		{"Monero without -release suffix", protocol.Monero, "Monero 'Fluorine Fermi' (v0.18.5.5)\n", "0.18.5.5"},
		{"Monero future 3-part format", protocol.Monero, "Monero 'Next' (v0.19.0-release)\n", "0.19.0"},
		{"Monero candidate naming", protocol.Monero, "Monero 'Next' (v0.18.6.0-rc1)\n", "0.18.6.0-rc1"},
		{"no version at all", protocol.Monero, "Monero 'Name' (unknown)\n", ""},
		{"only a year range", protocol.Monero, "Copyright (C) 2014-2026 The Monero Project\n", ""},
		{"text unsafe to show", protocol.Monero, "Monero 'Name' (v1.0/../../x)\n", ""},
		{"text too long to show", protocol.Monero, "Monero 'Name' (v1." + strings.Repeat("9", 40) + "-release)\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := componentVersion(tc.c, tc.out); got != tc.want {
				t.Fatalf("read %q, want %q", got, tc.want)
			}
		})
	}
}

func TestObserveUpdateVersions(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vpnBin := filepath.Join(dir, "vpn")
	moneroBin := filepath.Join(dir, "monerod")
	moneroConf := filepath.Join(dir, "monerod.conf")
	if err := os.WriteFile(vpnBin, []byte("vpn"), 0755); err != nil {
		t.Fatal(err)
	}
	baseObs := func() versionObserver {
		return versionObserver{
			checkFile:     func(string, bool) error { return nil },
			lstat:         os.Lstat,
			vpnVersion:    func() (string, error) { return "0.8.0\n", nil },
			moneroVersion: func() (string, error) { return "Monero 'Fluorine Fermi' (v0.18.5.5-release)\n", nil },
			moneroResidue: []string{moneroBin, moneroConf},
			moneroBinPath: moneroBin,
			vpnBinaryPath: vpnBin,
		}
	}

	t.Run("base-only node", func(t *testing.T) {
		got, err := observeUpdateVersions("0.8.0", config.Default(), baseObs())
		if err != nil || got != (protocol.Versions{VPN: "0.8.0"}) {
			t.Fatalf("got (%+v, %v), want VPN 0.8.0 only", got, err)
		}
	})

	t.Run("VPN executable changed", func(t *testing.T) {
		obs := baseObs()
		obs.vpnVersion = func() (string, error) { return "0.8.1\n", nil }
		if _, err := observeUpdateVersions("0.8.0", config.Default(), obs); err == nil || !strings.Contains(err.Error(), "VPN executable changed") {
			t.Fatalf("wrong error: %v", err)
		}
	})

	t.Run("Monero residue while disabled", func(t *testing.T) {
		if err := os.WriteFile(moneroConf, []byte("prune-blockchain=1\n"), 0640); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(moneroConf) })
		if _, err := observeUpdateVersions("0.8.0", config.Default(), baseObs()); err == nil || !strings.Contains(err.Error(), "disagrees with node configuration") {
			t.Fatalf("wrong error: %v", err)
		}
	})

	t.Run("Monero enabled", func(t *testing.T) {
		cfg := config.Default()
		cfg.MoneroEnabled = true
		got, err := observeUpdateVersions("0.8.0", cfg, baseObs())
		if err != nil || got != (protocol.Versions{VPN: "0.8.0", Monero: "0.18.5.5"}) {
			t.Fatalf("got (%+v, %v), want VPN 0.8.0 + Monero 0.18.5.5", got, err)
		}
	})

	t.Run("Monero unrecognized version", func(t *testing.T) {
		cfg := config.Default()
		cfg.MoneroEnabled = true
		obs := baseObs()
		obs.moneroVersion = func() (string, error) { return "unknown", nil }
		if _, err := observeUpdateVersions("0.8.0", cfg, obs); err == nil || !strings.Contains(err.Error(), "unrecognized monero version") {
			t.Fatalf("wrong error: %v", err)
		}
	})
}

func TestGuardAndReleaseUpdateServices(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(base, "run")
	systemdDir := filepath.Join(base, "systemd")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(systemdDir, 0755); err != nil {
		t.Fatal(err)
	}
	stalePermit := permitPath(runtimeDir, protocol.Monero)
	if err := os.WriteFile(stalePermit, []byte("permitted\n"), 0600); err != nil {
		t.Fatal(err)
	}

	reloads := 0
	reload := func() error { reloads++; return nil }

	if err := guardUpdateServices(runtimeDir, systemdDir, reload, []protocol.Component{protocol.Monero}); err != nil {
		t.Fatalf("guardUpdateServices: %v", err)
	}
	if reloads != 1 {
		t.Fatalf("reloads = %d, want 1", reloads)
	}
	if _, err := os.Lstat(stalePermit); !os.IsNotExist(err) {
		t.Fatal("stale permit file was not removed by GuardUpdateServices")
	}
	dropIn := updateDropIn(systemdDir, protocol.Monero)
	body, err := os.ReadFile(dropIn)
	if err != nil {
		t.Fatalf("read drop-in: %v", err)
	}
	wantBody := "[Unit]\nConditionPathExists=" + stalePermit + "\n\n[Service]\nRestart=no\n"
	if string(body) != wantBody {
		t.Fatalf("drop-in body = %q, want %q", string(body), wantBody)
	}

	// Releasing removes the drop-in and its empty directory.
	if err := releaseUpdateGuards(runtimeDir, systemdDir, reload, []protocol.Component{protocol.Monero}); err != nil {
		t.Fatalf("releaseUpdateGuards: %v", err)
	}
	if reloads != 2 {
		t.Fatalf("reloads = %d, want 2", reloads)
	}
	if _, err := os.Lstat(filepath.Dir(dropIn)); !os.IsNotExist(err) {
		t.Fatal("empty drop-in directory was not removed")
	}

	// Independent drop-ins must survive ReleaseUpdateGuards.
	if err := guardUpdateServices(runtimeDir, systemdDir, reload, []protocol.Component{protocol.Monero}); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(dropIn), "50-other.conf")
	if err := os.WriteFile(other, []byte("# keep\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := releaseUpdateGuards(runtimeDir, systemdDir, reload, []protocol.Component{protocol.Monero}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dropIn); !os.IsNotExist(err) {
		t.Fatal("update drop-in still exists after release")
	}
	if _, err := os.Lstat(other); err != nil {
		t.Fatalf("unrelated drop-in was removed: %v", err)
	}

	if guardUpdateServices(runtimeDir, systemdDir, reload, []protocol.Component{"unknown"}) == nil {
		t.Fatal("guard accepted unknown component")
	}
}

func TestStopUpdateService(t *testing.T) {
	runtimeDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("already failed calls reset-failed without stop", func(t *testing.T) {
		resetCalled, stopCalled := false, false
		err := stopUpdateService(protocol.Monero, runtimeDir,
			func(protocol.Component) (map[string]string, error) {
				return map[string]string{"MainPID": "0", "ControlPID": "0", "ActiveState": "failed"}, nil
			},
			func(unit string) error { resetCalled = unit == "monerod.service"; return nil },
			func(string) error { stopCalled = true; return nil },
		)
		if err != nil || !resetCalled || stopCalled {
			t.Fatalf("err=%v reset=%v stop=%v", err, resetCalled, stopCalled)
		}
	})

	t.Run("clean stop succeeds", func(t *testing.T) {
		calls := 0
		err := stopUpdateService(protocol.Monero, runtimeDir,
			func(protocol.Component) (map[string]string, error) {
				calls++
				if calls == 1 {
					return map[string]string{"MainPID": "1234", "ControlPID": "0", "ActiveState": "active"}, nil
				}
				return map[string]string{"MainPID": "0", "ControlPID": "0", "ActiveState": "inactive", "Result": "success"}, nil
			},
			func(string) error { t.Fatal("unexpected reset-failed"); return nil },
			func(unit string) error {
				if unit != "monerod.service" {
					t.Fatalf("wrong unit %q", unit)
				}
				return nil
			},
		)
		if err != nil {
			t.Fatalf("clean stop failed: %v", err)
		}
	})

	t.Run("dirty stop returns ErrUpdateServiceStop", func(t *testing.T) {
		calls := 0
		err := stopUpdateService(protocol.Monero, runtimeDir,
			func(protocol.Component) (map[string]string, error) {
				calls++
				if calls == 1 {
					return map[string]string{"MainPID": "1234", "ControlPID": "0", "ActiveState": "active"}, nil
				}
				return map[string]string{"MainPID": "0", "ControlPID": "0", "ActiveState": "failed", "Result": "timeout"}, nil
			},
			func(string) error { return nil },
			func(string) error { return nil },
		)
		if !errors.Is(err, ErrUpdateServiceStop) {
			t.Fatalf("err = %v, want ErrUpdateServiceStop", err)
		}
	})
}

func TestStartUpdateServiceRequiresGuardAndRemovesPermit(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(base, "run")
	systemdDir := filepath.Join(base, "systemd")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		t.Fatal(err)
	}
	dropIn := updateDropIn(systemdDir, protocol.Monero)
	permit := permitPath(runtimeDir, protocol.Monero)

	t.Run("refuses unguarded service", func(t *testing.T) {
		err := startUpdateService(protocol.Monero, runtimeDir, systemdDir,
			func(protocol.Component) (map[string]string, error) {
				return map[string]string{"Restart": "on-failure", "NeedDaemonReload": "no", "DropInPaths": dropIn}, nil
			},
			func(string) error { t.Fatal("started unguarded service"); return nil },
		)
		if err == nil || !strings.Contains(err.Error(), "guard is not loaded") {
			t.Fatalf("wrong error: %v", err)
		}
	})

	t.Run("creates permit during start and removes it afterwards", func(t *testing.T) {
		sawPermit := false
		err := startUpdateService(protocol.Monero, runtimeDir, systemdDir,
			func(protocol.Component) (map[string]string, error) {
				return map[string]string{"Restart": "no", "NeedDaemonReload": "no", "DropInPaths": dropIn}, nil
			},
			func(unit string) error {
				if unit != "monerod.service" {
					t.Fatalf("wrong unit %q", unit)
				}
				_, statErr := os.Stat(permit)
				sawPermit = statErr == nil
				return nil
			},
		)
		if err != nil || !sawPermit {
			t.Fatalf("err=%v sawPermit=%v", err, sawPermit)
		}
		if _, err := os.Lstat(permit); !os.IsNotExist(err) {
			t.Fatal("permit remained after StartUpdateService returned")
		}
	})
}

func TestCheckUpdateProcess(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(dir, "monerod-1")
	f2 := filepath.Join(dir, "monerod-2")
	for _, p := range []string{f1, f2} {
		if err := os.WriteFile(p, []byte("bin"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("inactive service", func(t *testing.T) {
		err := checkUpdateProcess(protocol.Monero,
			func(protocol.Component) (map[string]string, error) {
				return map[string]string{"MainPID": "0", "ActiveState": "inactive"}, nil
			},
			func(int) (os.FileInfo, error) { t.Fatal("stat called for inactive service"); return nil, nil },
			func(protocol.Component) (os.FileInfo, error) { return os.Stat(f1) },
		)
		if !errors.Is(err, ErrUpdateServiceNotActive) {
			t.Fatalf("err = %v, want ErrUpdateServiceNotActive", err)
		}
	})

	t.Run("different executable inode", func(t *testing.T) {
		err := checkUpdateProcess(protocol.Monero,
			func(protocol.Component) (map[string]string, error) {
				return map[string]string{"MainPID": "42", "ActiveState": "active"}, nil
			},
			func(int) (os.FileInfo, error) { return os.Stat(f1) },
			func(protocol.Component) (os.FileInfo, error) { return os.Stat(f2) },
		)
		if !errors.Is(err, ErrUpdateServiceChanged) {
			t.Fatalf("err = %v, want ErrUpdateServiceChanged", err)
		}
	})

	t.Run("same executable inode", func(t *testing.T) {
		err := checkUpdateProcess(protocol.Monero,
			func(protocol.Component) (map[string]string, error) {
				return map[string]string{"MainPID": "42", "ActiveState": "active"}, nil
			},
			func(int) (os.FileInfo, error) { return os.Stat(f1) },
			func(protocol.Component) (os.FileInfo, error) { return os.Stat(f1) },
		)
		if err != nil {
			t.Fatalf("matching inode failed: %v", err)
		}
	})
}
