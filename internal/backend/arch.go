package backend

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	if emulated(binfmtDir, machine) {
		return nil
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
