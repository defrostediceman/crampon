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
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/manifest"
)

// TestTarget is the image a boot test boots, as its manifest.json describes it.
type TestTarget struct {
	Image, Format, Arch, SHA256, Mirror string
	// Unpacked is the size of a UKI's root file system in memory.
	Unpacked uint64
}

// seedFiles are the NoCloud files a seed directory may hold.
var seedFiles = []string{"meta-data", "user-data", "network-config", "vendor-data"}

// ResolveTestTarget finds the image to boot: the output of a configuration
// (with the same overrides it was built with), or an output directory (or a
// file in one). The image is the one its manifest.json names, which must be a
// plain file name in that directory. For a configuration, the manifest must
// describe the image that configuration builds, not an earlier build into the
// same directory with other settings, such as another architecture.
func ResolveTestTarget(target string, overrides []string) (*TestTarget, error) {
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
	if err != nil {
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
		if err := sameBuild(m.Effective, cfg.Summary()); err != nil {
			return nil, fmt.Errorf("%s holds another build than %s asks for: %w; build it first", dir, target, err)
		}
	}
	return &TestTarget{Image: filepath.Join(dir, file), Format: m.Effective.Format, Arch: m.Effective.Architecture, SHA256: m.Image.SHA256, Mirror: mirror, Unpacked: m.Image.VirtualSize}, nil
}

// sameBuild reports how the build a manifest describes differs from the one a
// configuration asks for. The output directory is left out: it is where the
// manifest was found, and a project that moved keeps its builds.
func sameBuild(built, want config.Summary) error {
	built.OutputDir, want.OutputDir = "", ""
	if built.Architecture != want.Architecture || built.Format != want.Format {
		return fmt.Errorf("it is %s %s, not %s %s", built.Architecture, built.Format, want.Architecture, want.Format)
	}
	b, err := json.Marshal(built)
	if err != nil {
		return err
	}
	w, err := json.Marshal(want)
	if err != nil {
		return err
	}
	if string(b) != string(w) {
		return fmt.Errorf("it was built with %s, not %s", b, w)
	}
	return nil
}

// Test boots a copy of the target image with QEMU and UEFI firmware
// installed from Alpine, so the host needs neither. o carries the test's
// Expect and Timeout, and CIDATA as the seed directory to read; Test fills in
// the rest.
func Test(ctx context.Context, t *TestTarget, o backend.TestOptions, stderr io.Writer) error {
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
		o.Cache = cacheFor(Options{CacheDir: o.Cache}, backend.HostArch(), stderr)
	}
	boot, err := bootstrap(ctx, filepath.Join(work, "backend"), t.Mirror, resolution.Branch)
	if err != nil {
		return err
	}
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
