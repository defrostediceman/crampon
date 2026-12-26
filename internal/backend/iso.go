package backend

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// FormatISO is the image format of a live ISO: an ISO 9660 image with the root
// file system in a SquashFS, which liveInit copies into memory.
const FormatISO = "iso"

var isoToolPackages = []string{"busybox", "dosfstools", "mtools", "squashfs-tools", "xorriso"}

// The files of the ISO, whose names ISO 9660 allows as they are.
const (
	isoKernel    = "/BOOT/VMLINUZ"
	isoInitramfs = "/BOOT/INITRD"
	isoRoot      = "/ROOTFS.SFS"
)

// liveInit is /init of a live ISO's initramfs.
//
//go:embed live-init.sh
var liveInit string

// liveFeatures are the mkinitfs features a live ISO boots with, and live is
// Crampon's own, which adds what liveInit runs beyond BusyBox.
var liveFeatures = []string{"cdrom", "squashfs", "live"}

const liveFiles = "/sbin/e2fsck\n/sbin/mkfs.ext4\n/sbin/sfdisk\n"

var notISOLabel = regexp.MustCompile(`[^A-Z0-9]+`)

// newISOLabel returns a volume label of the characters ISO 9660 allows. With a
// random id it is unlike that of any other build: the boot loader and liveInit
// find the ISO by it.
func newISOLabel(name string, id [4]byte) string {
	return fmt.Sprintf("%.23s_%X", notISOLabel.ReplaceAllString(strings.ToUpper(name), "_"), id)
}

// isoDir holds what is made in the image for the ISO. The ISO's root file
// system leaves out all of /boot.
const isoDir = "boot/crampon-iso"

// makeISOLoader makes the ISO's boot loader. As with fetchStub, GRUB is
// installed in the image only for this.
func (b *builder) makeISOLoader() error {
	efi, ok := efiTargets[b.o.Arch]
	if !ok {
		return fmt.Errorf("no UEFI GRUB target for %s", b.o.Arch)
	}
	if err := b.disableGRUBTrigger(); err != nil {
		return err
	}
	if err := b.apk("add", "--virtual", ".crampon-iso", "grub-efi"); err != nil {
		return err
	}
	find := "search --no-floppy --set=root --label " + b.isoLabel + "\nset prefix=($root)/BOOT/GRUB\n"
	if err := b.writeFile(isoDir+"/grub.cfg", []byte(find), 0o644); err != nil {
		return err
	}
	if err := b.chroot("/"+isoDir, "grub-mkimage -O "+efi.Platform+" -o grub.efi -c grub.cfg -p /BOOT/GRUB "+grubModules+" iso9660"); err != nil {
		return err
	}
	return b.apk("del", ".crampon-iso")
}

func isoGRUBConfig(o *Options) string {
	entry := func(title, args string) string {
		return fmt.Sprintf("menuentry '%s' {\n\tlinux %s\n\tinitrd %s\n}\n", title, strings.TrimSpace(isoKernel+" "+o.KernelArgs+args), isoInitramfs)
	}
	first := 0
	if o.Persistence {
		first = 1
	}
	return fmt.Sprintf("set timeout=5\nset default=%d\n\n", first) +
		entry("Alpine Linux (in memory: changes are lost)", "") +
		entry("Alpine Linux (persistent: changes are kept)", " crampon.persistent")
}

// makeLiveInitramfs makes the initramfs the ISO boots with. The image keeps
// Alpine's own configuration of mkinitfs, for a disk setup-disk installs to.
func (b *builder) makeLiveInitramfs() error {
	release, err := b.kernelRelease()
	if err != nil {
		return err
	}
	if err := b.editFile(mkinitfsConf, mkinitfsHeldLine, ""); err != nil {
		return err
	}
	if err := b.writeFile(isoDir+"/init", []byte(strings.ReplaceAll(liveInit, "@LABEL@", b.isoLabel)), 0o755); err != nil {
		return err
	}
	if err := b.writeFile(isoDir+"/features/live.files", []byte(liveFiles), 0o644); err != nil {
		return err
	}
	features := strings.Join(initfsFeatures(append(liveFeatures, b.o.InitfsFeatures...)), " ")
	return b.chroot("/"+isoDir, "mkinitfs -P /"+isoDir+"/features -F "+shellQuote(features)+" -i init -o initramfs "+shellQuote(release))
}

// assembleISO turns the root file system directory into the ISO. It starts
// from a CD through El Torito, and from a USB drive as the disk it also is: an
// MBR whose EFI system partition follows the ISO 9660 file system, which
// leaves the rest of the drive free for liveInit's partition.
func (b *builder) assembleISO() error {
	o := b.o
	work := func(name string) string { return filepath.Join(o.Work, name) }
	if err := os.WriteFile(work("iso.cfg"), []byte(isoGRUBConfig(o)), 0o600); err != nil {
		return err
	}
	in := b.inTools
	made := func(name string) string { return in(filepath.Join(b.dir, isoDir, name)) }
	if err := b.tool(nil, "mksquashfs", in(b.dir), in(work("rootfs.sfs")), "-comp", "zstd", "-quiet", "-no-progress", "-wildcards", "-e", "boot/*"); err != nil {
		return err
	}
	esp := in(work("esp.img"))
	if err := b.tool(nil, "mkfs.fat", "-n", espLabel, "-C", esp, "8192"); err != nil {
		return err
	}
	mtools := []string{"MTOOLS_SKIP_CHECK=1"}
	if err := b.tool(mtools, "mmd", "-i", esp, "::/EFI", "::/EFI/BOOT"); err != nil {
		return err
	}
	if err := b.tool(mtools, "mcopy", "-i", esp, made("grub.efi"), "::/EFI/BOOT/"+EFILoader(o.Arch)); err != nil {
		return err
	}
	if err := b.tool(nil, "xorriso", "-as", "mkisofs", "-quiet", "-iso-level", "3", "-r", "-V", b.isoLabel,
		"-append_partition", "2", "0xef", esp, "-partition_cyl_align", "off",
		"-e", "--interval:appended_partition_2:all::", "-no-emul-boot", "-c", "/BOOT/BOOT.CAT",
		"-o", in(o.Output), "-graft-points",
		isoKernel+"="+in(filepath.Join(b.dir, "boot/vmlinuz-"+o.KernelFlavour)), isoInitramfs+"="+made("initramfs"),
		"/BOOT/GRUB/grub.cfg="+in(work("iso.cfg")), isoRoot+"="+in(work("rootfs.sfs"))); err != nil {
		return err
	}
	return os.Chmod(o.Output, 0o644)
}
