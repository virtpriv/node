// Package protocol defines the signed, versioned managed-release contract.
// It contains no host execution or caller-selected commands and paths.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"

	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/release"
)

// Protocol is 2 since a plan stopped naming Bitcoin Core, LND and Syncthing.
// A plan with the number 1 is for a Bitcoin and Lightning node.
const Protocol = 2

type Component = component.Component

const (
	Monero Component = component.Monero
)

var Components = []Component{Monero}

// Versions is an exact tested combination, not independently combinable ranges.
// Monero is empty when the optional add-on is not installed.
type Versions struct {
	VPN    string `json:"vpn"`
	Monero string `json:"monero,omitempty"`
}

func (v Versions) Get(c Component) string {
	switch c {
	case Monero:
		return v.Monero
	}
	return ""
}

// Artifact hashes bind upstream archives to the maintainer's tested bytes,
// whose signatures the maintainer checked at the bump. The node checks each
// archive against its hash before any service is stopped.
type Artifact struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type Manifest struct {
	Protocol       int        `json:"protocol"`
	Version        string     `json:"version"`
	Platform       string     `json:"platform"`
	Summary        string     `json:"summary"`
	MinimumFreeMiB int64      `json:"minimum_free_mib"`
	Sources        []Versions `json:"sources"`
	Monero         Artifact   `json:"monero"`
	// HostSteps names changes to the machine that the release's worker makes.
	// Both release authoring and the target worker refuse any step ID the
	// worker does not explicitly implement.
	HostSteps    []string    `json:"host_steps"`
	HostServices []Component `json:"host_services,omitempty"`
	// RecoveryFrom identifies exact failed VPN archive digests. A corrective
	// release must explicitly acknowledge the interrupted release as well as
	// the observed source in Sources.
	RecoveryFrom []string `json:"recovery_from,omitempty"`
	// Bridge optionally names one earlier release. A node this plan does not
	// admit is told to install that release first.
	Bridge string `json:"bridge,omitempty"`
}

func (m Manifest) Artifact(c Component) Artifact {
	switch c {
	case Monero:
		return m.Monero
	}
	return Artifact{}
}

var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var hostStep = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
var safeVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]{0,31}$`)

func ValidDigest(s string) bool { return digest.MatchString(s) }

func ValidVersion(c Component, s string) bool {
	return component.ValidVersion(c, s)
}

// SafeVersion accepts a version in a format this build may not know. Such text
// is only shown, stored and compared for equality, so it must be short and
// free of control and path characters.
func SafeVersion(s string) bool { return safeVersion.MatchString(s) }

func Decode(data []byte) (Manifest, error) {
	var m Manifest
	if len(data) > 32<<10 {
		return m, errors.New("release plan exceeds 32 KiB")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return m, errors.New("release plan has trailing content")
	}
	return m, m.Validate()
}

// Validate is the full check used by release authoring and by the worker.
func (m Manifest) Validate() error { return m.validate(true) }

// validate with strict false is the installed side's check. It accepts service
// names and component version formats added by later releases: the installed
// side only shows and compares versions, and the newer worker checks every
// name and format it acts on.
func (m Manifest) validate(strict bool) error {
	accepted := func(c Component, s string) bool {
		if strict {
			return ValidVersion(c, s)
		}
		return SafeVersion(s)
	}
	if m.Protocol != Protocol || m.Platform != "debian-13-amd64" || !release.ValidVersion(m.Version) {
		return errors.New("unsupported release protocol, platform or version")
	}
	if len(m.Summary) == 0 || len(m.Summary) > 500 {
		return errors.New("release summary must contain 1 to 500 bytes")
	}
	if m.MinimumFreeMiB < 1024 || m.MinimumFreeMiB > 1<<30 {
		return errors.New("release must declare at least 1024 MiB of free space")
	}
	for _, r := range m.Summary {
		if r < 32 || r == 127 {
			return errors.New("release summary contains control characters")
		}
	}
	if len(m.Sources) == 0 || len(m.Sources) > 64 {
		return errors.New("release needs explicit tested sources")
	}
	for _, c := range Components {
		a := m.Artifact(c)
		if !accepted(c, a.Version) || !ValidDigest(a.SHA256) {
			return fmt.Errorf("invalid %s artifact", c)
		}
	}
	for _, v := range m.Sources {
		if newer, err := release.Newer(v.VPN, m.Version); err != nil || !newer {
			return errors.New("target VPN must be newer than every supported source")
		}
		for _, c := range Components {
			if c == Monero && v.Monero == "" {
				continue
			}
			from, to := v.Get(c), m.Artifact(c).Version
			// Order is only defined between two versions in a known format.
			// The strict check has required that format of both by here.
			if !accepted(c, from) || (ValidVersion(c, from) && ValidVersion(c, to) && component.Compare(to, from) < 0) {
				return fmt.Errorf("unsupported source or downgrade for %s", c)
			}
		}
	}
	seen := map[string]bool{}
	for _, step := range m.HostSteps {
		if !hostStep.MatchString(step) || seen[step] {
			return fmt.Errorf("invalid or duplicate host step %q", step)
		}
		seen[step] = true
	}
	for _, h := range m.RecoveryFrom {
		if !ValidDigest(h) {
			return errors.New("invalid recovery release digest")
		}
	}
	for _, c := range m.HostServices {
		if strict && !slices.Contains(Components, c) {
			return errors.New("unknown host-step service")
		}
	}
	if m.Bridge != "" {
		older, err := release.Newer(m.Bridge, m.Version)
		if err != nil || !older || (release.IsStable(m.Version) && !release.IsStable(m.Bridge)) {
			return errors.New("bridge must be an earlier release, and a stable one for a stable release")
		}
	}
	return nil
}

// Admission is how the installed side reads a signed plan. It stays in
// service for later releases, so it ignores fields it does not know. The
// target worker reads the same plan in full with Decode. Admission returns
// either a plan that admits this node, or the release to install first.
func Admission(data []byte, selected, current string, source Versions, failed string) (Manifest, string, error) {
	var m Manifest
	if len(data) > 32<<10 {
		return m, "", errors.New("release plan exceeds 32 KiB")
	}
	// These three fields keep their meaning in every protocol, so a plan the
	// installed side cannot otherwise read can still name its bridge.
	var head struct {
		Protocol int    `json:"protocol"`
		Version  string `json:"version"`
		Bridge   string `json:"bridge"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := d.Decode(&head); err != nil {
		return m, "", err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return m, "", errors.New("release plan has trailing content")
	}
	if head.Version != selected {
		return m, "", errors.New("signed plan version differs from selected release")
	}
	// A failed update needs its repair release, never a detour.
	bridge := func() string {
		if failed != "" {
			return ""
		}
		if newer, err := release.Newer(current, head.Bridge); err != nil || !newer {
			return ""
		}
		if older, err := release.Newer(head.Bridge, head.Version); err != nil || !older {
			return ""
		}
		if release.IsStable(head.Version) && !release.IsStable(head.Bridge) {
			return ""
		}
		return head.Bridge
	}
	if head.Protocol != Protocol {
		if first := bridge(); first != "" {
			return m, first, nil
		}
		if head.Protocol < Protocol {
			return m, "", errors.New("this release was made for an older VPN and cannot update this node")
		}
		return m, "", errors.New("this release needs a newer VPN first, see its release notes")
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, "", err
	}
	if err := m.validate(false); err != nil {
		return m, "", err
	}
	if !slices.Contains(m.Sources, source) {
		if first := bridge(); first != "" {
			return m, first, nil
		}
	}
	return m, "", m.admit(source, failed)
}

// Admit reports whether a valid plan has a tested way from source, and from
// the failed release when an update is unfinished.
func (m Manifest) Admit(source Versions, failedRelease string) error {
	if err := m.Validate(); err != nil {
		return err
	}
	return m.admit(source, failedRelease)
}

// AdmitInstalled is Admit for a plan the installed side read with Admission.
func (m Manifest) AdmitInstalled(source Versions, failedRelease string) error {
	if err := m.validate(false); err != nil {
		return err
	}
	return m.admit(source, failedRelease)
}

func (m Manifest) admit(source Versions, failedRelease string) error {
	if !slices.Contains(m.Sources, source) {
		return errors.New("this installed version has no tested transition in this release")
	}
	if failedRelease != "" && !slices.Contains(m.RecoveryFrom, failedRelease) {
		return errors.New("this release cannot repair the unfinished update, select Retry first")
	}
	return nil
}

// Target returns the expected versions after installing m from source.
// An absent optional add-on stays absent.
func (m Manifest) Target(source Versions) Versions {
	v := Versions{VPN: m.Version}
	if source.Monero != "" {
		v.Monero = m.Monero.Version
	}
	return v
}

// Affected returns the installed components that this release must stop,
// update or restart. An absent add-on is never enabled or affected.
func (m Manifest) Affected(source Versions) []Component {
	var out []Component
	if source.Monero != "" && (source.Monero != m.Monero.Version || slices.Contains(m.HostServices, Monero)) {
		out = append(out, Monero)
	}
	return out
}
