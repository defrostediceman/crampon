package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/manifest"
)

// Target is a built image, as its manifest.json describes it.
type Target struct {
	Name, Image, Format, Arch, SHA256, Mirror string
	Branch                                    string // of Alpine, as built
	BuiltAt                                   time.Time
	// Unpacked is the size of a UKI's root file system in memory.
	Unpacked uint64
	// Certificate (PEM) verifies a UKI signed for Secure Boot; "" for none.
	Certificate string
	RaspberryPi bool
	// NoSerial is set if a configuration, when one was given, turns the serial
	// console off.
	NoSerial bool
}

// seedFiles are the NoCloud files a seed directory may hold.
var seedFiles = []string{"meta-data", "user-data", "network-config", "vendor-data"}

// ResolveTestTarget finds the image to boot, as ResolveTarget does.
func ResolveTestTarget(target string, overrides []string) (*Target, error) {
	t, err := ResolveTarget(target, overrides)
	switch {
	case err != nil:
		return nil, err
	case t.RaspberryPi:
		return nil, errors.New("cannot boot a Raspberry Pi image here: it starts only on a Raspberry Pi")
	case t.NoSerial && t.Format != "oci":
		return nil, errors.New("the image's serial console, which the test reads, is off: build it with --set boot.serial_console=true, and test it with the same")
	}
	return t, nil
}

// ResolveTarget finds a built image: the output of a configuration
// (with the same overrides it was built with), or an output directory (or a
// file in one). The image is the one its manifest.json names, which must be a
// plain file name in that directory. For a configuration, the manifest must
// describe the image that configuration builds, not an earlier build into the
// same directory with other settings, such as another architecture.
func ResolveTarget(target string, overrides []string) (*Target, error) {
	dir, mirror := target, config.DefaultMirror
	var cfg *config.Config
	if strings.HasSuffix(target, ".toml") {
		var err error
		if cfg, err = config.LoadWith(target, overrides); err != nil {
			return nil, fmt.Errorf("configuration invalid: %w", err)
		}
		dir, mirror = cfg.Image.OutputDir, cfg.Alpine.Mirror
	} else if info, err := os.Stat(target); err != nil {
		return nil, err
	} else if !info.IsDir() {
		dir = filepath.Dir(target)
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no image in %s: run crampon build first", dir)
	} else if err != nil {
		return nil, fmt.Errorf("no Crampon manifest in %s: %w", dir, err)
	}
	var m manifest.Document
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	file := m.Image.File
	switch {
	case file == "" || file == "." || file == ".." || file != filepath.Base(file):
		return nil, fmt.Errorf("manifest.json: image file %q is not a file name", file)
	case !slices.Contains(config.ImageFormats, m.Effective.Format):
		return nil, fmt.Errorf("manifest.json: unknown image format %q", m.Effective.Format)
	case !slices.Contains([]string{"x86_64", "aarch64"}, m.Effective.Architecture):
		return nil, fmt.Errorf("manifest.json: unknown architecture %q", m.Effective.Architecture)
	case len(m.Image.SHA256) != 64:
		return nil, errors.New("manifest.json: no image checksum")
	}
	if cfg != nil {
		err := sameBuild(m.Effective, cfg.Summary())
		if err == nil && cfg.Signed() {
			err = sameCertificate(m.Image.SecureBootCertificate, cfg)
		}
		if err == nil && m.ConfigSHA256 != cfg.SourceSHA256 {
			err = errors.New("the configuration has changed since")
		}
		if err != nil {
			return nil, fmt.Errorf("%s holds another build than %s asks for: %w; build it first, or pass the --set options it was built with", dir, target, err)
		}
	}
	return &Target{
		Name:        m.Effective.Name,
		Image:       filepath.Join(dir, file),
		Format:      m.Effective.Format,
		Arch:        m.Effective.Architecture,
		SHA256:      m.Image.SHA256,
		Mirror:      mirror,
		Branch:      m.Alpine.Branch,
		BuiltAt:     m.BuiltAt,
		Unpacked:    m.Image.VirtualSize,
		Certificate: m.Image.SecureBootCertificate,
		RaspberryPi: strings.HasPrefix(m.Effective.Kernel, "linux-rpi@"),
		NoSerial:    cfg != nil && !*cfg.Boot.SerialConsole,
	}, nil
}

// sameBuild reports how the build a manifest describes differs from the one a
// configuration asks for, in the settings a manifest records: architecture,
// format, size, Alpine branch, kernel, boot, packages, and how many files,
// hooks and scripts. The output directory is left out: it is where the
// manifest was found, and a project that moved keeps its builds.
func sameBuild(built, want config.Summary) error {
	built.OutputDir, want.OutputDir = "", ""
	if want.Format == "oci" {
		// what crampon v0.7.1 and older wrongly recorded for an OCI image
		built.Kernel, built.Boot = "", ""
	}
	b, err := summaryFields(built)
	if err != nil {
		return err
	}
	w, err := summaryFields(want)
	if err != nil {
		return err
	}
	var diff []string
	for _, k := range slices.Sorted(maps.Keys(w)) {
		if string(b[k]) != string(w[k]) {
			diff = append(diff, fmt.Sprintf("%s %s, not %s", k, b[k], w[k]))
		}
	}
	for k := range b {
		if _, ok := w[k]; !ok {
			diff = append(diff, k+" "+string(b[k]))
		}
	}
	if len(diff) > 0 {
		return fmt.Errorf("its %s", strings.Join(diff, "; "))
	}
	return nil
}

// sameCertificate reports whether the image is signed with the configured key,
// which its certificate identifies.
func sameCertificate(built string, cfg *config.Config) error {
	f, err := config.OpenInput(cfg.SourceDir, cfg.Boot.SecureBoot.Certificate)
	if err != nil {
		return err
	}
	defer f.Close()
	want, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if built != string(want) {
		return errors.New("it is signed with another Secure Boot key")
	}
	return nil
}

func summaryFields(s config.Summary) (map[string]json.RawMessage, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	return m, json.Unmarshal(data, &m)
}

// Test boots a copy of the target image with QEMU and UEFI firmware
// installed from Alpine, so the host needs neither. o carries the test's
// Expect and Timeout, and CIDATA as the seed directory to read; Test fills in
// the rest.
func Test(ctx context.Context, t *Target, o backend.TestOptions, stderr io.Writer) error {
	// Fail fast; the copy checks the file properly.
	if _, err := os.Lstat(t.Image); err != nil {
		return err
	}
	if t.Format == "oci" {
		return testContainer(ctx, t, o, stderr)
	}
	iso, err := backend.Detect()
	if err != nil {
		return err
	}
	resolution, err := alpine.Resolve(ctx, t.Mirror, "latest-stable", backend.HostArch())
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(testWorkParent(), "crampon-test-")
	if err != nil {
		return err
	}
	defer func() {
		if err := backend.RemoveAll(iso, work); err != nil {
			fmt.Fprintf(stderr, "warning: could not remove work directory %s: %v\n", work, err)
		}
	}()
	if o.CIDATA != "" {
		if o.CIDATA, err = copySeed(o.CIDATA, filepath.Join(work, "cidata")); err != nil {
			return err
		}
	}
	if o.Cache != "" {
		caches, release := lockedCaches(Options{CacheDir: o.Cache}, stderr, backend.HostArch())
		defer release()
		o.Cache = caches[0]
	}
	boot, err := bootstrap(ctx, filepath.Join(work, "backend"), t.Mirror, resolution.Branch)
	if err != nil {
		return err
	}
	o.Certificate = t.Certificate
	o.Work, o.Image, o.Format, o.Arch = work, filepath.Join(work, "disk.img"), t.Format, t.Arch
	if t.Format == backend.FormatUKI {
		o.Unpacked = t.Unpacked
	}
	o.APK, o.KeysDir, o.Repositories = boot.apk, boot.keys, boot.repos
	fmt.Fprintf(stderr, "copying and checking %s\n", t.Image)
	sum, err := copyFile(t.Image, o.Image)
	if err != nil {
		return err
	}
	if sum != t.SHA256 {
		return fmt.Errorf("%s does not match its manifest's checksum", t.Image)
	}
	err = backend.Test(ctx, iso, o, stderr)
	// The backend has already said why; its exit status adds nothing.
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && ctx.Err() == nil {
		return errors.New("the image did not pass its boot test")
	}
	return err
}

// copySeed copies the NoCloud files present in src (regular files, not
// symlinks) into a new directory dst and returns dst.
func copySeed(src, dst string) (string, error) {
	if err := os.Mkdir(dst, 0o700); err != nil {
		return "", err
	}
	found := false
	for _, name := range seedFiles {
		if _, err := copyFile(filepath.Join(src, name), filepath.Join(dst, name)); err == nil {
			found = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("NoCloud seed: %w", err)
		}
	}
	if !found {
		return "", fmt.Errorf("NoCloud seed %s holds none of %s", src, strings.Join(seedFiles, ", "))
	}
	return dst, nil
}

// testWorkParent is where boot tests work: for root, the root-owned
// /var/tmp, never a directory another user can write; otherwise the user's
// cache directory, which unlike /tmp is rarely mounted noexec.
func testWorkParent() string {
	if os.Geteuid() == 0 {
		return "/var/tmp"
	}
	if dir, err := os.UserCacheDir(); err == nil {
		dir = filepath.Join(dir, "crampon")
		if os.MkdirAll(dir, 0o700) == nil {
			return dir
		}
	}
	return os.TempDir()
}

// copyFile copies the regular file src (not a symlink, device or FIFO) to a
// new file dst and returns its SHA-256. The kernel keeps the copy sparse or
// shares extents where the file systems allow.
func copyFile(src, dst string) (string, error) {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil {
		return "", err
	} else if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", src)
	}
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer out.Close()
	// Copy first, then hash the copy: hashing while copying would stop the
	// kernel copying sparsely.
	if _, err := io.Copy(out, in); err != nil {
		return "", err
	}
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, out); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), out.Close()
}
