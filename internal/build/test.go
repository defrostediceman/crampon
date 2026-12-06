package build

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
)

// defaultMirror serves QEMU for boot tests of images given by their output.
const defaultMirror = "https://dl-cdn.alpinelinux.org/alpine"

// TestOptions controls a boot test.
type TestOptions struct {
	Expect     string // extended regular expression that must also appear on the console
	Timeout    int    // seconds to wait for the boot
	CIDATA     string // directory attached as a NoCloud seed
	Grow       string // enlarge the disk copy by this much first; "" for not
	Console    string // also save the serial console here
	Stderr     io.Writer
	HTTPClient *http.Client
}

// TestTarget is the image a boot test boots.
type TestTarget struct {
	Image, Format, Arch, Mirror string
}

// ResolveTestTarget finds the image to boot from a configuration (its output
// directory), an output directory, or an image file in one; the latter two
// are described by their manifest.json.
func ResolveTestTarget(target string) (*TestTarget, error) {
	if strings.HasSuffix(target, ".toml") {
		cfg, err := config.Load(target)
		if err != nil {
			return nil, fmt.Errorf("configuration invalid: %w", err)
		}
		return &TestTarget{
			Image:  filepath.Join(cfg.Image.OutputDir, "disk."+cfg.Image.Format),
			Format: cfg.Image.Format, Arch: cfg.Image.Arch, Mirror: cfg.Alpine.Mirror,
		}, nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	dir := target
	if !info.IsDir() {
		dir = filepath.Dir(target)
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("no Crampon manifest beside the image: %w", err)
	}
	var m struct {
		Effective config.Summary `json:"effective"`
		Image     struct {
			File string `json:"file"`
		} `json:"image"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	t := &TestTarget{Image: filepath.Join(dir, m.Image.File), Format: m.Effective.Format, Arch: m.Effective.Architecture, Mirror: defaultMirror}
	if !info.IsDir() && filepath.Clean(target) != filepath.Clean(t.Image) {
		return nil, fmt.Errorf("%s is not the image manifest.json describes (%s)", target, m.Image.File)
	}
	return t, nil
}

// Test boots a copy of the target image with QEMU and UEFI firmware
// installed from Alpine, so the host needs neither.
func Test(ctx context.Context, t *TestTarget, opts TestOptions) error {
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	if _, err := os.Stat(t.Image); err != nil {
		return err
	}
	iso, err := backend.Detect()
	if err != nil {
		return err
	}
	cidata := ""
	if opts.CIDATA != "" {
		if cidata, err = filepath.Abs(opts.CIDATA); err != nil {
			return err
		}
		if info, err := os.Stat(cidata); err != nil || !info.IsDir() {
			return fmt.Errorf("NoCloud seed %s is not a directory", opts.CIDATA)
		}
	}
	resolution, err := alpine.Resolve(ctx, opts.HTTPClient, t.Mirror, "latest-stable", backend.HostArch())
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(testWorkParent(), "crampon-test-")
	if err != nil {
		return err
	}
	defer func() {
		if err := backend.RemoveAll(iso, work); err != nil {
			fmt.Fprintf(opts.Stderr, "warning: could not remove work directory %s: %v\n", work, err)
		}
	}()
	boot, err := bootstrap(ctx, opts.HTTPClient, filepath.Join(work, "backend"), t.Mirror, resolution.Branch)
	if err != nil {
		return err
	}
	image := filepath.Join(work, "disk."+t.Format)
	fmt.Fprintf(opts.Stderr, "copying %s\n", t.Image)
	if err := copyFile(t.Image, image); err != nil {
		return err
	}
	console := filepath.Join(work, "console.log")
	err = backend.Test(ctx, iso, backend.TestOptions{
		Work: work, Image: image, Format: t.Format, Arch: t.Arch,
		APK: boot.apk, KeysDir: boot.keys, Repositories: boot.repos,
		Expect: opts.Expect, Timeout: opts.Timeout, CIDATA: cidata, Grow: opts.Grow, Console: console,
	}, backend.RunOptions{Stderr: opts.Stderr})
	if opts.Console != "" {
		if copyErr := copyFile(console, opts.Console); copyErr != nil {
			fmt.Fprintf(opts.Stderr, "warning: could not save the console: %v\n", copyErr)
		}
	}
	// The backend has already said why; its exit status adds nothing.
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && ctx.Err() == nil {
		return errors.New("the image did not pass its boot test")
	}
	return err
}

// testWorkParent is where boot tests work: the user's cache directory, which
// unlike /tmp is rarely mounted noexec, else the temporary directory.
func testWorkParent() string {
	if dir, err := os.UserCacheDir(); err == nil {
		dir = filepath.Join(dir, "crampon")
		if os.MkdirAll(dir, 0o700) == nil {
			return dir
		}
	}
	return os.TempDir()
}

// copyFile copies src to a new file dst (the kernel keeps it sparse or
// shares extents where the file systems allow).
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}
