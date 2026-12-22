package system

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestStderrBufferBoundsRetention(t *testing.T) {
	var buf StderrBuffer
	chunk := []byte(strings.Repeat("a", 1024))
	for range 20 {
		n, err := buf.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("Write returned (%d, %v), want (%d, nil)", n, err, len(chunk))
		}
	}
	if got := len(buf.Bytes()); got != maxCapturedStderr {
		t.Fatalf("retained %d bytes, want %d", got, maxCapturedStderr)
	}
}

func TestCommandError(t *testing.T) {
	if err := CommandError(nil, []byte("ignored")); err != nil {
		t.Fatalf("CommandError(nil, ...) = %v, want nil", err)
	}

	base := errors.New("exit status 1")
	if err := CommandError(base, []byte("  \n\t ")); err != base {
		t.Fatalf("whitespace-only stderr changed error: got %v, want %v", err, base)
	}

	wrapped := CommandError(base, []byte("Operation inhibited by \"vpn\".\n\tPlease retry later.\n"))
	if !errors.Is(wrapped, base) {
		t.Fatalf("wrapped error lost cause: %v", wrapped)
	}
	want := `exit status 1: Operation inhibited by "vpn". Please retry later.`
	if wrapped.Error() != want {
		t.Fatalf("got %q, want %q", wrapped.Error(), want)
	}

	_, outErr := exec.Command("sh", "-c", "printf 'first line\\nsecond line\\n' >&2; exit 1").Output()
	if outErr == nil {
		t.Fatal("expected command to fail")
	}
	fromExit := CommandError(outErr, nil)
	if _, ok := errors.AsType[*exec.ExitError](fromExit); !ok {
		t.Fatalf("lost *exec.ExitError: %v", fromExit)
	}
	if !strings.Contains(fromExit.Error(), "first line second line") {
		t.Fatalf("missing ExitError.Stderr: %v", fromExit)
	}
}

func TestCommandContextErrorPreservesDeadlineAndStderr(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	_, outErr := exec.Command("sh", "-c", "printf 'still waiting\\n' >&2; exit 1").Output()
	if outErr == nil {
		t.Fatal("expected command to fail")
	}

	err := CommandContextError(ctx, outErr, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline lost: %v", err)
	}
	if !strings.Contains(err.Error(), "still waiting") {
		t.Fatalf("stderr lost on timeout: %v", err)
	}
}

func TestRunOutputAndTimeoutCaptureStderr(t *testing.T) {
	_, err := RunOutput("sh", "-c", "printf 'first line\\nsecond line\\n' >&2; exit 1")
	if err == nil {
		t.Fatal("RunOutput succeeded, want error")
	}
	if _, ok := errors.AsType[*exec.ExitError](err); !ok {
		t.Fatalf("RunOutput lost *exec.ExitError: %v", err)
	}
	if !strings.Contains(err.Error(), "first line second line") {
		t.Fatalf("RunOutput lost stderr: %v", err)
	}

	_, err = RunOutputWithTimeout(time.Second, "sh", "-c", "printf 'permission denied\\n' >&2; exit 1")
	if err == nil {
		t.Fatal("RunOutputWithTimeout succeeded, want error")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("RunOutputWithTimeout lost stderr: %v", err)
	}

	_, err = RunOutputWithTimeout(200*time.Millisecond, "sh", "-c", "printf 'hanging on bus\\n' >&2; sleep 8")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunOutputWithTimeout lost deadline: %v", err)
	}
	if !strings.Contains(err.Error(), "hanging on bus") {
		t.Fatalf("RunOutputWithTimeout lost stderr on timeout: %v", err)
	}
}
