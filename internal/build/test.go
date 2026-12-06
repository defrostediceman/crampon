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
	"github.com/defrostediceman/crampon/internal/manifest"
)

// defaultMirror serves QEMU for boot tests of images given by their output.
const defaultMirror = "https://dl-cdn.alpinelinux.org/alpine"

// TestTarget is the image a boot test boots.
type TestTarget struct {
	Image, Format, Arch, Mirror string
}

// ResolveTestTarget finds the image to boot from a configuration (its output
// directory) or an output directory (or a file in one), described by its
// manifest.json.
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
	dir := target
	if info, err := os.Stat(target); err != nil {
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
	return &TestTarget{Image: filepath.Join(dir, m.Image.File), Format: m.Effective.Format, Arch: m.Effective.Architecture, Mirror: defaultMirror}, nil
}

// Test boots a copy of the target image with QEMU and UEFI firmware
// installed from Alpine, so the host needs neither. o carries the test's
// Expect, Timeout and CIDATA; Test fills in the rest.
func Test(ctx context.Context, t *TestTarget, o backend.TestOptions, client *http.Client, stderr io.Writer) error {
	if _, err := os.Stat(t.Image); err != nil {
		return err
	}
	iso, err := backend.Detect()
	if err != nil {
		return err
	}
	if o.CIDATA != "" {
		if o.CIDATA, err = filepath.Abs(o.CIDATA); err != nil {
			return err
		}
		if info, err := os.Stat(o.CIDATA); err != nil || !info.IsDir() {
			return fmt.Errorf("NoCloud seed %s is not a directory", o.CIDATA)
		}
	}
	resolution, err := alpine.Resolve(ctx, client, t.Mirror, "latest-stable", backend.HostArch())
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
	boot, err := bootstrap(ctx, client, filepath.Join(work, "backend"), t.Mirror, resolution.Branch)
	if err != nil {
		return err
	}
	o.Work, o.Image, o.Format, o.Arch = work, filepath.Join(work, "disk."+t.Format), t.Format, t.Arch
	o.APK, o.KeysDir, o.Repositories = boot.apk, boot.keys, boot.repos
	fmt.Fprintf(stderr, "copying %s\n", t.Image)
	if err := copyFile(t.Image, o.Image); err != nil {
		return err
	}
	err = backend.Test(ctx, iso, o, backend.RunOptions{Stderr: stderr})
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
