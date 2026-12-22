package system

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Without curl, both DownloadRequireTor and FetchOverTor must fail without
// running wget even when wget is on PATH.
func TestDownloadWithoutCurlStartsNoWget(t *testing.T) {
	bin := t.TempDir()
	mark := filepath.Join(t.TempDir(), "wget-ran")
	stub := []byte("#!/bin/sh\n: > '" + mark + "'\n")
	if err := os.WriteFile(filepath.Join(bin, "wget"), stub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(filepath.Join(bin, "wget")).Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}

	origDelay := downloadRetryDelay
	downloadRetryDelay = 0
	t.Cleanup(func() { downloadRetryDelay = origDelay })
	t.Setenv("PATH", bin)

	dest := filepath.Join(t.TempDir(), "file")
	if err := DownloadRequireTor("https://example.invalid/file", dest); err == nil {
		t.Fatal("DownloadRequireTor without curl succeeded")
	}
	if _, err := FetchOverTor(time.Second, "https://example.invalid/file"); err == nil {
		t.Fatal("FetchOverTor without curl succeeded")
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Fatalf("wget ran when curl was missing (stat: %v)", err)
	}
}

func TestDownloadUsesHardenedTorCurlAndIsolatesRetries(t *testing.T) {
	bin := t.TempDir()
	logDir := t.TempDir()
	wgetMark := filepath.Join(logDir, "wget-ran")

	if err := os.WriteFile(filepath.Join(bin, "wget"), []byte("#!/bin/sh\n: > '"+wgetMark+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Stub curl records each attempt's NUL-delimited argv, writes partial data
	// to -o's path, and exits 22 on every call to exercise retries and cleanup.
	curlStub := fmt.Sprintf(`#!/bin/sh
n=1
while [ -e "%s/call-$n" ]; do n=$((n + 1)); done
for arg in "$@"; do
  printf '%%s\0' "$arg" >> "%s/call-$n"
done
out=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "-o" ]; then out="$arg"; fi
  prev="$arg"
done
if [ -n "$out" ]; then
  printf 'partial' > "$out"
fi
exit 22
`, logDir, logDir)
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curlStub), 0o755); err != nil {
		t.Fatal(err)
	}

	origDelay := downloadRetryDelay
	downloadRetryDelay = 0
	t.Cleanup(func() { downloadRetryDelay = origDelay })
	t.Setenv("PATH", bin)

	dest := filepath.Join(t.TempDir(), "archive.tar.gz")
	const targetURL = "https://example.invalid/archive.tar.gz"
	if err := DownloadRequireTor(targetURL, dest); err == nil {
		t.Fatal("expected DownloadRequireTor to fail when stub curl exits 22")
	}
	if _, err := os.Stat(wgetMark); !os.IsNotExist(err) {
		t.Fatal("wget was invoked despite curl being present")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("partial file was not removed after failed download (stat: %v)", err)
	}

	seenUsers := map[string]bool{}
	for i := 1; i <= 3; i++ {
		args := readRecordedArgs(t, filepath.Join(logDir, fmt.Sprintf("call-%d", i)))
		user := assertHardenedTorCurlArgs(t, args, targetURL)
		assertFlagPair(t, args, "--connect-timeout", "60")
		assertFlagPair(t, args, "--max-time", "1800")
		assertFlagPair(t, args, "-o", dest)
		if seenUsers[user] {
			t.Fatalf("attempt %d reused Tor circuit isolation user %q", i, user)
		}
		seenUsers[user] = true
	}
	if _, err := os.Stat(filepath.Join(logDir, "call-4")); !os.IsNotExist(err) {
		t.Fatal("expected exactly 3 attempts, found a 4th")
	}
}

func TestFetchOverTorUsesHardenedTorCurlAndIsolatesCalls(t *testing.T) {
	bin := t.TempDir()
	logDir := t.TempDir()
	curlStub := fmt.Sprintf(`#!/bin/sh
n=1
while [ -e "%s/call-$n" ]; do n=$((n + 1)); done
for arg in "$@"; do
  printf '%%s\0' "$arg" >> "%s/call-$n"
done
printf '  {"IsTor":true}\n'
`, logDir, logDir)
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curlStub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	const targetURL = "https://check.torproject.org/api/ip"
	seenUsers := map[string]bool{}
	for i := 1; i <= 2; i++ {
		got, err := FetchOverTor(10*time.Second, targetURL)
		if err != nil {
			t.Fatalf("FetchOverTor call %d failed: %v", i, err)
		}
		if got != `{"IsTor":true}` {
			t.Fatalf("FetchOverTor call %d output = %q, want %q", i, got, `{"IsTor":true}`)
		}
		args := readRecordedArgs(t, filepath.Join(logDir, fmt.Sprintf("call-%d", i)))
		user := assertHardenedTorCurlArgs(t, args, targetURL)
		assertFlagPair(t, args, "--max-time", "10")
		if seenUsers[user] {
			t.Fatalf("call %d reused Tor circuit isolation user %q", i, user)
		}
		seenUsers[user] = true
	}
}

// End-to-end check with the real curl binary against loopback listeners:
// even when NO_PROXY='*' is set in the environment, FetchOverTor must connect
// to the Tor SOCKS5 proxy, offer username/password auth for stream isolation,
// and never dial the target host directly.
func TestFetchOverTorRealCurlIgnoresNoProxyAndSendsSocks5Auth(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}

	directLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer directLn.Close()
	var directHits atomic.Int32
	go func() {
		for {
			c, err := directLn.Accept()
			if err != nil {
				return
			}
			directHits.Add(1)
			c.Close()
		}
	}()

	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()

	type authResult struct {
		user string
		pass string
		err  error
	}
	authCh := make(chan authResult, 1)
	go func() {
		c, err := proxyLn.Accept()
		if err != nil {
			authCh <- authResult{err: err}
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))

		// SOCKS5 greeting: VER (1), NMETHODS (1), METHODS (NMETHODS).
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(c, hdr); err != nil {
			authCh <- authResult{err: fmt.Errorf("read greeting header: %w", err)}
			return
		}
		if hdr[0] != 0x05 {
			authCh <- authResult{err: fmt.Errorf("unexpected SOCKS version %d", hdr[0])}
			return
		}
		methods := make([]byte, hdr[1])
		if _, err := io.ReadFull(c, methods); err != nil {
			authCh <- authResult{err: fmt.Errorf("read greeting methods: %w", err)}
			return
		}
		if !slices.Contains(methods, 0x02) {
			authCh <- authResult{err: fmt.Errorf("curl did not offer username/password auth (methods: %x)", methods)}
			return
		}
		// Select RFC 1929 username/password auth (0x02), as Tor does for IsolateSOCKSAuth.
		if _, err := c.Write([]byte{0x05, 0x02}); err != nil {
			authCh <- authResult{err: err}
			return
		}
		// RFC 1929 auth: VER=1, ULEN, UNAME, PLEN, PASSWD.
		var ver, ulen, plen [1]byte
		if _, err := io.ReadFull(c, ver[:]); err != nil || ver[0] != 0x01 {
			authCh <- authResult{err: fmt.Errorf("read auth version: %v (got %d)", err, ver[0])}
			return
		}
		if _, err := io.ReadFull(c, ulen[:]); err != nil {
			authCh <- authResult{err: err}
			return
		}
		uname := make([]byte, ulen[0])
		if _, err := io.ReadFull(c, uname); err != nil {
			authCh <- authResult{err: err}
			return
		}
		if _, err := io.ReadFull(c, plen[:]); err != nil {
			authCh <- authResult{err: err}
			return
		}
		passwd := make([]byte, plen[0])
		if _, err := io.ReadFull(c, passwd); err != nil {
			authCh <- authResult{err: err}
			return
		}
		// Send auth failure so curl exits immediately without making an HTTPS request.
		_, _ = c.Write([]byte{0x01, 0x01})
		authCh <- authResult{user: string(uname), pass: string(passwd)}
	}()

	origProxy := torSocksProxy
	torSocksProxy = proxyLn.Addr().String()
	t.Cleanup(func() { torSocksProxy = origProxy })

	t.Setenv("NO_PROXY", "*")
	t.Setenv("no_proxy", "*")

	target := fmt.Sprintf("https://%s/check", directLn.Addr().String())
	_, _ = FetchOverTor(2*time.Second, target)

	if hits := directHits.Load(); hits != 0 {
		t.Fatalf("curl bypassed SOCKS5 proxy and dialed target directly (%d times)", hits)
	}
	res := <-authCh
	if res.err != nil {
		t.Fatalf("fake SOCKS5 proxy error: %v", res.err)
	}
	if !strings.HasPrefix(res.user, "vpn-") || len(res.user) != len("vpn-")+16 {
		t.Fatalf("unexpected SOCKS5 isolation username %q", res.user)
	}
	if res.pass != "x" {
		t.Fatalf("unexpected SOCKS5 isolation password %q", res.pass)
	}
}

func readRecordedArgs(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read recorded curl args %s: %v", path, err)
	}
	data = bytes.TrimSuffix(data, []byte{0})
	parts := bytes.Split(data, []byte{0})
	args := make([]string, len(parts))
	for i, p := range parts {
		args[i] = string(p)
	}
	return args
}

func assertHardenedTorCurlArgs(t *testing.T, args []string, wantURL string) string {
	t.Helper()
	if len(args) < 3 {
		t.Fatalf("too few curl args: %q", args)
	}
	if args[0] != "-q" {
		t.Fatalf("first curl arg = %q, want -q (must be first to disable .curlrc)", args[0])
	}
	assertFlagPair(t, args, "--socks5-hostname", TorSocksProxy)
	assertFlagPair(t, args, "--noproxy", "")
	assertFlagPair(t, args, "--proto", "=https")
	assertFlagPair(t, args, "--proto-redir", "=https")
	if !slices.Contains(args, "-fsSL") {
		t.Fatalf("curl args missing -fsSL: %q", args)
	}
	if args[len(args)-2] != "--" || args[len(args)-1] != wantURL {
		t.Fatalf("curl args must end with -- %q, got %q", wantURL, args[len(args)-2:])
	}
	idx := slices.Index(args, "--proxy-user")
	if idx < 0 || idx+1 >= len(args) {
		t.Fatalf("curl args missing --proxy-user: %q", args)
	}
	cred := args[idx+1]
	user, pass, ok := strings.Cut(cred, ":")
	if !ok || !strings.HasPrefix(user, "vpn-") || len(user) != len("vpn-")+16 || pass != "x" {
		t.Fatalf("unexpected --proxy-user value %q", cred)
	}
	return user
}

func assertFlagPair(t *testing.T, args []string, flag, want string) {
	t.Helper()
	idx := slices.Index(args, flag)
	if idx < 0 || idx+1 >= len(args) {
		t.Fatalf("curl args missing %s %q: %q", flag, want, args)
	}
	if args[idx+1] != want {
		t.Fatalf("curl arg %s = %q, want %q", flag, args[idx+1], want)
	}
}
