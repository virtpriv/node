package host

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"testing"

	"github.com/virtpriv/node/internal/paths"
)

func TestOperatorAccountLookupRefusesUncertainState(t *testing.T) {
	lookupFailure := errors.New("account database unavailable")
	createFailure := errors.New("account creation failed")
	for _, tt := range []struct {
		name      string
		lookupErr error
		runErr    error
		wantErr   error
		creates   int
	}{
		{name: "existing account"},
		{name: "absent account", lookupErr: user.UnknownUserError(paths.AdminUser), creates: 1},
		{name: "unexpected lookup failure", lookupErr: lookupFailure, wantErr: lookupFailure},
		{name: "wrapped lookup failure", lookupErr: fmt.Errorf("lookup: %w", lookupFailure), wantErr: lookupFailure},
		{name: "creation failure", lookupErr: user.UnknownUserError(paths.AdminUser), runErr: createFailure, wantErr: createFailure, creates: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			creates := 0
			err := ensureOperatorAccount(func(name string) (*user.User, error) {
				if name != paths.AdminUser {
					t.Fatalf("looked up a different identity: %q", name)
				}
				return &user.User{Username: paths.AdminUser}, tt.lookupErr
			}, func(name string, args ...string) error {
				creates++
				if name != "adduser" || len(args) == 0 || args[len(args)-1] != paths.AdminUser {
					t.Fatalf("unexpected mutation: %q %v", name, args)
				}
				return tt.runErr
			})
			if !errors.Is(err, tt.wantErr) || creates != tt.creates {
				t.Fatalf("error=%v creation attempts=%d; want error=%v attempts=%d", err, creates, tt.wantErr, tt.creates)
			}
		})
	}
}

func TestEnsureConfigDirGroup(t *testing.T) {
	t.Run("missing dir is a no-op", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "vpn")
		err := ensureConfigDirGroup(missing, paths.AdminUser,
			func(string) (*user.Group, error) { t.Fatal("should not look up group"); return nil, nil },
			func(string, int, int) error { t.Fatal("should not chown"); return nil },
			func(string, os.FileMode) error { t.Fatal("should not chmod"); return nil },
		)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("existing dir gets root:vpn 0750", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "vpn")
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		var gotUID, gotGID int
		var gotMode os.FileMode
		err := ensureConfigDirGroup(dir, paths.AdminUser,
			func(name string) (*user.Group, error) {
				if name != paths.AdminUser {
					t.Fatalf("group %q", name)
				}
				return &user.Group{Name: name, Gid: "1001"}, nil
			},
			func(path string, uid, gid int) error {
				if path != dir {
					t.Fatalf("chown path %q", path)
				}
				gotUID, gotGID = uid, gid
				return nil
			},
			func(path string, mode os.FileMode) error {
				if path != dir {
					t.Fatalf("chmod path %q", path)
				}
				gotMode = mode
				return nil
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		if gotUID != 0 || gotGID != 1001 || gotMode != 0o750 {
			t.Fatalf("got uid=%d gid=%d mode=%04o, want 0:1001 0750", gotUID, gotGID, gotMode)
		}
	})

	t.Run("symlink dir is refused", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "real")
		if err := os.Mkdir(target, 0o750); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "vpn")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		err := ensureConfigDirGroup(link, paths.AdminUser,
			func(string) (*user.Group, error) { return &user.Group{Gid: "1001"}, nil },
			func(string, int, int) error { t.Fatal("should not chown symlink"); return nil },
			func(string, os.FileMode) error { t.Fatal("should not chmod symlink"); return nil },
		)
		if err == nil {
			t.Fatal("symlink accepted")
		}
	})
}
