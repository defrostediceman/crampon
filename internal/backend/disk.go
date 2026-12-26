package backend

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// partition is one entry of `sfdisk --json`.
type partition struct {
	Start uint64 `json:"start"`
	Size  uint64 `json:"size"`
}

type partitionTable struct {
	PartitionTable struct {
		SectorSize uint64      `json:"sectorsize"`
		Partitions []partition `json:"partitions"`
	} `json:"partitiontable"`
}

// espSize is the EFI system partition's size: it holds the kernels and
// initramfs.
const espSize = 512 << 20

// gptScript is the sfdisk input: upstream's UEFI layout with the ESP size
// Crampon uses.
func gptScript(espSize uint64) string {
	return fmt.Sprintf("label: gpt\nname=efi,type=U,size=%dKiB,bootable\nname=system,type=L\n", espSize>>10)
}

// mbrScript is the same layout for a Raspberry Pi: the boot ROM of a Pi 3
// finds its firmware on a FAT partition (type c) of an MBR.
func mbrScript(espSize uint64) string {
	return fmt.Sprintf("label: dos\ntype=c,size=%dKiB,bootable\ntype=83\n", espSize>>10)
}

// assemble turns the root file system directory into the disk image:
// a partitioned disk file, an ESP holding /boot, and an ext4 root file system.
func (b *builder) assemble() error {
	o, dir := b.o, b.dir
	raw := filepath.Join(o.Work, "disk.raw")
	if err := createSparse(raw, int64(o.Size)); err != nil {
		return err
	}
	layout, err := b.partitionDisk(raw, espSize)
	if err != nil {
		return err
	}
	ss := layout.PartitionTable.SectorSize
	esp, system := layout.PartitionTable.Partitions[0], layout.PartitionTable.Partitions[1]

	espImage := filepath.Join(o.Work, "esp.img")
	if err := b.buildESP(espImage, filepath.Join(dir, "boot"), esp.Size*ss); err != nil {
		return err
	}
	rootImage := filepath.Join(o.Work, "root.img")
	if err := createSparse(rootImage, int64(system.Size*ss)); err != nil {
		return err
	}
	if err := b.tool(nil, "mkfs.ext4", "-q", "-F", "-L", ext4Label, "-U", b.rootUUID, "-O", ext4Features,
		"-E", ext4Extended+",root_owner=0:0", "-d", b.inTools(dir), b.inTools(rootImage)); err != nil {
		return fmt.Errorf("making the root file system (if it is full, raise image.size): %w", err)
	}
	for _, part := range []struct {
		image  string
		offset uint64
	}{{espImage, esp.Start * ss}, {rootImage, system.Start * ss}} {
		if err := copyInto(raw, int64(part.offset), part.image); err != nil {
			return err
		}
		if err := os.Remove(part.image); err != nil {
			return err
		}
	}
	format := qemuFormats[o.Format]
	if format.name == "" {
		return fmt.Errorf("unsupported image format %s", o.Format)
	}
	if o.Format == "raw" {
		// Published with the same mode qemu-img gives a converted image.
		if err := os.Chmod(raw, 0o644); err != nil {
			return err
		}
		if err := os.Rename(raw, o.Output); err != nil {
			return err
		}
	} else {
		args := []string{"convert", "-f", "raw", "-O", format.name}
		if format.options != "" {
			args = append(args, "-o", format.options)
		}
		if err := b.tool(nil, "qemu-img", append(args, b.inTools(raw), b.inTools(o.Output))...); err != nil {
			return err
		}
		if err := os.Remove(raw); err != nil {
			return err
		}
	}
	if format.check {
		if err := b.tool(nil, "qemu-img", "check", "-q", "-f", format.name, b.inTools(o.Output)); err != nil {
			return err
		}
	}
	return b.imageInfo(o.Output, format.name)
}

// qemuFormat is how qemu-img writes and checks one of Crampon's formats.
type qemuFormat struct {
	name    string // qemu-img's format name
	options string // -o creation options
	check   bool   // qemu-img check supports the format
}

var qemuFormats = map[string]qemuFormat{
	"qcow2": {name: "qcow2", check: true},
	"raw":   {name: "raw"},
	"vmdk":  {name: "vmdk", check: true},
	"vhdx":  {name: "vhdx", check: true},
	// Azure takes fixed-size VHDs whose size is exactly the virtual size.
	"vhd": {name: "vpc", options: "subformat=fixed,force_size=on"},
	"vdi": {name: "vdi", check: true},
}

// QemuFormat returns qemu-img's name for one of Crampon's image formats.
func QemuFormat(format string) string { return qemuFormats[format].name }

// ImageInfoFile is written next to the image: qemu-img's view of it, which
// the frontend checks against the configuration.
const ImageInfoFile = "image-info.json"

func (b *builder) imageInfo(image, format string) error {
	cmd, err := b.toolCmd(nil, "qemu-img", "info", "--output=json", "-f", format, b.inTools(image))
	if err != nil {
		return err
	}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("qemu-img info: %w", err)
	}
	return os.WriteFile(filepath.Join(b.o.Work, ImageInfoFile), out, 0o600)
}

func createSparse(name string, size int64) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (b *builder) partitionDisk(raw string, espSize uint64) (*partitionTable, error) {
	cmd, err := b.toolCmd(nil, "sfdisk", "--quiet", "--no-reread", "--no-tell-kernel", b.inTools(raw))
	if err != nil {
		return nil, err
	}
	script := gptScript(espSize)
	if b.o.MBR {
		script = mbrScript(espSize)
	}
	cmd.Stdin = bytes.NewBufferString(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sfdisk: %v: %s", err, out)
	}
	if cmd, err = b.toolCmd(nil, "sfdisk", "--json", b.inTools(raw)); err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("sfdisk --json: %w", err)
	}
	return parseLayout(out)
}

func parseLayout(out []byte) (*partitionTable, error) {
	var t partitionTable
	if err := json.Unmarshal(out, &t); err != nil {
		return nil, fmt.Errorf("parse partition table: %w", err)
	}
	if t.PartitionTable.SectorSize == 0 || len(t.PartitionTable.Partitions) != 2 {
		return nil, errors.New("unexpected partition table: want two partitions")
	}
	return &t, nil
}

// buildESP creates a FAT32 EFI system partition image holding the contents
// of the image's /boot, then empties /boot, which becomes its mount point.
// FAT cannot store symlinks, so they are dropped (Alpine adds /boot/boot -> .),
// as they are when packages install onto a mounted ESP.
func (b *builder) buildESP(image, boot string, size uint64) error {
	err := filepath.WalkDir(boot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type().IsRegular() || d.IsDir() {
			return err
		}
		name := strings.TrimPrefix(p, filepath.Dir(boot))
		if d.Type()&fs.ModeSymlink == 0 {
			// mcopy would copy a device's contents into the ESP.
			return fmt.Errorf("%s is not a regular file or directory", name)
		}
		fmt.Fprintf(b.log, "skipping symlink %s: FAT cannot store it\n", name)
		return os.Remove(p)
	})
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(boot)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("/boot is empty")
	}
	if err := b.tool(nil, "mkfs.fat", "-F", "32", "-n", espLabel, "-i", strings.ReplaceAll(b.espUUID, "-", ""), "-C", b.inTools(image), fmt.Sprint(size>>10)); err != nil {
		return err
	}
	args := []string{"-s", "-p", "-m", "-Q", "-i", b.inTools(image)}
	var names []string
	for _, e := range entries {
		names = append(names, filepath.Join(boot, e.Name()))
	}
	sort.Strings(names)
	for _, n := range names {
		args = append(args, b.inTools(n))
	}
	args = append(args, "::/")
	if err := b.tool([]string{"MTOOLS_SKIP_CHECK=1"}, "mcopy", args...); err != nil {
		return err
	}
	for _, n := range names {
		if err := os.RemoveAll(n); err != nil {
			return err
		}
	}
	return nil
}

// copyInto writes src into dst at offset, skipping all-zero blocks so the
// sparse disk file stays sparse.
func copyInto(dst string, offset int64, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	zero := make([]byte, len(buf))
	pos := offset
	for {
		n, readErr := io.ReadFull(in, buf)
		if n > 0 && !bytes.Equal(buf[:n], zero[:n]) {
			if _, err := out.WriteAt(buf[:n], pos); err != nil {
				_ = out.Close()
				return err
			}
		}
		pos += int64(n)
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			_ = out.Close()
			return readErr
		}
	}
	return out.Close()
}
