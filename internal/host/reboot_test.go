package host

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRebootCommandAcceptanceFailureAndBound(t *testing.T) {
	for _, tc := range []struct {
		name, mode, stderr, wantErr string
	}{
		{name: "success", mode: "success"},
		{name: "fail", mode: "fail", wantErr: "reboot request was not confirmed: exit status 1"},
		{
			name:    "fail with stderr",
			mode:    "fail",
			stderr:  "Operation inhibited by \"vpn\" (PID 1234).\nPlease retry after closing inhibitors.\n",
			wantErr: "Operation inhibited by \"vpn\" (PID 1234). Please retry after closing inhibitors.",
		},
		{name: "block", mode: "block"},
		{name: "block with stderr", mode: "block", stderr: "Failed to connect to bus\n", wantErr: "Failed to connect to bus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var child *exec.Cmd
			timeout := 5 * time.Second
			if tc.mode == "block" {
				timeout = 200 * time.Millisecond
			}
			err := requestReboot(timeout, func(ctx context.Context, name string, args ...string) *exec.Cmd {
				if name != "systemctl" || !slices.Equal(args, []string{"reboot"}) {
					t.Fatalf("unexpected reboot command: %s %v", name, args)
				}
				// Reuse the safe child fixture; never invoke the host's systemctl.
				child = exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServiceControlProcess$")
				child.Env = append(os.Environ(), "VPN_SERVICE_CONTROL_TEST="+tc.mode, "VPN_SERVICE_CONTROL_STDERR="+tc.stderr)
				return child
			})
			if (err == nil) != (tc.mode == "success") {
				t.Fatalf("request: %v", err)
			}
			if child.ProcessState == nil {
				t.Fatal("command was not reaped")
			}
			if tc.mode == "block" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("deadline lost: %v", err)
			}
			if tc.mode == "fail" && tc.stderr == "" && err.Error() != tc.wantErr {
				t.Fatalf("err = %q, want %q", err.Error(), tc.wantErr)
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}
