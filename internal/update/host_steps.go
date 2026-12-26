package update

import (
	"fmt"
	"slices"

	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/update/protocol"
)

// hostStepSpec defines one explicitly implemented host migration that a signed
// update plan may invoke by ID in host_steps.
//
// Host steps must be repeat-safe (idempotent across crashes, reboots, and
// Retries) and preserve intentional vpn-managed host state (such as observed
// SSH ports, the SSH password toggle, apt components, and Monero credentials).
// A step that mutates a managed service's unit or configuration lists that
// service in services so ValidateBuild requires it in manifest.HostServices.
type hostStepSpec struct {
	id       string
	title    string
	services []protocol.Component
	// check is an optional read-only precondition run during "Check the node"
	// before host changes begin, so a refusal leaves Cancel available.
	check func() error
	// run performs the idempotent host change and verifies its postcondition.
	run func() error
}

// hostSteps holds every host step implemented by this release's worker.
// Retire entries once no admitted source release still needs them; cmd/release
// and the worker both refuse plans that name an unknown step.
var hostSteps = map[string]hostStepSpec{
	"fail2ban-ssh-normal-mode": {
		id:    "fail2ban-ssh-normal-mode",
		title: "Update fail2ban SSH settings",
		check: func() error {
			_, err := host.ObserveInitialSSHState()
			return err
		},
		run: host.MigrateFail2banNormalMode,
	},
	"ufw-to-nftables": {
		id:    "ufw-to-nftables",
		title: "Switch firewall from UFW to nftables",
		check: host.CheckUFWToNFTablesMigration,
		run:   host.MigrateUFWToNFTables,
	},
}

func hostStepKey(id string) string { return "host-step:" + id }

func validateHostSteps(m protocol.Manifest) error {
	return validateHostStepsWith(m, hostSteps)
}

func validateHostStepsWith(m protocol.Manifest, registry map[string]hostStepSpec) error {
	for _, id := range m.HostSteps {
		spec, ok := registry[id]
		if !ok {
			return fmt.Errorf("this worker does not implement host step %q", id)
		}
		for _, svc := range spec.services {
			if !slices.Contains(m.HostServices, svc) {
				return fmt.Errorf("host step %q requires %q in host_services", id, svc)
			}
		}
	}
	return nil
}

func hostStepTitle(id string) string {
	return hostStepTitleWith(id, hostSteps)
}

func hostStepTitleWith(id string, registry map[string]hostStepSpec) string {
	if spec, ok := registry[id]; ok && spec.title != "" {
		return spec.title
	}
	return "Apply host change " + id
}

func checkHostSteps(steps []string, registry map[string]hostStepSpec) error {
	for _, id := range steps {
		spec, ok := registry[id]
		if !ok {
			return fmt.Errorf("this worker does not implement host step %q", id)
		}
		if spec.check != nil {
			if err := spec.check(); err != nil {
				return fmt.Errorf("host step %s: %w", id, err)
			}
		}
	}
	return nil
}

func runHostStep(id string, registry map[string]hostStepSpec) error {
	spec, ok := registry[id]
	if !ok {
		return fmt.Errorf("this worker does not implement host step %q", id)
	}
	if err := spec.run(); err != nil {
		return fmt.Errorf("host step %s: %w", id, err)
	}
	return nil
}
