package board

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadStringAndMissingError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "monero-rpc-pass")
	if err := os.WriteFile(path, []byte("secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadString(path)
	if err != nil || got != "secret-value" {
		t.Fatalf("ReadString = (%q, %v), want (%q, nil)", got, err, "secret-value")
	}
	_, err = ReadString(filepath.Join(dir, "missing"))
	if err == nil || !strings.Contains(err.Error(), "journalctl -t vpnd") {
		t.Fatalf("missing file error = %v, want journalctl pointer", err)
	}
}
