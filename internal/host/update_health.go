package host

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/virtpriv/node/internal/monero"
	"github.com/virtpriv/node/internal/update/protocol"
)

// CheckUpdateHealth separates normal startup progress (ready=false, err=nil)
// from a post-update verification failure (err!=nil). Synchronization is normal
// runtime progress and does not block readiness.
func CheckUpdateHealth(c protocol.Component, version string) (bool, error) {
	return checkUpdateHealth(c, version, CheckUpdateProcess, monero.GetInfo)
}

func checkUpdateHealth(
	c protocol.Component,
	version string,
	checkProcess func(protocol.Component) error,
	getInfo func(context.Context) (monero.Info, error),
) (bool, error) {
	if c != protocol.Monero {
		return false, errors.New("unknown component")
	}
	if err := checkProcess(c); err != nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := getInfo(ctx)
	if err != nil {
		return false, nil
	}
	if info.Status != "OK" {
		return false, nil
	}
	if !info.Mainnet || info.NetType != "mainnet" {
		return false, errors.New("monero network identity changed")
	}
	if !moneroRPCVersionMatches(info.Version, version) {
		return false, errors.New("monero RPC version differs from release")
	}
	return true, nil
}

func moneroRPCVersionMatches(got, want string) bool {
	got = strings.TrimPrefix(strings.TrimSpace(got), "v")
	return got == want || got == want+"-release"
}
