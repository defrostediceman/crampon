package backend

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// toolPackages make the disk from the root file system directory. They come
// from Alpine, so hosts need none of them and all build with the same ones.
var toolPackages = []string{"busybox", "e2fsprogs", "dosfstools", "mtools", "sfdisk", "qemu-img"}

// toolsWork is where the work directory appears inside the tools root.
const toolsWork = "/work"

func (b *builder) installTools() error { return b.installRoot("tools", toolPackages) }

// installRoot installs packages into an Alpine root named name inside the
// work directory, for the host's architecture, and prepares it for commands
// (toolCmd): a private /dev and the work directory bound at /work.
func (b *builder) installRoot(name string, packages []string) error {
	dir := filepath.Join(b.o.Work, name)
	if err := os.MkdirAll(filepath.Join(dir, "etc/apk/keys"), 0o755); err != nil {
		return err
	}
	// The tools root is Crampon's own, so plain writes are safe here.
	err := b.seedAPK(b.o.ToolsRepositories, func(name string, data []byte) error {
		return os.WriteFile(filepath.Join(dir, name), data, 0o644)
	})
	if err != nil {
		return err
	}
	args := []string{"--no-progress", "--root", dir, "--arch", HostArch()}
	if b.o.ToolsCache != "" {
		args = append(args, "--cache-dir", b.o.ToolsCache)
	}
	args = append(append(args, "add", "--update-cache", "--initdb"), packages...)
	if err := b.run(b.o.APK, args...); err != nil {
		return err
	}
	// An empty mount table instead of the /proc/mounts link, which needs the
	// /proc this root does not have: mke2fs warns when it cannot read one.
	mtab := filepath.Join(dir, "etc/mtab")
	if err := os.Remove(mtab); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(mtab, nil, 0o644); err != nil {
		return err
	}
	// Mount only on real directories: a symlink from a package must not
	// redirect a mount. There is deliberately no /proc: through
	// /proc/1/root, a path an image names (a qcow2 backing file, a VMDK
	// extent) would reach the host's files.
	for _, d := range []string{"dev", strings.TrimPrefix(toolsWork, "/")} {
		p := filepath.Join(dir, d)
		if err := os.Mkdir(p, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if info, err := os.Lstat(p); err != nil || !info.IsDir() {
			return fmt.Errorf("%s root /%s is not a directory", name, d)
		}
	}
	if err := mountDev(filepath.Join(dir, "dev")); err != nil {
		return err
	}
	if err := unix.Mount(b.o.Work, filepath.Join(dir, toolsWork), "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind work directory: %w", err)
	}
	b.tools = dir
	return nil
}

// inTools returns where a path in the work directory appears in the tools root.
func (b *builder) inTools(p string) string {
	rel, ok := relWithin(b.o.Work, p)
	if !ok {
		return p // not in the work directory; the tool reports it as missing
	}
	return path.Join(toolsWork, filepath.ToSlash(rel))
}

// relWithin returns p relative to base, and whether p is base or beneath it.
func relWithin(base, p string) (string, bool) {
	rel, err := filepath.Rel(base, p)
	return rel, err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// toolCmd prepares a command from the tools root, run chrooted into it.
func (b *builder) toolCmd(env []string, name string, args ...string) (*exec.Cmd, error) {
	bin := ""
	for _, d := range []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		// Lstat: a symlink (mkfs.ext4 -> mke2fs) resolves inside the chroot.
		if info, err := os.Lstat(filepath.Join(b.tools, d, name)); err == nil && (info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
			bin = path.Join(d, name)
			break
		}
	}
	if bin == "" {
		return nil, fmt.Errorf("%s is not in the tools root", name)
	}
	cmd := exec.CommandContext(b.ctx, bin, args...)
	// No network: none of the tools needs it, and an image QEMU opens could
	// otherwise name a network backing file (nbd://host:port).
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: b.tools, Cloneflags: syscall.CLONE_NEWNET}
	cmd.Dir = "/"
	cmd.Env = append(append([]string{}, guestEnv...), env...)
	return cmd, nil
}

// tool runs a command from the tools root, logging its output.
func (b *builder) tool(env []string, name string, args ...string) error {
	cmd, err := b.toolCmd(env, name, args...)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = b.log, b.log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// systemPath is searched before the invoking PATH for the host commands
// Crampon runs itself: newuidmap and newgidmap, for rootless builds.
const systemPath = "/usr/sbin:/usr/bin:/sbin:/bin"

// searchPath is the PATH the backend uses: the system directories, then the
// invoking PATH (where, for example, NixOS keeps its tools).
func searchPath() string {
	if p := os.Getenv("PATH"); p != "" {
		return systemPath + ":" + p
	}
	return systemPath
}

func lookPath(name string) string {
	for _, dir := range filepath.SplitList(searchPath()) {
		if dir == "" {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path
		}
	}
	return ""
}
