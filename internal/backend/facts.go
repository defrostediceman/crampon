package backend

// Facts mirrored from alpine-make-vm-image (third_party/alpine-make-vm-image).
//
// The native backend follows upstream step by step and produces the same root
// file system layout. Each value below is copied from the vendored upstream
// script, and TestFactsMatchUpstream fails when the script no longer contains
// it. After a backend update (scripts/deps-update-backend.sh), a failing test
// names exactly which behaviour to port.
//
// Deliberate differences from upstream, all in how the image is produced
// rather than what it contains:
//   - no NBD device and no mounted image: the root file system is installed
//     into a directory and the partitions are built from it with
//     mkfs.ext4 -d and mtools, then written into a GPT disk file;
//   - the build runs in private user, mount and PID namespaces, so it can run
//     without root and nothing it starts or mounts outlives it;
//   - /dev in the chroot is a private tmpfs with a few device nodes rather
//     than a bind of the host's /dev;
//   - GRUB is installed (upstream writes startup.nsh for the EFI shell), and
//     the initramfs is regenerated after configuration;
//   - skeleton files never change the owner, group or mode of directories
//     that already exist in the image (Crampon's former adapter patch);
//   - the serial console on aarch64 is ttyAMA0 (QEMU virt's PL011), where
//     upstream uses ttyS0 on every architecture.

const (
	// basePackage is installed with --initdb (upstream: "Installing base system").
	basePackage = "alpine-base"
	// mkinitfsPackage provides the initramfs generator.
	mkinitfsPackage = "mkinitfs"
	// firmwarePackage avoids installing every linux-firmware-* package for
	// kernels other than virt.
	firmwarePackage = "linux-firmware-none"
	// virtFlavour is the kernel flavour that needs no firmware package.
	virtFlavour = "virt"

	// rootfsType is the only root file system Crampon builds.
	rootfsType = "ext4"
	// ext4Label and the ext4 options passed to mkfs.ext4.
	ext4Label    = "root"
	ext4Features = "^64bit"
	ext4Extended = "nodiscard"
	// espLabel is the FAT label of the EFI system partition; fstab mounts it by label.
	espLabel = "EFI"

	// fstabRootOptions and fstabESPOptions are the fstab mount options.
	fstabRootOptions = "relatime"
	fstabESPOptions  = "rw,relatime,fmask=0133,codepage=437,iocharset=ascii,shortname=mixed,utf8,errors=remount-ro"

	// resolvConfMark marks the host resolv.conf copied in for the build; a
	// file that still carries it at the end is replaced with defaults.
	resolvConfMark = "### created by alpine-make-vm-image ###"
	// defaultResolvConf replaces the build-time resolv.conf.
	defaultResolvConf = "# Default nameservers, replace them with your own.\nnameserver 1.1.1.1\nnameserver 2606:4700:4700::1111\n"

	// defaultInterfaces is the network configuration upstream prepares.
	defaultInterfaces = "auto eth0\niface eth0 inet dhcp\n\npost-up /etc/network/if-post-up.d/*\npost-down /etc/network/if-post-down.d/*\n"

	// serialPort is upstream's serial console device, on every architecture;
	// Crampon's per-architecture port comes from the configuration.
	serialPort = "ttyS0"
)

// efiTarget is GRUB's UEFI platform and the removable-media loader path
// (EFI/BOOT/<Loader>) for an architecture. These are Crampon's: upstream
// writes startup.nsh rather than installing GRUB.
type efiTarget struct{ Platform, Loader string }

var efiTargets = map[string]efiTarget{
	"x86_64":  {Platform: "x86_64-efi", Loader: "BOOTX64.EFI"},
	"aarch64": {Platform: "arm64-efi", Loader: "BOOTAA64.EFI"},
}

// grubTriggerConf disables the GRUB package's update-grub trigger while it
// holds disable_trigger=1 (Alpine's grub package).
const grubTriggerConf = "etc/update-grub.conf"

// fsProgs are the guest file system tools: e2fsprogs for ext4 and dosfstools
// for the EFI system partition.
var fsProgs = []string{"e2fsprogs", "dosfstools"}

// serviceRule adds Service to Runlevel. When IfPresent is set the service is
// added only if /etc/init.d/<Service> exists; Fallback, if set, is added
// instead when it does not.
type serviceRule struct {
	Runlevel, Service, Fallback string
	IfPresent                   bool
}

// baseServices are the OpenRC services upstream enables ("Enabling base
// system services"), in upstream order.
var baseServices = []serviceRule{
	{Runlevel: "sysinit", Service: "devfs"},
	{Runlevel: "sysinit", Service: "dmesg"},
	{Runlevel: "sysinit", Service: "mdev"},
	{Runlevel: "sysinit", Service: "hwdrivers"},
	{Runlevel: "sysinit", Service: "cgroups", IfPresent: true},
	{Runlevel: "boot", Service: "modules"},
	{Runlevel: "boot", Service: "hwclock"},
	{Runlevel: "boot", Service: "swap"},
	{Runlevel: "boot", Service: "hostname"},
	{Runlevel: "boot", Service: "sysctl"},
	{Runlevel: "boot", Service: "bootmisc"},
	{Runlevel: "boot", Service: "syslog"},
	{Runlevel: "boot", Service: "seedrng", IfPresent: true, Fallback: "urandom"},
	{Runlevel: "shutdown", Service: "killprocs"},
	{Runlevel: "shutdown", Service: "savecache"},
	{Runlevel: "shutdown", Service: "mount-ro"},
}
