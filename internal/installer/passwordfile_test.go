// internal/installer/passwordfile_test.go

package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadPasswordFile(t *testing.T) {
	t.Run("regular file with one trailing newline", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "pw")
		if err := os.WriteFile(p, []byte("correct-horse-battery-staple\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pw, err := readPasswordFile(p, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pw.Text() != "correct-horse-battery-staple" {
			t.Fatalf("got %q", pw.Text())
		}
	})

	t.Run("regular file without trailing newline", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "pw")
		if err := os.WriteFile(p, []byte("  padded-password-123  "), 0o600); err != nil {
			t.Fatal(err)
		}
		pw, err := readPasswordFile(p, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pw.Text() != "  padded-password-123  " {
			t.Fatalf("got %q", pw.Text())
		}
	})

	t.Run("stdin", func(t *testing.T) {
		pw, err := readPasswordFile("-", strings.NewReader("stdin-secret-password\n"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pw.Text() != "stdin-secret-password" {
			t.Fatalf("got %q", pw.Text())
		}
	})

	t.Run("empty path rejected", func(t *testing.T) {
		if _, err := readPasswordFile("", nil); err == nil || !strings.Contains(err.Error(), "--password-file") {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("directory rejected", func(t *testing.T) {
		if _, err := readPasswordFile(t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "directory") {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("missing file rejected", func(t *testing.T) {
		if _, err := readPasswordFile(filepath.Join(t.TempDir(), "missing"), nil); err == nil {
			t.Fatal("missing file accepted")
		}
	})

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"only newline", "\n"},
		{"too short", "short-password\n"},
		{"two lines", "abcdefghijklmnop\nsecond\n"},
		{"two trailing newlines", "abcdefghijklmnop\n\n"},
		{"nul byte", "abcdefgh\x00ijklmnop\n"},
		{"oversized", strings.Repeat("a", maxPasswordFileBytes+1)},
	} {
		t.Run("reject "+tc.name, func(t *testing.T) {
			if _, err := readPasswordFile("-", strings.NewReader(tc.raw)); err == nil {
				t.Fatalf("%s accepted", tc.name)
			}
		})
	}
}
