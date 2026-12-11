package host

import (
	"errors"
	"fmt"
	"os/user"

	"github.com/virtpriv/node/internal/system"
)

const moneroUser = "monero"

// CreateSystemUser creates a non-login service identity when it is absent.
// Existing identities are left unchanged; callers own lifecycle admission.
func CreateSystemUser(username, home string) error {
	if _, err := user.Lookup(username); err == nil {
		return nil
	} else {
		var unknown user.UnknownUserError
		if !errors.As(err, &unknown) {
			return fmt.Errorf("look up system user %s: %w", username, err)
		}
	}
	return system.RunRoot("adduser",
		"--system", "--group",
		"--home", home,
		"--no-create-home",
		"--shell", "/usr/sbin/nologin",
		username)
}
