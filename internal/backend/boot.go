package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// TestOptions describes one boot test: QEMU and its UEFI firmware are
// installed from Alpine into a root in Work, and Image is booted from there
// until the guest's login prompt (and Expect, if set) appears on its serial
// console.
type TestOptions struct {
	Work         string `json:"work"`         // private work directory; must exist
	Image        string `json:"image"`        // copy of the image to boot, in Work; the test may change it
	Format       string `json:"format"`       // Crampon image format (config.ImageFormats)
	Arch         string `json:"arch"`         // the image's architecture
	APK          string `json:"apk"`          // path of a verified apk.static
	KeysDir      string `json:"keys_dir"`     // Alpine signing keys
	Repositories string `json:"repositories"` // repositories providing QEMU (main and community)
	Expect       string `json:"expect"`       // extended regular expression that must also appear
	Timeout      int    `json:"timeout"`      // seconds to wait for the boot
	Unpacked     uint64 `json:"unpacked"`     // bytes a UKI's root file system takes in memory
	CIDATA       string `json:"cidata"`       // NoCloud seed directory in Work; "" for none
	Cache        string `json:"cache"`        // apk cache directory for the QEMU root; "" for none
	Certificate  string `json:"certificate"`  // PEM: enforce Secure Boot, trusting only this; "" for none
}

// growBy enlarges the disk before booting, as a VM's disk often is, so an
// image with system.grow_root has room to grow.
const growBy = "1G"

// qemuPackages are what booting an image of each architecture needs: the
// system emulator (which ships UEFI firmware), the firmware's variable store
// template and qemu-img.
var qemuPackages = map[string][]string{
	"x86_64":  {"qemu-system-x86_64", "qemu-edk2-i386-vars", "qemu-img"},
	"aarch64": {"qemu-system-aarch64", "qemu-edk2-arm-vars", "qemu-img"},
}

// firmware is the UEFI code and variable store template in the QEMU root.
var firmware = map[string][2]string{
	"x86_64":  {"/usr/share/qemu/edk2-x86_64-code.fd", "/usr/share/qemu/edk2-i386-vars.fd"},
	"aarch64": {"/usr/share/qemu/edk2-aarch64-code.fd", "/usr/share/qemu/edk2-arm-vars.fd"},
}

// secureFirmware is the UEFI code that enforces Secure Boot. QEMU has none
// for aarch64.
var secureFirmware = map[string]string{"x86_64": "/usr/share/qemu/edk2-x86_64-secure-code.fd"}

var (
	// The guest is up at its login prompt or, with console autologin, at
	// root's shell prompt.
	loginPrompt   = regexp.MustCompile(`[A-Za-z0-9-]+ login:|[A-Za-z0-9-]+:~# `)
	kernelVersion = regexp.MustCompile(`Linux version (\S+)`)
	failedService = regexp.MustCompile(`ERROR: (\S+) failed to start`) // OpenRC's
)

// Test boots an image (see TestOptions). It returns ctx.Err() when cancelled.
func Test(ctx context.Context, iso Isolation, o TestOptions, log io.Writer) error {
	if !filepath.IsAbs(o.Work) || !filepath.IsAbs(o.Image) {
		return errors.New("backend: work and image paths must be absolute")
	}
	if _, ok := qemuPackages[o.Arch]; !ok {
		return fmt.Errorf("cannot boot %s images", o.Arch)
	}
	if QemuFormat(o.Format) == "" && o.Format != FormatUKI && o.Format != FormatISO {
		return fmt.Errorf("cannot boot %s images", o.Format)
	}
	if _, err := regexp.Compile(o.Expect); err != nil {
		return fmt.Errorf("expected console output: %w", err)
	}
	return runHelper(ctx, iso, "test", o.Work, o, log)
}

// bootTest runs in the helper.
func bootTest(ctx context.Context, o *TestOptions, log io.Writer) (err error) {
	work, err := filepath.EvalSymlinks(o.Work)
	if err != nil {
		return err
	}
	inWork := func(p string) (string, error) {
		rel, ok := relWithin(o.Work, p)
		if !ok {
			return "", fmt.Errorf("%s is not in the work directory", p)
		}
		return filepath.Join(work, rel), nil
	}
	image, err := inWork(o.Image)
	if err != nil {
		return err
	}
	b := &builder{ctx: ctx, o: &Options{Work: work, APK: o.APK, KeysDir: o.KeysDir, ToolsRepositories: o.Repositories, ToolsCache: o.Cache}, log: log}
	defer func() {
		killStrays()
		cleanup := unmountAll(work)
		if cleanup == nil {
			cleanup = removeTree(filepath.Join(work, "qemu"))
		}
		if err == nil {
			err = cleanup
		}
	}()
	fmt.Fprintf(log, "\n> Installing QEMU for %s\n", o.Arch)
	if err := b.installRoot("qemu", qemuPackages[o.Arch]); err != nil {
		return err
	}
	kvm, err := b.passKVM(o.Arch)
	if err != nil {
		return err
	}
	var seed []string
	if o.CIDATA != "" {
		dir, err := inWork(o.CIDATA)
		if err != nil {
			return err
		}
		// QEMU reads the seed after it has become nobody, which cannot enter
		// the private work directory, so it gets a readable copy in its root.
		if err := copyReadable(dir, filepath.Join(b.tools, "cidata")); err != nil {
			return err
		}
		// QEMU presents the directory, read-only, as a FAT disk labelled cidata.
		seed = []string{"-blockdev", "driver=vvfat,node-name=cidata,dir=/cidata,label=cidata,read-only=on", "-device", "virtio-blk-pci,drive=cidata"}
	}
	// The firmware starts a UKI as the machine's kernel, with no disk.
	info, err := os.Stat(image)
	if err != nil {
		return err
	}
	memory, bootFrom := uint64(512), []string{"-kernel", b.inTools(image)}
	switch o.Format {
	case FormatUKI:
		memory = max(memory, ukiMemory(o.Unpacked, uint64(info.Size())))
	case FormatISO:
		memory += 2 * uint64(info.Size()) >> 20
		bootFrom = []string{"-device", "virtio-scsi-pci", "-drive", "if=none,id=iso,media=cdrom,format=raw,file=" + b.inTools(image), "-device", "scsi-cd,drive=iso"}
	default:
		format := QemuFormat(o.Format)
		if err := b.tool(nil, "qemu-img", "resize", "-q", "-f", format, b.inTools(image), "+"+growBy); err != nil {
			fmt.Fprintf(log, "not enlarging the %s disk: %v\n", o.Format, err)
		}
		bootFrom = []string{"-drive", "if=virtio,format=" + format + ",file=" + b.inTools(image)}
	}
	fw := firmware[o.Arch]
	vars, err := os.ReadFile(filepath.Join(b.tools, fw[1]))
	if err != nil {
		return err
	}
	args := machineArgs(o.Arch, kvm)
	secure := ""
	if o.Certificate != "" {
		if code, ok := secureFirmware[o.Arch]; !ok {
			fmt.Fprintf(log, "booting with Secure Boot off: QEMU has no %s firmware for it\n", o.Arch)
		} else {
			if vars, err = enrolCertificate(vars, o.Certificate); err != nil {
				return err
			}
			fw[0], secure = code, ", Secure Boot"
			// This firmware keeps its variables from the guest in SMM.
			args = append(args, "-machine", "smm=on", "-global", "driver=cfi.pflash01,property=secure,value=on")
		}
	}
	varsPath := filepath.Join(work, "efivars.fd")
	if err := os.WriteFile(varsPath, vars, 0o600); err != nil {
		return err
	}
	args = append(args, "-smp", "2", "-m", fmt.Sprintf("%dM", memory), "-nodefaults",
		"-chardev", "stdio,id=serial0,signal=off")
	args = append(args, serialDevice(o.Arch)...)
	args = append(args,
		"-drive", "if=pflash,format=raw,unit=0,readonly=on,file="+fw[0],
		"-drive", "if=pflash,format=raw,unit=1,file="+b.inTools(varsPath))
	args = append(args, bootFrom...)
	args = append(args,
		"-netdev", "user,id=net0,restrict=on", "-device", "virtio-net-pci,netdev=net0,mac=52:54:00:12:34:56",
		"-device", "virtio-rng-pci", "-display", "none", "-monitor", "none",
		"-sandbox", "on,obsolete=deny,spawn=deny,resourcecontrol=deny")
	// The expected output may come after the guest restarts, such as into an
	// upgraded kernel. With none, a restart is a failure to report at once.
	if o.Expect == "" {
		args = append(args, "-no-reboot")
	}
	// Once set up, QEMU runs as nobody under its seccomp sandbox, so a device
	// emulation bug the guest triggers does not get root.
	args = append(args, "-run-with", "user=65534:65534")
	args = append(args, seed...)
	accel := "emulation"
	if kvm {
		accel = "KVM"
	}
	fmt.Fprintf(log, "\n> Booting the image (%s, %s%s)\n", o.Arch, accel, secure)
	return b.boot(o, args)
}

// passKVM binds /dev/kvm into the QEMU root when the image's architecture is
// the host's and this process can open it.
func (b *builder) passKVM(arch string) (bool, error) {
	if arch != HostArch() {
		return false, nil
	}
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return false, nil
	}
	_ = f.Close()
	target := filepath.Join(b.tools, "dev", "kvm")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		return false, err
	}
	if err := unix.Mount("/dev/kvm", target, "", unix.MS_BIND, ""); err != nil {
		return false, fmt.Errorf("bind /dev/kvm: %w", err)
	}
	return true, nil
}

// machineArgs selects QEMU's machine and CPU: KVM with the host's CPU, or
// emulation of a concrete CPU (the aarch64 firmware barely progresses under
// emulation with -cpu max).
func machineArgs(arch string, kvm bool) []string {
	switch {
	case arch == "x86_64" && kvm:
		return []string{"-machine", "q35,accel=kvm", "-cpu", "host"}
	case arch == "x86_64":
		return []string{"-machine", "q35,accel=tcg", "-cpu", "max"}
	case kvm:
		return []string{"-machine", "virt,accel=kvm,gic-version=host", "-cpu", "host"}
	default:
		return []string{"-machine", "virt,accel=tcg,gic-version=max", "-cpu", "neoverse-n1"}
	}
}

// serialDevice attaches the console to the machine's serial port (q35's
// 16550, virt's built-in PL011).
func serialDevice(arch string) []string {
	if arch == "x86_64" {
		return []string{"-device", "isa-serial,chardev=serial0"}
	}
	return []string{"-serial", "chardev:serial0"}
}

// boot runs QEMU until the console shows the login prompt and the expected
// output, it exits, or the timeout passes.
func (b *builder) boot(o *TestOptions, args []string) error {
	cmd, err := b.toolCmd(nil, "qemu-system-"+o.Arch, args...)
	if err != nil {
		return err
	}
	console := &consoleWatch{}
	if o.Expect != "" {
		console.expect = regexp.MustCompile(o.Expect)
	}
	cmd.Stdout, cmd.Stderr = console, console
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start QEMU: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timeout := time.NewTimer(time.Duration(o.Timeout) * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	stop := func() { _ = cmd.Process.Kill(); <-done } //nolint:errcheck // killed
	var reason error
	for reason == nil {
		select {
		case <-tick.C:
			if console.passed() {
				stop()
				return b.bootPassed(console)
			}
		case exited := <-done:
			// The guest may have printed everything just before it stopped.
			if console.passed() {
				return b.bootPassed(console)
			}
			reason = fmt.Errorf("QEMU exited (%v)", exited)
		case <-timeout.C:
			stop()
			reason = fmt.Errorf("timed out after %ds", o.Timeout)
		case <-b.ctx.Done():
			stop()
			return b.ctx.Err()
		}
	}
	want := "the login prompt"
	if o.Expect != "" {
		want += " and " + o.Expect
	}
	fmt.Fprintf(b.log, "--- last console output ---\n%s\n---\n", tail(console.last(), 120))
	return fmt.Errorf("%s did not appear on the serial console (boot.serial_console): %w", want, reason)
}

// bootPassed reports a passed boot test with the guest's kernel version.
func (b *builder) bootPassed(console *consoleWatch) error {
	kernel := ""
	// the last one, as the guest may have restarted into another
	if m := kernelVersion.FindAllSubmatch(append(console.first(), console.last()...), -1); m != nil {
		kernel = fmt.Sprintf(" (kernel %s)", m[len(m)-1][1])
	}
	// Only the last boot counts, as one that ends in a restart may fail services.
	boot := console.last()
	boot = boot[max(0, bytes.LastIndex(boot, []byte("Linux version "))):]
	failed := map[string]bool{}
	for _, m := range failedService.FindAllSubmatch(boot, -1) {
		failed[string(m[1])] = true
	}
	for _, name := range slices.Sorted(maps.Keys(failed)) {
		fmt.Fprintf(b.log, "warning: the service %s failed to start\n", name)
	}
	fmt.Fprintf(b.log, "boot test passed: Alpine reached its login prompt%s\n", kernel)
	return nil
}

// consoleWatch receives QEMU's output and matches it as it arrives, keeping
// only its start and a bounded tail, so a guest flooding its console costs
// neither memory nor disk.
type consoleWatch struct {
	mu        sync.Mutex
	expect    *regexp.Regexp
	head, end []byte
	login     bool // the login prompt (or root's shell) appeared
	expected  bool // expect matched
}

const (
	consoleHead = 64 << 10  // enough for the kernel's version line
	consoleTail = 256 << 10 // the recent output that is matched and reported
)

func (c *consoleWatch) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := consoleHead - len(c.head); n > 0 {
		c.head = append(c.head, p[:min(n, len(p))]...)
	}
	c.end = append(c.end, p...)
	if !c.login {
		c.login = loginPrompt.Match(c.end)
	}
	if !c.expected {
		c.expected = c.expect == nil || c.expect.Match(c.end)
	}
	if len(c.end) > consoleTail {
		c.end = append([]byte(nil), c.end[len(c.end)-consoleTail/2:]...)
	}
	return len(p), nil
}

func (c *consoleWatch) passed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.login && c.expected
}

func (c *consoleWatch) first() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.head...)
}

func (c *consoleWatch) last() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.end...)
}

// tail returns the last n lines of data.
func tail(data []byte, n int) []byte {
	lines := bytes.Split(bytes.TrimRight(data, "\n"), []byte("\n"))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return bytes.Join(lines, []byte("\n"))
}

// copyReadable copies the regular files of src into a new directory dst,
// readable by any user.
func copyReadable(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ukiMemory is the memory, in MiB, a UKI needs to boot: its root file system
// unpacks into a tmpfs, which takes at most half the memory, while the
// firmware and the stub each still hold the packed image.
func ukiMemory(unpacked, packed uint64) uint64 {
	const slack = 128 << 20
	return (max(2*unpacked, unpacked+2*packed) + slack + 1<<20 - 1) >> 20
}
