package backend

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var guestEnv = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C", "HOME=/root"}

// devNodes are bound from the host into the chroot's private /dev.
var devNodes = []string{"null", "zero", "full", "random", "urandom"}

type builder struct {
	ctx            context.Context
	o              *Options
	dir            string   // root file system directory
	root           *os.Root // every write into the image goes through this
	log            io.Writer
	rootUUID       string
	espUUID        string // a FAT volume ID, XXXX-XXXX
	isoLabel       string // a live ISO's volume label
	tools          string // the tools root, once installed
	ownershipTools string
	targetTools    string
	ownership      *exec.Cmd
	ownershipDone  chan error
	ownershipMount string
	controlProc    string
	fakeKey        string
	fakeDaemon     *exec.Cmd
	fakeDone       chan error
	fakeStats      map[fakeFileID]fakeStat
}

// build runs every step inside the helper. The root file system directory is
// always removed afterwards, but only once nothing is mounted inside it.
func build(ctx context.Context, o *Options, log io.Writer) (err error) {
	// Mount checks compare resolved paths, so work from the resolved one. The
	// output lies in the work directory (the tools write it from there).
	work, err := filepath.EvalSymlinks(o.Work)
	if err != nil {
		return err
	}
	rel, ok := relWithin(o.Work, o.Output)
	if !ok {
		return fmt.Errorf("output %s is not in the work directory", o.Output)
	}
	o.Work, o.Output = work, filepath.Join(work, rel)
	dir := filepath.Join(work, "rootfs")
	b := &builder{ctx: ctx, o: o, dir: dir, log: log}
	defer func() {
		b.killStrays()
		cleanup := b.unmountGuest()
		if o.VirtualOwnership {
			cleanup = errors.Join(cleanup, b.stopVirtualOwnership(), b.stopFakeroot())
		}
		killStrays()
		cleanup = errors.Join(cleanup, unmountAll(work))
		if cleanup == nil {
			for _, name := range []string{"rootfs", "rootfs-lower", "rootfs-upper", "rootfs-overlay-work", "tools", "ownership-tools", "fakeroot-target", "fakeroot-host.so", "fakeroot-target.so", "fakeroot.state"} {
				cleanup = errors.Join(cleanup, removeTree(filepath.Join(work, name)))
			}
		}
		if err == nil {
			err = cleanup
		}
	}()
	if o.VirtualOwnership {
		fmt.Fprintln(log, "\n> Preparing virtual ownership")
		if err := b.startVirtualOwnership(); err != nil {
			return err
		}
	} else if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	b.root = root
	if b.rootUUID, err = newUUID(); err != nil {
		return err
	}
	var volume [4]byte
	if _, err := rand.Read(volume[:]); err != nil {
		return err
	}
	b.espUUID = fmt.Sprintf("%X-%X", volume[:2], volume[2:])
	b.isoLabel = newISOLabel(o.Name, volume)
	// A container image (o.Container) is the root file system alone: it has
	// only the steps for every image. A machine also gets a kernel and VM
	// configuration such as fstab and OpenRC base services: a disk with its own
	// initramfs and a boot loader, a UKI with the EFI stub, a live ISO with an
	// initramfs of its own. The image tools make a machine's image, and list the
	// software in any (o.SBOM).
	// A disk's kernel is started by GRUB, or by the firmware as a UKI.
	every, machine := true, o.Container == nil
	uki := machine && o.Format == FormatUKI
	iso := machine && o.Format == FormatISO
	disk := machine && !uki && !iso
	grub, diskUKI := disk && !o.BootUKI, disk && o.BootUKI
	steps := []struct {
		name string
		run  func() error
		on   bool
	}{
		{"Installing image tools", b.installTools, machine || o.SBOM},
		{"Installing base system", b.installBase, every},
		{"Preparing chroot", b.prepareChroot, every},
		{"Installing and configuring mkinitfs", b.installMkinitfs, disk || iso},
		{"Installing kernel " + o.KernelPackage, b.installKernel, machine},
		{"Fetching the EFI stub", b.fetchStub, uki},
		{"Making the boot loader", b.makeISOLoader, iso},
		{"Configuring system", b.configureSystem, machine},
		{"Enabling base system services", b.enableServices, machine},
		{"Installing additional packages", b.installPackages, every},
		{"Copying content of the skeleton into image", b.copySkeleton, every},
		{"Executing script in chroot", b.runScript, every},
		{"Generating initramfs", b.generateInitramfs, grub},
		{"Installing GRUB", b.installGRUB, grub},
		{"Generating initramfs and unified kernel image", b.runUKIHook, diskUKI},
		{"Writing /init", b.writeInit, uki},
		{"Making the live initramfs", b.makeLiveInitramfs, iso},
		{"Finishing root file system", b.finish, every},
	}
	for _, s := range steps {
		if !s.on {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(log, "\n> %s\n", s.name)
		if err := s.run(); err != nil {
			return fmt.Errorf("%s: %w", strings.ToLower(s.name[:1])+s.name[1:], err)
		}
	}
	// Nothing may still run in, or be mounted inside, the tree that is
	// about to become the image.
	b.killStrays()
	if err := b.unmountGuest(); err != nil {
		return err
	}
	if o.VirtualOwnership {
		if err := b.normalizeOwnership(o.Container == nil); err != nil {
			return err
		}
	}
	if o.SBOM {
		fmt.Fprintln(log, "\n> Listing the image's software")
		if err := b.writeSBOM(); err != nil {
			return err
		}
	}
	if o.Container != nil {
		fmt.Fprintf(log, "\n> Creating OCI image %s:%s\n", o.Container.Name, o.Container.Tag)
		return b.writeOCI(dir, o.Output)
	}
	if o.Format == FormatUKI {
		fmt.Fprintln(log, "\n> Creating unified kernel image")
		return b.assembleUKI()
	}
	if o.Format == FormatISO {
		fmt.Fprintln(log, "\n> Creating live ISO")
		return b.assembleISO()
	}
	fmt.Fprintf(log, "\n> Creating %s disk image\n", o.Format)
	return b.assemble()
}

func (b *builder) run(name string, args ...string) error {
	cmd := exec.CommandContext(b.ctx, name, args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "LANG=C", "LC_ALL=C"}, b.fakeEnv(filepath.Join(b.o.Work, "fakeroot-target.so"))...)
	cmd.Stdout, cmd.Stderr = b.log, b.log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return nil
}

func (b *builder) apk(args ...string) error {
	if b.o.VirtualOwnership {
		return b.virtualAPK(args...)
	}
	full := []string{"--no-progress", "--root", b.dir, "--arch", b.o.Arch}
	if b.o.GuestCache != "" {
		full = append(full, "--cache-dir", b.o.GuestCache)
	}
	return b.run(b.o.APK, append(full, args...)...)
}

func (b *builder) chroot(dir, script string) error {
	cmd := exec.CommandContext(b.ctx, "/bin/sh", "-euc", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: b.dir}
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, guestEnv...), b.fakeEnv("/run/crampon-fakeroot/libfakeroot.so")...)
	cmd.Stdout, cmd.Stderr = b.log, b.log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("in chroot: %s: %w", script, err)
	}
	return nil
}

// writeFile writes name in the image. Its directory is resolved as the guest
// would resolve it (see resolveDir). The file is written to a temporary name
// and renamed into place, so it replaces an existing file, or a symlink, rather
// than writing through it, and leaves other hard links to an old file alone.
func (b *builder) writeFile(name string, data []byte, mode os.FileMode) error {
	return b.copyFile(name, bytes.NewReader(data), mode)
}

// copyFile is writeFile for data that may not fit in memory.
func (b *builder) copyFile(name string, data io.Reader, mode os.FileMode) error {
	dir, err := b.resolveDir(path.Dir(name))
	if err != nil {
		return err
	}
	target := path.Join(dir, path.Base(name))
	tmp := path.Join(dir, "."+path.Base(name)+".crampon-new")
	_ = b.root.Remove(tmp) // a leftover from an interrupted earlier write
	f, err := b.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := io.Copy(f, data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		_ = b.root.Remove(tmp)
		return err
	}
	if err := b.root.Rename(tmp, target); err != nil {
		_ = b.root.Remove(tmp)
		return err
	}
	return nil
}

// resolveDir resolves a directory path in the image as the guest would,
// creating missing directories (mode 0755) on the way. Symlinks are followed:
// relative ones from where they are, absolute ones from the image root, which
// os.Root alone refuses. The result is a path relative to the image root.
func (b *builder) resolveDir(dir string) (string, error) {
	pending := strings.Split(dir, "/")
	cur, hops := "", 0
	for len(pending) > 0 {
		c := pending[0]
		pending = pending[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			if cur = path.Dir(cur); cur == "." {
				cur = ""
			}
			continue
		}
		next := path.Join(cur, c)
		info, err := b.root.Lstat(next)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := b.root.Mkdir(next, 0o755); err != nil {
				return "", err
			}
			cur = next
		case err != nil:
			return "", err
		case info.Mode()&fs.ModeSymlink != 0:
			if hops++; hops > 40 {
				return "", fmt.Errorf("/%s: too many levels of symbolic links", dir)
			}
			target, err := b.root.Readlink(next)
			if err != nil {
				return "", err
			}
			if path.IsAbs(target) {
				cur = ""
			}
			pending = append(strings.Split(target, "/"), pending...)
		case info.IsDir():
			cur = next
		default:
			return "", fmt.Errorf("/%s in the image is not a directory", next)
		}
	}
	if cur == "" {
		return ".", nil
	}
	return cur, nil
}

func (b *builder) appendFile(name, line string) error {
	f, err := b.root.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, line); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// editFile applies re/repl to every line of an existing file.
func (b *builder) editFile(name string, re *regexp.Regexp, repl string) error {
	data, err := b.root.ReadFile(name)
	if err != nil {
		return err
	}
	info, err := b.root.Stat(name)
	if err != nil {
		return err
	}
	return b.writeFile(name, re.ReplaceAll(data, []byte(repl)), info.Mode().Perm())
}

// mountpoint returns the host path of a directory in the image, creating it
// and refusing a symlink, so a mount can never land outside the image.
func (b *builder) mountpoint(name string) (string, error) {
	if err := b.root.MkdirAll(name, 0o755); err != nil {
		return "", err
	}
	info, err := b.root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("/%s in the image is not a directory", name)
	}
	return filepath.Join(b.dir, name), nil
}

// seedGuestAPK is seedAPK for the image. Alpine's keys come last, so that no
// other key can take the place of one.
func (b *builder) seedGuestAPK(write func(name string, data []byte) error) error {
	return seedAPK(b.o.Repositories, []string{b.o.GuestKeysDir, b.o.KeysDir}, write)
}

// seedAPK gives a new root its repositories file and the signing keys in
// keysDirs, writing each with write (path relative to the root).
func seedAPK(repositories string, keysDirs []string, write func(name string, data []byte) error) error {
	repos, err := os.ReadFile(repositories)
	if err != nil {
		return err
	}
	if err := write("etc/apk/repositories", repos); err != nil {
		return err
	}
	for _, dir := range keysDirs {
		keys, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, k := range keys {
			data, err := os.ReadFile(filepath.Join(dir, k.Name()))
			if err != nil {
				return err
			}
			if err := write("etc/apk/keys/"+k.Name(), data); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *builder) installBase() error {
	err := b.seedGuestAPK(func(name string, data []byte) error { return b.writeFile(name, data, 0o644) })
	if err != nil {
		return err
	}
	if err := b.apk("add", "--update-cache", "--initdb", basePackage); err != nil {
		return err
	}
	// apk add only warns of a repository it cannot use, and takes what the
	// others have instead.
	if err := b.apk("update"); err != nil {
		return fmt.Errorf("a package repository is unavailable, or not signed by its key: %w", err)
	}
	if b.o.Container != nil || b.o.Format == FormatUKI {
		return nil
	}
	// The disk's file systems need their fsck tools.
	packages := append([]string{"add"}, fsProgs...)
	if b.o.Format == FormatISO {
		packages = append(packages, "sfdisk") // for liveInit
	}
	return b.apk(packages...)
}

// prepareChroot gives package scripts and the guest script /proc, /sys and a
// private /dev. The mounts exist only in this helper's mount namespace.
func (b *builder) prepareChroot() error {
	proc, err := b.mountpoint("proc")
	if err != nil {
		return err
	}
	if err := unix.Mount("proc", proc, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mount /proc: %w", err)
	}
	sys, err := b.mountpoint("sys")
	if err != nil {
		return err
	}
	if err := unix.Mount("/sys", sys, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("bind /sys: %w", err)
	}
	dev, err := b.mountpoint("dev")
	if err != nil {
		return err
	}
	if err := mountDev(dev); err != nil {
		return err
	}
	resolv, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return fmt.Errorf("host resolv.conf: %w", err)
	}
	if err := b.writeFile("etc/resolv.conf", append(resolv, []byte("\n"+resolvConfMark+"\n")...), 0o644); err != nil {
		return err
	}
	return b.wrapScanelf()
}

// mountDev mounts a private /dev at dev: a tmpfs holding binds of a few host
// device nodes and the usual links, instead of the host's whole /dev.
func mountDev(dev string) error {
	if err := unix.Mount("tmpfs", dev, "tmpfs", unix.MS_NOSUID|unix.MS_NOEXEC, "mode=0755,size=1m"); err != nil {
		return fmt.Errorf("mount /dev: %w", err)
	}
	for _, n := range devNodes {
		if err := bindDevice(dev, n); err != nil {
			return err
		}
	}
	for name, target := range map[string]string{"fd": "/proc/self/fd", "stdin": "/proc/self/fd/0", "stdout": "/proc/self/fd/1", "stderr": "/proc/self/fd/2"} {
		if err := os.Symlink(target, filepath.Join(dev, name)); err != nil {
			return err
		}
	}
	for _, d := range []string{"pts", "shm"} {
		if err := os.Mkdir(filepath.Join(dev, d), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func bindDevice(dev, name string) error {
	target := filepath.Join(dev, name)
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		return err
	}
	if err := unix.Mount("/dev/"+name, target, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind /dev/%s: %w", name, err)
	}
	return nil
}

func (b *builder) installKernel() error {
	args := []string{"add", b.o.KernelPackage}
	if b.o.KernelFlavour != virtFlavour {
		args = append(args, firmwarePackage)
	}
	return b.apk(args...)
}

const (
	mkinitfsConf = "etc/mkinitfs/mkinitfs.conf"
	// mkinitfsHeld stops apk making an initramfs on every change until
	// generateInitramfs makes the only one the image needs.
	mkinitfsHeld = "disable_trigger=yes # while Crampon builds the image\n"
)

var (
	mkinitfsFeatures = regexp.MustCompile(`(?m)^[# ]*(features)=.*$`)
	mkinitfsHeldLine = regexp.MustCompile("(?m)^" + regexp.QuoteMeta(mkinitfsHeld))
)

func (b *builder) installMkinitfs() error {
	if err := b.apk("add", mkinitfsPackage); err != nil {
		return err
	}
	if err := b.editFile(mkinitfsConf, mkinitfsFeatures, `${1}="`+strings.Join(initfsFeatures(b.o.InitfsFeatures), " ")+`"`); err != nil {
		return err
	}
	if b.o.BootUKI {
		// The hook that makes the UKI makes its initramfs too.
		return b.appendFile(mkinitfsConf, "disable_trigger=yes\n")
	}
	return b.appendFile(mkinitfsConf, mkinitfsHeld)
}

// initfsFeatures is upstream's "base $ROOTFS $INITFS_FEATURES", sorted and
// without duplicates.
func initfsFeatures(extra []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range append([]string{"base", rootfsType}, extra...) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

func (b *builder) configureSystem() error {
	fstab := "# <fs>\t\t<mountpoint>\t<type>\t<opts>\t\t<dump/pass>\n"
	// The initramfs of a UKI or a live ISO has already mounted all there is.
	if b.o.Format != FormatUKI && b.o.Format != FormatISO {
		fstab += fmt.Sprintf("UUID=%s\t/\t\t%s\t%s\t0 1\nUUID=%s\t/boot\t\tvfat\t%s\t0 2\n",
			b.rootUUID, rootfsType, fstabRootOptions, b.espUUID, fstabESPOptions)
	}
	if err := b.writeFile("etc/fstab", []byte(fstab), 0o644); err != nil {
		return err
	}
	if err := b.writeFile("etc/network/interfaces", []byte(defaultInterfaces), 0o644); err != nil {
		return err
	}
	for _, d := range []string{"etc/network/if-post-up.d", "etc/network/if-post-down.d"} {
		if err := b.root.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if len(b.o.Consoles) == 0 {
		return nil
	}
	inittab, err := b.root.ReadFile("etc/inittab")
	if err != nil {
		return err
	}
	info, err := b.root.Stat("etc/inittab")
	if err != nil {
		return err
	}
	for _, port := range b.o.Consoles {
		if err := b.appendFile("etc/securetty", port+"\n"); err != nil {
			return err
		}
		inittab = serialGetty(inittab, port, "/"+gettyPath+" "+port)
	}
	if b.o.ConsoleAutologin || b.o.ImportCredentials {
		if err := b.writeFile(autologinPath, []byte("#!/bin/sh\nexec /bin/login -f root\n"), 0o755); err != nil {
			return err
		}
	}
	if err := b.writeFile(gettyPath, []byte(gettyScript(b.o.ConsoleAutologin, b.o.ImportCredentials)), 0o755); err != nil {
		return err
	}
	return b.writeFile("etc/inittab", inittab, info.Mode().Perm())
}

// autologinPath is the program the consoles' getty runs instead of
// /bin/login to log root in.
const autologinPath = "usr/libexec/crampon/autologin"

// gettyPath runs a console's getty, once the VM has the console (a legacy
// serial port with no UART is not one). It logs root in with
// console_autologin or, with import_credentials, when the hypervisor passed
// spawnah's autologin credential for that console.
const gettyPath = "usr/libexec/crampon/getty"

func gettyScript(autologin, credentials bool) string {
	// It waits here, not by exiting: init sets its own console's terminal
	// modes again each time it respawns an entry that names no device.
	s := "#!/bin/sh\nuntil [ -c \"/dev/$1\" ] && [ \"$(cat \"/sys/class/tty/$1/type\" 2>/dev/null)\" != 0 ]; do sleep 60; done\n"
	login := "exec /sbin/getty -n -l /" + autologinPath + " -L 0 \"$1\" vt100\n"
	switch {
	case autologin:
		return s + login
	case credentials:
		s += "if [ -e \"/run/credentials/@system/systemd.unit-dropin.serial-getty@$1.service\" ]; then\n\t" + login + "fi\n"
	}
	return s + "exec /sbin/getty -L 0 \"$1\" vt100\n"
}

// serialGetty sets port's getty in inittab, replacing its line, commented
// or not, or adding one when Alpine ships none (ttyAMA0, hvc0). The entry
// names no device: busybox init opens the one an entry names before running
// its program, and reports a console the VM lacks on every respawn. The getty
// opens the port itself.
func serialGetty(inittab []byte, port, getty string) []byte {
	line := regexp.MustCompile(`(?m)^[# ]*` + regexp.QuoteMeta(port) + `:.*$`)
	entry := "::respawn:" + getty
	if line.Match(inittab) {
		return line.ReplaceAllLiteral(inittab, []byte(entry))
	}
	return append(bytes.TrimRight(inittab, "\n"), []byte("\n"+entry+"\n")...)
}

func (b *builder) enableServices() error {
	for _, r := range baseServices {
		svc := r.Service
		if r.IfPresent {
			if _, err := b.root.Stat("etc/init.d/" + svc); err != nil {
				if r.Fallback == "" {
					continue
				}
				svc = r.Fallback
			}
		}
		dir := "etc/runlevels/" + r.Runlevel
		if err := b.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := b.root.Symlink("/etc/init.d/"+svc, dir+"/"+svc); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		fmt.Fprintf(b.log, " * service %s added to runlevel %s\n", svc, r.Runlevel)
	}
	return nil
}

// disableGRUBTrigger turns GRUB's package trigger off, with Alpine's own switch,
// until finish removes it again. It runs update-grub, which cannot find the
// root device during the build: its failure would make every later apk command,
// including those in build hooks, report an error.
func (b *builder) disableGRUBTrigger() error {
	return b.writeFile(grubTriggerConf, []byte("disable_trigger=1\n"), 0o644)
}

func (b *builder) installPackages() error {
	if err := b.disableGRUBTrigger(); err != nil {
		return err
	}
	if len(b.o.Packages) > 0 {
		if err := b.apk(append([]string{"add"}, b.o.Packages...)...); err != nil {
			return err
		}
	}
	return b.copyIndexes()
}

// copyIndexes gives the guest the package indexes apk fetched into the
// package cache, which apk otherwise keeps in the guest's /var/cache/apk, so
// apk in build hooks works as it does without the cache. finish removes them.
func (b *builder) copyIndexes() error {
	if b.o.GuestCache == "" {
		return nil
	}
	indexes, err := filepath.Glob(filepath.Join(b.o.GuestCache, "APKINDEX.*.tar.gz"))
	if err != nil {
		return err
	}
	for _, index := range indexes {
		data, err := os.ReadFile(index)
		if err != nil {
			return err
		}
		if err := b.writeFile("var/cache/apk/"+filepath.Base(index), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// copySkeleton copies the staged files into the image. New directories get
// mode 0755; existing directories, including ones reached through symlinks,
// keep their owner, group and mode, and a file replaces any existing file or
// symlink at its path.
func (b *builder) copySkeleton() error {
	if b.o.SkeletonDir == "" {
		return nil
	}
	return filepath.WalkDir(b.o.SkeletonDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(b.o.SkeletonDir, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			_, err := b.resolveDir(rel)
			return err
		case d.Type().IsRegular():
			data, err := os.Open(p)
			if err != nil {
				return err
			}
			defer data.Close()
			info, err := d.Info()
			if err != nil {
				return err
			}
			fmt.Fprintf(b.log, "/%s\n", rel)
			return b.copyFile(rel, data, info.Mode().Perm()&^0o022)
		default:
			return fmt.Errorf("skeleton entry %s is not a regular file or directory", rel)
		}
	})
}

// runScript binds the script's directory at /mnt and runs it there.
func (b *builder) runScript() error {
	if b.o.Script == "" {
		return nil
	}
	// Nothing a package script left running may swap /mnt between the check
	// and the mount.
	b.killStrays()
	mnt, err := b.mountpoint("mnt")
	if err != nil {
		return err
	}
	if err := unix.Mount(filepath.Dir(b.o.Script), mnt, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind script directory: %w", err)
	}
	// The guest writes its report here, which crampon reads on the host.
	if err := unix.Mount("", mnt, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_NODEV|unix.MS_NOSUID, ""); err != nil {
		return fmt.Errorf("remount script directory: %w", err)
	}
	runErr := b.chroot("/mnt", "./"+filepath.Base(b.o.Script))
	// Processes the script left behind would keep /mnt busy.
	b.killStrays()
	if err := unix.Unmount(mnt, unix.MNT_DETACH); err != nil {
		return errors.Join(runErr, fmt.Errorf("unmount /mnt: %w", err))
	}
	return runErr
}

// generateInitramfs makes the initramfs once everything is configured, and
// leaves apk to make it again on kernel upgrades in the guest.
func (b *builder) generateInitramfs() error {
	release, err := b.kernelRelease()
	if err != nil {
		return err
	}
	if err := b.editFile(mkinitfsConf, mkinitfsHeldLine, ""); err != nil {
		return err
	}
	return b.chroot("/", "mkinitfs "+shellQuote(release))
}

// runUKIHook makes the UKI the firmware starts, with the hook that Alpine runs
// in the guest on kernel upgrades. The guest script has configured it.
func (b *builder) runUKIHook() error {
	release, err := b.kernelRelease()
	if err != nil {
		return err
	}
	version, ok := strings.CutSuffix(release, "-"+b.o.KernelFlavour)
	if !ok {
		return fmt.Errorf("kernel %s is not linux-%s's", release, b.o.KernelFlavour)
	}
	if err := b.chroot("/", ukiHook+" "+shellQuote(b.o.KernelFlavour)+" "+shellQuote(version)); err != nil {
		return err
	}
	if info, err := b.root.Lstat(EFIBootDir + "/" + EFILoader(b.o.Arch)); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("the unified kernel image was not created")
	}
	return nil
}

// installGRUB lays out what grub-install --removable would: the EFI image at
// the removable-media fallback path, GRUB's modules, font and environment
// block, and a configuration. Nothing here probes a device. The image's prefix
// is /grub on the partition it was loaded from (the ESP, mounted at /boot in
// the guest), where grub-mkconfig in the running guest rewrites grub.cfg on
// kernel upgrades.
func (b *builder) installGRUB() error {
	efi, ok := efiTargets[b.o.Arch]
	if !ok {
		return fmt.Errorf("no UEFI GRUB target for %s", b.o.Arch)
	}
	for _, d := range []string{EFIBootDir, "boot/grub/" + efi.Platform, "boot/grub/fonts"} {
		if err := b.root.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	script := "cp /usr/lib/grub/" + efi.Platform + "/*.mod /usr/lib/grub/" + efi.Platform + "/*.lst /boot/grub/" + efi.Platform + "/\n" +
		"if [ -f /usr/share/grub/unicode.pf2 ]; then cp /usr/share/grub/unicode.pf2 /boot/grub/fonts/; fi\n" +
		"grub-mkimage -O " + efi.Platform + " -o /" + EFIBootDir + "/" + efi.Loader + " -p /grub " + grubModules
	if err := b.chroot("/", script); err != nil {
		return err
	}
	if info, err := b.root.Stat(EFIBootDir + "/" + efi.Loader); err != nil || info.Size() == 0 {
		return errors.New("GRUB EFI image was not created")
	}
	// An empty environment block, as grub-editenv creates it.
	env := []byte("# GRUB Environment Block\n")
	env = append(env, bytes.Repeat([]byte("#"), 1024-len(env))...)
	if err := b.writeFile("boot/grub/grubenv", env, 0o644); err != nil {
		return err
	}
	return b.writeFile("boot/grub/grub.cfg", []byte(grubConfig(b.o.KernelFlavour, b.rootUUID, b.o.KernelArgs)), 0o644)
}

// grubModules are the modules built into the EFI image.
const grubModules = "part_gpt part_msdos fat ext2 normal linux echo search search_fs_uuid search_label configfile gzio all_video test"

func grubConfig(flavour, rootUUID, args string) string {
	cmdline := strings.TrimSpace("root=UUID=" + rootUUID + " " + args)
	return fmt.Sprintf("set timeout=1\n\nmenuentry 'Alpine Linux' {\n\tlinux /vmlinuz-%s %s\n\tinitrd /initramfs-%s\n}\n", flavour, cmdline, flavour)
}

func (b *builder) finish() error {
	if err := b.restoreScanelf(); err != nil {
		return err
	}
	if b.o.VirtualOwnership {
		if err := b.apk("del", ".crampon-fakeroot"); err != nil {
			return err
		}
		if err := b.recordInventoryAgain(); err != nil {
			return err
		}
	}
	// Nothing is deleted below while anything runs or is mounted in the image.
	b.killStrays()
	if err := b.unmountGuest(); err != nil {
		return err
	}
	if err := b.root.Remove(grubTriggerConf); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := b.root.RemoveAll("run/crampon-fakeroot"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if data, err := b.root.ReadFile("etc/resolv.conf"); err == nil && strings.Contains(string(data), resolvConfMark) {
		if err := b.writeFile("etc/resolv.conf", []byte(defaultResolvConf), 0o644); err != nil {
			return err
		}
	}
	entries, err := fs.ReadDir(b.root.FS(), "var/cache/apk")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if err := b.root.RemoveAll("var/cache/apk/" + e.Name()); err != nil {
			return err
		}
	}
	return nil
}

func shellQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }

func newUUID() (string, error) {
	var u [16]byte
	if _, err := rand.Read(u[:]); err != nil {
		return "", err
	}
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16]), nil
}
