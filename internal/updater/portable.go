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

func (m *Manager) verifiedPortableManifest(ctx context.Context, release availableRelease) (portableManifest, error) {
	var manifest portableManifest
	target := m.portable
	if len(target.PublicKey) != ed25519.PublicKeySize {
		return manifest, errors.New("the release verification key is unavailable in this build")
	}
	body, err := m.getBounded(ctx, release.ManifestURL, maxMetadata, nil)
	if err != nil {
		return manifest, fmt.Errorf("download signed release manifest: %w", err)
	}
	sig, err := m.getBounded(ctx, release.SignatureURL, ed25519.SignatureSize, nil)
	if err != nil {
		return manifest, fmt.Errorf("download release signature: %w", err)
	}
	if !ed25519.Verify(target.PublicKey, body, sig) {
		return manifest, errors.New("release manifest signature is invalid")
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return manifest, fmt.Errorf("invalid release manifest: %w", err)
	}
	if normalizeVersion(manifest.Version) != release.Version || !hex40.MatchString(manifest.Commit) || manifest.Platform != target.Platform || manifest.Arch != target.Arch || manifest.Kind != target.Kind || manifest.File != target.File || manifest.Bytes < 1 || !hex64.MatchString(manifest.SHA256) {
		return manifest, errors.New("signed release manifest identity is invalid")
	}
	return manifest, nil
}

type PortableAsset struct {
	Path, Version, Commit string
}

func (m *Manager) downloadPortable(ctx context.Context, release availableRelease) (PortableAsset, error) {
	var asset PortableAsset
	m.setStep("verifying", "verifying the release manifest", 0, 0)
	manifest, err := m.verifiedPortableManifest(ctx, release)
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
	dir := filepath.Join(m.dataRoot, "updates", release.Version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return asset, err
	}
	file, err := os.CreateTemp(dir, ".portable-update-")
	if err != nil {
		return asset, err
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	hash := sha256.New()
	writer := &portableProgress{writer: io.MultiWriter(file, hash), total: manifest.Bytes, report: func(read int64) {
		m.setStep("downloading", "downloading agent_b "+release.Version, read, manifest.Bytes)
	}}
	// Copy exactly the signed byte count and prove that the response ends there.
	count, err := io.CopyN(writer, response.Body, manifest.Bytes)
	if err != nil || count != manifest.Bytes {
		return asset, errors.New("update size mismatch")
	}
	if n, err := io.CopyN(io.Discard, response.Body, 1); n != 0 || err != io.EOF {
		return asset, errors.New("update size mismatch")
	}
	m.setStep("verifying", "verifying the download's checksum and signature", count, manifest.Bytes)
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), manifest.SHA256) {
		return asset, errors.New("update SHA-256 mismatch")
	}
	if err := file.Chmod(0o700); err != nil {
		return asset, err
	}
	if err := file.Sync(); err != nil {
		return asset, err
	}
	if err := file.Close(); err != nil {
		return asset, err
	}
	final := filepath.Join(dir, filepath.Base(m.portable.File))
	if err := os.Rename(file.Name(), final); err != nil {
		return asset, err
	}
	return PortableAsset{Path: final, Version: release.Version, Commit: manifest.Commit}, nil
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
