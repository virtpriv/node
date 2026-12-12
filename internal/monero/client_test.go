package monero

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestGetInfoWithDigestAuth(t *testing.T) {
	const (
		wantUser = "vpn"
		wantPass = "s3cr3tpass"
		realm    = "monero-rpc"
		nonce    = "abcdef1234567890"
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.Header().Set("WWW-Authenticate", `Digest qop="auth",algorithm=MD5,realm="`+realm+`",nonce="`+nonce+`"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(auth, "Digest ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p := parseDigestChallenge(strings.TrimPrefix(auth, "Digest "))
		ha1 := md5Hex(wantUser + ":" + realm + ":" + wantPass)
		ha2 := md5Hex(r.Method + ":" + p["uri"])
		wantResp := md5Hex(ha1 + ":" + nonce + ":" + p["nc"] + ":" + p["cnonce"] + ":" + p["qop"] + ":" + ha2)
		if p["username"] != wantUser || p["response"] != wantResp {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      "0",
			"result": map[string]any{
				"height":                     3300000,
				"target_height":              3300500,
				"synchronized":               false,
				"busy_syncing":               true,
				"database_size":              105000000000,
				"outgoing_connections_count": 12,
				"incoming_connections_count": 0,
				"tx_pool_size":               7,
				"mainnet":                    true,
				"nettype":                    "mainnet",
				"version":                    "0.18.5.5-release",
				"status":                     "OK",
			},
		})
	}))
	defer srv.Close()

	info, err := getInfo(context.Background(), srv.URL+"/json_rpc", wantUser, wantPass)
	if err != nil {
		t.Fatalf("getInfo failed: %v", err)
	}
	if info.Height != 3300000 || info.TargetHeight != 3300500 || info.OutgoingPeers != 12 || !info.Mainnet || info.NetType != "mainnet" || info.Version != "0.18.5.5-release" {
		t.Fatalf("unexpected info: %+v", info)
	}

	if _, err := getInfo(context.Background(), srv.URL+"/json_rpc", wantUser, "wrongpass"); err == nil {
		t.Fatal("wrong password accepted")
	}
}

func TestSyncPercent(t *testing.T) {
	if got := (Info{Height: 3300000, TargetHeight: 0, Synchronized: true}).SyncPercent(); got != 100 {
		t.Fatalf("synced percent = %v, want 100", got)
	}
	if got := (Info{Height: 500, TargetHeight: 1000}).SyncPercent(); got != 50 {
		t.Fatalf("half synced percent = %v, want 50", got)
	}
	if got := (Info{}).SyncPercent(); got != 0 {
		t.Fatalf("empty info percent = %v, want 0", got)
	}
}

func TestReadConnectionInfo(t *testing.T) {
	dir := t.TempDir()
	onionPath := filepath.Join(dir, "monero-rpc-onion")
	passPath := filepath.Join(dir, "monero-rpc-pass")
	host := strings.Repeat("a", 56) + ".onion"
	if err := os.WriteFile(onionPath, []byte(host+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(passPath, []byte("pw123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := readConnectionInfo(onionPath, passPath)
	if got.OnionErr != nil || got.PassErr != nil || got.OnionHost != host || got.Password != "pw123" || got.Port != RestrictedRPCPort {
		t.Fatalf("unexpected connection info: %+v", got)
	}
}
