package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/artifact/gpgtest"
	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/upstream"
)

// pincheck gives the maintainer the hash to pin at a bump. It must print no
// hash at all when the release fails any rule: a bad signature, a missing
// signature, a revoked key, or a hash differing from the pin.
func TestPincheckPrintsNoHashWhenARuleFails(t *testing.T) {
	const version = "0.99.9.9"
	archiveName := component.ArchiveName(component.Monero, version)
	archive := []byte("the archive Monero published")
	sum := sha256.Sum256(archive)
	hash := hex.EncodeToString(sum[:])

	h := gpgtest.NewHome(t)
	fp := h.Key("signer", "never", "")
	list := h.File("hashes.txt", hash+"  "+archiveName+"\n")
	clearsigned := h.Clearsign(fp, list, "hashes.asc")
	keyFile := h.Export("signer", "signer.asc")
	archiveFile := h.File(archiveName, string(archive))

	// A tampered clearsigned file (signature no longer matches text).
	rawClear, err := os.ReadFile(clearsigned)
	if err != nil {
		t.Fatal(err)
	}
	badSig := h.File("bad-hashes.asc", strings.Replace(string(rawClear), hash, strings.Repeat("0", 64), 1))

	// Pinned version signed with different bytes than the pin.
	pinnedName := component.ArchiveName(component.Monero, component.MoneroVersion)
	pinnedList := h.File("pinned-hashes.txt", hash+"  "+pinnedName+"\n")
	pinnedSigned := h.Clearsign(fp, pinnedList, "pinned-hashes.asc")

	h.RevokeKey("signer", gpgtest.Compromised)
	revokedKey := h.Export("signer", "signer-revoked.asc")

	served := map[string]string{
		"sig":        clearsigned,
		"pinned-sig": pinnedSigned,
		"key":        keyFile,
		"archive":    archiveFile,
	}

	monero := upstream.Program{
		Component:    component.Monero,
		Name:         "Monero",
		SignersAre:   "release signers",
		Signers:      []upstream.Signer{{Name: "signer", Fingerprint: fp, KeyURL: "key"}},
		MinSigners:   1,
		SignatureURL: func(string, upstream.Signer) string { return "sig" },
		ArchiveURL:   func(string) string { return "archive" },
	}
	pinned := monero
	pinned.SignatureURL = func(string, upstream.Signer) string { return "pinned-sig" }

	for _, tc := range []struct {
		name     string
		args     []string
		programs []upstream.Program
		change   map[string]string
		printed  bool
	}{
		{name: "the pinned version with another hash than the pin", args: []string{"-monero", component.MoneroVersion}, programs: []upstream.Program{pinned}},
		{name: "good signature", printed: true},
		{name: "a bad signature", change: map[string]string{"sig": badSig}},
		{name: "missing signature", change: map[string]string{"sig": ""}},
		{name: "a revoked key", change: map[string]string{"key": revokedKey}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetch := func(url, path string) error {
				src, ok := served[url]
				if changed, ok2 := tc.change[url]; ok2 {
					src, ok = changed, changed != ""
				}
				if !ok {
					return errors.New("not found")
				}
				b, err := os.ReadFile(src)
				if err != nil {
					return err
				}
				return os.WriteFile(path, b, 0o600)
			}
			var out bytes.Buffer
			args, programs := tc.args, tc.programs
			if args == nil {
				args, programs = []string{"-monero", version}, []upstream.Program{monero}
			}
			err := run(args, &out, programs, fetch)
			printed := strings.Contains(out.String(), "Hash to pin")
			if printed != tc.printed || (err == nil) != tc.printed {
				t.Fatalf("printed a hash %v, error %v, want a hash %v\n%s", printed, err, tc.printed, out.String())
			}
			if printed && !strings.Contains(out.String(), "Hash to pin: "+hash) {
				t.Fatalf("printed another hash\n%s", out.String())
			}
		})
	}
}
