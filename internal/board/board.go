// Package board reads the staging board, the root-written files under
// /var/lib/vpn/state that carry deliberately staged credentials and fixed
// facts to the admin user, with no privileged code on the read path.
package board

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Read reads one staging board file. The error names the file and points at
// vpnd's journal, because a missing board file means a staging step failed
// or was skipped.
func Read(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf(
			"staged fact %s unavailable (%v). A change on the node should "+
				"have staged it. Check: journalctl -t vpnd",
			filepath.Base(path), err)
	}
	return data, nil
}

// ReadString reads a board file as a trimmed string (hostname files and
// passwords are single lines).
func ReadString(path string) (string, error) {
	data, err := Read(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}
