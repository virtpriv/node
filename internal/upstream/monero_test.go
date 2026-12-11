package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/artifact/gpgtest"
)

// Monero publishes one file (hashes.txt) that holds its checksum list and the
// signature over it. Only text inside the signed block may decide the hash
// pincheck prints. These cases use the real gpg program with throwaway keys.
func TestMoneroArchiveIsCheckedOnlyAgainstSignedChecksums(t *testing.T) {
	const (
		version     = "0.99.9.9"
		archiveName = "monero-linux-x64-v0.99.9.9.tar.bz2"
	)
	archive := []byte("the archive that was downloaded")
	sum := sha256.Sum256(archive)
	archiveLine := hex.EncodeToString(sum[:]) + "  " + archiveName + "\n"
	otherHash := strings.Repeat("0", 64)

	h := gpgtest.NewHome(t)
	release := h.Key("release", "never", "")
	retired := h.Key("retired", "never", "")
	stranger := h.Key("stranger", "never", "")
	keyFile := h.Export("release", "release-key.asc")
	program := Monero
	program.Signers = []Signer{{Name: "release", Fingerprint: release, KeyURL: "key"}}

	n := 0
	signed := func(list string, signers ...string) string {
		t.Helper()
		n++
		name := "list-" + string(rune('a'+n))
		b, err := os.ReadFile(h.ClearsignBy(h.File(name+".txt", list), name+".asc", signers...))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	thisRelease := "#\n## CLI\n" + otherHash + "  monero-linux-x86-v0.99.9.9.tar.bz2\n" + archiveLine + "# ~binaryFate\n"
	olderRelease := signed(otherHash+"  monero-linux-x64-v0.99.9.8.tar.bz2\n", release)
	genuine := signed(thisRelease, release, retired)

	cases := []struct {
		name     string
		checksum string
		archive  []byte
		accepted bool
	}{
		{"genuine list with a second signature from a key the node lacks",
			strings.TrimRight(genuine, "\n"), archive, true},
		{"unsigned line before an older signed list",
			archiveLine + olderRelease, archive, false},
		{"unsigned line after an older signed list",
			olderRelease + archiveLine, archive, false},
		{"second signed block from an unknown key",
			olderRelease + signed(archiveLine, stranger), archive, false},
		{"signed list does not name the archive",
			olderRelease, archive, false},
		{"signed list names the archive twice",
			signed(thisRelease+otherHash+"  "+archiveName+"\n", release), archive, false},
		{"archive differs from the signed checksum",
			genuine, []byte("another archive"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			served := map[string][]byte{"signature": []byte(c.checksum), "archive": c.archive}
			fetch := func(url, path string) error {
				if url == "key" {
					b, err := os.ReadFile(keyFile)
					if err != nil {
						return err
					}
					return os.WriteFile(path, b, 0o600)
				}
				return os.WriteFile(path, served[url], 0o600)
			}
			program.SignatureURL = func(string, Signer) string { return "signature" }
			program.ArchiveURL = func(string) string { return "archive" }
			_, err := program.Check(version, fetch, t.TempDir())
			if c.accepted && err != nil {
				t.Fatalf("genuine release refused: %v", err)
			}
			if !c.accepted && err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
