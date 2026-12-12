// Package monero talks to the local monerod over its loopback JSON-RPC
// interface, authenticating with HTTP Digest Auth using the staged RPC
// password in /var/lib/vpn/state. No privileged code runs on this read path.
package monero

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/virtpriv/node/internal/board"
	"github.com/virtpriv/node/internal/paths"
)

const (
	// RPCUser is the HTTP Digest username configured in monerod.conf.
	RPCUser = "vpn"
	// DefaultRPCPort is the loopback-only unrestricted RPC port for the TUI.
	DefaultRPCPort = 18081
	// RestrictedRPCPort is the loopback-bound restricted RPC port exposed over Tor.
	RestrictedRPCPort = 18089
)

// Info is the subset of monerod's get_info response shown in the TUI.
type Info struct {
	Height        uint64 `json:"height"`
	TargetHeight  uint64 `json:"target_height"`
	Synchronized  bool   `json:"synchronized"`
	BusySyncing   bool   `json:"busy_syncing"`
	DatabaseSize  uint64 `json:"database_size"`
	OutgoingPeers uint64 `json:"outgoing_connections_count"`
	IncomingPeers uint64 `json:"incoming_connections_count"`
	TxPoolSize    uint64 `json:"tx_pool_size"`
	Mainnet       bool   `json:"mainnet"`
	NetType       string `json:"nettype"`
	Version       string `json:"version"`
	Restricted    bool   `json:"restricted"`
	Status        string `json:"status"`
}

// EffectiveTarget returns the target height for progress display. monerod
// reports target_height=0 once synchronized; in that case height is the target.
func (i Info) EffectiveTarget() uint64 {
	if i.TargetHeight > i.Height {
		return i.TargetHeight
	}
	return i.Height
}

// SyncPercent returns synchronization progress in [0, 100].
func (i Info) SyncPercent() float64 {
	if i.Synchronized && i.Height > 0 {
		return 100
	}
	target := i.EffectiveTarget()
	if target == 0 {
		return 0
	}
	pct := float64(i.Height) / float64(target) * 100
	if pct > 100 {
		return 100
	}
	return pct
}

// ConnectionInfo holds the staged remote wallet connection credentials read
// from /var/lib/vpn/state.
type ConnectionInfo struct {
	OnionHost string
	OnionErr  error
	Username  string
	Password  string
	PassErr   error
	Port      int
}

// ReadConnectionInfo reads the staged Tor onion hostname and RPC password.
// Missing or unreadable files are kept as explicit errors, never guessed.
func ReadConnectionInfo() ConnectionInfo {
	return readConnectionInfo(paths.StateMoneroRPCOnion, paths.StateMoneroRPCPass)
}

func readConnectionInfo(onionPath, passPath string) ConnectionInfo {
	onion, onionErr := board.ReadString(onionPath)
	pass, passErr := board.ReadString(passPath)
	return ConnectionInfo{
		OnionHost: onion,
		OnionErr:  onionErr,
		Username:  RPCUser,
		Password:  pass,
		PassErr:   passErr,
		Port:      RestrictedRPCPort,
	}
}

// GetInfo queries get_info on the local monerod loopback RPC port.
func GetInfo(ctx context.Context) (Info, error) {
	pass, err := board.ReadString(paths.StateMoneroRPCPass)
	if err != nil {
		return Info{}, err
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/json_rpc", DefaultRPCPort)
	return getInfo(ctx, endpoint, RPCUser, pass)
}

func getInfo(ctx context.Context, endpoint, username, password string) (Info, error) {
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "0",
		"method":  "get_info",
	})
	if err != nil {
		return Info{}, err
	}
	body, err := postDigest(ctx, endpoint, payload, username, password)
	if err != nil {
		return Info{}, err
	}
	var rpcResp struct {
		Result Info `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return Info{}, fmt.Errorf("decode get_info response: %w", err)
	}
	if rpcResp.Error != nil {
		return Info{}, fmt.Errorf("get_info rpc error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	if rpcResp.Result.Status != "" && rpcResp.Result.Status != "OK" {
		return Info{}, fmt.Errorf("get_info status: %s", rpcResp.Result.Status)
	}
	return rpcResp.Result, nil
}

// postDigest sends one JSON-RPC POST request, handling monerod's HTTP Digest
// authentication challenge (RFC 2617 / RFC 7616, MD5 or SHA-256).
func postDigest(ctx context.Context, endpoint string, payload []byte, username, password string) ([]byte, error) {
	client := &http.Client{Timeout: 10 * time.Second}

	do := func(authHeader string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		return client.Do(req)
	}

	resp, err := do("")
	if err != nil {
		return nil, fmt.Errorf("monerod unreachable: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("WWW-Authenticate")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()

		authHeader, err := buildDigestHeader(challenge, http.MethodPost, "/json_rpc", username, password)
		if err != nil {
			return nil, err
		}
		resp, err = do(authHeader)
		if err != nil {
			return nil, fmt.Errorf("monerod unreachable: %w", err)
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("monerod rejected the staged RPC credential because monerod.conf and the staged password disagree")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("monerod RPC returned HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func buildDigestHeader(challenge, method, uri, username, password string) (string, error) {
	if !strings.HasPrefix(challenge, "Digest ") {
		return "", errors.New("monerod did not offer HTTP Digest authentication")
	}
	params := parseDigestChallenge(strings.TrimPrefix(challenge, "Digest "))
	realm := params["realm"]
	nonce := params["nonce"]
	if realm == "" || nonce == "" {
		return "", errors.New("monerod Digest challenge missing realm or nonce")
	}
	alg := strings.ToUpper(params["algorithm"])
	var newHash func() hash.Hash
	switch alg {
	case "", "MD5":
		alg = "MD5"
		newHash = md5.New
	case "SHA-256", "SHA256":
		alg = "SHA-256"
		newHash = sha256.New
	default:
		return "", fmt.Errorf("unsupported Digest algorithm %q", alg)
	}
	hashHex := func(s string) string {
		h := newHash()
		_, _ = h.Write([]byte(s))
		return hex.EncodeToString(h.Sum(nil))
	}

	ha1 := hashHex(username + ":" + realm + ":" + password)
	ha2 := hashHex(method + ":" + uri)

	qop := chooseQop(params["qop"])
	var response, cnonce, nc string
	if qop == "auth" {
		nc = "00000001"
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		cnonce = hex.EncodeToString(b)
		response = hashHex(ha1 + ":" + nonce + ":" + nc + ":" + cnonce + ":" + qop + ":" + ha2)
	} else {
		response = hashHex(ha1 + ":" + nonce + ":" + ha2)
	}

	var parts []string
	parts = append(parts,
		fmt.Sprintf(`username=%q`, username),
		fmt.Sprintf(`realm=%q`, realm),
		fmt.Sprintf(`nonce=%q`, nonce),
		fmt.Sprintf(`uri=%q`, uri),
		fmt.Sprintf(`algorithm=%s`, alg),
		fmt.Sprintf(`response=%q`, response),
	)
	if qop != "" {
		parts = append(parts, fmt.Sprintf(`qop=%s`, qop), fmt.Sprintf(`nc=%s`, nc), fmt.Sprintf(`cnonce=%q`, cnonce))
	}
	if opaque := params["opaque"]; opaque != "" {
		parts = append(parts, fmt.Sprintf(`opaque=%q`, opaque))
	}
	return "Digest " + strings.Join(parts, ", "), nil
}

func chooseQop(raw string) string {
	for _, token := range strings.Split(raw, ",") {
		if strings.TrimSpace(token) == "auth" {
			return "auth"
		}
	}
	return ""
}

func parseDigestChallenge(s string) map[string]string {
	out := map[string]string{}
	for len(s) > 0 {
		s = strings.TrimLeft(s, " \t,")
		if s == "" {
			break
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = s[eq+1:]
		var val string
		if len(s) > 0 && s[0] == '"' {
			s = s[1:]
			var b strings.Builder
			escaped := false
			end := len(s)
			for i := 0; i < len(s); i++ {
				if escaped {
					b.WriteByte(s[i])
					escaped = false
					continue
				}
				if s[i] == '\\' {
					escaped = true
					continue
				}
				if s[i] == '"' {
					end = i + 1
					break
				}
				b.WriteByte(s[i])
			}
			val = b.String()
			s = s[end:]
		} else {
			comma := strings.IndexByte(s, ',')
			if comma < 0 {
				val = strings.TrimSpace(s)
				s = ""
			} else {
				val = strings.TrimSpace(s[:comma])
				s = s[comma+1:]
			}
		}
		out[key] = val
	}
	return out
}
