package host

import (
	"bufio"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/virtpriv/node/internal/logger"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/system"
)

// ValidV3OnionHostname checks the syntax of a native Tor v3 hostname.
func ValidV3OnionHostname(hostname string) bool {
	const suffix = ".onion"
	if len(hostname) != 56+len(suffix) ||
		!strings.HasSuffix(hostname, suffix) {
		return false
	}
	for _, c := range strings.TrimSuffix(hostname, suffix) {
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// ValidV3ServiceID checks the 56-character base32 service ID without ".onion".
func ValidV3ServiceID(id string) bool {
	return ValidV3OnionHostname(id + ".onion")
}

// torControlConn dials Debian's Tor control socket and authenticates using
// the root-readable cookie file.
func torControlConn() (net.Conn, *bufio.Reader, error) {
	cookie, err := system.ReadFileRoot(paths.TorControlCookie)
	if err != nil {
		return nil, nil, fmt.Errorf("read Tor control cookie: %w", err)
	}
	conn, err := net.DialTimeout("unix", paths.TorControlSocket, 5*time.Second)
	if err != nil {
		return nil, nil, fmt.Errorf("dial Tor control socket: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	r := bufio.NewReader(conn)
	if err := torAuthenticate(conn, r, cookie); err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, r, nil
}

func torAuthenticate(conn net.Conn, r *bufio.Reader, cookie []byte) error {
	if _, err := fmt.Fprintf(conn, "AUTHENTICATE %s\r\n", hex.EncodeToString(cookie)); err != nil {
		return fmt.Errorf("write AUTHENTICATE: %w", err)
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read AUTHENTICATE reply: %w", err)
	}
	if !strings.HasPrefix(line, "250") {
		return fmt.Errorf("control auth refused by Tor: %s", strings.TrimSpace(line))
	}
	return nil
}

// torAddOnion sends ADD_ONION over an authenticated Tor control connection.
// keySpec is "NEW:ED25519-V3" when creating a new service, or a saved
// "ED25519-V3:<base64>" private key blob when re-registering an existing one.
func torAddOnion(conn net.Conn, r *bufio.Reader, keySpec string, port int) (serviceID, privateKey string, err error) {
	cmd := fmt.Sprintf("ADD_ONION %s Flags=Detach Port=%d,127.0.0.1:%d\r\n", keySpec, port, port)
	if _, err := fmt.Fprint(conn, cmd); err != nil {
		return "", "", fmt.Errorf("write ADD_ONION: %w", err)
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", "", fmt.Errorf("read ADD_ONION reply: %w", err)
		}
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "250-ServiceID="):
			serviceID = strings.TrimPrefix(trimmed, "250-ServiceID=")
		case strings.HasPrefix(trimmed, "250-PrivateKey="):
			privateKey = strings.TrimPrefix(trimmed, "250-PrivateKey=")
		case strings.HasPrefix(trimmed, "250 "):
			if !ValidV3ServiceID(serviceID) {
				return "", "", fmt.Errorf("invalid ServiceID %q returned by Tor", serviceID)
			}
			return serviceID, privateKey, nil
		case strings.HasPrefix(trimmed, "250-"):
			// Ignore additional informational 250- lines.
		default:
			return "", "", fmt.Errorf("failed ADD_ONION on Tor: %s", trimmed)
		}
	}
}

// torDetachedOnions returns the ServiceIDs of detached onion services
// currently active in the running Tor instance.
func torDetachedOnions(conn net.Conn, r *bufio.Reader) ([]string, error) {
	if _, err := fmt.Fprint(conn, "GETINFO onions/detached\r\n"); err != nil {
		return nil, fmt.Errorf("write GETINFO onions/detached: %w", err)
	}
	var ids []string
	multiline := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("read GETINFO onions/detached: %w", err)
		}
		trimmed := strings.TrimSpace(line)
		if multiline {
			if trimmed == "." {
				multiline = false
				continue
			}
			if trimmed != "" {
				ids = append(ids, trimmed)
			}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "250+onions/detached="):
			multiline = true
		case strings.HasPrefix(trimmed, "250-onions/detached="):
			val := strings.TrimPrefix(trimmed, "250-onions/detached=")
			if val != "" {
				ids = append(ids, val)
			}
		case strings.HasPrefix(trimmed, "250 "):
			return ids, nil
		case strings.HasPrefix(trimmed, "250-"):
		default:
			return nil, fmt.Errorf("failed GETINFO onions/detached on Tor: %s", trimmed)
		}
	}
}

// CreateMoneroRPCOnion asks Tor to generate a persistent Ed25519 v3 hidden
// service for Monero's restricted RPC port (18089), writes the private key
// and service ID under /var/lib/vpn/private (root-only 0600), and returns
// the resulting .onion hostname. Tor's /etc/tor/torrc is not touched.
func CreateMoneroRPCOnion() (string, error) {
	if os.Geteuid() != 0 {
		return "", errors.New("creating Monero onion service requires root")
	}
	conn, r, err := torControlConn()
	if err != nil {
		return "", err
	}
	defer func() {
		_, _ = fmt.Fprint(conn, "QUIT\r\n")
		conn.Close()
	}()
	serviceID, privKey, err := torAddOnion(conn, r, "NEW:ED25519-V3", MoneroRestrictedRPCPort)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(privKey, "ED25519-V3:") || len(privKey) <= len("ED25519-V3:") {
		return "", errors.New("missing ED25519-V3 private key in Tor reply")
	}
	if err := system.WriteFileRoot(paths.MoneroRPCOnionKey, []byte(privKey+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("save Monero onion key: %w", err)
	}
	if err := system.WriteFileRoot(paths.MoneroRPCOnionID, []byte(serviceID+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("save Monero onion service ID: %w", err)
	}
	hostname := serviceID + ".onion"
	logger.Install("Created Monero RPC onion service %s", hostname)
	return hostname, nil
}

// RegisterMoneroRPCOnion re-registers the saved Monero RPC hidden service on
// Tor's control socket after Tor starts, restarts, or reboots. It is called
// by vpn-monero-onion.service. If the service ID is already registered on
// the running Tor instance, it succeeds without error.
func RegisterMoneroRPCOnion() error {
	if os.Geteuid() != 0 {
		return errors.New("registering Monero onion service requires root")
	}
	keyBytes, err := system.ReadFileRoot(paths.MoneroRPCOnionKey)
	if err != nil {
		return fmt.Errorf("read Monero onion key: %w", err)
	}
	privKey := strings.TrimSpace(string(keyBytes))
	if !strings.HasPrefix(privKey, "ED25519-V3:") {
		return errors.New("saved Monero onion key is malformed")
	}
	idBytes, err := system.ReadFileRoot(paths.MoneroRPCOnionID)
	if err != nil {
		return fmt.Errorf("read Monero onion service ID: %w", err)
	}
	wantID := strings.TrimSpace(string(idBytes))
	if !ValidV3ServiceID(wantID) {
		return fmt.Errorf("saved Monero onion service ID %q is invalid", wantID)
	}

	var lastErr error
	for attempt := 0; attempt < 30; attempt++ {
		if err := registerMoneroOnionOnce(privKey, wantID); err == nil {
			if err := StageMoneroRPCOnion(wantID + ".onion"); err != nil {
				return fmt.Errorf("stage Monero onion hostname: %w", err)
			}
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("register Monero RPC onion service: %w", lastErr)
}

func registerMoneroOnionOnce(privKey, wantID string) error {
	conn, r, err := torControlConn()
	if err != nil {
		return err
	}
	defer func() {
		_, _ = fmt.Fprint(conn, "QUIT\r\n")
		conn.Close()
	}()
	existing, err := torDetachedOnions(conn, r)
	if err != nil {
		return err
	}
	if slices.Contains(existing, wantID) {
		return nil
	}
	gotID, _, err := torAddOnion(conn, r, privKey, MoneroRestrictedRPCPort)
	if err != nil {
		return err
	}
	if gotID != wantID {
		return fmt.Errorf("unexpected service ID %q registered by Tor, expected %q", gotID, wantID)
	}
	return nil
}
