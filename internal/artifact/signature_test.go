package artifact

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/logger"
)

// ── Test helpers ────────────────────────────────────────

func gpgAvailable() bool {
	_, err := exec.LookPath("gpg")
	return err == nil
}

// testGenKey generates a GPG key in the given homedir and
// returns the primary-key fingerprint. If addSigningSubkey
// is true, the primary key has certify-only usage and a
// separate signing subkey is added.
func testGenKey(
	t *testing.T, gpgHome, name string,
	addSigningSubkey bool,
) string {
	t.Helper()

	var params string
	if addSigningSubkey {
		params = fmt.Sprintf(`%%no-protection
Key-Type: RSA
Key-Length: 2048
Key-Usage: cert
Subkey-Type: RSA
Subkey-Length: 2048
Subkey-Usage: sign
Name-Real: %s
Name-Email: %s@test.local
%%commit
`, name, name)
	} else {
		params = fmt.Sprintf(`%%no-protection
Key-Type: RSA
Key-Length: 2048
Key-Usage: sign
Name-Real: %s
Name-Email: %s@test.local
%%commit
`, name, name)
	}

	paramFile := filepath.Join(gpgHome, "params-"+name)
	if err := os.WriteFile(
		paramFile, []byte(params), 0600); err != nil {
		t.Fatalf("write key params for %s: %v", name, err)
	}

	output, err := exec.Command(
		"gpg", "--homedir", gpgHome,
		"--batch", "--gen-key", paramFile,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("generate key %s: %v\n%s", name, err, output)
	}

	return testGetFingerprint(t, gpgHome, name)
}

// testGetFingerprint extracts the primary-key fingerprint for
// the named key from the given GPG homedir.
func testGetFingerprint(
	t *testing.T, gpgHome, name string,
) string {
	t.Helper()

	output, err := exec.Command(
		"gpg", "--homedir", gpgHome,
		"--batch", "--with-colons",
		"--list-keys", name,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("list key %s: %v\n%s", name, err, output)
	}

	for _, line := range strings.Split(string(output), "\n") {
		if strings.HasPrefix(line, "fpr:") {
			fields := strings.Split(line, ":")
			if len(fields) >= 10 && fields[9] != "" {
				return fields[9]
			}
		}
	}
	t.Fatalf("fingerprint not found for %s in:\n%s",
		name, output)
	return ""
}

// testExportKey exports the public key for the given fingerprint
// to a file.
func testExportKey(
	t *testing.T, gpgHome, fingerprint, destFile string,
) {
	t.Helper()

	output, err := exec.Command(
		"gpg", "--homedir", gpgHome,
		"--batch", "--armor",
		"--export", fingerprint,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("export key %s: %v", fingerprint, err)
	}
	if err := os.WriteFile(destFile, output, 0600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
}

// testSign creates an armored detached signature of dataFile
// using the key identified by fingerprint.
func testSign(
	t *testing.T, gpgHome, fingerprint,
	dataFile, sigFile string,
) {
	t.Helper()

	output, err := exec.Command(
		"gpg", "--homedir", gpgHome,
		"--batch", "--armor",
		"--local-user", fingerprint,
		"--detach-sign",
		"--output", sigFile,
		dataFile,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("sign with %s: %v\n%s",
			fingerprint, err, output)
	}
}

// ── Hermetic test suite ─────────────────────────────────

func TestVerifySignature(t *testing.T) {
	if !gpgAvailable() {
		t.Fatal("these tests need the real gpg program")
	}

	// Set up a key-generation homedir with two distinct keys
	// and one subkey-only key.
	genHome, err := os.MkdirTemp("", "vpn-test-gen-")
	if err != nil {
		t.Fatalf("create gen home: %v", err)
	}
	defer os.RemoveAll(genHome)

	fpAlpha := testGenKey(t, genHome, "Alpha", false)
	fpBeta := testGenKey(t, genHome, "Beta", false)
	fpSubkey := testGenKey(t, genHome, "SubkeySigner", true)

	// Create test data file.
	dataDir, err := os.MkdirTemp("", "vpn-test-data-")
	if err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	defer os.RemoveAll(dataDir)

	dataFile := filepath.Join(dataDir, "testdata.txt")
	if err := os.WriteFile(
		dataFile, []byte("test data content\n"), 0600); err != nil {
		t.Fatalf("write test data: %v", err)
	}

	// Create a tampered data file (for case 2).
	tamperedFile := filepath.Join(dataDir, "tampered.txt")
	if err := os.WriteFile(
		tamperedFile,
		[]byte("tampered data content\n"), 0600); err != nil {
		t.Fatalf("write tampered data: %v", err)
	}

	// Export all keys to files (for VerifySignature to import).
	keyAlpha := filepath.Join(dataDir, "alpha.asc")
	keyBeta := filepath.Join(dataDir, "beta.asc")
	keySubkey := filepath.Join(dataDir, "subkey.asc")
	testExportKey(t, genHome, fpAlpha, keyAlpha)
	testExportKey(t, genHome, fpBeta, keyBeta)
	testExportKey(t, genHome, fpSubkey, keySubkey)

	// Sign test data with each key.
	sigAlpha := filepath.Join(dataDir, "sig-alpha.asc")
	sigBeta := filepath.Join(dataDir, "sig-beta.asc")
	sigSubkey := filepath.Join(dataDir, "sig-subkey.asc")
	testSign(t, genHome, fpAlpha, dataFile, sigAlpha)
	testSign(t, genHome, fpBeta, dataFile, sigBeta)
	testSign(t, genHome, fpSubkey, dataFile, sigSubkey)

	// Create combined signatures for multi-signer tests.
	sigAlphaData, _ := os.ReadFile(sigAlpha)
	sigBetaData, _ := os.ReadFile(sigBeta)

	// Alpha + Beta combined (for case 5).
	sigAlphaBeta := filepath.Join(dataDir, "sig-alpha-beta.asc")
	if err := os.WriteFile(
		sigAlphaBeta,
		append(sigAlphaData, sigBetaData...),
		0600); err != nil {
		t.Fatalf("write combined sig: %v", err)
	}

	// Alpha + Alpha combined (for case 4).
	sigAlphaAlpha := filepath.Join(dataDir,
		"sig-alpha-alpha.asc")
	if err := os.WriteFile(
		sigAlphaAlpha,
		append(sigAlphaData, sigAlphaData...),
		0600); err != nil {
		t.Fatalf("write double sig: %v", err)
	}

	// ── Case 1: Good sig from a pinned key → accept ────
	t.Run("pinned_key_accepts", func(t *testing.T) {
		pinned := map[string]bool{fpAlpha: true}
		result, err := VerifySignature(
			[]string{keyAlpha}, sigAlpha, dataFile, pinned)
		distinct, bad := result.Signers, result.Bad
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if bad {
			t.Fatal("unexpected BADSIG")
		}
		if distinct != 1 {
			t.Fatalf("distinct = %d, want 1", distinct)
		}
	})

	// ── Case 2: Tampered file → BADSIG → reject ────────
	t.Run("tampered_file_badsig", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := logger.SetOutput(&logBuf)
		defer logger.SetOutput(prev)

		pinned := map[string]bool{fpAlpha: true}
		result, err := VerifySignature(
			[]string{keyAlpha}, sigAlpha, tamperedFile, pinned)
		bad := result.Bad
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !bad {
			t.Fatal("expected BADSIG for tampered file")
		}
		logged := logBuf.String()
		if !strings.Contains(logged, "] [verify] BADSIG: ") {
			t.Fatalf("expected BADSIG log line, got %q", logged)
		}
		if strings.Contains(logged, "[GNUPG:]") {
			t.Fatalf("BADSIG log must not include raw GPG prefix: %q", logged)
		}
		if strings.Contains(logged, "Alpha") {
			t.Fatalf("BADSIG log must not include key UID: %q", logged)
		}
	})

	// ── Case 3: Good sig from UNPINNED key → reject ────
	t.Run("unpinned_key_rejects", func(t *testing.T) {
		// Alpha signed, but only Beta is pinned.
		pinned := map[string]bool{fpBeta: true}
		result, err := VerifySignature(
			[]string{keyAlpha}, sigAlpha, dataFile, pinned)
		distinct, bad := result.Signers, result.Bad
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if bad {
			t.Fatal("unexpected BADSIG")
		}
		if distinct != 0 {
			t.Fatalf("distinct = %d, want 0 "+
				"(signature valid but not from pinned key)",
				distinct)
		}
	})

	// ── Case 4: Same key twice → counts as 1 ───────────
	//     → fails threshold 2
	t.Run("same_key_twice_counts_once", func(t *testing.T) {
		pinned := map[string]bool{fpAlpha: true}
		result, err := VerifySignature(
			[]string{keyAlpha},
			sigAlphaAlpha, dataFile, pinned)
		distinct, bad := result.Signers, result.Bad
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if bad {
			t.Fatal("unexpected BADSIG")
		}
		if distinct != 1 {
			t.Fatalf("distinct = %d, want 1 "+
				"(same key signing twice should count once)",
				distinct)
		}
	})

	// ── Case 5: Two different pinned keys → clears 2 ───
	t.Run("two_pinned_keys_clears_threshold", func(t *testing.T) {
		pinned := map[string]bool{
			fpAlpha: true,
			fpBeta:  true,
		}
		result, err := VerifySignature(
			[]string{keyAlpha, keyBeta},
			sigAlphaBeta, dataFile, pinned)
		distinct, bad := result.Signers, result.Bad
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if bad {
			t.Fatal("unexpected BADSIG")
		}
		if distinct != 2 {
			t.Fatalf("distinct = %d, want 2", distinct)
		}
	})

	// ── Case 6: Subkey-signed → matches primary FP ─────
	t.Run("subkey_signed_matches_primary", func(t *testing.T) {
		// fpSubkey is the PRIMARY fingerprint. The signing
		// subkey has a different fingerprint. VerifySignature
		// must match the VALIDSIG last field (primary), not
		// the first field (subkey).
		pinned := map[string]bool{fpSubkey: true}
		result, err := VerifySignature(
			[]string{keySubkey},
			sigSubkey, dataFile, pinned)
		distinct, bad := result.Signers, result.Bad
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if bad {
			t.Fatal("unexpected BADSIG")
		}
		if distinct != 1 {
			t.Fatalf("distinct = %d, want 1 "+
				"(subkey-signed should match primary FP)",
				distinct)
		}
	})
}

func TestReadStatusBADSIGOmitsUID(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		want   string
	}{
		{
			name:   "keyid and uid",
			status: "[GNUPG:] BADSIG 1234567890ABCDEF Alice Example <alice@example.invalid>\n",
			want:   "BADSIG: 1234567890ABCDEF",
		},
		{
			name:   "no keyid",
			status: "[GNUPG:] BADSIG\n",
			want:   "BADSIG",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			prev := logger.SetOutput(&logBuf)
			defer logger.SetOutput(prev)

			res := readStatus(tc.status, map[string]bool{}, map[string]bool{})
			if !res.Bad {
				t.Fatal("expected res.Bad = true")
			}
			line := strings.TrimSuffix(logBuf.String(), "\n")
			_, got, ok := strings.Cut(line, "] [verify] ")
			if !ok {
				t.Fatalf("unexpected log format: %q", logBuf.String())
			}
			if got != tc.want {
				t.Fatalf("logged %q, want %q", got, tc.want)
			}
		})
	}
}
