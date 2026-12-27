package backend

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

func TestParseSubordinate(t *testing.T) {
	data := "other:100000:65536\nbuilder:200000:1000\nbuilder:300000:65536\n1001:400000:70000\n"
	if got, err := parseSubordinate(strings.NewReader(data), "/etc/subuid", "builder", 1000); err != nil || got != 300000 {
		t.Fatalf("by name: got %d, %v", got, err)
	}
	if got, err := parseSubordinate(strings.NewReader(data), "/etc/subgid", "nobody-here", 1001); err != nil || got != 400000 {
		t.Fatalf("by uid: got %d, %v", got, err)
	}
	if _, err := parseSubordinate(strings.NewReader(data), "/etc/subuid", "missing", 5); err == nil {
		t.Fatal("missing user was accepted")
	}
}

func TestIsolationString(t *testing.T) {
	for _, tc := range []struct {
		isolation Isolation
		want      string
	}{
		{Isolation{}, "root"},
		{Isolation{Rootless: true}, "rootless (user namespace)"},
	} {
		if got := tc.isolation.String(); got != tc.want {
			t.Errorf("Isolation.String() = %q, want %q", got, tc.want)
		}
	}
}

func TestPartitionLayout(t *testing.T) {
	out := []byte(`{"partitiontable":{"label":"gpt","sectorsize":512,"partitions":[{"node":"d1","start":2048,"size":1048576},{"node":"d2","start":1050624,"size":3143647}]}}`)
	layout, err := parseLayout(out)
	if err != nil {
		t.Fatal(err)
	}
	if p := layout.PartitionTable.Partitions[1]; layout.PartitionTable.SectorSize != 512 || p.Start != 1050624 || p.Size != 3143647 {
		t.Fatalf("unexpected layout: %+v", layout)
	}
	if _, err := parseLayout([]byte(`{"partitiontable":{"sectorsize":512,"partitions":[]}}`)); err == nil {
		t.Fatal("empty partition table accepted")
	}
}

func TestCopyIntoKeepsDiskSparse(t *testing.T) {
	d := t.TempDir()
	src, dst := filepath.Join(d, "src"), filepath.Join(d, "dst")
	payload := make([]byte, 3<<20)
	copy(payload[(2<<20)+5:], "data")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createSparse(dst, 8<<20); err != nil {
		t.Fatal(err)
	}
	if err := copyInto(dst, 1<<20, src); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[1<<20:(1<<20)+len(payload)], payload) {
		t.Fatal("copied data differs")
	}
	var st syscall.Stat_t
	if err := syscall.Stat(dst, &st); err != nil {
		t.Fatal(err)
	}
	if st.Blocks*512 > 2<<20 {
		t.Fatalf("zero blocks were written: %d bytes allocated", st.Blocks*512)
	}
}

func TestInitfsFeaturesAndGRUBConfig(t *testing.T) {
	if got := strings.Join(initfsFeatures([]string{"virtio", "scsi", "ext4"}), " "); got != "base ext4 scsi virtio" {
		t.Fatalf("initfsFeatures = %q", got)
	}
	cfg := grubConfig("virt", "u-u-i-d", "modules=scsi,virtio console=ttyS0,115200")
	for _, want := range []string{"linux /vmlinuz-virt root=UUID=u-u-i-d modules=scsi,virtio console=ttyS0,115200\n", "initrd /initramfs-virt\n"} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("grub.cfg lacks %q:\n%s", want, cfg)
		}
	}
}

// Alpine makes the initramfs again on a kernel upgrade only without the line
// that holds it back during the build.
func TestMkinitfsIsReleased(t *testing.T) {
	d := t.TempDir()
	root, err := os.OpenRoot(d)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	b := &builder{root: root, dir: d}
	const own = "features=\"base\"\ndisable_trigger=yes\n"
	if err := b.writeFile(mkinitfsConf, []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.appendFile(mkinitfsConf, mkinitfsHeld); err != nil {
		t.Fatal(err)
	}
	if err := b.editFile(mkinitfsConf, mkinitfsHeldLine, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(d, mkinitfsConf)); err != nil || string(got) != own {
		t.Fatalf("%q %v", got, err)
	}
}

func TestUnescapeMountPath(t *testing.T) {
	if got := unescapeMountPath(`/tmp/a\040b\134c`); got != `/tmp/a b\c` {
		t.Fatalf("got %q", got)
	}
}

func TestImageWritesFollowGuestSymlinks(t *testing.T) {
	d := t.TempDir()
	root, err := os.OpenRoot(d)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	b := &builder{root: root, dir: d}
	for _, dir := range []string{"run", "etc/crontabs", "var/spool/cron", "usr/bin"} {
		if err := os.MkdirAll(filepath.Join(d, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// As in alpine-baselayout: a relative and an absolute directory symlink.
	if err := os.Symlink("../run", filepath.Join(d, "var/run")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/crontabs", filepath.Join(d, "var/spool/cron/crontabs")); err != nil {
		t.Fatal(err)
	}
	if err := b.writeFile("var/run/app.pid", []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.writeFile("var/spool/cron/crontabs/root", []byte("cron"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.writeFile("new/dir/file", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{"run/app.pid": "1", "etc/crontabs/root": "cron", "new/dir/file": "x"} {
		if got, err := os.ReadFile(filepath.Join(d, file)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", file, got, err, want)
		}
	}
	// Replacing a hard-linked file leaves the other link alone.
	if err := os.WriteFile(filepath.Join(d, "usr/bin/a"), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(d, "usr/bin/a"), filepath.Join(d, "usr/bin/b")); err != nil {
		t.Fatal(err)
	}
	if err := b.writeFile("usr/bin/a", []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(d, "usr/bin/b")); string(got) != "old" {
		t.Fatalf("hard link was rewritten: %q", got)
	}
	// A symlink chain that loops is an error, not a hang.
	if err := os.Symlink("loop", filepath.Join(d, "loop")); err != nil {
		t.Fatal(err)
	}
	if err := b.writeFile("loop/x", nil, 0o644); err == nil {
		t.Fatal("symlink loop was accepted")
	}
}

func TestSerialGetty(t *testing.T) {
	inittab := "tty1::respawn:/sbin/getty 38400 tty1\n#ttyS0::respawn:/sbin/getty -L 0 ttyS0 vt100\n"
	// Alpine's own line is replaced, and no entry names the port as its
	// device, which init would open and report missing.
	if got := string(serialGetty([]byte(inittab), "ttyS0", "/g ttyS0")); got != "tty1::respawn:/sbin/getty 38400 tty1\n::respawn:/g ttyS0\n" {
		t.Fatalf("ttyS0: %q", got)
	}
	if got := string(serialGetty([]byte(inittab), "hvc0", "/g hvc0")); got != inittab+"::respawn:/g hvc0\n" {
		t.Fatalf("hvc0: %q", got)
	}
}

func TestGettyScript(t *testing.T) {
	cred := "/run/credentials/@system/systemd.unit-dropin.serial-getty@$1.service"
	for _, c := range []struct {
		autologin, credentials, plain, cred bool
	}{{true, true, false, false}, {false, true, true, true}, {false, false, true, false}} {
		s := gettyScript(c.autologin, c.credentials)
		if !strings.HasPrefix(s, "#!/bin/sh\nuntil [ -c \"/dev/$1\" ] && [ \"$(cat \"/sys/class/tty/$1/type\" 2>/dev/null)\" != 0 ]; do sleep 60; done\n") ||
			strings.Contains(s, "-l /"+autologinPath) != (c.autologin || c.credentials) ||
			strings.Contains(s, "getty -L 0") != c.plain || strings.Contains(s, cred) != c.cred {
			t.Fatalf("autologin %v, credentials %v: %q", c.autologin, c.credentials, s)
		}
	}
}

func TestEmulated(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("status", "enabled\n")
	write("qemu-aarch64", "enabled\ninterpreter /usr/bin/qemu-aarch64-static\nflags: F\noffset 0\nmagic 7f454c460201010000000000000000000200b700\nmask ffffffffffffff00fffffffffffffffffeffffff\n")
	write("qemu-riscv64", "enabled\ninterpreter /usr/bin/qemu-riscv64\nflags: \noffset 0\nmagic 7f454c460201010000000000000000000200f300\n")
	if !emulated(dir, elfMachines["aarch64"]) {
		t.Fatal("aarch64 handler with F flag not found")
	}
	if emulated(dir, elfMachines["x86_64"]) {
		t.Fatal("no x86_64 handler is registered")
	}
	if emulated(dir, 0xf3) {
		t.Fatal("a handler without the F flag must not count")
	}
	write("status", "disabled\n")
	if emulated(dir, elfMachines["aarch64"]) {
		t.Fatal("binfmt_misc is disabled")
	}
}

func TestRunsNativeProgram(t *testing.T) {
	if err := runs(elfMachines[HostArch()]); err != nil {
		t.Fatalf("the probe program for this host's own architecture did not run: %v", err)
	}
}

// The aarch64 firmware barely progresses under emulation with -cpu max.
func TestMachineArgsAndTail(t *testing.T) {
	if got := strings.Join(machineArgs("aarch64", false), " "); !strings.Contains(got, "accel=tcg") || !strings.Contains(got, "neoverse-n1") {
		t.Fatalf("emulated aarch64: %s", got)
	}
	if got := strings.Join(machineArgs("x86_64", true), " "); !strings.Contains(got, "accel=kvm") || !strings.Contains(got, "-cpu host") {
		t.Fatalf("x86_64 with KVM: %s", got)
	}
	if got := string(tail([]byte("a\nb\nc\n"), 2)); got != "b\nc" {
		t.Fatalf("tail: %q", got)
	}
}

func TestWriteOCIKeepsLinksAndOwners(t *testing.T) {
	work := t.TempDir()
	dir := filepath.Join(work, "rootfs")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "busybox"), []byte("bb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "bin", "busybox"), filepath.Join(dir, "bin", "sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/busybox", filepath.Join(dir, "bin", "ls")); err != nil {
		t.Fatal(err)
	}
	sock, err := net.Listen("unix", filepath.Join(dir, "bin", "socket"))
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	b := &builder{ctx: context.Background(), o: &Options{Work: work, Arch: "aarch64", Size: 1 << 20, Container: &ContainerOptions{Name: "t", Tag: "1", Cmd: []string{"/bin/sh"}}}, log: io.Discard}
	if err := b.writeOCI(dir, filepath.Join(work, "image.tar")); err != nil {
		t.Fatal(err)
	}
	layer, _, err := b.writeLayer(dir, filepath.Join(work, "check.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(layer.path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*tar.Header{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[hdr.Name] = hdr
	}
	if h := got["bin/"]; h == nil || h.Typeflag != tar.TypeDir {
		t.Fatalf("bin/ missing: %v", got)
	}
	if h := got["bin/sh"]; h == nil || h.Typeflag != tar.TypeLink || h.Linkname != "bin/busybox" {
		t.Fatalf("bin/sh should be a hard link to bin/busybox: %+v", h)
	}
	if h := got["bin/ls"]; h == nil || h.Typeflag != tar.TypeSymlink || h.Linkname != "/bin/busybox" {
		t.Fatalf("bin/ls should be a symlink: %+v", h)
	}
	if h := got["bin/busybox"]; h == nil || h.Uid != os.Getuid() || h.Uname != "" {
		t.Fatalf("owner should be the numeric owner only: %+v", h)
	}
	if _, ok := got["bin/socket"]; ok {
		t.Fatal("a socket must be left out")
	}
	b.o.Size = 1 // smaller than busybox (its hard link adds nothing)
	if _, _, err := b.writeLayer(dir, filepath.Join(work, "small.tar.gz")); err == nil || !strings.Contains(err.Error(), "image.size") {
		t.Fatalf("want the size cap, got %v", err)
	}
	b.o.Size = 1 << 20
	if err := os.WriteFile(filepath.Join(dir, ".wh.etc"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.writeLayer(dir, filepath.Join(work, "wh.tar.gz")); err == nil || !strings.Contains(err.Error(), "whiteout") {
		t.Fatalf("want the whiteout refusal, got %v", err)
	}
}

func TestConsoleWatch(t *testing.T) {
	c := &consoleWatch{expect: regexp.MustCompile(`FIRST-BOOT-OK`)}
	_, _ = c.Write([]byte("Linux version 7.3.7-1-virt (builder)\nweb-01 lo"))
	_, _ = c.Write([]byte("gin: "))
	if c.passed() {
		t.Fatal("passed before the expected output")
	}
	flood := bytes.Repeat([]byte("x"), consoleTail)
	for range 8 {
		_, _ = c.Write(flood)
	}
	_, _ = c.Write([]byte("FIRST-BOOT-OK\n"))
	if !c.passed() || len(c.last()) > consoleTail+64 || !bytes.Contains(c.first(), []byte("Linux version")) {
		t.Fatalf("passed=%v tail=%d", c.passed(), len(c.last()))
	}
	failure := "\x1b[31;01m*\x1b[0m ERROR: web failed to start\r\n"
	_, _ = c.Write([]byte(strings.ReplaceAll(failure, "web", "old") + "Linux version 7.3.7-1-virt (builder)\n" + failure + failure))
	var log bytes.Buffer
	if err := (&builder{log: &log}).bootPassed(c); err != nil || log.String() != "warning: the service web failed to start\nboot test passed: Alpine reached its login prompt (kernel 7.3.7-1-virt)\n" {
		t.Fatalf("error %v, log %q", err, log.String())
	}
}
