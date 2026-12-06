// Package build stages a configuration, runs the native image backend and
// publishes verified artefacts.
package build

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/manifest"
	"github.com/defrostediceman/crampon/internal/staging"
	upstream "github.com/defrostediceman/crampon/third_party/alpine-make-vm-image"
)

type Options struct {
	Version string
	// CacheDir keeps downloaded packages between builds, one directory per
	// architecture; "" disables the cache.
	CacheDir       string
	Stdout, Stderr io.Writer
	HTTPClient     *http.Client
}

func Run(ctx context.Context, cfg *config.Config, opts Options) error {
	if opts.Stdout == nil {
		opts.Stdout = io.Discard
	}
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	iso, err := backend.Detect()
	if err != nil {
		return err
	}
	resolution, err := alpine.Resolve(ctx, opts.HTTPClient, cfg.Alpine.Mirror, cfg.Alpine.Branch, cfg.Image.Arch)
	if err != nil {
		return err
	}
	fmt.Fprintf(opts.Stderr, "resolved Alpine branch: %s\n", resolution.Branch)
	parent := filepath.Dir(cfg.Image.OutputDir)
	owner, err := outputOwner(parent)
	if err != nil {
		return err
	}
	created := missingDirs(parent)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create output parent: %w", err)
	}
	for _, dir := range created {
		if err := owner.chown(dir); err != nil {
			return err
		}
	}
	work, err := os.MkdirTemp(parent, ".crampon-work-")
	if err != nil {
		return err
	}
	defer func() {
		if err := backend.RemoveAll(iso, work); err != nil {
			fmt.Fprintf(opts.Stderr, "warning: could not remove work directory %s: %v\n", work, err)
		}
	}()
	if err := os.Chmod(work, 0o700); err != nil {
		return err
	}
	stage, err := staging.Prepare(filepath.Join(work, "stage"), cfg, resolution.Branch)
	if err != nil {
		return fmt.Errorf("stage inputs: %w", err)
	}
	inputs := filepath.Join(work, "backend")
	keysDir := filepath.Join(inputs, "keys")
	if err := upstream.WriteKeys(keysDir); err != nil {
		return err
	}
	apkTools, err := upstream.APKToolsFor(backend.HostArch())
	if err != nil {
		return err
	}
	// The image tools come from the same mirror and branch as the guest.
	toolsRepos := filepath.Join(inputs, "tools-repositories")
	mirror := strings.TrimSuffix(cfg.Alpine.Mirror, "/")
	repos := fmt.Sprintf("%s/%s/main\n%s/%s/community\n", mirror, resolution.Branch, mirror, resolution.Branch)
	if err := os.WriteFile(toolsRepos, []byte(repos), 0o600); err != nil {
		return err
	}
	apkPath := filepath.Join(inputs, "apk.static")
	if err := downloadVerified(ctx, opts.HTTPClient, apkTools.URL, apkTools.SHA256, apkPath); err != nil {
		return fmt.Errorf("APK bootstrap: %w", err)
	}
	if err := os.Chmod(apkPath, 0o755); err != nil {
		return err
	}
	artefact := filepath.Join(work, "artefact")
	if err := os.Mkdir(artefact, 0o700); err != nil {
		return err
	}
	imagePath := filepath.Join(artefact, "disk."+cfg.Image.Format)
	size, _ := config.ParseSize(cfg.Image.Size)
	fmt.Fprintf(opts.Stderr, "building image (%s)\n", iso)
	err = backend.Run(ctx, iso, backend.Options{
		Work:              work,
		Output:            imagePath,
		Format:            cfg.Image.Format,
		Size:              size,
		ESPSize:           espSize,
		Arch:              cfg.Image.Arch,
		APK:               apkPath,
		KeysDir:           keysDir,
		Repositories:      stage.Repositories,
		ToolsRepositories: toolsRepos,
		ToolsCache:        cacheFor(opts, backend.HostArch(), opts.Stderr),
		GuestCache:        cacheFor(opts, cfg.Image.Arch, opts.Stderr),
		KernelFlavour:     cfg.Kernel.Flavour,
		KernelPackage:     kernelPackage(cfg),
		KernelArgs:        cfg.KernelArgs(),
		InitfsFeatures:    cfg.Kernel.InitramfsFeatures,
		SerialPort:        cfg.SerialPort(),
		Packages:          cfg.EffectivePackages(),
		SkeletonDir:       stage.Skeleton,
		Script:            stage.GuestScript,
	}, backend.RunOptions{Stderr: opts.Stderr})
	if err != nil {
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
	doc, err := manifest.New(opts.Version, cfg, resolution, stage.Inputs, packages, report, imagePath, manifest.Backend{
		Name:            "crampon-native",
		Isolation:       iso.String(),
		Reference:       manifest.Reference{Repository: upstream.Repository, Tag: upstream.Tag, Commit: upstream.Commit, SHA256: upstream.SHA256},
		APKToolsVersion: apkTools.Version,
		APKToolsSHA256:  apkTools.SHA256,
		TrustMaterialID: upstream.TrustMaterialID(),
	})
	if err != nil {
		return err
	}
	if err := manifest.Write(artefact, doc); err != nil {
		return err
	}
	if err := owner.chown(artefact); err != nil {
		return err
	}
	if err := publishNoReplace(work, artefact, cfg.Image.OutputDir); err != nil {
		return err
	}
	fmt.Fprintf(opts.Stderr, "published %s\n", cfg.Image.OutputDir)
	return nil
}

// cacheFor returns the package cache directory for arch, creating it, or ""
// when caching is off or the directory cannot be created.
func cacheFor(opts Options, arch string, stderr io.Writer) string {
	if opts.CacheDir == "" {
		return ""
	}
	dir := filepath.Join(opts.CacheDir, arch)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fmt.Fprintf(stderr, "warning: not caching packages: %v\n", err)
		return ""
	}
	return dir
}

// espSize is the EFI system partition size; it holds the kernel and initramfs.
const espSize = 512 << 20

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

func kernelPackage(c *config.Config) string {
	p := "linux-" + c.Kernel.Flavour
	if c.Kernel.Version != "latest" {
		p += "=" + c.Kernel.Version
	}
	return p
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

// verifyImage checks the image's format and virtual size from its header.
func verifyImage(path string, c *config.Config) error {
	format, size, err := imageInfo(path)
	if err != nil {
		return err
	}
	want, _ := config.ParseSize(c.Image.Size)
	if format != c.Image.Format || size != want {
		return fmt.Errorf("image mismatch: format=%s size=%d, want %s %d", format, size, c.Image.Format, want)
	}
	return nil
}

// qcow2Magic starts every qcow2 image; its header holds the virtual size, a
// big-endian uint64, at byte 24.
var qcow2Magic = []byte{'Q', 'F', 'I', 0xfb}

// imageInfo reports an image's format (qcow2, or raw for anything else) and
// virtual size.
func imageInfo(path string) (string, uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if info.Size() == 0 {
		return "", 0, errors.New("backend produced an empty image")
	}
	header := make([]byte, 32)
	if _, err := io.ReadFull(f, header); err != nil || !bytes.Equal(header[:4], qcow2Magic) {
		return "raw", uint64(info.Size()), nil
	}
	return "qcow2", binary.BigEndian.Uint64(header[24:32]), nil
}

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

// outputOwner decides who owns the output of a build run as root: the user
// who ran Crampon through sudo or, without sudo (for example as root in a
// container with the output directory bind-mounted), the owner of the nearest
// existing directory the output is published into. Other builds keep the
// owner they create files with.
func outputOwner(dir string) (*invoker, error) {
	if os.Geteuid() != 0 {
		return nil, nil
	}
	if uidText, gidText := os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID"); uidText != "" && gidText != "" {
		uid, err := strconv.Atoi(uidText)
		if err != nil {
			return nil, err
		}
		gid, err := strconv.Atoi(gidText)
		if err != nil {
			return nil, err
		}
		return &invoker{uid, gid}, nil
	}
	for {
		info, err := os.Stat(dir)
		if err == nil {
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok || st.Uid == 0 {
				return nil, nil
			}
			return &invoker{int(st.Uid), int(st.Gid)}, nil
		}
		if !os.IsNotExist(err) {
			return nil, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, nil
		}
		dir = parent
	}
}

// invoker is the user that receives the published output.
type invoker struct{ uid, gid int }

// chown hands root and everything beneath it to the invoker; nil does nothing.
func (i *invoker) chown(root string) error {
	if i == nil {
		return nil
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return os.Lchown(path, i.uid, i.gid)
	})
}
