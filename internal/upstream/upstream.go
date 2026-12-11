// Package upstream checks pinned upstream releases against their developers'
// signatures. Only the maintainer's pincheck tool uses it, at a bump. Nodes
// check these programs by the hash vpn pins.
package upstream

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/virtpriv/node/internal/artifact"
	"github.com/virtpriv/node/internal/component"
)

// Signer is one person or key whose signature counts on a release.
type Signer struct {
	Name string
	// Fingerprint is the primary key's, also when a subkey signs.
	Fingerprint string
	KeyURL      string
}

// Program is how one upstream program publishes and signs a release.
type Program struct {
	Component component.Component
	Name      string
	// SignersAre names the signers in pincheck's lines, as in "Monero's
	// listed release signers".
	SignersAre string
	Signers    []Signer
	MinSigners int
	// ListURL is the signed checksum list. Empty means the signature file
	// holds the list, clearsigned.
	ListURL func(version string) string
	// SignatureURL is the file holding s's signature. Several signers may
	// share one file.
	SignatureURL func(version string, s Signer) string
	ArchiveURL   func(version string) string
}

// Fetch saves what url serves as the file path.
type Fetch func(url, path string) error

// Checked is what a check proved. Hash is set only when every rule held.
type Checked struct {
	Signers []string
	Hash    string
}

// Check downloads version's checksum list, signatures, signer keys and
// archive into work, and returns the archive's SHA-256 only when at least
// MinSigners listed signers signed the list, no signature is bad and the
// archive matches the list. Each signer's signature is checked with that
// signer's key alone, so the result names who signed. A revoked key never
// counts and an expired one does.
func (p Program) Check(version string, fetch Fetch, work string) (Checked, error) {
	if !component.ValidVersion(p.Component, version) {
		return Checked{}, fmt.Errorf("%q is not a %s version", version, p.Name)
	}
	list := ""
	if p.ListURL != nil {
		list = filepath.Join(work, "checksums")
		if err := fetch(p.ListURL(version), list); err != nil {
			return Checked{}, fmt.Errorf("download the checksum list: %w", err)
		}
	}
	signatures := map[string]string{}
	var signed []string
	var signedText []byte
	revoked := 0
	for i, s := range p.Signers {
		url := p.SignatureURL(version, s)
		sig, seen := signatures[url]
		if !seen {
			sig = filepath.Join(work, fmt.Sprintf("signature-%d", i))
			if err := fetch(url, sig); err != nil {
				sig = ""
			}
			signatures[url] = sig
		}
		if sig == "" {
			continue
		}
		key := filepath.Join(work, fmt.Sprintf("key-%d", i))
		if err := fetch(s.KeyURL, key); err != nil {
			continue
		}
		result, err := artifact.VerifySignature([]string{key}, sig, list, map[string]bool{s.Fingerprint: true})
		if err != nil {
			return Checked{}, err
		}
		if result.Bad {
			return Checked{}, fmt.Errorf("%s's signature does not match %s %s", s.Name, p.Name, version)
		}
		if len(result.Revoked) > 0 {
			revoked++
			continue
		}
		if result.Signers == 1 {
			signed = append(signed, s.Name)
			signedText = result.SignedText
		}
	}
	if len(signed) < p.MinSigners {
		msg := fmt.Sprintf("%d of %s's listed %s signed %s %s, %d needed", len(signed), p.Name, p.SignersAre, p.Name, version, p.MinSigners)
		if revoked > 0 {
			msg += fmt.Sprintf(", %d with a revoked key", revoked)
		}
		return Checked{}, errors.New(msg)
	}
	if list != "" {
		b, err := os.ReadFile(list)
		if err != nil {
			return Checked{}, err
		}
		signedText = b
	}
	name := component.ArchiveName(p.Component, version)
	want, err := artifact.SignedSHA256(signedText, name)
	if err != nil {
		return Checked{}, err
	}
	archive := filepath.Join(work, name)
	if err := fetch(p.ArchiveURL(version), archive); err != nil {
		return Checked{}, fmt.Errorf("download %s: %w", name, err)
	}
	got, err := sha256File(archive)
	if err != nil {
		return Checked{}, err
	}
	if got != want {
		return Checked{}, fmt.Errorf("%s differs from %s's signed list", name, p.Name)
	}
	return Checked{Signers: signed, Hash: got}, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Programs are the upstream programs in the order pincheck checks them.
var Programs = []Program{Monero}

// Monero signs its canonical release checksum list (hashes.txt) with
// binaryFate's PGP key.
// Source: utils/gpg_keys/binaryfate.asc in github.com/monero-project/monero,
// verified on December 11 2026 against hashes.txt for v0.18.5.5.
//
// hashes.txt is one clearsigned file at a fixed URL carrying the current
// release's SHA-256 sums. Only the text inside the signed block is trusted.
var Monero = Program{
	Component:  component.Monero,
	Name:       component.Name(component.Monero),
	SignersAre: "release signers",
	Signers: []Signer{{
		Name:        "binaryFate",
		Fingerprint: "81AC591FE9C4B65C5806AFC3F0AF4D462A0BDF92",
		KeyURL:      "https://raw.githubusercontent.com/monero-project/monero/master/utils/gpg_keys/binaryfate.asc",
	}},
	MinSigners: 1,
	SignatureURL: func(_ string, _ Signer) string {
		return "https://www.getmonero.org/downloads/hashes.txt"
	},
	ArchiveURL: func(v string) string { return component.ArchiveURL(component.Monero, v) },
}
