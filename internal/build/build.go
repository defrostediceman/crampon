// Package build runs the pinned image backend and publishes verified artefacts.
package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/manifest"
	"github.com/defrostediceman/crampon/internal/staging"
	upstream "github.com/defrostediceman/crampon/third_party/alpine-make-vm-image"
)

type Options struct {
	Version        string
	Stdout, Stderr io.Writer
	HTTPClient     *http.Client
	// Abort, when closed after ctx is cancelled, kills the backend at once
	// instead of waiting for it to clean up.
	Abort <-chan struct{}
}

func Run(ctx context.Context, cfg *config.Config, opts Options) error {
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	lock, err := acquireLock(ctx, opts.Stderr)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Flock(int(lock.Fd()), unix.LOCK_UN); _ = lock.Close() }()
	// Preflight ran before the lock was held; another build may have published since.
	if _, err := os.Lstat(cfg.Image.OutputDir); err == nil {
		return fmt.Errorf("output directory already exists: %s", cfg.Image.OutputDir)
	}
	resolution, err := alpine.Resolve(ctx, opts.HTTPClient, cfg.Alpine.Mirror, cfg.Alpine.Branch, cfg.Image.Arch)
	if err != nil {
		return err
	}
	fmt.Fprintf(opts.Stderr, "resolved Alpine branch: %s\n", resolution.Branch)
	parent := filepath.Dir(cfg.Image.OutputDir)
	created := missingDirs(parent)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create output parent: %w", err)
	}
	for _, dir := range created {
		if err := chownForInvoker(dir); err != nil {
			return err
		}
	}
	work, err := os.MkdirTemp(parent, ".crampon-work-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	if err := os.Chmod(work, 0o700); err != nil {
		return err
	}
	stage, err := staging.Prepare(filepath.Join(work, "stage"), cfg, resolution.Branch)
	if err != nil {
		return fmt.Errorf("stage inputs: %w", err)
	}
	backendDir := filepath.Join(work, "backend")
	if err := os.Mkdir(backendDir, 0o700); err != nil {
		return err
	}
	backendPath, keysDir, err := upstream.Materialize(backendDir)
	if err != nil {
		return err
	}
	apkPath := filepath.Join(backendDir, "apk.static")
	if err := downloadVerified(ctx, opts.HTTPClient, upstream.APKToolsURL, upstream.APKToolsSHA256, apkPath); err != nil {
		return fmt.Errorf("APK bootstrap: %w", err)
	}
	if err := os.Chmod(apkPath, 0o700); err != nil {
		return err
	}
	artefact := filepath.Join(work, "artefact")
	if err := os.Mkdir(artefact, 0o700); err != nil {
		return err
	}
	imageName := "disk." + cfg.Image.Format
	imagePath := filepath.Join(artefact, imageName)
	args := backendArgs(cfg, stage, keysDir, imagePath)
	env := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C", "HOME=/root", "INSTALL_HOST_PKGS=no", "APK=" + apkPath, "APK_OPTS=--no-progress", "CRAMPON_ESP_SIZE=512M", "CRAMPON_KERNEL_PACKAGE=" + kernelPackage(cfg)}
	fmt.Fprintln(opts.Stderr, "starting pinned alpine-make-vm-image backend")
	if err := runBackend(ctx, opts.Abort, backendPath, args, env, opts.Stdout, opts.Stderr); err != nil {
		return err
	}
	if err := verifyImage(imagePath, cfg); err != nil {
		return err
	}
	report, err := manifest.ReadGuestReport(filepath.Join(stage.HookDir, "guest-report.json"))
	if err != nil {
		return fmt.Errorf("guest report: %w", err)
	}
	packages, err := manifest.ReadPackages(filepath.Join(stage.HookDir, "packages.txt"))
	if err != nil {
		return fmt.Errorf("package inventory: %w", err)
	}
	if err := verifyInventory(cfg, packages); err != nil {
		return err
	}
	doc, err := manifest.New(opts.Version, cfg, resolution, stage.Inputs, packages, report, imagePath, manifest.Backend{Repository: upstream.Repository, Commit: upstream.Commit, OriginalSHA256: upstream.OriginalSHA256, EffectiveSHA256: upstream.EffectiveSHA256, PatchID: upstream.PatchID, APKToolsVersion: upstream.APKToolsVersion, APKToolsSHA256: upstream.APKToolsSHA256, TrustMaterialID: upstream.TrustMaterialID()})
	if err != nil {
		return err
	}
	if err := manifest.Write(artefact, doc); err != nil {
		return err
	}
	if err := chownForInvoker(artefact); err != nil {
		return err
	}
	if err := publishNoReplace(work, artefact, cfg.Image.OutputDir); err != nil {
		return err
	}
	fmt.Fprintf(opts.Stderr, "published %s\n", cfg.Image.OutputDir)
	return nil
}

func verifyInventory(cfg *config.Config, installed []string) error {
	names, exact := make(map[string]bool, len(installed)), make(map[string]bool, len(installed))
	for _, pkg := range installed {
		exact[pkg], names[packageName(pkg)] = true, true
	}
	requests := append(cfg.EffectivePackages(), kernelPackage(cfg))
	for _, request := range requests {
		name, version, pinned := strings.Cut(request, "=")
		found := names[name]
		if pinned {
			found = exact[name+"-"+version]
		}
		if !found {
			return fmt.Errorf("guest inventory does not contain requested package %s", request)
		}
	}
	return nil
}

// packageName strips the trailing -<version>-r<release> from an `apk info -v` entry.
func packageName(entry string) string {
	release := strings.LastIndex(entry, "-")
	if release <= 0 {
		return entry
	}
	version := strings.LastIndex(entry[:release], "-")
	if version <= 0 {
		return entry
	}
	return entry[:version]
}

func backendArgs(c *config.Config, s *staging.Result, keysDir, image string) []string {
	size, _ := config.ParseSize(c.Image.Size)
	args := []string{"--arch", c.Image.Arch, "--boot-mode", "UEFI", "--image-format", c.Image.Format, "--image-size", strconv.FormatUint(size, 10), "--rootfs", "ext4", "--kernel-flavor", c.Kernel.Flavour, "--repositories-file", s.Repositories, "--keys-dir", keysDir, "--fs-skel-dir", s.Skeleton, "--script-chroot"}
	for _, f := range c.Kernel.InitramfsFeatures {
		args = append(args, "--initfs-features", f)
	}
	if c.Boot.SerialConsole {
		args = append(args, "--serial-console")
	}
	for _, p := range c.EffectivePackages() {
		args = append(args, "--packages", p)
	}
	return append(args, "--", image, s.GuestScript)
}
func kernelPackage(c *config.Config) string {
	p := "linux-" + c.Kernel.Flavour
	if c.Kernel.Version != "latest" {
		p += "=" + c.Kernel.Version
	}
	return p
}

func runBackend(ctx context.Context, abort <-chan struct{}, path string, args, env []string, stdout, stderr io.Writer) error {
	cmd := exec.Command(path, args...)
	cmd.Env = env
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("backend failed: %w", err)
		}
		return nil
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
			return ctx.Err()
		case <-abort:
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			return fmt.Errorf("backend killed before it finished cleaning up: %w", ctx.Err())
		case <-time.After(30 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
			return fmt.Errorf("backend did not clean up after cancellation: %w", ctx.Err())
		}
	}
}

func downloadVerified(ctx context.Context, client *http.Client, url, want, path string) error {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 64<<20))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		_ = os.Remove(path)
		return fmt.Errorf("checksum mismatch: got %s, want %s", got, want)
	}
	return nil
}

func verifyImage(path string, c *config.Config) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		return errors.New("backend produced an empty image")
	}
	out, err := exec.Command("qemu-img", "info", "--output=json", path).Output()
	if err != nil {
		return fmt.Errorf("qemu-img verify: %w", err)
	}
	var v struct {
		Format      string `json:"format"`
		VirtualSize uint64 `json:"virtual-size"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return err
	}
	want, _ := config.ParseSize(c.Image.Size)
	if v.Format != c.Image.Format || v.VirtualSize != want {
		return fmt.Errorf("image mismatch: format=%s size=%d, want %s %d", v.Format, v.VirtualSize, c.Image.Format, want)
	}
	return nil
}

func acquireLock(ctx context.Context, notice io.Writer) (*os.File, error) {
	f, err := os.OpenFile("/run/lock/crampon.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Poll rather than block in flock so a cancelled context can stop the wait.
	for waiting := false; ; {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("acquire build lock: %w", err)
		}
		if !waiting {
			fmt.Fprintln(notice, "waiting for another crampon build to finish")
			waiting = true
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// missingDirs lists dir and its ancestors that do not exist yet.
func missingDirs(dir string) []string {
	var missing []string
	for {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			return missing
		}
		missing = append(missing, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			return missing
		}
		dir = parent
	}
}

func publishNoReplace(work, artefact, final string) error {
	parent := filepath.Dir(final)
	parentFD, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(parentFD) }()
	workFD, err := unix.Open(work, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(workFD) }()
	if err := unix.Renameat2(workFD, filepath.Base(artefact), parentFD, filepath.Base(final), unix.RENAME_NOREPLACE); err != nil {
		return fmt.Errorf("publish artefact: %w", err)
	}
	return nil
}
func chownForInvoker(root string) error {
	uidText, gidText := os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID")
	if uidText == "" || gidText == "" {
		return nil
	}
	uid, err := strconv.Atoi(uidText)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(gidText)
	if err != nil {
		return err
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return os.Chown(path, uid, gid)
	})
}
