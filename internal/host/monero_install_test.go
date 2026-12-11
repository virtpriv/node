package host

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/virtpriv/node/internal/config"
	"github.com/virtpriv/node/internal/steps"
)

func runStepsImmediate(list ...steps.Step) error {
	for _, s := range list {
		if err := s.Run(context.Background()); err != nil {
			return err
		}
	}
	return nil
}

func TestMoneroRefusesBeforeProvisioning(t *testing.T) {
	failure := errors.New("observation failed")
	for _, cause := range []string{"config", "enabled", "residue", "unknown residue", "prerequisite"} {
		t.Run(cause, func(t *testing.T) {
			cfg := config.Default()
			cfg.MoneroEnabled = cause == "enabled"
			before := *cfg
			ops := moneroInstallOps{
				load: func() (*config.AppConfig, error) {
					if cause == "config" {
						return nil, failure
					}
					return cfg, nil
				},
				residue: func() (bool, error) {
					if cause == "enabled" {
						t.Fatal("enabled installation reached fresh admission")
					}
					if cause == "unknown residue" {
						return false, failure
					}
					return cause == "residue", nil
				},
				prerequisites: func() error {
					if cause != "prerequisite" {
						t.Fatal("refused state reached prerequisite work")
					}
					return failure
				},
				steps: func() ([]moneroInstallStep, string, func() string) {
					t.Fatal("refused state reached provisioning")
					return nil, "", nil
				},
			}
			err := installMonero(ops, func(...steps.Step) error {
				t.Fatal("refusal ran steps")
				return nil
			})
			if err == nil || !reflect.DeepEqual(*cfg, before) {
				t.Fatalf("refusal changed configuration or succeeded: %v", err)
			}
			if !errors.Is(err, ErrNothingChanged) {
				t.Fatalf("a refusal before any change is not marked as one: %v", err)
			}
			if cause != "enabled" && cause != "residue" && !errors.Is(err, failure) {
				t.Fatalf("observation failure lost: %v", err)
			}
		})
	}
}

func TestMoneroPublishesOnlyAfterProvisioningAndStaging(t *testing.T) {
	failure := errors.New("injected operation failure")
	const password = "private-generated-rpc-password"
	onion := strings.Repeat("a", 56) + ".onion"

	for _, failAt := range []string{"first step", "second step", "password staging", "onion staging", "save", ""} {
		t.Run(failAt, func(t *testing.T) {
			cfg := config.Default()
			before := *cfg
			var applied []string
			published := false
			apply := func(name string) error {
				if name == failAt {
					return failure
				}
				applied = append(applied, name)
				return nil
			}
			ops := moneroInstallOps{
				load:          func() (*config.AppConfig, error) { return cfg, nil },
				residue:       func() (bool, error) { return false, nil },
				prerequisites: func() error { return nil },
				steps: func() ([]moneroInstallStep, string, func() string) {
					return []moneroInstallStep{
						{name: "first step", run: func() error { return apply("first step") }, noChange: true},
						{name: "second step", run: func() error { return apply("second step") }},
					}, password, func() string { return onion }
				},
				stagePassword: func(got string) error {
					if got != password || !slices.Equal(applied, []string{"first step", "second step"}) {
						t.Fatal("password staging lost its secret or order")
					}
					return apply("password staging")
				},
				stageOnion: func(got string) error {
					if got != onion || !slices.Contains(applied, "password staging") {
						t.Fatal("onion staging lost its hostname or order")
					}
					return apply("onion staging")
				},
				save: func(proposed *config.AppConfig) error {
					if !slices.Equal(applied, []string{"first step", "second step", "password staging", "onion staging"}) {
						t.Fatal("desired setting published before staging")
					}
					want := before
					want.MoneroEnabled = true
					if !reflect.DeepEqual(*proposed, want) {
						t.Fatal("publication changed unrelated authoritative settings")
					}
					if failAt == "save" {
						return failure
					}
					published = true
					return nil
				},
			}
			err := installMonero(ops, runStepsImmediate)
			if (failAt == "") != published || (err != nil) != (failAt != "") {
				t.Fatalf("publication=%v error=%v", published, err)
			}
			if err != nil && (!errors.Is(err, failure) || strings.Contains(err.Error(), password)) {
				t.Fatal("failure lost its cause or exposed the password")
			}
			if errors.Is(err, ErrNothingChanged) != (failAt == "first step") {
				t.Fatalf("only a failure before any change may say nothing changed: %v", err)
			}
			if !reflect.DeepEqual(*cfg, before) {
				t.Fatal("operation changed the loaded snapshot before durable publication")
			}
		})
	}
}

// Only steps before anything is installed may say that nothing changed.
func TestMoneroMarksOnlyStepsBeforeInstalling(t *testing.T) {
	list, _, _ := moneroInstallSteps()
	installing := false
	for _, step := range list {
		installing = installing || step.name == "Installing Monero"
		if installing && step.noChange {
			t.Fatalf("%q changes the node but is marked as changing nothing", step.name)
		}
	}
	if !installing {
		t.Fatal("the install step was not found")
	}
}

func TestMoneroConfigSelfVerify(t *testing.T) {
	rendered := renderMoneroConfig("secretpass")
	if err := verifyMoneroConfigContent(rendered); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	if err := verifyMoneroConfigContent(strings.Replace(rendered, "proxy=127.0.0.1:9050", "", 1)); err == nil {
		t.Fatal("accepted config without Tor proxy")
	}
	if err := verifyMoneroConfigContent(rendered + "\nproxy-allow-dns-leaks=1\n"); err == nil {
		t.Fatal("accepted config with proxy-allow-dns-leaks")
	}
}

func TestMoneroPrerequisitesCheckFreeSpaceAndTor(t *testing.T) {
	origBin, origEn, origAct, origFree := torBinaryPresentForMonero, torServiceEnabledForMonero, torServiceActiveForMonero, readVarLibFreeBytes
	t.Cleanup(func() {
		torBinaryPresentForMonero = origBin
		torServiceEnabledForMonero = origEn
		torServiceActiveForMonero = origAct
		readVarLibFreeBytes = origFree
	})

	torBinaryPresentForMonero = func() bool { return true }
	torServiceEnabledForMonero = func() bool { return true }
	torServiceActiveForMonero = func() bool { return true }
	readVarLibFreeBytes = func() (uint64, error) { return MoneroMinFreeBytes, nil }

	if err := verifyMoneroInstallPrerequisites(); err != nil {
		t.Fatalf("healthy prerequisites refused: %v", err)
	}

	readVarLibFreeBytes = func() (uint64, error) { return MoneroMinFreeBytes - 1, nil }
	if err := verifyMoneroInstallPrerequisites(); err == nil || !strings.Contains(err.Error(), "150 GiB") {
		t.Fatalf("low free space error = %v, want 150 GiB message", err)
	}

	readVarLibFreeBytes = func() (uint64, error) { return MoneroMinFreeBytes, nil }
	torServiceActiveForMonero = func() bool { return false }
	if err := verifyMoneroInstallPrerequisites(); err == nil {
		t.Fatal("inactive Tor accepted")
	}
}
