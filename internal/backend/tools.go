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

// toolPackages are installed into the tools root: the commands that turn the
// root file system directory into a disk image. They come from Alpine, signed
// with the same keys as the guest's packages, so a build host needs none of
// them and every host builds with the same versions.
var toolPackages = []string{"busybox", "e2fsprogs", "dosfstools", "mtools", "sfdisk", "qemu-img"}

// toolsWork is where the work directory appears inside the tools root.
const toolsWork = "/work"

// installTools installs the image tools into their own Alpine root.
func (b *builder) installTools() error { return b.installRoot("tools", toolPackages) }

// installRoot installs packages into an Alpine root named name inside the
// work directory, for the host's architecture, and prepares it for commands
// (toolCmd): /proc, a private /dev, and the work directory bound at /work.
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
	// Mount only on real directories: a symlink from a package must not
	// redirect a mount.
	for _, d := range []string{"proc", "dev", strings.TrimPrefix(toolsWork, "/")} {
		p := filepath.Join(dir, d)
		if err := os.Mkdir(p, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if info, err := os.Lstat(p); err != nil || !info.IsDir() {
			return fmt.Errorf("%s root /%s is not a directory", name, d)
		}
	}
	if err := unix.Mount("proc", filepath.Join(dir, "proc"), "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mount /proc: %w", err)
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
	rel, err := filepath.Rel(b.o.Work, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return p // not in the work directory; the tool reports it as missing
	}
	return path.Join(toolsWork, filepath.ToSlash(rel))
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
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: b.tools}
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

// systemPath is searched before the invoking PATH for the few host commands
// Crampon still runs itself (newuidmap and newgidmap for rootless builds).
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
