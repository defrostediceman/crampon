package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
	CIDATA       string `json:"cidata"`       // directory attached as a NoCloud seed; "" for none
	Grow         string `json:"grow"`         // enlarge the disk by this much first (qemu-img resize); "" for not
	Console      string `json:"console"`      // file receiving the serial console, in Work
}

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

var (
	loginPrompt   = regexp.MustCompile(`[A-Za-z0-9-]+ login:`)
	alpineStarted = regexp.MustCompile(`Welcome to Alpine Linux|[A-Za-z0-9-]+ login:`)
	kernelVersion = regexp.MustCompile(`Linux version (\S+)`)
)

// Test boots an image (see TestOptions). It returns ctx.Err() when cancelled.
func Test(ctx context.Context, iso Isolation, o TestOptions, ro RunOptions) error {
	if !filepath.IsAbs(o.Work) || !filepath.IsAbs(o.Image) {
		return errors.New("backend: work and image paths must be absolute")
	}
	if _, ok := qemuPackages[o.Arch]; !ok {
		return fmt.Errorf("cannot boot %s images", o.Arch)
	}
	if QemuFormat(o.Format) == "" {
		return fmt.Errorf("cannot boot %s images", o.Format)
	}
	if _, err := regexp.Compile(o.Expect); err != nil {
		return fmt.Errorf("expected console output: %w", err)
	}
	return runHelper(ctx, iso, "test", o.Work, o, ro)
}

// bootTest runs in the helper.
func bootTest(ctx context.Context, o *TestOptions, log io.Writer) (err error) {
	work, err := filepath.EvalSymlinks(o.Work)
	if err != nil {
		return err
	}
	inWork := func(p string) (string, error) {
		rel, err := filepath.Rel(o.Work, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", fmt.Errorf("%s is not in the work directory", p)
		}
		return filepath.Join(work, rel), nil
	}
	image, err := inWork(o.Image)
	if err != nil {
		return err
	}
	console, err := inWork(o.Console)
	if err != nil {
		return err
	}
	b := &builder{ctx: ctx, o: &Options{Work: work, APK: o.APK, KeysDir: o.KeysDir, ToolsRepositories: o.Repositories}, log: log}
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
	seed, err := b.attachSeed(o.CIDATA)
	if err != nil {
		return err
	}
	format := QemuFormat(o.Format)
	if o.Grow != "" {
		if err := b.tool(nil, "qemu-img", "resize", "-q", "-f", format, b.inTools(image), "+"+o.Grow); err != nil {
			fmt.Fprintf(log, "not enlarging the %s disk: %v\n", o.Format, err)
		}
	}
	fw := firmware[o.Arch]
	vars, err := os.ReadFile(filepath.Join(b.tools, fw[1]))
	if err != nil {
		return err
	}
	varsPath := filepath.Join(work, "efivars.fd")
	if err := os.WriteFile(varsPath, vars, 0o600); err != nil {
		return err
	}
	args := machineArgs(o.Arch, kvm)
	args = append(args, "-smp", "2", "-m", "512M", "-nodefaults",
		"-chardev", "stdio,id=serial0,signal=off")
	args = append(args, serialDevice(o.Arch)...)
	args = append(args,
		"-drive", "if=pflash,format=raw,unit=0,readonly=on,file="+fw[0],
		"-drive", "if=pflash,format=raw,unit=1,file="+b.inTools(varsPath),
		"-drive", "if=virtio,format="+format+",file="+b.inTools(image),
		"-device", "virtio-rng-pci", "-display", "none", "-monitor", "none", "-no-reboot")
	args = append(args, seed...)
	accel := "emulation"
	if kvm {
		accel = "KVM"
	}
	fmt.Fprintf(log, "\n> Booting %s (%s, %s)\n", filepath.Base(o.Image), o.Arch, accel)
	return b.boot(o, args, console)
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

// attachSeed binds a NoCloud seed directory into the QEMU root and returns
// the QEMU arguments that present it, read-only, as a FAT disk labelled
// cidata.
func (b *builder) attachSeed(dir string) ([]string, error) {
	if dir == "" {
		return nil, nil
	}
	target := filepath.Join(b.tools, "cidata")
	if err := os.Mkdir(target, 0o755); err != nil {
		return nil, err
	}
	if err := unix.Mount(dir, target, "", unix.MS_BIND, ""); err != nil {
		return nil, fmt.Errorf("bind %s: %w", dir, err)
	}
	return []string{"-blockdev", "driver=vvfat,node-name=cidata,dir=/cidata,label=cidata,read-only=on", "-device", "virtio-blk-pci,drive=cidata"}, nil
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
func (b *builder) boot(o *TestOptions, args []string, console string) error {
	out, err := os.OpenFile(console, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	cmd, err := b.toolCmd(nil, "qemu-system-"+o.Arch, args...)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start QEMU: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	expect := regexp.MustCompile(o.Expect)
	passed := func() bool {
		data, _ := os.ReadFile(console)
		return loginPrompt.Match(data) && (o.Expect == "" || expect.Match(data))
	}
	timeout := time.NewTimer(time.Duration(o.Timeout) * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var exited error
	stop := func() { _ = cmd.Process.Kill(); <-done }
loop:
	for {
		select {
		case <-tick.C:
			if passed() {
				stop()
				break loop
			}
		case exited = <-done:
			break loop
		case <-timeout.C:
			stop()
			break loop
		case <-b.ctx.Done():
			stop()
			return b.ctx.Err()
		}
	}
	data, _ := os.ReadFile(console)
	switch {
	case loginPrompt.Match(data) && (o.Expect == "" || expect.Match(data)):
		kernel := ""
		if m := kernelVersion.FindSubmatch(data); m != nil {
			kernel = fmt.Sprintf(" (kernel %s)", m[1])
		}
		fmt.Fprintf(b.log, "boot test passed: UEFI fallback loader reached Alpine%s\n", kernel)
		return nil
	case !alpineStarted.Match(data):
		err = errors.New("Alpine did not reach userspace")
	case !loginPrompt.Match(data):
		err = errors.New("the login prompt was not reached")
	default:
		err = fmt.Errorf("expected console output not found: %s", o.Expect)
	}
	if exited != nil {
		err = fmt.Errorf("%w (QEMU: %v)", err, exited)
	} else if !passed() {
		err = fmt.Errorf("%w within %ds", err, o.Timeout)
	}
	fmt.Fprintf(b.log, "--- last console output ---\n%s\n---\n", tail(data, 120))
	return err
}

// tail returns the last n lines of data.
func tail(data []byte, n int) []byte {
	lines := bytes.Split(bytes.TrimRight(data, "\n"), []byte("\n"))
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return bytes.Join(lines, []byte("\n"))
}
