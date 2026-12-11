package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/virtpriv/node/internal/component"
)

// Taking the owner's replaced file into an earlier work folder must replace
// the previous copy and give the new bytes.
func TestTakingAnArchiveAgainReplacesTheEarlierCopy(t *testing.T) {
	folder, work := t.TempDir(), t.TempDir()
	name := component.ArchiveName(component.Monero, component.MoneroVersion)
	for _, content := range []string{"the wrong file", "the owner's replacement"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		from, err := TakeArchive(component.Monero, component.MoneroVersion, folder, work)
		if err != nil || from != folder {
			t.Fatalf("take %q: from %q, %v", content, from, err)
		}
		got, err := os.ReadFile(filepath.Join(work, name))
		if err != nil || string(got) != content {
			t.Fatalf("work copy is %q, %v, want %q", got, err, content)
		}
	}
}
