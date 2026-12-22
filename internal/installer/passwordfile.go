// internal/installer/passwordfile.go

package installer

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/virtpriv/node/internal/loginpassword"
)

const maxPasswordFileBytes = 4 << 10

// readPasswordFile reads and validates the owner login password for
// `vpn install --unattended --password-file <path|->`. At most one trailing
// newline is stripped so normal text files work while multi-line input is
// rejected by loginpassword.New.
func readPasswordFile(path string, stdin io.Reader) (loginpassword.Password, error) {
	if path == "" {
		return loginpassword.Password{}, errors.New("--unattended requires --password-file <path|->")
	}
	var raw []byte
	var err error
	if path == "-" {
		if stdin == nil {
			return loginpassword.Password{}, errors.New("read password from stdin: input unavailable")
		}
		raw, err = readBoundedPassword(stdin)
		if err != nil {
			return loginpassword.Password{}, fmt.Errorf("read password from stdin: %w", err)
		}
	} else {
		f, openErr := os.Open(path)
		if openErr != nil {
			return loginpassword.Password{}, fmt.Errorf("open password file %s: %w", path, openErr)
		}
		defer f.Close()
		info, statErr := f.Stat()
		if statErr != nil {
			return loginpassword.Password{}, fmt.Errorf("inspect password file %s: %w", path, statErr)
		}
		if info.IsDir() {
			return loginpassword.Password{}, fmt.Errorf("password file %s is a directory", path)
		}
		raw, err = readBoundedPassword(f)
		if err != nil {
			return loginpassword.Password{}, fmt.Errorf("read password file %s: %w", path, err)
		}
	}
	// Strip at most one trailing LF (matching TUI paste handling); a second LF
	// or embedded NUL is rejected by loginpassword.New.
	text := strings.TrimSuffix(string(raw), "\n")
	pw, err := loginpassword.New(text)
	if err != nil {
		return loginpassword.Password{}, fmt.Errorf("invalid password in %s: %w", passwordSourceLabel(path), err)
	}
	return pw, nil
}

func readBoundedPassword(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxPasswordFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPasswordFileBytes {
		return nil, fmt.Errorf("exceeds %d bytes", maxPasswordFileBytes)
	}
	return data, nil
}

func passwordSourceLabel(path string) string {
	if path == "-" {
		return "stdin"
	}
	return path
}
