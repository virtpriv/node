package host

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/monero"
	"github.com/virtpriv/node/internal/update/protocol"
)

func TestCheckUpdateHealth(t *testing.T) {
	okProcess := func(protocol.Component) error { return nil }
	healthy := monero.Info{Mainnet: true, NetType: "mainnet", Status: "OK", Version: "0.18.5.5-release"}

	for _, tc := range []struct {
		name    string
		c       protocol.Component
		version string
		procErr error
		info    monero.Info
		infoErr error
		ready   bool
		wantErr string
	}{
		{name: "unknown component", c: "other", version: "0.18.5.5", wantErr: "unknown component"},
		{name: "process starting", c: protocol.Monero, version: "0.18.5.5", procErr: ErrUpdateServiceNotActive},
		{name: "RPC not open yet", c: protocol.Monero, version: "0.18.5.5", infoErr: errors.New("connection refused")},
		{name: "RPC status not OK", c: protocol.Monero, version: "0.18.5.5", info: monero.Info{Mainnet: true, NetType: "mainnet", Status: "BUSY", Version: "0.18.5.5-release"}},
		{name: "mainnet false", c: protocol.Monero, version: "0.18.5.5", info: monero.Info{Mainnet: false, NetType: "mainnet", Status: "OK", Version: "0.18.5.5-release"}, wantErr: "network identity changed"},
		{name: "wrong nettype", c: protocol.Monero, version: "0.18.5.5", info: monero.Info{Mainnet: true, NetType: "stagenet", Status: "OK", Version: "0.18.5.5-release"}, wantErr: "network identity changed"},
		{name: "wrong RPC version", c: protocol.Monero, version: "0.18.5.5", info: monero.Info{Mainnet: true, NetType: "mainnet", Status: "OK", Version: "0.18.5.4-release"}, wantErr: "RPC version differs"},
		{name: "ready with -release suffix", c: protocol.Monero, version: "0.18.5.5", info: healthy, ready: true},
		{name: "ready without -release suffix", c: protocol.Monero, version: "0.18.5.5", info: monero.Info{Mainnet: true, NetType: "mainnet", Status: "OK", Version: "0.18.5.5"}, ready: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := okProcess
			if tc.procErr != nil {
				proc = func(protocol.Component) error { return tc.procErr }
			}
			ready, err := checkUpdateHealth(tc.c, tc.version, proc, func(context.Context) (monero.Info, error) {
				return tc.info, tc.infoErr
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || ready {
					t.Fatalf("got (ready=%v, err=%v), want err containing %q", ready, err, tc.wantErr)
				}
				return
			}
			if err != nil || ready != tc.ready {
				t.Fatalf("got (ready=%v, err=%v), want (ready=%v, nil)", ready, err, tc.ready)
			}
		})
	}
}
