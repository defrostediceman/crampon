// Package build stages a configuration, runs the backend, and verifies and
// publishes what it built.
package build

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/manifest"
	"github.com/defrostediceman/crampon/internal/podman"
	"github.com/defrostediceman/crampon/internal/staging"
	upstream "github.com/defrostediceman/crampon/third_party/alpine-make-vm-image"
)

type Options struct {
	Version string
	// CacheDir keeps downloaded packages between builds, one directory per
	// architecture; "" disables the cache.
	CacheDir string
	Stderr   io.Writer
}

func Run(ctx context.Context, cfg *config.Config, opts Options) error {
	if opts.Stderr == nil {
		opts.Stderr = io.Discard
	}
	iso, err := backend.Detect()
	if err != nil {
		return err
	}
	resolution, err := alpine.Resolve(ctx, cfg.Alpine.Mirror, cfg.Alpine.Branch, cfg.Image.Arch)
	if err != nil {
		return err
	}
	fmt.Fprintf(opts.Stderr, "crampon %s on %s, resolved Alpine branch: %s\n", opts.Version, backend.HostArch(), resolution.Branch)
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
	workParent, err := buildWorkParent(parent)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(workParent, ".crampon-work-")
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
	if images := cfg.Podman.Images; len(images) > 0 {
		if !alpine.AtLeast(resolution.Branch, 3, 22) {
			return errors.New("podman.images: needs Alpine 3.22 or newer, as older ones' Podman cannot load every image")
		}
		fmt.Fprintf(opts.Stderr, "downloading %d container images\n", len(images))
		digests, err := podman.Fetch(ctx, filepath.Join(stage.Skeleton, staging.ImagesDir), cfg.Image.Arch, images)
		if err != nil {
			return fmt.Errorf("container images: %w", err)
		}
		for i, digest := range digests {
			stage.Inputs = append(stage.Inputs, staging.Input{Kind: "container_image", Source: images[i], SHA256: digest})
		}
	}
	boot, err := bootstrap(ctx, filepath.Join(work, "backend"), cfg.Alpine.Mirror, resolution.Branch)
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
	caches, release := lockedCaches(opts, opts.Stderr, backend.HostArch(), cfg.Image.Arch)
	defer release()
	fmt.Fprintf(opts.Stderr, "building image (%s)\n", iso)
	options := backend.Options{
		Name:              cfg.Image.Name,
		SBOM:              alpine.AtLeast(resolution.Branch, 3, 20), // older ones have no working Syft
		Work:              work,
		Output:            imagePath,
		Format:            cfg.Image.Format,
		Size:              size,
		Arch:              cfg.Image.Arch,
		APK:               boot.apk,
		KeysDir:           boot.keys,
		GuestKeysDir:      stage.KeysDir,
		Repositories:      stage.Repositories,
		ToolsRepositories: boot.repos,
		ToolsCache:        caches[0],
		GuestCache:        caches[1],
		KernelFlavour:     cfg.Kernel.Flavour,
		KernelPackage:     kernel,
		KernelArgs:        cfg.KernelArgs(),
		InitfsFeatures:    cfg.Kernel.InitramfsFeatures,
		BootUKI:           cfg.BootsUKI(),
		MBR:               cfg.IsRaspberryPi(),
		Persistence:       cfg.Boot.Persistence,
		Consoles:          cfg.Consoles(),
		ConsoleAutologin:  cfg.Boot.ConsoleAutologin,
		ImportCredentials: cfg.ImportsCredentials(),
		Packages:          cfg.EffectivePackages(),
		SkeletonDir:       stage.Skeleton,
		Script:            stage.GuestScript,
		Container:         container,
	}
	if cfg.IsUKI() {
		options.SigningKey, options.SigningCert = stage.SigningKey, stage.SigningCert
	}
	err = backend.Run(ctx, iso, options, opts.Stderr)
	if err == nil {
		// an interrupt the backend did not report still stops the build
		err = ctx.Err()
	}
	// The backend has already said why; its exit status adds nothing.
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.Exited() && ctx.Err() == nil {
		return errors.New("see the error above")
	}
	if err != nil {
		return err
	}
	var unpacked uint64
	switch {
	case cfg.IsContainer():
		err = verifyOCI(imagePath)
	case cfg.IsUKI():
		if err = verifyUKI(imagePath); err == nil {
			unpacked, err = ukiUnpacked(filepath.Join(work, backend.ImageInfoFile))
		}
	case cfg.IsISO():
		// xorriso reports an ISO it could not write
	default:
		err = verifyImage(filepath.Join(work, backend.ImageInfoFile), cfg)
	}
	if err != nil {
		return err
	}
	report, err := manifest.ReadGuestReport(filepath.Join(stage.HookDir, "guest-report.json"), !cfg.IsContainer(), cfg.HasDisk())
	if err != nil {
		return fmt.Errorf("guest report: %w", err)
	}
	packages, err := manifest.ReadPackages(filepath.Join(stage.HookDir, "packages.txt"))
	if err != nil {
		return fmt.Errorf("package inventory: %w", err)
	}
	provided, err := manifest.ReadPackages(filepath.Join(stage.HookDir, "provided.txt"))
	if err != nil {
		return fmt.Errorf("package inventory: %w", err)
	}
	if err := verifyInventory(cfg, packages, provided); err != nil {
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
	if cfg.IsUKI() {
		// What a UKI grows to is its root file system in memory.
		doc.Image.VirtualSize = unpacked
	}
	if stage.SigningCert != "" {
		certificate, err := os.ReadFile(stage.SigningCert)
		if err != nil {
			return err
		}
		doc.Image.SecureBootCertificate = string(certificate)
	}
	if options.SBOM {
		if err := os.Rename(filepath.Join(work, backend.SBOMFile), filepath.Join(artefact, backend.SBOMFile)); err != nil {
			return err
		}
	}
	if err := manifest.Write(artefact, doc); err != nil {
		return err
	}
	if err := owner.chown(artefact); err != nil {
		return err
	}
	// the last point at which an interrupt leaves the output as it was
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := publishNoReplace(work, artefact, cfg.Image.OutputDir); err != nil {
		return err
	}
	fmt.Fprintf(opts.Stderr, "published %s\n", cfg.Image.OutputDir)
	return nil
}

// lockedCaches returns the package cache directory of each arch, created and
// locked for this build until release is called, or "" where caching is off or
// another build or test holds that cache: apk may not share one at a time.
func lockedCaches(opts Options, stderr io.Writer, arches ...string) ([]string, func()) {
	dirs := make([]string, len(arches))
	var locks []*os.File
	release := func() {
		for _, f := range locks {
			_ = f.Close()
		}
	}
	held := map[string]string{}
	for i, arch := range arches {
		if dir, ok := held[arch]; ok {
			dirs[i] = dir
			continue
		}
		dir, lock := lockCache(opts, arch, stderr)
		if lock != nil {
			locks = append(locks, lock)
		}
		dirs[i], held[arch] = dir, dir
	}
	return dirs, release
}

// lockCache returns the package cache directory for arch, created, with the
// open lock file that holds it, or "" when caching is off, the directory
// cannot be created or another process holds the lock.
func lockCache(opts Options, arch string, stderr io.Writer) (string, *os.File) {
	if opts.CacheDir == "" {
		return "", nil
	}
	dir := filepath.Join(opts.CacheDir, arch)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fmt.Fprintf(stderr, "warning: not caching packages: %v\n", err)
		return "", nil
	}
	// beside the cache, not in it, where apk would see a file it does not know;
	// read-only, so one that a build under sudo made still serves the user
	f, err := os.OpenFile(dir+".lock", os.O_RDONLY|os.O_CREATE, 0o644)
	if err != nil {
		fmt.Fprintf(stderr, "warning: not caching packages: %v\n", err)
		return "", nil
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			fmt.Fprintf(stderr, "note: another build or test is using the %s package cache, so this one does not\n", arch)
		} else {
			fmt.Fprintf(stderr, "warning: not caching packages: lock %s: %v\n", dir, err)
		}
		return "", nil
	}
	return dir, f
}

type apkBootstrap struct {
	tools upstream.APKTools
	apk   string // verified apk.static for this host
	keys  string // Alpine signing keys
	repos string // repositories file: main and community of mirror/branch
}

// bootstrap writes the Alpine keys and a main + community repositories file
// into dir and downloads the pinned apk.static for this host, checking it.
func bootstrap(ctx context.Context, dir, mirror, branch string) (*apkBootstrap, error) {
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
	for attempt := 1; ; attempt++ {
		err := downloadVerified(ctx, b.tools.URL, b.tools.SHA256, b.apk)
		if err == nil {
			break
		}
		if attempt == 3 || ctx.Err() != nil {
			return nil, fmt.Errorf("APK bootstrap: %w", err)
		}
	}
	return b, os.Chmod(b.apk, 0o755)
}

func ImageFile(cfg *config.Config) string {
	switch {
	case cfg.IsContainer():
		return "image.tar"
	case cfg.IsUKI():
		return "uki.efi"
	}
	return "disk." + cfg.Image.Format
}

// ukiUnpacked reads the size of a UKI's root file system from the backend's
// report (backend.ImageInfoFile).
func ukiUnpacked(infoPath string) (uint64, error) {
	data, err := os.ReadFile(infoPath)
	if err != nil {
		return 0, fmt.Errorf("image info: %w", err)
	}
	var info backend.UKIInfo
	if err := json.Unmarshal(data, &info); err != nil || info.Unpacked == 0 {
		return 0, fmt.Errorf("image info: no unpacked size (%v)", err)
	}
	return info.Unpacked, nil
}

// verifyUKI checks that the image is a PE program with the sections a UKI
// boots from.
func verifyUKI(path string) error {
	f, err := pe.Open(path)
	if err != nil {
		return fmt.Errorf("unified kernel image: %w", err)
	}
	defer f.Close()
	for _, name := range []string{".linux", ".initrd", ".osrel", ".uname"} {
		if s := f.Section(name); s == nil || s.Size == 0 {
			return fmt.Errorf("unified kernel image: no %s section", name)
		}
	}
	return nil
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
		// Keep the small files (layout, index, manifest, config) to read;
		// the layer is only hashed.
		h := sha256.New()
		var data bytes.Buffer
		w := io.Writer(h)
		if hdr.Size <= 1<<20 {
			w = io.MultiWriter(h, &data)
		}
		if _, err := io.Copy(w, tr); err != nil {
			return err
		}
		files[hdr.Name] = data.Bytes()
		if digest, ok := strings.CutPrefix(hdr.Name, "blobs/sha256/"); ok {
			if hex.EncodeToString(h.Sum(nil)) != digest {
				return fmt.Errorf("OCI image: blob %s does not match its digest", digest)
			}
			blobs[digest] = true
		}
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
	referenced := []string{m.Config.Digest}
	for _, l := range m.Layers {
		referenced = append(referenced, l.Digest)
	}
	for _, d := range referenced {
		if !blobs[strings.TrimPrefix(d, "sha256:")] {
			return fmt.Errorf("OCI image: blob %s is missing", d)
		}
	}
	return nil
}

// verifyInventory checks that every requested package is installed: under
// its own name, or for an unpinned request, as provided by another package.
func verifyInventory(cfg *config.Config, installed, provided []string) error {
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
		found := names[name] || slices.Contains(provided, name)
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

func downloadVerified(ctx context.Context, url, want, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := alpine.HTTPClient.Do(req)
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
	if err := errors.Join(copyErr, closeErr); err != nil {
		_ = os.Remove(path)
		return err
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

// buildWorkParent keeps a direct root process's private work outside a
// directory controlled by the output's owner. A sudo caller and a local
// container caller already control the root process, so retaining the output
// parent also preserves publication across bind-mount file systems.
func buildWorkParent(outputParent string) (string, error) {
	if os.Geteuid() != 0 || (os.Getenv("SUDO_UID") != "" && os.Getenv("SUDO_GID") != "") || inContainer() {
		return outputParent, nil
	}
	parent, err := secureWorkParent(outputParent, 0, "/var/tmp", "/tmp")
	if err != nil {
		return "", fmt.Errorf("secure build work directory: %w", err)
	}
	return parent, nil
}

func inContainer() bool {
	for _, path := range []string{"/run/.containerenv", "/.dockerenv"} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// secureWorkParent finds a root-owned directory on the output file system.
// A sticky directory is safe because other users cannot rename a root-owned
// MkdirTemp child. Keeping the file system the same lets publication remain
// one atomic rename.
func secureWorkParent(outputParent string, trustedUID uint32, preferred ...string) (string, error) {
	resolved, err := filepath.EvalSymlinks(outputParent)
	if err != nil {
		return "", err
	}
	outputInfo, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	outputStat, ok := outputInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errors.New("output parent has no Unix ownership information")
	}
	safe := func(dir string) bool {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Dev != outputStat.Dev || st.Uid != trustedUID {
			return false
		}
		return info.Mode().Perm()&0o022 == 0 || info.Mode()&os.ModeSticky != 0
	}
	for _, dir := range preferred {
		if safe(dir) {
			return dir, nil
		}
	}
	for dir := resolved; ; dir = filepath.Dir(dir) {
		if safe(dir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
	}
	return "", fmt.Errorf("no trusted directory exists on the output file system containing %s", outputParent)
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
