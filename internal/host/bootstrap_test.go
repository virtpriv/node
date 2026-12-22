package host

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestConfigureFail2banRefusesBeforeWritingWhenSSHObservationFails(t *testing.T) {
	oldObserve, oldWrite, oldRun := observeSSHForFail2ban, writeFail2banJail, runFail2banCommand
	t.Cleanup(func() {
		observeSSHForFail2ban, writeFail2banJail, runFail2banCommand = oldObserve, oldWrite, oldRun
	})
	observeSSHForFail2ban = func() (SSHObservation, error) {
		return SSHObservation{}, errors.New("sshd unavailable")
	}
	mutated := false
	writeFail2banJail = func([]byte) error { mutated = true; return nil }
	runFail2banCommand = func(...string) error { mutated = true; return nil }
	if err := ConfigureFail2ban(); err == nil {
		t.Fatal("fail2ban setup accepted unavailable SSH observation")
	}
	if mutated {
		t.Fatal("fail2ban setup wrote or restarted before SSH observation succeeded")
	}
}

func TestMigrateFail2banNormalMode(t *testing.T) {
	ports := []int{22, 2222}
	wantJail := fail2banJail(ports)
	oldV080Jail := strings.Replace(
		strings.Replace(wantJail, "mode = normal", "mode = aggressive", 1),
		"# Virtual Private Node SSH login protection.",
		"# Virtual Private Node, stricter SSH login protection.",
		1,
	)

	for _, tc := range []struct {
		name           string
		observeErr     error
		jailBytes      []byte
		readErr        error
		active         bool
		activeErr      error
		verdictErr     error
		configureErr   error
		verifyErr      error
		wantConfigured bool
		wantVerified   bool
		wantErr        string
	}{
		{
			name:      "already migrated and healthy is a no-op",
			jailBytes: []byte(wantJail),
			active:    true,
		},
		{
			name:           "v0.8.0 aggressive jail converges and verifies",
			jailBytes:      []byte(oldV080Jail),
			active:         true,
			wantConfigured: true,
			wantVerified:   true,
		},
		{
			name:           "missing jail file converges and verifies",
			readErr:        os.ErrNotExist,
			active:         true,
			wantConfigured: true,
			wantVerified:   true,
		},
		{
			name:           "customized jail file converges and verifies",
			jailBytes:      []byte("[sshd]\nenabled = true\nmaxretry = 99\n"),
			active:         true,
			wantConfigured: true,
			wantVerified:   true,
		},
		{
			name:           "matching file with stopped fail2ban restarts and verifies",
			jailBytes:      []byte(wantJail),
			active:         false,
			wantConfigured: true,
			wantVerified:   true,
		},
		{
			name:           "matching file with failing live verdict reconfigures and verifies",
			jailBytes:      []byte(wantJail),
			active:         true,
			verdictErr:     errors.New("override in jail.d"),
			verifyErr:      errors.New("override in jail.d"),
			wantConfigured: true,
			wantVerified:   true,
			wantErr:        "override in jail.d",
		},
		{
			name:       "sshd observation failure refuses before reading or mutating",
			observeErr: errors.New("sshd unavailable"),
			wantErr:    "sshd unavailable",
		},
		{
			name:    "non-ENOENT read error refuses before mutating",
			readErr: errors.New("permission denied"),
			wantErr: "permission denied",
		},
		{
			name:           "configure failure stops before verify",
			jailBytes:      []byte(oldV080Jail),
			active:         true,
			configureErr:   errors.New("restart failed"),
			wantConfigured: true,
			wantErr:        "restart failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var configured, verified bool
			err := migrateFail2banNormalMode(
				func() (SSHObservation, error) {
					if tc.observeErr != nil {
						return SSHObservation{}, tc.observeErr
					}
					return SSHObservation{Ports: ports}, nil
				},
				func() ([]byte, error) { return tc.jailBytes, tc.readErr },
				func() (bool, error) { return tc.active, tc.activeErr },
				func(got []int) error {
					if len(got) != len(ports) || got[0] != 22 || got[1] != 2222 {
						t.Fatalf("verdict checked ports %v, want %v", got, ports)
					}
					return tc.verdictErr
				},
				func() error { configured = true; return tc.configureErr },
				func() error { verified = true; return tc.verifyErr },
			)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if configured != tc.wantConfigured {
				t.Fatalf("configured = %v, want %v", configured, tc.wantConfigured)
			}
			if verified != tc.wantVerified {
				t.Fatalf("verified = %v, want %v", verified, tc.wantVerified)
			}
		})
	}
}
