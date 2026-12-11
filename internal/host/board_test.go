package host

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func requireStagingRoot(t *testing.T) {
	t.Helper()
	required := os.Getenv("VPN_REQUIRE_ROOT_TESTS")
	if required != "" && required != "1" {
		t.Fatal("VPN_REQUIRE_ROOT_TESTS must be unset or 1")
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return
	}
	if required == "1" {
		t.Fatal("staging filesystem tests require Linux root")
	}
	t.Skip("staging filesystem tests require Linux root")
}

func TestBoardRefusesSymlinkDirectory(t *testing.T) {
	requireStagingRoot(t)
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	b := stagingBoard{dir: filepath.Join(dir, "state")}
	if err := os.Symlink(outside, b.dir); err != nil {
		t.Fatal(err)
	}
	if err := b.write("credential", []byte("secret"), os.Rename); err == nil {
		t.Fatal("followed board symlink")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("wrote through the board symlink")
	}
}
