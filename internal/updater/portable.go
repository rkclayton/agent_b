package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// PortableTarget selects an asset for an installed Unix host or desktop.
// PublicKey is compiled into the application, never read from the feed.
type PortableTarget struct {
	Platform, Arch, Kind, File string
	PublicKey                  ed25519.PublicKey
}

type portableManifest struct {
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	Kind     string `json:"kind"`
	File     string `json:"file"`
	Bytes    int64  `json:"bytes"`
	SHA256   string `json:"sha256"`
}

// PortableProof carries the exact signed manifest across the Linux package
// authorization boundary. The privileged receiver verifies it independently.
type PortableProof struct {
	Manifest  []byte
	Signature []byte
}

func (target PortableTarget) verifyProof(proof PortableProof) (portableManifest, error) {
	var manifest portableManifest
	if len(target.PublicKey) != ed25519.PublicKeySize {
		return manifest, errors.New("the release verification key is unavailable in this build")
	}
	if len(proof.Manifest) > maxMetadata || !ed25519.Verify(target.PublicKey, proof.Manifest, proof.Signature) {
		return manifest, errors.New("release manifest signature is invalid")
	}
	if err := json.Unmarshal(proof.Manifest, &manifest); err != nil {
		return manifest, fmt.Errorf("invalid release manifest: %w", err)
	}
	if !hex40.MatchString(manifest.Commit) || manifest.Platform != target.Platform || manifest.Arch != target.Arch || manifest.Kind != target.Kind || manifest.File != target.File || manifest.Bytes < 1 || !hex64.MatchString(manifest.SHA256) {
		return manifest, errors.New("signed release manifest identity is invalid")
	}
	return manifest, nil
}

// StageAuthorizedPackage authenticates a strictly newer package and copies only
// the signed number of bytes. The caller supplies a private staging file.
func (target PortableTarget) StageAuthorizedPackage(proof PortableProof, current string, out io.Writer, in io.Reader) (version, commit string, err error) {
	manifest, err := target.verifyProof(proof)
	if err != nil {
		return "", "", err
	}
	installed, installedOK := semanticVersion(current)
	release, releaseOK := semanticVersion(manifest.Version)
	if !installedOK || !releaseOK || compareVersion(release, installed) <= 0 {
		return "", "", errors.New("the signed update is not newer than the installed version")
	}
	if err := copyVerifiedPortable(out, in, manifest); err != nil {
		return "", "", err
	}
	return normalizeVersion(manifest.Version), manifest.Commit, nil
}

func (p PortableTarget) manifestName() string {
	return fmt.Sprintf("release-%s-%s-%s.json", p.Platform, p.Arch, p.Kind)
}

func (m *Manager) selectPortable(release *availableRelease, assets []releaseAsset) error {
	target := m.portable
	name := target.manifestName()
	for _, asset := range assets {
		switch asset.Name {
		case name:
			release.ManifestURL = asset.URL
		case name + ".sig":
			release.SignatureURL = asset.URL
		case target.File:
			release.SetupURL = asset.URL
		}
	}
	release.SetupFile = target.File
	if release.ManifestURL == "" || release.SignatureURL == "" || release.SetupURL == "" {
		return errors.New("this release has no signed update for this installation")
	}
	return m.validateAssetURL(release.SignatureURL)
}

func (m *Manager) portableReleaseProof(ctx context.Context, release availableRelease) (portableManifest, PortableProof, error) {
	if len(m.portable.PublicKey) != ed25519.PublicKeySize {
		return portableManifest{}, PortableProof{}, errors.New("the release verification key is unavailable in this build")
	}
	body, err := m.getBounded(ctx, release.ManifestURL, maxMetadata, nil)
	if err != nil {
		return portableManifest{}, PortableProof{}, fmt.Errorf("download signed release manifest: %w", err)
	}
	sig, err := m.getBounded(ctx, release.SignatureURL, ed25519.SignatureSize, nil)
	if err != nil {
		return portableManifest{}, PortableProof{}, fmt.Errorf("download release signature: %w", err)
	}
	proof := PortableProof{Manifest: body, Signature: sig}
	manifest, err := m.portable.verifyProof(proof)
	if err != nil {
		return portableManifest{}, PortableProof{}, err
	}
	if normalizeVersion(manifest.Version) != release.Version {
		return portableManifest{}, PortableProof{}, errors.New("signed release manifest identity is invalid")
	}
	return manifest, proof, nil
}

type PortableAsset struct {
	Path, Version, Commit string
	Proof                 PortableProof
}

func (m *Manager) downloadPortable(ctx context.Context, release availableRelease) (PortableAsset, error) {
	var asset PortableAsset
	m.setStep("verifying", "verifying the release manifest", 0, 0)
	manifest, proof, err := m.portableReleaseProof(ctx, release)
	if err != nil {
		return asset, err
	}
	m.setStep("downloading", "downloading agent_b "+release.Version, 0, manifest.Bytes)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, release.SetupURL, nil)
	if err != nil {
		return asset, err
	}
	response, err := m.client.Do(request)
	if err != nil {
		return asset, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return asset, fmt.Errorf("download update: HTTP %d", response.StatusCode)
	}
	dir := filepath.Join(m.dataRoot, "updates")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return asset, err
	}
	file, err := os.CreateTemp(dir, ".portable-update-")
	if err != nil {
		return asset, err
	}
	ready := false
	defer func() {
		_ = file.Close()
		if !ready {
			_ = os.Remove(file.Name())
		}
	}()
	writer := &portableProgress{writer: file, total: manifest.Bytes, report: func(read int64) {
		m.setStep("downloading", "downloading agent_b "+release.Version, read, manifest.Bytes)
	}}
	if err := copyVerifiedPortable(writer, response.Body, manifest); err != nil {
		return asset, err
	}
	m.setStep("verifying", "verified the download's checksum and signature", manifest.Bytes, manifest.Bytes)
	if err := file.Chmod(0o700); err != nil {
		return asset, err
	}
	if err := file.Sync(); err != nil {
		return asset, err
	}
	if err := file.Close(); err != nil {
		return asset, err
	}
	ready = true
	return PortableAsset{Path: file.Name(), Version: release.Version, Commit: manifest.Commit, Proof: proof}, nil
}

func copyVerifiedPortable(out io.Writer, in io.Reader, manifest portableManifest) error {
	hash := sha256.New()
	count, err := io.CopyN(io.MultiWriter(out, hash), in, manifest.Bytes)
	if err != nil || count != manifest.Bytes {
		return errors.New("update size mismatch")
	}
	if n, err := io.CopyN(io.Discard, in, 1); n != 0 || err != io.EOF {
		return errors.New("update size mismatch")
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), manifest.SHA256) {
		return errors.New("update SHA-256 mismatch")
	}
	return nil
}

type portableProgress struct {
	writer            io.Writer
	read, total, last int64
	report            func(int64)
}

func (p *portableProgress) Write(value []byte) (int, error) {
	n, err := p.writer.Write(value)
	p.read += int64(n)
	if p.read-p.last >= 256<<10 || p.read == p.total {
		p.last = p.read
		p.report(p.read)
	}
	return n, err
}
