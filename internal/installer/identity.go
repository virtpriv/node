// internal/installer/identity.go

package installer

// Installer owns confirmed decisions.
// Host owns account creation, password application and login-shell writes.

import (
	"fmt"

	"github.com/virtpriv/node/internal/host"
	"github.com/virtpriv/node/internal/loginpassword"
)

// ── Applying the decisions ───────────────────────────────

// InstallDecisions carries the owner's password into the engine steps. It is
// collected before the steps run (typed on the password screen, or read from
// --password-file in unattended mode) and read by step closures at execution.
type InstallDecisions struct {
	// Password is validated using the initial login-password policy.
	Password loginpassword.Password
}

// applyIdentityAccess coordinates access provisioning.
func applyIdentityAccess(dec *InstallDecisions) error {
	return provisionIdentityAccess(dec, identityAccessOps{
		create:     host.CreateOperatorAccount,
		password:   host.SetLoginPassword,
		sudo:       host.ConfigureOperatorSudo,
		autoLaunch: host.ConfigureOperatorAutoLaunch,
	})
}

// Keep password application ahead of sudo and shell setup. A failed password
// operation must never reach the sudo grant.
type identityAccessOps struct {
	create           func() error
	password         func(loginpassword.Password) error
	sudo, autoLaunch func() error
}

func provisionIdentityAccess(dec *InstallDecisions, ops identityAccessOps) error {
	if err := ops.create(); err != nil {
		return err
	}
	if err := ops.password(dec.Password); err != nil {
		return fmt.Errorf("set owner password: %w", err)
	}
	if err := ops.sudo(); err != nil {
		return err
	}
	return ops.autoLaunch()
}
