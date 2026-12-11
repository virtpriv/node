package host

import (
	"bufio"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
)

func TestValidV3OnionHostname(t *testing.T) {
	valid := strings.Repeat("a", 56) + ".onion"
	if !ValidV3OnionHostname(valid) {
		t.Fatalf("rejected valid hostname %q", valid)
	}
	for _, bad := range []string{
		"",
		"short.onion",
		strings.Repeat("A", 56) + ".onion",
		strings.Repeat("0", 56) + ".onion",
		strings.Repeat("a", 56),
	} {
		if ValidV3OnionHostname(bad) {
			t.Errorf("accepted malformed hostname %q", bad)
		}
	}
}

func TestTorControlAddAndDetachedOnions(t *testing.T) {
	wantID := strings.Repeat("a", 56)
	wantKey := "ED25519-V3:dGVzdGtleQ=="
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		sr := bufio.NewReader(server)
		line, _ := sr.ReadString('\n')
		if !strings.HasPrefix(line, "AUTHENTICATE ") {
			fmt.Fprint(server, "515 Bad auth\r\n")
			return
		}
		fmt.Fprint(server, "250 OK\r\n")

		line, _ = sr.ReadString('\n')
		if strings.TrimSpace(line) != "ADD_ONION NEW:ED25519-V3 Flags=Detach Port=18089,127.0.0.1:18089" {
			fmt.Fprintf(server, "512 Unexpected %s\r\n", strings.TrimSpace(line))
			return
		}
		fmt.Fprintf(server, "250-ServiceID=%s\r\n250-PrivateKey=%s\r\n250 OK\r\n", wantID, wantKey)

		line, _ = sr.ReadString('\n')
		if strings.TrimSpace(line) != "GETINFO onions/detached" {
			fmt.Fprintf(server, "512 Unexpected %s\r\n", strings.TrimSpace(line))
			return
		}
		fmt.Fprintf(server, "250+onions/detached=\r\n%s\r\n.\r\n250 OK\r\n", wantID)
	}()

	cr := bufio.NewReader(client)
	if err := torAuthenticate(client, cr, []byte{0x01, 0x02}); err != nil {
		t.Fatalf("auth: %v", err)
	}
	id, key, err := torAddOnion(client, cr, "NEW:ED25519-V3", 18089)
	if err != nil || id != wantID || key != wantKey {
		t.Fatalf("add onion: got (%q, %q, %v)", id, key, err)
	}
	ids, err := torDetachedOnions(client, cr)
	if err != nil || !slices.Equal(ids, []string{wantID}) {
		t.Fatalf("detached onions: got (%v, %v)", ids, err)
	}
}
