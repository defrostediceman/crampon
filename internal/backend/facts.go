package backend

// Values copied from the vendored alpine-make-vm-image script, which
// TestFactsMatchUpstream checks it still contains. How Crampon differs from
// upstream is described in docs/architecture.md.

const (
	basePackage     = "alpine-base"
	mkinitfsPackage = "mkinitfs"
	// firmwarePackage avoids installing every linux-firmware-* package for
	// kernels other than virt.
	firmwarePackage = "linux-firmware-none"
	virtFlavour     = "virt"

	// config.KernelArgs names it on the kernel command line too
	rootfsType   = "ext4"
	ext4Label    = "root"
	ext4Features = "^64bit"
	ext4Extended = "nodiscard"
	// Upstream's fstab mounts the EFI system partition by this label. Crampon's
	// uses its volume ID, as a machine may have another disk with the label.
	espLabel = "EFI"

	fstabRootOptions = "relatime"
	fstabESPOptions  = "rw,relatime,fmask=0133,codepage=437,iocharset=ascii,shortname=mixed,utf8,errors=remount-ro"

	// resolvConfMark marks the host resolv.conf copied in for the build; a
	// file that still carries it at the end is replaced with defaults.
	resolvConfMark    = "### created by alpine-make-vm-image ###"
	defaultResolvConf = "# Default nameservers, replace them with your own.\nnameserver 1.1.1.1\nnameserver 2606:4700:4700::1111\n"

	defaultInterfaces = "auto eth0\niface eth0 inet dhcp\n\npost-up /etc/network/if-post-up.d/*\npost-down /etc/network/if-post-down.d/*\n"
)

// efiTarget is GRUB's UEFI platform, the removable-media loader path
// (EFI/BOOT/<Loader>) and systemd's EFI stub for an architecture. These are
// Crampon's: upstream writes startup.nsh rather than installing GRUB.
type efiTarget struct{ Platform, Loader, Stub string }

var efiTargets = map[string]efiTarget{
	"x86_64":  {Platform: "x86_64-efi", Loader: "BOOTX64.EFI", Stub: "linuxx64.efi.stub"},
	"aarch64": {Platform: "arm64-efi", Loader: "BOOTAA64.EFI", Stub: "linuxaa64.efi.stub"},
}

// EFIBootDir is where the firmware looks for a disk's boot loader, in the
// image, whose /boot is the EFI system partition.
const EFIBootDir = "boot/EFI/BOOT"

// EFILoader is the name of the boot loader there for an architecture.
func EFILoader(arch string) string { return efiTargets[arch].Loader }

// ukiHook is Alpine's kernel hook that makes, and signs, a disk's UKI.
const ukiHook = "/usr/share/kernel-hooks.d/secureboot.hook"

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
