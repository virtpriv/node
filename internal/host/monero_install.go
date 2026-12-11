package host

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/steps"
)

type moneroInstallStep struct {
	name string
	run  func() error
	// noChange marks a step that changes nothing on the node, so its
	// failure is reported as a failure before any change.
	noChange bool
}

type moneroInstallOps struct {
	load          func() (*config.AppConfig, error)
	residue       func() (bool, error)
	prerequisites func() error
	steps         func() ([]moneroInstallStep, string, func() string)
	stagePassword func(string) error
	stageOnion    func(string) error
	save          func(*config.AppConfig) error
}

// InstallMonero owns fresh Monero add-on provisioning and final desired
// publication. Accepted work continues if the terminal disconnects. Neither a
// failed step nor disconnect implies rollback.
func InstallMonero(run func(...steps.Step) error) error {
	if os.Geteuid() != 0 {
		return nothingChanged(errors.New("monero installation requires root"))
	}
	return installMonero(moneroInstallOps{
		load:          config.Load,
		residue:       moneroResiduePresent,
		prerequisites: verifyMoneroInstallPrerequisites,
		steps:         moneroInstallSteps,
		stagePassword: StageMoneroRPCPassword,
		stageOnion:    StageMoneroRPCOnion,
		save:          config.Save,
	}, run)
}

func installMonero(ops moneroInstallOps, run func(...steps.Step) error) error {
	// Every refusal here comes before any change to the node.
	cfg, err := ops.load()
	if err != nil {
		return nothingChanged(fmt.Errorf("read node configuration: %w", err))
	}
	if cfg.MoneroEnabled {
		return nothingChanged(errors.New("the Monero add-on is already enabled"))
	}
	residue, err := ops.residue()
	if err != nil {
		return nothingChanged(err)
	}
	if residue {
		return nothingChanged(errors.New("existing Monero add-on residue found while desired enablement is false, refusing to modify it; retained-state recovery is not supported"))
	}
	if err := ops.prerequisites(); err != nil {
		return nothingChanged(err)
	}

	proposed := *cfg
	proposed.MoneroEnabled = true
	rawSteps, rpcPassword, onionHostname := ops.steps()

	jobSteps := make([]steps.Step, 0, len(rawSteps)+1)
	for _, s := range rawSteps {
		s := s
		jobSteps = append(jobSteps, steps.Step{
			Name: s.name,
			Run: func(context.Context) error {
				if err := s.run(); err != nil {
					err = fmt.Errorf("%s: %w", s.name, err)
					if s.noChange {
						return nothingChanged(err)
					}
					return err
				}
				return nil
			},
		})
	}
	jobSteps = append(jobSteps, steps.Step{
		Name: "Publishing Monero settings",
		Run: func(context.Context) error {
			// Both staged facts must be published before desired enablement
			// is recorded in config.json.
			if err := ops.stagePassword(rpcPassword); err != nil {
				return fmt.Errorf("stage Monero RPC password: %w", err)
			}
			if err := ops.stageOnion(onionHostname()); err != nil {
				return fmt.Errorf("stage Monero onion hostname: %w", err)
			}
			if err := ops.save(&proposed); err != nil {
				return fmt.Errorf("publish Monero setting: %w", err)
			}
			return nil
		},
	})

	return run(jobSteps...)
}

func moneroInstallSteps() ([]moneroInstallStep, string, func() string) {
	passBytes := make([]byte, 16)
	// The pinned Go toolchain fills the buffer or terminates on entropy failure.
	rand.Read(passBytes)
	rpcPassword := hex.EncodeToString(passBytes)

	var workDir, from, onion string
	list := []moneroInstallStep{
		{
			name: "Getting Monero " + component.MoneroVersion,
			run: func() error {
				var err error
				workDir, err = os.MkdirTemp("", "vpn-monero-")
				if err != nil {
					return fmt.Errorf("create work dir: %w", err)
				}
				from, err = TakeArchive(component.Monero,
					component.MoneroVersion, paths.ReleasesFolder, workDir)
				return err
			},
			// The work folder lives in the job service's private /tmp
			// (PrivateTmp=yes), not on the node.
			noChange: true,
		},
		{
			name: "Checking Monero against the pinned hash",
			run: func() error {
				return CheckPinnedArchive(component.Monero, workDir, from)
			},
			noChange: true,
		},
		{
			name: "Installing Monero",
			run: func() error {
				if err := InstallPinnedPrograms(component.Monero, workDir); err != nil {
					return err
				}
				os.RemoveAll(workDir)
				return nil
			},
		},
		{
			name: "Creating Monero account and directories",
			run: func() error {
				if err := CreateSystemUser(moneroUser, paths.MoneroDataDir); err != nil {
					return err
				}
				return createMoneroDirs()
			},
		},
		{
			name: "Writing Monero configuration",
			run: func() error {
				return writeAndVerifyMoneroConfig(rpcPassword)
			},
		},
		{
			name: "Creating Monero service",
			run:  writeMoneroServiceUnits,
		},
		{
			name: "Creating Tor hidden service",
			run: func() error {
				var err error
				onion, err = CreateMoneroRPCOnion()
				if err != nil {
					return err
				}
				return enableMoneroOnionService()
			},
		},
		{
			name: "Starting Monero",
			run:  startMonero,
		},
	}
	return list, rpcPassword, func() string { return onion }
}
