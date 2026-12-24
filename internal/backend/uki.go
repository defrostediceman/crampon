package backend

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
)

// FormatUKI is the image format of a unified kernel image: one EFI program
// holding the kernel, the kernel command line and the whole root file system
// as its initramfs, so it boots without a disk or a boot loader.
const FormatUKI = "uki"

// stubPackage is Alpine's package of systemd's EFI stub, the program a UKI
// starts with: it hands the sections appended to it to the kernel.
const stubPackage = "systemd-efistub"

// ukiTools make the initramfs from the root file system directory.
var ukiToolPackages = []string{"busybox", "zstd"}

// ukiInit is /init, which the kernel runs as PID 1 of an initramfs. The
// kernel mounts /dev only on a root file system it mounts itself, and init
// needs /dev/console.
const ukiInit = `#!/bin/sh
# Crampon: this image's root file system is its initramfs.
mount -t devtmpfs -o nosuid,mode=0755 devtmpfs /dev
exec /sbin/init "$@" </dev/console >/dev/console 2>&1
`

func (b *builder) stubFile() string { return filepath.Join(b.o.Work, "efi.stub") }

// fetchStub takes the EFI stub for the image's architecture from Alpine. Its
// package is installed in the image only while the stub is copied out, and
// before the image's own packages, files and hooks, so a build that cannot
// get it fails early and nothing of the image's decides where it comes from.
func (b *builder) fetchStub() error {
	efi, ok := efiTargets[b.o.Arch]
	if !ok {
		return fmt.Errorf("no EFI stub for %s", b.o.Arch)
	}
	if err := b.apk("add", "--virtual", ".crampon-uki", stubPackage); err != nil {
		return fmt.Errorf("%w (a UKI needs the %s package of the Alpine branch)", err, stubPackage)
	}
	stub, err := b.readRegular("usr/lib/systemd/boot/efi/"+efi.Stub, 16<<20)
	if err != nil {
		return fmt.Errorf("the EFI stub: %w", err)
	}
	if err := os.WriteFile(b.stubFile(), stub, 0o600); err != nil {
		return err
	}
	return b.apk("del", ".crampon-uki")
}

// writeInit gives the image its /init. Nothing in Alpine owns the path: one a
// package or build hook made would be lost here without a word.
func (b *builder) writeInit() error {
	if _, err := b.root.Lstat("init"); err == nil {
		return errors.New("/init exists in the image: a UKI's /init is Crampon's")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return b.writeFile("init", []byte(ukiInit), 0o755)
}

// readRegular reads a regular file of the image, of at most limit bytes. A
// FIFO or device a package or hook left at the path is refused, not read.
func (b *builder) readRegular(name string, limit int64) ([]byte, error) {
	f, err := b.openRegular(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("/%s is larger than %d bytes", name, limit)
	}
	return data, nil
}

func (b *builder) openRegular(name string) (*os.File, error) {
	if info, err := b.root.Stat(name); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("/%s in the image is not a regular file", name)
	}
	return b.root.Open(name)
}

// kernelRelease is the installed kernel's release, the name of its modules
// directory.
func (b *builder) kernelRelease() (string, error) {
	entries, err := fs.ReadDir(b.root.FS(), "lib/modules")
	if err != nil {
		return "", err
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		return "", fmt.Errorf("expected exactly one kernel in /lib/modules, found %d", len(entries))
	}
	return entries[0].Name(), nil
}

// initramfsScript archives the root file system at $1 into $2 and compresses
// it. /boot holds only the kernel, which the UKI carries itself. Inodes are
// renumbered because the archive format keeps 32 bits of them, and hard links
// are told by them. It keeps 32 bits of a file's size too, and cpio would
// write a larger file's size wrong without complaint.
const initramfsScript = `set -o pipefail
cd "$1"
large=$(find . -path './boot/*' -prune -o -type f -size +4194303k -print | head -n 1)
[ -z "$large" ] || { echo "${large#.} is 4 GiB or larger, more than an initramfs can hold" >&2; exit 1; }
find . -path './boot/*' -prune -o -print0 | cpio -0 -o -H newc --renumber-inodes > "$2"
zstd -q -T0 -19 "$2"`

// UKIInfo is what ImageInfoFile holds for a UKI.
type UKIInfo struct {
	// Unpacked is the size of the root file system the kernel unpacks into
	// memory: the VM needs room for it.
	Unpacked uint64 `json:"unpacked"`
}

// assembleUKI turns the root file system directory into the UKI.
func (b *builder) assembleUKI() error {
	o := b.o
	release, err := b.kernelRelease()
	if err != nil {
		return err
	}
	osRelease, err := b.readRegular("etc/os-release", 1<<20)
	if err != nil {
		return err
	}
	stub, err := os.ReadFile(b.stubFile())
	if err != nil {
		return err
	}
	kernel, err := b.openRegular("boot/vmlinuz-" + o.KernelFlavour)
	if err != nil {
		return err
	}
	defer kernel.Close()
	// The stub starts the kernel as an EFI program and does not unpack one.
	if magic := make([]byte, 2); !readsAs(kernel, magic, "MZ") {
		return fmt.Errorf("/boot/vmlinuz-%s is not an EFI program", o.KernelFlavour)
	}
	archive := filepath.Join(o.Work, "initramfs.cpio")
	if err := b.tool(nil, "sh", "-euc", initramfsScript, "sh", b.inTools(b.dir), b.inTools(archive)); err != nil {
		return err
	}
	unpacked, err := os.Stat(archive)
	if err != nil {
		return err
	}
	initramfs := archive + ".zst"
	initrd, err := os.Open(initramfs)
	if err != nil {
		return err
	}
	defer initrd.Close()
	sections := []ukiSection{{name: ".osrel", data: bytes.NewReader(osRelease)}}
	// With every console off there are no arguments.
	if o.KernelArgs != "" {
		sections = append(sections, ukiSection{name: ".cmdline", data: bytes.NewReader([]byte(o.KernelArgs))})
	}
	sections = append(sections,
		ukiSection{name: ".uname", data: bytes.NewReader([]byte(release))},
		ukiSection{name: ".initrd", data: initrd},
		ukiSection{name: ".linux", data: kernel})
	out, err := os.OpenFile(o.Output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if err := errors.Join(writeUKI(out, stub, sections), out.Close()); err != nil {
		return err
	}
	for _, name := range []string{archive, initramfs, b.stubFile()} {
		if err := os.Remove(name); err != nil {
			return err
		}
	}
	if o.SigningKey != "" {
		if err := b.signUKI(); err != nil {
			return err
		}
	}
	info, err := json.Marshal(UKIInfo{Unpacked: uint64(unpacked.Size())})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(o.Work, ImageInfoFile), info, 0o600)
}

// signUKI signs the UKI for Secure Boot.
func (b *builder) signUKI() error {
	unsigned := filepath.Join(b.o.Work, "unsigned.efi")
	if err := os.Rename(b.o.Output, unsigned); err != nil {
		return err
	}
	if err := b.tool(nil, "sbsign", "--key", b.inTools(b.o.SigningKey), "--cert", b.inTools(b.o.SigningCert), "--output", b.inTools(b.o.Output), b.inTools(unsigned)); err != nil {
		return err
	}
	if err := os.Chmod(b.o.Output, 0o644); err != nil {
		return err
	}
	return os.Remove(unsigned)
}

// readsAs reports whether f starts with want, reading into buf.
func readsAs(f io.ReadSeeker, buf []byte, want string) bool {
	_, err := io.ReadFull(f, buf)
	return err == nil && string(buf) == want
}

// ukiSection is one PE section appended to the stub.
type ukiSection struct {
	name string // at most 8 bytes
	data io.ReadSeeker
}

const (
	peSectionHeader = 40
	// Initialised data the loader maps read-only.
	peSectionFlags = 0x40000040
)

// writeUKI writes stub, a PE32+ EFI program, to w with the sections appended:
// each gets a section header in the room the stub's headers leave, its data
// after the stub's own, and the next free address in the loaded image. This
// is what objcopy --add-section does to a stub, for any architecture.
func writeUKI(w io.Writer, stub []byte, sections []ukiSection) error {
	bad := func(what string) error { return fmt.Errorf("the EFI stub is not a PE32+ program: %s", what) }
	le := binary.LittleEndian
	if len(stub) < 0x40 || stub[0] != 'M' || stub[1] != 'Z' {
		return bad("no DOS header")
	}
	coff := int(le.Uint32(stub[0x3c:])) + 4
	if coff < 4 || coff+20 > len(stub) || !bytes.Equal(stub[coff-4:coff], []byte("PE\x00\x00")) {
		return bad("no PE signature")
	}
	count := int(le.Uint16(stub[coff+2:]))
	optional := coff + 20
	table := optional + int(le.Uint16(stub[coff+16:]))
	if table < optional+112 || optional+112 > len(stub) || le.Uint16(stub[optional:]) != 0x20b || table+count*peSectionHeader > len(stub) {
		return bad("no PE32+ optional header")
	}
	sectionAlign, fileAlign := uint64(le.Uint32(stub[optional+32:])), uint64(le.Uint32(stub[optional+36:]))
	// The format's own limits: powers of two, 512 bytes to 64 KiB in the file.
	if fileAlign < 512 || fileAlign > 64<<10 || fileAlign&(fileAlign-1) != 0 || sectionAlign < fileAlign || sectionAlign&(sectionAlign-1) != 0 {
		return bad("invalid alignment")
	}
	// The section headers must fit before the headers end and before the
	// first section's data.
	room := uint64(le.Uint32(stub[optional+60:]))
	var address uint64
	for i := range count {
		h := stub[table+i*peSectionHeader:]
		for _, s := range sections {
			if string(bytes.TrimRight(h[:8], "\x00")) == s.name {
				return fmt.Errorf("the EFI stub already has a %s section", s.name)
			}
		}
		address = max(address, uint64(le.Uint32(h[12:]))+uint64(le.Uint32(h[8:])))
		if raw := uint64(le.Uint32(h[20:])); raw != 0 {
			room = min(room, raw)
		}
	}
	end := table + (count+len(sections))*peSectionHeader
	if uint64(end) > room || end > len(stub) {
		return fmt.Errorf("the EFI stub has no room for %d more section headers", len(sections))
	}
	align := func(n, to uint64) uint64 { return (n + to - 1) / to * to }
	header := bytes.Clone(stub)
	offset := align(uint64(len(stub)), fileAlign)
	sizes := make([]uint64, len(sections))
	for i, s := range sections {
		if len(s.name) > 8 {
			return fmt.Errorf("section name %s is longer than 8 bytes", s.name)
		}
		size, err := s.data.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		if _, err := s.data.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if size == 0 {
			return fmt.Errorf("section %s is empty", s.name)
		}
		sizes[i] = uint64(size)
		address = align(address, sectionAlign)
		raw := align(sizes[i], fileAlign)
		if align(address+sizes[i], sectionAlign) > math.MaxUint32 || offset+raw > math.MaxUint32 {
			return errors.New("the image is larger than the 4 GiB a UKI can be")
		}
		h := header[table+(count+i)*peSectionHeader:][:peSectionHeader]
		clear(h)
		copy(h, s.name)
		le.PutUint32(h[8:], uint32(sizes[i])) // size in memory
		le.PutUint32(h[12:], uint32(address))
		le.PutUint32(h[16:], uint32(raw)) // size in the file
		le.PutUint32(h[20:], uint32(offset))
		le.PutUint32(h[36:], peSectionFlags)
		address += sizes[i]
		offset += raw
	}
	le.PutUint16(header[coff+2:], uint16(count+len(sections)))
	le.PutUint32(header[optional+56:], uint32(align(address, sectionAlign))) // size of the loaded image
	le.PutUint32(header[optional+64:], 0)                                    // checksum: unused by UEFI

	out := bufio.NewWriterSize(w, 1<<20)
	if _, err := out.Write(header); err != nil {
		return err
	}
	pad := func(written uint64) error {
		_, err := out.Write(make([]byte, align(written, fileAlign)-written))
		return err
	}
	if err := pad(uint64(len(header))); err != nil {
		return err
	}
	for i, s := range sections {
		n, err := io.Copy(out, s.data)
		if err != nil {
			return err
		}
		if uint64(n) != sizes[i] {
			return fmt.Errorf("section %s changed while it was written", s.name)
		}
		if err := pad(sizes[i]); err != nil {
			return err
		}
	}
	return out.Flush()
}
