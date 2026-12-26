// Package manifest records source details, inventory, and artefact checksums.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/staging"
)

type Document struct {
	ManifestVersion int               `json:"manifest_version"`
	FrontendVersion string            `json:"frontend_version"`
	SchemaVersion   int               `json:"schema_version"`
	BuiltAt         time.Time         `json:"built_at"`
	Backend         Backend           `json:"backend"`
	Alpine          alpine.Resolution `json:"alpine"`
	Effective       config.Summary    `json:"effective"`
	ConfigSHA256    string            `json:"config_sha256"`
	ConfigFiles     []string          `json:"config_files"`
	ConfigOverrides []string          `json:"config_overrides,omitempty"`
	Inputs          []staging.Input   `json:"inputs"`
	Packages        []string          `json:"packages"`
	Guest           Guest             `json:"guest"`
	Image           Image             `json:"image"`
	Checks          []string          `json:"checks"`
	BootTested      bool              `json:"boot_tested"`
}
type Guest struct {
	KernelRelease string `json:"kernel_release"`
	RootUUID      string `json:"root_uuid"`
}

// Backend records the image backend and the upstream alpine-make-vm-image
// revision it follows.
type Backend struct {
	Name            string    `json:"name"`
	Isolation       string    `json:"isolation"`
	Reference       Reference `json:"reference"`
	APKToolsVersion string    `json:"apk_tools_version"`
	APKToolsSHA256  string    `json:"apk_tools_sha256"`
	TrustMaterialID string    `json:"trust_material_id"`
}

// Reference identifies the vendored alpine-make-vm-image script.
type Reference struct {
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	Commit     string `json:"commit"`
	SHA256     string `json:"sha256"`
}
type Image struct {
	File          string `json:"file"`
	Format        string `json:"format"`
	VirtualSize   uint64 `json:"virtual_size"`
	AllocatedSize int64  `json:"allocated_size"`
	SHA256        string `json:"sha256"`
	// SecureBootCertificate (PEM) verifies the image's UKI: the certificate
	// to enrol in the firmware.
	SecureBootCertificate string `json:"secure_boot_certificate,omitempty"`
}

func New(frontend string, cfg *config.Config, res alpine.Resolution, inputs []staging.Input, packages []string, guest Guest, imagePath string, backend Backend) (*Document, error) {
	if cfg.SourceSHA256 == "" {
		return nil, errors.New("configuration digest is missing")
	}
	if inputs == nil {
		inputs = []staging.Input{}
	}
	imageHash, err := hashFile(imagePath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(imagePath)
	if err != nil {
		return nil, err
	}
	allocated := info.Size()
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		allocated = stat.Blocks * 512
	}
	var virtual uint64
	if cfg.HasDisk() {
		if virtual, err = config.ParseSize(cfg.Image.Size); err != nil {
			return nil, err
		}
	}
	return &Document{ManifestVersion: 2, FrontendVersion: frontend, SchemaVersion: cfg.SchemaVersion, BuiltAt: time.Now().UTC(), Backend: backend, Alpine: res, Effective: cfg.Summary(), ConfigSHA256: cfg.SourceSHA256, ConfigFiles: cfg.SourceFiles, ConfigOverrides: cfg.Overrides, Inputs: inputs, Packages: packages, Guest: guest, Image: Image{File: filepath.Base(imagePath), Format: cfg.Image.Format, VirtualSize: virtual, AllocatedSize: allocated, SHA256: imageHash}, Checks: []string{"backend completed", "guest report parsed", "requested packages present", "image exists and is non-empty", "checksums generated"}, BootTested: false}, nil
}

// ReadGuestReport reads the guest's report. An image with a kernel must
// report its release, and one with a disk its root UUID; a container image
// has neither.
func ReadGuestReport(path string, kernel, disk bool) (Guest, error) {
	data, err := readGuestFile(path, 64<<10)
	if err != nil {
		return Guest{}, err
	}
	var report Guest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		return Guest{}, fmt.Errorf("decode guest report: %w", err)
	}
	valid := func(value string) bool {
		return value != "" && !strings.ContainsAny(value, "\x00\r\n\t \"\\")
	}
	if kernel && !valid(report.KernelRelease) || disk && !valid(report.RootUUID) {
		return Guest{}, errors.New("guest report contains invalid kernel release or root UUID")
	}
	return report, nil
}

func Write(dir string, doc *Document) error {
	path := filepath.Join(dir, "manifest.json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	names := []string{doc.Image.File, "manifest.json"}
	if _, err := os.Stat(filepath.Join(dir, backend.SBOMFile)); err == nil {
		names = append(names, backend.SBOMFile)
	}
	return WriteChecksums(dir, names)
}

func WriteChecksums(dir string, names []string) error {
	sort.Strings(names)
	f, err := os.OpenFile(filepath.Join(dir, "SHA256SUMS"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	for _, name := range names {
		sum, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			_ = f.Close()
			return err
		}
		if _, err := fmt.Fprintf(f, "%s  %s\n", sum, name); err != nil {
			_ = f.Close()
			return err
		}
	}
	return f.Close()
}
func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func ReadPackages(path string) ([]string, error) {
	b, err := readGuestFile(path, 1<<20)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range strings.Split(string(b), "\n") {
		if s != "" {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out, nil
}

// readGuestFile reads a file the guest wrote: a regular file, not followed
// through a symlink, opened without blocking (a FIFO), at most limit bytes.
func readGuestFile(path string, limit int64) ([]byte, error) {
	if info, err := os.Lstat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("%s is not a regular file of at most %d bytes", filepath.Base(path), limit)
	}
	return io.ReadAll(io.LimitReader(f, limit))
}
