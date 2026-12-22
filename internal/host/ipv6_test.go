package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeIPv6Host struct {
	t           *testing.T
	confFile    string
	procNetDir  string
	ipv6ConfDir string
	ifInet6File string
}

func newFakeIPv6Host(t *testing.T) *fakeIPv6Host {
	t.Helper()
	root := t.TempDir()
	h := &fakeIPv6Host{
		t:           t,
		confFile:    filepath.Join(root, "etc/sysctl.d/99-disable-ipv6.conf"),
		procNetDir:  filepath.Join(root, "proc/sys/net"),
		ipv6ConfDir: filepath.Join(root, "proc/sys/net/ipv6/conf"),
		ifInet6File: filepath.Join(root, "proc/net/if_inet6"),
	}
	h.writeConf(disableIPv6Settings)
	h.setKnob("all", "1\n")
	h.setKnob("default", "1\n")
	h.setKnob("lo", "1\n")
	h.setKnob("eth0", "1\n")
	h.writeIfInet6("")
	return h
}

func (h *fakeIPv6Host) writeConf(content string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.confFile), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.confFile, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *fakeIPv6Host) setKnob(name, value string) {
	h.t.Helper()
	dir := filepath.Join(h.ipv6ConfDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "disable_ipv6"), []byte(value), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *fakeIPv6Host) writeIfInet6(content string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.ifInet6File), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.ifInet6File, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *fakeIPv6Host) check() FactAnswer {
	return (fact{id: "ipv6.disabled", line: "IPv6 is turned on."}).answer(
		checkIPv6Disabled(h.confFile, h.procNetDir, h.ipv6ConfDir, h.ifInet6File),
	)
}

func TestCheckIPv6Disabled(t *testing.T) {
	t.Run("healthy host holds", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if got := h.check(); got.Answer != Holds {
			t.Fatalf("got %q (%v), want Holds", got.Answer, got.Err)
		}
	})

	t.Run("kernel without ipv6 stack holds when config is intact", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.RemoveAll(filepath.Join(h.procNetDir, "ipv6")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(h.ifInet6File); err != nil {
			t.Fatal(err)
		}
		if got := h.check(); got.Answer != Holds {
			t.Fatalf("got %q (%v), want Holds", got.Answer, got.Err)
		}
	})

	t.Run("kernel without ipv6 stack still checks sysctl file", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.RemoveAll(filepath.Join(h.procNetDir, "ipv6")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(h.confFile); err != nil {
			t.Fatal(err)
		}
		got := h.check()
		if got.Answer != DoesNotHold || !strings.Contains(got.Err.Error(), "missing") {
			t.Fatalf("got %q (%v), want DoesNotHold naming missing file", got.Answer, got.Err)
		}
	})

	t.Run("missing proc/sys/net is cannot tell", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.RemoveAll(h.procNetDir); err != nil {
			t.Fatal(err)
		}
		if got := h.check(); got.Answer != CannotTell {
			t.Fatalf("got %q (%v), want CannotTell", got.Answer, got.Err)
		}
	})

	t.Run("missing sysctl file does not hold", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.Remove(h.confFile); err != nil {
			t.Fatal(err)
		}
		got := h.check()
		if got.Answer != DoesNotHold || !strings.Contains(got.Err.Error(), "missing") {
			t.Fatalf("got %q (%v), want DoesNotHold", got.Answer, got.Err)
		}
	})

	t.Run("changed sysctl file does not hold", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		h.writeConf("net.ipv6.conf.all.disable_ipv6 = 0\n")
		got := h.check()
		if got.Answer != DoesNotHold || !strings.Contains(got.Err.Error(), "changed") {
			t.Fatalf("got %q (%v), want DoesNotHold", got.Answer, got.Err)
		}
	})

	t.Run("required knob set to 0 does not hold", func(t *testing.T) {
		for _, knob := range []string{"all", "default", "lo"} {
			t.Run(knob, func(t *testing.T) {
				h := newFakeIPv6Host(t)
				h.setKnob(knob, "0\n")
				got := h.check()
				want := "net.ipv6.conf." + knob + ".disable_ipv6 = 0"
				if got.Answer != DoesNotHold || !strings.Contains(got.Err.Error(), want) {
					t.Fatalf("got %q (%v), want DoesNotHold containing %q", got.Answer, got.Err, want)
				}
			})
		}
	})

	t.Run("per-interface re-enablement does not hold and deduplicates if_inet6", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		h.setKnob("ens3", "0\n")
		h.writeIfInet6("fe80000000000000505400fffe123456 02 40 20 80 ens3\n")
		got := h.check()
		if got.Answer != DoesNotHold {
			t.Fatalf("got %q (%v), want DoesNotHold", got.Answer, got.Err)
		}
		msg := got.Err.Error()
		if !strings.Contains(msg, "ens3") {
			t.Fatalf("expected ens3 in error: %s", msg)
		}
		if strings.Contains(msg, "address assigned to ens3") {
			t.Fatalf("duplicated ens3 finding from if_inet6: %s", msg)
		}
	})

	t.Run("stale address in if_inet6 does not hold and deduplicates per interface", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		h.writeIfInet6(
			"fe80000000000000505400fffe123456 02 40 20 80 eth0\n" +
				"20010db8000000000000000000000001 02 40 00 80 eth0\n",
		)
		got := h.check()
		if got.Answer != DoesNotHold {
			t.Fatalf("got %q (%v), want DoesNotHold", got.Answer, got.Err)
		}
		if n := strings.Count(got.Err.Error(), "assigned to eth0"); n != 1 {
			t.Fatalf("got %d eth0 address findings, want 1: %s", n, got.Err)
		}
	})

	t.Run("missing if_inet6 with active ipv6 stack is cannot tell", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.Remove(h.ifInet6File); err != nil {
			t.Fatal(err)
		}
		if got := h.check(); got.Answer != CannotTell {
			t.Fatalf("got %q (%v), want CannotTell", got.Answer, got.Err)
		}
	})

	t.Run("missing required disable_ipv6 file is cannot tell", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.Remove(filepath.Join(h.ipv6ConfDir, "all", "disable_ipv6")); err != nil {
			t.Fatal(err)
		}
		if got := h.check(); got.Answer != CannotTell {
			t.Fatalf("got %q (%v), want CannotTell", got.Answer, got.Err)
		}
	})
}

func TestIPv6Changed(t *testing.T) {
	t.Run("healthy host offers nothing", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		what, err := ipv6ChangedWith(h.confFile, h.procNetDir, h.ipv6ConfDir)
		if err != nil || what != "" {
			t.Fatalf("got (%q, %v), want empty", what, err)
		}
	})

	t.Run("missing config file offers put back", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.Remove(h.confFile); err != nil {
			t.Fatal(err)
		}
		what, err := ipv6ChangedWith(h.confFile, h.procNetDir, h.ipv6ConfDir)
		if err != nil || what == "" {
			t.Fatalf("got (%q, %v), want offer", what, err)
		}
	})

	t.Run("modified config file offers put back", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		h.writeConf("# edited\n")
		what, err := ipv6ChangedWith(h.confFile, h.procNetDir, h.ipv6ConfDir)
		if err != nil || what == "" {
			t.Fatalf("got (%q, %v), want offer", what, err)
		}
	})

	t.Run("required knob set to 0 offers put back", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		h.setKnob("all", "0\n")
		what, err := ipv6ChangedWith(h.confFile, h.procNetDir, h.ipv6ConfDir)
		if err != nil || what == "" {
			t.Fatalf("got (%q, %v), want offer", what, err)
		}
	})

	t.Run("per-interface override alone is not offered to put back", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		h.setKnob("eth0", "0\n")
		what, err := ipv6ChangedWith(h.confFile, h.procNetDir, h.ipv6ConfDir)
		if err != nil || what != "" {
			t.Fatalf("got (%q, %v), want empty (another program's change)", what, err)
		}
	})

	t.Run("kernel without ipv6 stack and intact config offers nothing", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.RemoveAll(filepath.Join(h.procNetDir, "ipv6")); err != nil {
			t.Fatal(err)
		}
		what, err := ipv6ChangedWith(h.confFile, h.procNetDir, h.ipv6ConfDir)
		if err != nil || what != "" {
			t.Fatalf("got (%q, %v), want empty", what, err)
		}
	})

	t.Run("unreadable proc/sys/net returns error", func(t *testing.T) {
		h := newFakeIPv6Host(t)
		if err := os.RemoveAll(h.procNetDir); err != nil {
			t.Fatal(err)
		}
		if _, err := ipv6ChangedWith(h.confFile, h.procNetDir, h.ipv6ConfDir); err == nil {
			t.Fatal("expected error when proc/sys/net is missing")
		}
	})
}
