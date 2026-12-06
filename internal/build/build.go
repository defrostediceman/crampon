// Package build stages a configuration, runs the native image backend and
// publishes verified artefacts.
package build

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	// The image tools come from the same mirror and branch as the guest.
	boot, err := bootstrap(ctx, opts.HTTPClient, filepath.Join(work, "backend"), cfg.Alpine.Mirror, resolution.Branch)
	if err != nil {
		return err
	}
	artefact := filepath.Join(work, "artefact")
	if err := os.Mkdir(artefact, 0o700); err != nil {
		return err
	}
	imagePath := filepath.Join(artefact, ImageFile(cfg))
	size, _ := config.ParseSize(cfg.Image.Size)
	var container *backend.ContainerOptions
	kernel := kernelPackage(cfg)
	if cfg.IsContainer() {
		c := cfg.Container
		container = &backend.ContainerOptions{Name: cfg.Image.Name, Tag: c.Tag, Cmd: c.Cmd, Entrypoint: c.Entrypoint, Env: c.Env, WorkingDir: c.WorkingDir, User: c.User}
		kernel = ""
	}
	fmt.Fprintf(opts.Stderr, "building image (%s)\n", iso)
	err = backend.Run(ctx, iso, backend.Options{
		Work:              work,
		Output:            imagePath,
		Format:            cfg.Image.Format,
		Size:              size,
		ESPSize:           espSize,
		Arch:              cfg.Image.Arch,
		APK:               boot.apk,
		KeysDir:           boot.keys,
		Repositories:      stage.Repositories,
		ToolsRepositories: boot.repos,
		ToolsCache:        cacheFor(opts, backend.HostArch(), opts.Stderr),
		GuestCache:        cacheFor(opts, cfg.Image.Arch, opts.Stderr),
		KernelFlavour:     cfg.Kernel.Flavour,
		KernelPackage:     kernel,
		KernelArgs:        cfg.KernelArgs(),
		InitfsFeatures:    cfg.Kernel.InitramfsFeatures,
		Consoles:          cfg.Consoles(),
		Packages:          cfg.EffectivePackages(),
		SkeletonDir:       stage.Skeleton,
		Script:            stage.GuestScript,
		Container:         container,
	}, backend.RunOptions{Stderr: opts.Stderr})
	if err != nil {
		return err
	}
	if cfg.IsContainer() {
		err = verifyOCI(imagePath)
	} else {
		err = verifyImage(filepath.Join(work, backend.ImageInfoFile), cfg)
	}
	if err != nil {
		return err
	}
	report, err := manifest.ReadGuestReport(filepath.Join(stage.HookDir, "guest-report.json"), !cfg.IsContainer())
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
		APKToolsVersion: boot.tools.Version,
		APKToolsSHA256:  boot.tools.SHA256,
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

// apkBootstrap is what installing an Alpine root on this host needs.
type apkBootstrap struct {
	tools upstream.APKTools
	apk   string // verified apk.static for this host
	keys  string // Alpine signing keys
	repos string // repositories file: main and community of mirror/branch
}

// bootstrap writes the Alpine keys and a main + community repositories file
// into dir and downloads the pinned apk.static for this host, checking it.
func bootstrap(ctx context.Context, client *http.Client, dir, mirror, branch string) (*apkBootstrap, error) {
	b := &apkBootstrap{keys: filepath.Join(dir, "keys"), repos: filepath.Join(dir, "repositories"), apk: filepath.Join(dir, "apk.static")}
	if err := upstream.WriteKeys(b.keys); err != nil {
		return nil, err
	}
	var err error
	if b.tools, err = upstream.APKToolsFor(backend.HostArch()); err != nil {
		return nil, err
	}
	mirror = strings.TrimSuffix(mirror, "/")
	repos := fmt.Sprintf("%s/%s/main\n%s/%s/community\n", mirror, branch, mirror, branch)
	if err := os.WriteFile(b.repos, []byte(repos), 0o600); err != nil {
		return nil, err
	}
	if err := downloadVerified(ctx, client, b.tools.URL, b.tools.SHA256, b.apk); err != nil {
		return nil, fmt.Errorf("APK bootstrap: %w", err)
	}
	return b, os.Chmod(b.apk, 0o755)
}

// espSize is the EFI system partition size; it holds the kernel and initramfs.
const espSize = 512 << 20

// ImageFile is the name of the image in the output directory.
func ImageFile(cfg *config.Config) string {
	if cfg.IsContainer() {
		return "image.tar"
	}
	return "disk." + cfg.Image.Format
}

// verifyOCI checks an OCI image archive: the layout marker, an index naming
// one manifest, and every blob matching its digest, with the manifest's
// config and layers present.
func verifyOCI(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	files, blobs := map[string][]byte{}, map[string]bool{}
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("OCI image: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if digest, ok := strings.CutPrefix(hdr.Name, "blobs/sha256/"); ok {
			h := sha256.New()
			var small bytes.Buffer
			if _, err := io.Copy(io.MultiWriter(h, &limitedBuffer{&small, 1 << 20}), tr); err != nil {
				return err
			}
			if hex.EncodeToString(h.Sum(nil)) != digest {
				return fmt.Errorf("OCI image: blob %s does not match its digest", digest)
			}
			blobs[digest] = true
			files[hdr.Name] = small.Bytes()
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, 1<<20))
		if err != nil {
			return err
		}
		files[hdr.Name] = data
	}
	if _, ok := files["oci-layout"]; !ok {
		return errors.New("OCI image: oci-layout missing")
	}
	var index struct {
		Manifests []struct{ Digest string } `json:"manifests"`
	}
	if err := json.Unmarshal(files["index.json"], &index); err != nil || len(index.Manifests) != 1 {
		return errors.New("OCI image: index.json must name one manifest")
	}
	var m struct {
		Config struct{ Digest string }   `json:"config"`
		Layers []struct{ Digest string } `json:"layers"`
	}
	manifestDigest := strings.TrimPrefix(index.Manifests[0].Digest, "sha256:")
	if err := json.Unmarshal(files["blobs/sha256/"+manifestDigest], &m); err != nil || !blobs[manifestDigest] {
		return errors.New("OCI image: the index's manifest is missing")
	}
	for _, d := range append([]string{m.Config.Digest}, func() (l []string) {
		for _, x := range m.Layers {
			l = append(l, x.Digest)
		}
		return
	}()...) {
		if !blobs[strings.TrimPrefix(d, "sha256:")] {
			return fmt.Errorf("OCI image: blob %s is missing", d)
		}
	}
	return nil
}

// limitedBuffer keeps at most max bytes and discards the rest.
type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		l.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func verifyInventory(cfg *config.Config, installed []string) error {
	names, exact := make(map[string]bool, len(installed)), make(map[string]bool, len(installed))
	for _, pkg := range installed {
		exact[pkg], names[packageName(pkg)] = true, true
	}
	requests := cfg.EffectivePackages()
	if !cfg.IsContainer() {
		requests = append(requests, kernelPackage(cfg))
	}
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

// verifyImage checks the image's format and virtual size as qemu-img in the
// tools root reported them (backend.ImageInfoFile).
func verifyImage(infoPath string, c *config.Config) error {
	data, err := os.ReadFile(infoPath)
	if err != nil {
		return fmt.Errorf("image info: %w", err)
	}
	var info struct {
		Format      string `json:"format"`
		VirtualSize uint64 `json:"virtual-size"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return fmt.Errorf("image info: %w", err)
	}
	want, _ := config.ParseSize(c.Image.Size)
	if info.Format != backend.QemuFormat(c.Image.Format) || info.VirtualSize != want {
		return fmt.Errorf("image mismatch: format=%s size=%d, want %s %d", info.Format, info.VirtualSize, backend.QemuFormat(c.Image.Format), want)
	}
	return nil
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
