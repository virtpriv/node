package host

import (
	"archive/tar"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/virtpriv/node/internal/component"
	"github.com/virtpriv/node/internal/paths"
	"github.com/virtpriv/node/internal/update/files"
	"github.com/virtpriv/node/internal/update/protocol"
)

// UpdateArchive returns the archive filename and the allowlisted member map
// (tar member path -> installed binary name) for c at version.
func UpdateArchive(c component.Component, version string) (string, map[string]string, error) {
	if !component.ValidVersion(c, version) {
		return "", nil, errors.New("invalid component version")
	}
	name := component.ArchiveName(c, version)
	switch c {
	case component.Monero:
		prefix := "monero-x86_64-linux-gnu-v" + version + "/"
		return name, map[string]string{prefix + "monerod": "monerod"}, nil
	}
	return "", nil, errors.New("unsupported component")
}

// ExtractUpdateArchive only copies explicitly selected regular members from a
// .tar.gz or .tar.bz2 archive. Tar paths, symlinks, ownership and permissions
// never select host destinations.
func ExtractUpdateArchive(archive, dest string, members map[string]string) error {
	if err := files.Directory(dest, 0700); err != nil {
		return err
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader
	switch {
	case strings.HasSuffix(archive, ".tar.bz2"):
		r = bzip2.NewReader(f)
	case strings.HasSuffix(archive, ".tar.gz"):
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	default:
		return fmt.Errorf("unsupported archive format %q", filepath.Base(archive))
	}
	tr := tar.NewReader(r)
	seen := map[string]bool{}
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		total += h.Size
		if h.Size < 0 || total > 2<<30 {
			return errors.New("release archive exceeds extraction limit")
		}
		name, wanted := members[h.Name]
		if !wanted {
			continue
		}
		if seen[h.Name] || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > 512<<20 || filepath.Base(name) != name {
			return fmt.Errorf("invalid or duplicate archive member %q", h.Name)
		}
		seen[h.Name] = true
		if err := files.Replace(filepath.Join(dest, name), 0700, func(w io.Writer) error { _, err := io.CopyN(w, tr, h.Size); return err }); err != nil {
			return err
		}
	}
	if len(seen) != len(members) {
		return errors.New("release archive is missing a required file")
	}
	return nil
}

// programDir holds the component programs vpn installs and updates.
const programDir = "/usr/local/bin"

// installPrograms unpacks the programs of a verified component archive and
// places each in /usr/local/bin, the way a managed update does, so that a
// power cut leaves the old program or the whole new one. Archive owners and
// modes are ignored. Each program ends root owned with mode 0755.
func installPrograms(c component.Component, version, workDir string) error {
	archive, members, err := UpdateArchive(c, version)
	if err != nil {
		return err
	}
	staged := filepath.Join(workDir, "bin")
	if err := ExtractUpdateArchive(filepath.Join(workDir, archive), staged, members); err != nil {
		return err
	}
	for _, name := range members {
		if err := files.Copy(filepath.Join(staged, name), filepath.Join(programDir, name), 0755); err != nil {
			return fmt.Errorf("install %s: %w", name, err)
		}
	}
	return nil
}

// StageUpdateComponent obtains c's archive (from the releases folder or Tor),
// verifies its pinned SHA-256, extracts allowlisted binaries into dir/bin, and
// returns each extracted binary's SHA-256 keyed by destination binary name.
func StageUpdateComponent(c protocol.Component, a protocol.Artifact, dir string) (map[string]string, error) {
	return stageUpdateComponent(c, a, paths.ReleasesFolder, dir)
}

func stageUpdateComponent(c protocol.Component, a protocol.Artifact, folder, dir string) (map[string]string, error) {
	if err := files.Directory(dir, 0700); err != nil {
		return nil, err
	}
	archive, members, err := UpdateArchive(c, a.Version)
	if err != nil {
		return nil, err
	}
	// The new release's worker runs this, and update.ValidateBuild already
	// required the plan's versions and hashes to be its pins.
	from, err := TakeArchive(c, a.Version, folder, dir)
	if err != nil {
		return nil, err
	}
	if err := CheckArchive(c, a.Version, a.SHA256, dir, from); err != nil {
		return nil, err
	}
	if err := ExtractUpdateArchive(filepath.Join(dir, archive), filepath.Join(dir, "bin"), members); err != nil {
		return nil, err
	}
	hashes := map[string]string{}
	for _, name := range members {
		hash, err := files.Hash(filepath.Join(dir, "bin", name))
		if err != nil {
			return nil, err
		}
		hashes[name] = hash
	}
	return hashes, nil
}

// UpdateBinaryNames is a closed destination allowlist for managed updates.
func UpdateBinaryNames(c protocol.Component) []string {
	switch c {
	case protocol.Monero:
		return []string{"monerod"}
	}
	return nil
}
