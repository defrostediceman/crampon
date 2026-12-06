package backend

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// elfMachines are the ELF e_machine values of the architectures Crampon builds.
var elfMachines = map[string]uint16{"x86_64": 0x3e, "aarch64": 0xb7}

// binfmtDir is where the kernel lists registered binfmt_misc handlers.
const binfmtDir = "/proc/sys/fs/binfmt_misc"

// HostArch returns this host's Alpine architecture name, or "" if Crampon
// cannot build on it.
func HostArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	}
	return ""
}

// CheckArch reports whether this host can build images for arch: natively,
// or by running the guest's programs through a binfmt_misc emulator (such as
// qemu-user-static) registered with the F flag, which keeps it usable inside
// the build's chroot.
func CheckArch(arch string) error {
	host := HostArch()
	if host == "" {
		return fmt.Errorf("unsupported host architecture %s/%s: Crampon builds on Linux x86_64 and aarch64", runtime.GOOS, runtime.GOARCH)
	}
	if arch == host {
		return nil
	}
	machine, ok := elfMachines[arch]
	if !ok {
		return fmt.Errorf("unsupported image architecture %s", arch)
	}
	// Inside a container binfmt_misc is usually not mounted, although the
	// host's handlers still apply; then try running a program for arch.
	if _, err := os.Stat(filepath.Join(binfmtDir, "status")); err == nil {
		if emulated(binfmtDir, machine) {
			return nil
		}
	} else if err := runs(machine); err == nil {
		return nil
	} else if errors.Is(err, unix.EACCES) {
		return fmt.Errorf("cannot check for an %s emulator: vm.memfd_noexec=2 forbids running the check's in-memory program; lower it to 1, or mount binfmt_misc at %s", arch, binfmtDir)
	}
	return fmt.Errorf("building %s images on this %s host needs an enabled binfmt_misc emulator for %s registered with the F flag (for example from qemu-user-binfmt or qemu-user-static)", arch, host, arch)
}

// emulated reports whether dir lists an enabled handler with the F flag for
// 64-bit little-endian ELF executables of the given machine.
func emulated(dir string, machine uint16) bool {
	if status, err := os.ReadFile(filepath.Join(dir, "status")); err != nil || strings.TrimSpace(string(status)) != "enabled" {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == "status" || e.Name() == "register" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err == nil && handles(string(data), machine) {
			return true
		}
	}
	return false
}

// exitZero is the machine code of a program that exits with status 0.
var exitZero = map[uint16][]byte{
	0x3e: {0xb8, 0x3c, 0, 0, 0, 0x31, 0xff, 0x0f, 0x05},                            // mov eax,60; xor edi,edi; syscall
	0xb7: {0xa8, 0x0b, 0x80, 0xd2, 0x00, 0x00, 0x80, 0xd2, 0x01, 0x00, 0x00, 0xd4}, // mov x8,#93; mov x0,#0; svc #0
}

// runs runs a static ELF program for machine, natively or through an
// emulator, and returns nil if it succeeded. The program is run from a memfd,
// so no file system needs to allow execution. With vm.memfd_noexec=2 that is
// impossible and the error is EACCES.
func runs(machine uint16) error {
	// MFD_EXEC keeps the memfd executable under vm.memfd_noexec=1; kernels
	// before 6.3 reject the flag.
	fd, err := unix.MemfdCreate("crampon-arch-probe", unix.MFD_CLOEXEC|unix.MFD_EXEC)
	if errors.Is(err, unix.EINVAL) {
		fd, err = unix.MemfdCreate("crampon-arch-probe", unix.MFD_CLOEXEC)
	}
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), "crampon-arch-probe")
	defer f.Close()
	if _, err := f.Write(minimalELF(machine, exitZero[machine])); err != nil {
		return err
	}
	cmd := exec.Command("/proc/self/fd/3")
	cmd.ExtraFiles = []*os.File{f} // fd 3, still open when an emulator opens the path
	return cmd.Run()
}

// minimalELF returns a static 64-bit little-endian ELF executable that runs
// code: an ELF header and one loadable segment holding the whole file.
func minimalELF(machine uint16, code []byte) []byte {
	const base, headers = 0x400000, 64 + 56
	b := make([]byte, headers, headers+len(code))
	copy(b, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	le := binary.LittleEndian
	le.PutUint16(b[16:], 2) // ET_EXEC
	le.PutUint16(b[18:], machine)
	le.PutUint32(b[20:], 1)                          // EV_CURRENT
	le.PutUint64(b[24:], base+headers)               // entry
	le.PutUint64(b[32:], 64)                         // program headers
	le.PutUint16(b[52:], 64)                         // ELF header size
	le.PutUint16(b[54:], 56)                         // program header size
	le.PutUint16(b[56:], 1)                          // one program header
	le.PutUint32(b[64:], 1)                          // PT_LOAD
	le.PutUint32(b[68:], 5)                          // R+X
	le.PutUint64(b[80:], base)                       // vaddr
	le.PutUint64(b[88:], base)                       // paddr
	le.PutUint64(b[96:], uint64(headers+len(code)))  // file size
	le.PutUint64(b[104:], uint64(headers+len(code))) // memory size
	le.PutUint64(b[112:], 0x1000)                    // alignment
	return append(b, code...)
}

func handles(entry string, machine uint16) bool {
	enabled, fixed, offset := false, false, ""
	var magic []byte
	for _, line := range strings.Split(entry, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "enabled":
			enabled = true
		case "flags:":
			fixed = strings.Contains(value, "F")
		case "offset":
			offset = value
		case "magic":
			magic, _ = hex.DecodeString(value)
		}
	}
	elf64LE := []byte{0x7f, 'E', 'L', 'F', 2, 1}
	return enabled && fixed && offset == "0" && len(magic) >= 20 &&
		bytes.HasPrefix(magic, elf64LE) && binary.LittleEndian.Uint16(magic[18:20]) == machine
}
