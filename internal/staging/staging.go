// Package staging snapshots trusted inputs and renders backend build assets.
package staging

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
)

type Input struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Staged string `json:"-"`
	SHA256 string `json:"sha256"`
}
type Result struct {
	Root, Skeleton, HookDir, Repositories, KeysDir, GuestScript string
	// SigningKey and SigningCert are the Secure Boot key pair, "" without one.
	SigningKey, SigningCert string
	Inputs                  []Input
}

// ImagesDir holds container images, in an OCI layout, until the first boot.
const ImagesDir = "/var/lib/crampon/images"

func Prepare(root string, cfg *config.Config, branch string) (*Result, error) {
	r := &Result{Root: root, Skeleton: filepath.Join(root, "skeleton"), HookDir: filepath.Join(root, "hook"), KeysDir: filepath.Join(root, "keys")}
	for _, d := range []string{r.Skeleton, r.HookDir, r.KeysDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	for _, f := range cfg.Files {
		dst := filepath.Join(r.Skeleton, filepath.FromSlash(strings.TrimPrefix(f.Destination, "/")))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if f.Source != nil {
			in, err := snapshot(cfg.SourceDir, *f.Source, dst, "file")
			if err != nil {
				return nil, err
			}
			r.Inputs = append(r.Inputs, in)
		} else if err := os.WriteFile(dst, []byte(*f.Content), 0o600); err != nil {
			return nil, err
		}
	}
	for ui, u := range cfg.Users {
		for ki, p := range u.AuthorizedKeysFiles {
			dst := filepath.Join(r.HookDir, fmt.Sprintf("key-%d-%d", ui, ki))
			in, err := snapshot(cfg.SourceDir, p, dst, "authorized_key")
			if err != nil {
				return nil, err
			}
			r.Inputs = append(r.Inputs, in)
		}
	}
	for i, p := range cfg.Hooks.Build {
		dst := filepath.Join(r.HookDir, fmt.Sprintf("build-%03d.sh", i))
		in, err := snapshot(cfg.SourceDir, p, dst, "build_hook")
		if err != nil {
			return nil, err
		}
		r.Inputs = append(r.Inputs, in)
		if err := os.Chmod(dst, 0o700); err != nil {
			return nil, err
		}
	}
	for i, p := range cfg.FirstBoot.Scripts {
		dst := filepath.Join(r.Skeleton, "usr", "libexec", "crampon", fmt.Sprintf("first-boot-%03d.sh", i))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		in, err := snapshot(cfg.SourceDir, p, dst, "first_boot")
		if err != nil {
			return nil, err
		}
		r.Inputs = append(r.Inputs, in)
		if err := os.Chmod(dst, 0o700); err != nil {
			return nil, err
		}
	}
	if len(cfg.FirstBoot.Scripts) > 0 {
		if err := stageFirstBoot(r.Skeleton, cfg, r.Inputs); err != nil {
			return nil, err
		}
	}
	if cfg.Signed() {
		if err := stageKeyPair(r, cfg); err != nil {
			return nil, err
		}
	}
	services := map[string]string{}
	if cfg.HasWiFi() {
		if err := stageWiFi(r.Skeleton, cfg); err != nil {
			return nil, err
		}
		services["crampon-wifi"] = wifiService(cfg)
	}
	if cfg.System.GrowRoot {
		services["crampon-growroot"] = growRootService
	}
	if cfg.HasPodman() {
		dir := filepath.Join(r.Skeleton, "etc", "containers", "kube")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		for _, p := range cfg.Podman.Kube {
			in, err := snapshot(cfg.SourceDir, p, filepath.Join(dir, filepath.Base(p)), "kube")
			if err != nil {
				return nil, err
			}
			r.Inputs = append(r.Inputs, in)
		}
		services["crampon-podman"] = podmanService(cfg)
	}
	if cfg.Network.MAC != "" {
		services["crampon-network-name"] = networkNameService(cfg)
	}
	if cfg.ImportsCredentials() {
		services["crampon-credentials"] = credentialsService(cfg)
		if cfg.SSH.Enabled {
			services["crampon-vsock-ssh"] = vsockSSHService
		}
	}
	for name, body := range services {
		if err := os.MkdirAll(filepath.Join(r.Skeleton, "etc", "init.d"), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(r.Skeleton, "etc", "init.d", name), []byte(body), 0o755); err != nil {
			return nil, err
		}
	}
	r.Repositories = filepath.Join(root, "repositories")
	var repos strings.Builder
	for _, name := range cfg.Alpine.Repositories {
		fmt.Fprintf(&repos, "%s/%s/%s\n", strings.TrimSuffix(cfg.Alpine.Mirror, "/"), branch, name)
	}
	staged := map[string]bool{} // repositories may share a key
	for _, extra := range cfg.Alpine.Extra {
		repos.WriteString(extra.URL + "\n")
		if staged[extra.KeyFile] {
			continue
		}
		staged[extra.KeyFile] = true
		in, err := snapshot(cfg.SourceDir, extra.KeyFile, filepath.Join(r.KeysDir, filepath.Base(extra.KeyFile)), "repository_key")
		if err != nil {
			return nil, err
		}
		r.Inputs = append(r.Inputs, in)
	}
	if err := os.WriteFile(r.Repositories, []byte(repos.String()), 0o600); err != nil {
		return nil, err
	}
	r.GuestScript = filepath.Join(r.HookDir, "configure.sh")
	if err := os.WriteFile(r.GuestScript, []byte(renderGuestScript(cfg)), 0o700); err != nil {
		return nil, err
	}
	return r, nil
}

// stageKeyPair stages the Secure Boot key pair. A disk image gets it, where
// Alpine's secureboot-hook signs the UKI of every kernel upgrade with it; a
// UKI is signed outside the image, which never holds the key.
func stageKeyPair(r *Result, cfg *config.Config) error {
	dir := filepath.Join(r.Root, "uefi-keys")
	if cfg.BootsUKI() {
		dir = filepath.Join(r.Skeleton, "etc", "uefi-keys")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	r.SigningKey, r.SigningCert = filepath.Join(dir, "db.key"), filepath.Join(dir, "db.crt")
	// The manifest lists the certificate, which identifies the key.
	if _, err := snapshot(cfg.SourceDir, cfg.Boot.SecureBoot.Key, r.SigningKey, "secure_boot_key"); err != nil {
		return err
	}
	in, err := snapshot(cfg.SourceDir, cfg.Boot.SecureBoot.Certificate, r.SigningCert, "secure_boot_certificate")
	if err != nil {
		return err
	}
	r.Inputs = append(r.Inputs, in)
	return nil
}

// stageWiFi writes what Alpine's setup-interfaces would. The passphrase stays
// out of the inputs, as the manifest's digest of it could be guessed.
func stageWiFi(root string, cfg *config.Config) error {
	passphrase, err := cfg.WiFiPassphrase()
	if err != nil {
		return fmt.Errorf("network.wifi.passphrase_file: %w", err)
	}
	dir := filepath.Join(root, "etc", "wpa_supplicant")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// In hexadecimal, as wpa_supplicant takes a # after a lone " in a quoted
	// value for a comment. WPA2 uses the key, and WPA3 the passphrase.
	key, err := pbkdf2.Key(sha1.New, passphrase, []byte(cfg.Network.WiFi.SSID), 4096, 32)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "wpa_supplicant.conf"), fmt.Appendf(nil, `ctrl_interface=/run/wpa_supplicant
country=%s
sae_pwe=2
# %s
network={
	ssid=%x
	scan_ssid=1
	key_mgmt=WPA-PSK WPA-PSK-SHA256 SAE
	psk=%x
	sae_password=%x
	ieee80211w=1
}
`, cfg.Network.WiFi.Country, cfg.Network.WiFi.SSID, cfg.Network.WiFi.SSID, key, passphrase), 0o600)
}

// wifiService waits for the wireless interface, which appears once its driver
// has loaded its firmware; Alpine's services would fail without it.
func wifiService(c *config.Config) string {
	return fmt.Sprintf(`#!/sbin/openrc-run
description="Wait for the wireless interface"

depend() {
	after hwdrivers modules
	before wpa_supplicant networking
}

start() {
	ebegin "Waiting for %[1]s"
	timeout 30 sh -c 'until [ -e /sys/class/net/%[1]s ]; do sleep 1; done'
	eend $? "no wireless interface %[1]s"
	return 0 # or OpenRC would try, and wait, again
}
`, c.Network.Interface)
}

// podmanService loads the images that the build left in ImagesDir into Podman's
// storage and starts the kube files, each of them once. Alpine's podman service
// starts the containers at later boots, by their restart policy.
func podmanService(c *config.Config) string {
	var images, files strings.Builder
	for _, image := range c.Podman.Images {
		images.WriteString(" " + sh(image))
	}
	for _, p := range c.Podman.Kube {
		files.WriteString(" " + sh(filepath.Base(p)))
	}
	return `#!/sbin/openrc-run
description="Load container images and start kube files, once"

depend() {
	need sysfs cgroups
	use net
	before podman
}

start() {
	local state=/var/lib/crampon/podman images=` + ImagesDir + ` started="" failed=""
	mkdir -p $state
	# without the images, on a disk that setup-disk installed to, Podman
	# downloads them
	if [ ! -e $state/.loaded ] && [ -e $images ]; then
		ebegin "Loading container images"
		# Podman does not wait for the disk, so a power cut can break its storage.
		if [ -e $state/.loading ]; then
			rm -rf /var/lib/containers/storage /etc/containers/networks/podman-default-kube-network.json
		fi
		touch $state/.loading
		sync
		for image in` + images.String() + `; do
			podman pull -q "oci:$images:$image" >/dev/null || { eend 1; return 1; }
		done
		eend 0
	fi
	for file in` + files.String() + `; do
		[ ! -e "$state/$file" ] || continue
		ebegin "Starting $file"
		podman kube play --replace "/etc/containers/kube/$file" >/dev/null
		if eend $?; then
			started="$started $file"
		else
			failed=1
		fi
	done
	sync
	for file in .loaded $started; do touch "$state/$file"; done
	sync
	rm -rf $images
	[ -z "$failed" ]
}
`
}

func snapshot(base, source, dest, kind string) (Input, error) {
	in, err := config.OpenInput(base, source)
	if err != nil {
		return Input{}, fmt.Errorf("snapshot: %w", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return Input{}, err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), in)
	closeErr := out.Close()
	if copyErr != nil {
		return Input{}, copyErr
	}
	if closeErr != nil {
		return Input{}, closeErr
	}
	return Input{Kind: kind, Source: source, Staged: dest, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func sh(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
func renderGuestScript(c *config.Config) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\nset -eu\n")
	for _, u := range c.Users {
		password := rand.Text()
		// busybox adduser -G also lists the user as a member of its own
		// primary group; delgroup removes only that redundant membership.
		// It does not make the home's parent directory either.
		fmt.Fprintf(&b, "mkdir -p %s\n", sh(filepath.Dir(u.Home)))
		fmt.Fprintf(&b, "addgroup -g %d %s\nadduser -D -u %d -G %s -h %s -s %s %s\ndelgroup %s %s\nprintf '%%s:%%s\\n' %s %s | chpasswd\n", u.GID, sh(u.Name), u.UID, sh(u.Name), sh(u.Home), sh(u.Shell), sh(u.Name), sh(u.Name), sh(u.Name), sh(u.Name), sh(password))
		for _, dir := range homeDirs(c, u) {
			fmt.Fprintf(&b, "chown %d:%d %s\n", u.UID, u.GID, sh(dir))
		}
		for _, g := range u.Groups {
			fmt.Fprintf(&b, "addgroup %s %s\n", sh(u.Name), sh(g))
		}
	}
	for i, u := range c.Users {
		if len(u.AuthorizedKeysFiles) == 0 {
			continue
		}
		fmt.Fprintf(&b, "install -d -m 0700 -o %d -g %d %s/.ssh\n: > %s/.ssh/authorized_keys\n", u.UID, u.GID, sh(u.Home), sh(u.Home))
		for k := range u.AuthorizedKeysFiles {
			fmt.Fprintf(&b, "cat /mnt/key-%d-%d >> %s/.ssh/authorized_keys\nprintf '\\n' >> %s/.ssh/authorized_keys\n", i, k, sh(u.Home), sh(u.Home))
		}
		fmt.Fprintf(&b, "chown %d:%d %s/.ssh/authorized_keys\nchmod 0600 %s/.ssh/authorized_keys\n", u.UID, u.GID, sh(u.Home), sh(u.Home))
	}
	if c.ImportsCredentials() && c.System.HostnameDefault {
		// The credentials service sets the hostname. Without the file, apk
		// upgrade would bring Alpine's own, localhost.
		b.WriteString(": > /etc/hostname\n")
	} else {
		fmt.Fprintf(&b, "printf '%%s\\n' %s > /etc/hostname\n", sh(c.System.Hostname))
	}
	if c.System.Timezone != "UTC" {
		fmt.Fprintf(&b, "ln -sf %s /etc/localtime\nprintf '%%s\\n' %s > /etc/timezone\n", sh("/usr/share/zoneinfo/"+c.System.Timezone), sh(c.System.Timezone))
	}
	b.WriteString(renderNetwork(c))
	if c.SSH.Enabled {
		fmt.Fprintf(&b, "cat > /etc/ssh/sshd_config.d/50-crampon.conf <<'EOF'\nPort %d\nPermitRootLogin no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\n", c.SSH.Port)
		if c.ImportsCredentials() {
			b.WriteString("Match User root\n\tPermitRootLogin prohibit-password\n\tAuthorizedKeysFile " + credentialsDir + "/ssh.authorized_keys.root " + credentialsDir + "/ssh.ephemeral-authorized_keys-all\n")
		}
		b.WriteString("EOF\n")
	}
	if len(c.FirstBoot.Scripts) > 0 {
		b.WriteString("chmod 0700 /usr/libexec/crampon/first-boot-runner /usr/libexec/crampon/first-boot-*.sh\nchmod 0755 /etc/init.d/crampon-first-boot\nrc-update add crampon-first-boot default\n")
	}
	for _, f := range c.Files {
		fmt.Fprintf(&b, "chown %d:%d %s\nchmod %s %s\n", f.UID, f.GID, sh(f.Destination), f.Mode, sh(f.Destination))
	}
	for _, s := range c.Services.Boot {
		fmt.Fprintf(&b, "rc-update add %s boot\n", sh(s))
	}
	for _, s := range c.Services.Default {
		fmt.Fprintf(&b, "rc-update add %s default\n", sh(s))
	}
	if c.Network.Mode != "none" {
		if c.Network.MAC != "" {
			b.WriteString("cat >> /etc/conf.d/networking <<'EOF'\nrc_need=\"${rc_need:+$rc_need }crampon-network-name\"\nEOF\nrc-update add crampon-network-name boot\n")
		}
		if c.HasWiFi() {
			// Alpine is to run it as a user of its own, who could not read its
			// configuration.
			fmt.Fprintf(&b, "printf 'wpa_supplicant_args=\"-i%s\"\\ncommand_user=root:root\\n' >> /etc/conf.d/wpa_supplicant\nrc-update add crampon-wifi boot\nrc-update add wpa_supplicant boot\n", c.Network.Interface)
		}
		b.WriteString("rc-update add networking boot\n")
	}
	if c.SSH.Enabled {
		b.WriteString("rc-update add sshd default\n")
	}
	if c.System.GrowRoot {
		b.WriteString("rc-update add crampon-growroot boot\n")
	}
	if c.HasPodman() {
		b.WriteString("rc-update add podman default\nrc-update add crampon-podman default\n")
	}
	if c.ImportsCredentials() {
		b.WriteString("rc-update add crampon-credentials boot\n")
		if c.SSH.Enabled {
			b.WriteString("rc-update add crampon-vsock-ssh default\n")
		}
	}
	if !c.IsContainer() {
		// The hypervisor's shutdown request is an ACPI power button press, and
		// this handles the button of a Raspberry Pi 5 too.
		b.WriteString("rc-update add acpid default\n")
	}
	switch c.Cloud.Init {
	case "tiny-cloud":
		// Each provider package names itself in tiny-cloud.conf; with several,
		// tiny-cloud detects the cloud at boot.
		cloud := "auto"
		if len(c.Cloud.Providers) == 1 {
			cloud = c.Cloud.Providers[0]
		}
		fmt.Fprintf(&b, "sed -i '/^CLOUD=/d' /etc/tiny-cloud.conf\necho CLOUD=%s >> /etc/tiny-cloud.conf\ntiny-cloud --enable\n", cloud)
	case "cloud-init":
		// setup-cloud-init has it try each cloud it cannot rule out. Without
		// strict_id, any VM may be Amazon EC2: with no seed, SSH and the power
		// button would wait four minutes for EC2's metadata.
		b.WriteString("setup-cloud-init\nprintf 'datasource:\\n  Ec2:\\n    strict_id: true\\n' > /etc/cloud/cloud.cfg.d/05_crampon_ec2.cfg\n")
	}
	if c.IsRaspberryPi() {
		// Most models have no hardware clock. swclock starts from the time of the
		// last shutdown, even where the hardware clock is right.
		b.WriteString(raspberryPiBoot)
		if !slices.Contains(c.Services.Boot, "hwclock") {
			b.WriteString("rc-update del hwclock boot\nrc-update add swclock boot\n")
		}
	}
	for i, p := range c.Hooks.Build {
		// The backend kills anything a hook leaves running before it unmounts.
		fmt.Fprintf(&b, "timeout -k 5 %d /bin/sh /mnt/build-%03d.sh || { echo %s >&2; exit 1; }\n", c.Hooks.TimeoutSeconds, i, sh("Crampon: build hook "+p+" failed or timed out"))
	}
	for i, u := range c.Users {
		fmt.Fprintf(&b, "[ -x %s ] || { echo %s >&2; exit 1; }\n", sh(u.Shell), sh(fmt.Sprintf("Crampon: users[%d].shell: %s is not in the image; add its package", i, u.Shell)))
	}
	if c.IsRaspberryPi() {
		b.WriteString("k=/boot/$(sed -n 's/^kernel=//p' /boot/config.txt | tail -n 1)\n[ -f \"$k\" ] && [ -s \"$k\" ] || { echo 'Crampon: /boot/config.txt needs a kernel= line that names U-Boot in /boot' >&2; exit 1; }\n")
	}
	b.WriteString(renderResolvConf(c))
	// As in Alpine's own cloud and container images, root has no empty
	// password: it is locked unless a build hook set one. Console autologin
	// (boot.console_autologin) does not need it.
	b.WriteString("sed -i 's/^root::/root:*:/' /etc/shadow\n")
	if !c.HasDisk() {
		// A container image has no root partition, kernel or boot loader, and
		// a UKI no root partition or boot loader.
		b.WriteString("root_uuid=\n")
	} else {
		b.WriteString("root_uuid=$(awk '$2 == \"/\" { sub(/^UUID=/, \"\", $1); print $1; exit }' /etc/fstab)\n[ -n \"$root_uuid\" ] || { echo 'Crampon: root UUID missing from /etc/fstab' >&2; exit 1; }\n")
	}
	switch {
	case c.BootsUKI():
		// The backend runs the hook with this, as Alpine does in the running
		// guest on kernel upgrades.
		fmt.Fprintf(&b, "cat > /etc/kernel-hooks.d/secureboot.conf <<'EOF'\n%sEOF\n", hookConfig(c))
	case c.HasDisk():
		// The backend installs GRUB with the same command line; grub-mkconfig
		// in the running guest reads it from /etc/default/grub on kernel
		// upgrades.
		fmt.Fprintf(&b, "printf 'GRUB_TIMEOUT=1\\nGRUB_DISABLE_OS_PROBER=true\\nGRUB_CMDLINE_LINUX_DEFAULT=\"root=UUID=%%s %s\"\\n' \"$root_uuid\" > /etc/default/grub\n", c.KernelArgs())
	}
	if c.System.Physical || c.IsISO() {
		b.WriteString(installList(c))
	}
	b.WriteString("echo 'Crampon: recording guest metadata'\napk --no-network --repositories-file /dev/null info -v > /mnt/packages.txt\n" + providedScript(c) + "uname_kernel=$(ls /lib/modules 2>/dev/null | head -n1)\nprintf '{\"kernel_release\":\"%s\",\"root_uuid\":\"%s\"}\\n' \"$uname_kernel\" \"$root_uuid\" > /mnt/guest-report.json\nrm -f /etc/ssh/ssh_host_* /var/lib/dhcpcd/*.lease /var/lib/misc/random-seed\n")
	return b.String()
}

// hookConfig configures Alpine's secureboot-hook to write the UKI where the
// firmware looks for a disk's boot loader.
func hookConfig(c *config.Config) string {
	disabled := "yes"
	if c.Signed() {
		disabled = "no"
	}
	return fmt.Sprintf(`# Written by Crampon. Alpine rebuilds the unified kernel image with this on
# every kernel upgrade; see /usr/share/kernel-hooks.d/secureboot.hook.
# It reads the root and EFI system partitions from /etc/fstab, so it also holds
# on a disk that setup-disk installs to.
root=$(awk '$1 !~ /^#/ && $2 == "/" { print $1; exit }' /etc/fstab)
esp=$(awk '$1 !~ /^#/ && $2 ~ "^/boot(/efi)?$" && $3 == "vfat" { print $2; exit }' /etc/fstab)
cmdline="root=$root %s"
# An encrypted partition, with the root file system or its LVM volume group, is
# unlocked first: setup-disk names it root.
luks=$(cryptsetup status root 2>/dev/null | awk '$1 == "device:" { print $2 }' || true)
if [ -n "$luks" ]; then
	cmdline="cryptroot=UUID=$(cryptsetup luksUUID "$luks") cryptdm=root $cmdline"
fi
signing_cert="/etc/uefi-keys/db.crt"
signing_key="/etc/uefi-keys/db.key"
signing_disabled=%s
output_dir="$esp/EFI/BOOT"
output_name="%s"
`, c.KernelArgs(), disabled, backend.EFILoader(c.Image.Arch))
}

// raspberryPiBoot has the Raspberry Pi's firmware start U-Boot. Alpine updates
// the firmware in /boot itself, but U-Boot only in /usr/share, so an apk commit
// hook copies it. Alpine's own config.txt, which starts the kernel without
// U-Boot, is turned off.
const raspberryPiBoot = `echo disable_trigger=1 > /etc/update-raspberrypi-bootloader.conf
cat > /boot/config.txt <<'EOF'
# https://www.raspberrypi.com/documentation/computers/config_txt.html
arm_64bit=1
enable_uart=1
kernel=u-boot.bin
include usercfg.txt
EOF
mkdir -p /etc/apk/commit_hooks.d
cat > /etc/apk/commit_hooks.d/crampon-u-boot <<'EOF'
#!/bin/sh
# Written by Crampon: gives the Raspberry Pi's firmware the installed U-Boot.
new=/usr/share/u-boot/rpi_arm64/u-boot.bin
[ "$1" = post-commit ] && [ -e "$new" ] && ! cmp -s "$new" /boot/u-boot.bin || exit 0
cp "$new" /boot/u-boot.new && sync && mv /boot/u-boot.new /boot/u-boot.bin && { sync; exit 0; }
rm -f /boot/u-boot.new
echo "crampon-u-boot: ERROR: /boot still has the old U-Boot" >&2
exit 1
EOF
chmod 0755 /etc/apk/commit_hooks.d/crampon-u-boot
/etc/apk/commit_hooks.d/crampon-u-boot post-commit
`

// installList tells Alpine's lbu which files setup-disk copies to a disk it
// installs to, beyond the changed files of /etc it knows of. It installs the
// packages afresh.
func installList(c *config.Config) string {
	rules := []string{
		"+etc/init.d", // Alpine's own rules take only its links
		"+home", "+root", "+opt", "+srv", "+usr/local", "+usr/libexec/crampon", "+var",
		"-var/cache", "-var/log", "-var/tmp", "-var/lib/apk",
		// lbu loses the extended attributes that container images rely on
		"-var/lib/containers", "-var/lib/crampon/images", "-var/lib/crampon/podman",
		// each machine has its own
		"-etc/ssh/ssh_host_*", "-etc/dropbear/dropbear_*_host_key*", "-etc/machine-id", "-var/lib/dhcpcd", "-var/lib/seedrng", "-var/lib/misc/random-seed",
	}
	for _, u := range c.Users {
		rules = append(rules, "+"+strings.TrimPrefix(u.Home, "/"))
	}
	for _, f := range c.Files {
		rules = append(rules, "+"+strings.TrimPrefix(f.Destination, "/"))
	}
	return "mkdir -p /etc/apk/protected_paths.d\ncat >> /etc/apk/protected_paths.d/lbu.list <<'EOF'\n" + strings.Join(rules, "\n") + "\nEOF\n"
}

// homeDirs returns the user's home and every directory the skeleton creates
// beneath it for configured files. The skeleton is copied in as root before
// the user exists, so these would otherwise stay root-owned.
func homeDirs(c *config.Config, u config.User) []string {
	dirs, seen := []string{u.Home}, map[string]bool{u.Home: true}
	for _, f := range c.Files {
		if !strings.HasPrefix(f.Destination, u.Home+"/") {
			continue
		}
		for d := path.Dir(f.Destination); !seen[d]; d = path.Dir(d) {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	return dirs
}

func renderNetwork(c *config.Config) string {
	var b strings.Builder
	b.WriteString("cat > /etc/network/interfaces <<'EOF'\nauto lo\niface lo inet loopback\n")
	if c.Network.Mode != "none" {
		fmt.Fprintf(&b, "auto %s\n", c.Network.Interface)
	}
	static := func(family, address, gateway string) {
		if address == "" {
			return
		}
		fmt.Fprintf(&b, "iface %s %s static\n  address %s\n", c.Network.Interface, family, address)
		if gateway != "" {
			fmt.Fprintf(&b, "  gateway %s\n", gateway)
		}
	}
	if c.Network.Mode == "dhcp" {
		fmt.Fprintf(&b, "iface %s inet dhcp\n", c.Network.Interface)
	}
	static("inet", c.Network.Address, c.Network.Gateway)
	static("inet6", c.Network.Address6, c.Network.Gateway6)
	if c.HasWiFi() {
		// Services that need the network start after this, so it waits for
		// wpa_supplicant to join, but not for ever.
		fmt.Fprintf(&b, "  pre-up ! [ -e /sys/class/net/%[1]s ] || timeout 30 sh -c 'until grep -q up /sys/class/net/%[1]s/operstate; do sleep 1; done' || true\n", c.Network.Interface)
	}
	b.WriteString("EOF\n")
	return b.String()
}

func networkNameService(c *config.Config) string {
	return fmt.Sprintf(`#!/sbin/openrc-run
description="Name the configured network interface by MAC address"

depend() {
	before networking
}

start() {
	ebegin "Naming network interface %s"
	target=%s
	wanted=%s
	current=
	old=
	target_up=0
	current_up=0
	is_up() {
		flags=$(cat "/sys/class/net/$1/flags" 2>/dev/null) || return 1
		[ $((flags & 1)) -ne 0 ]
	}
	restore_old() {
		[ -n "$old" ] || return 0
		ip link set dev "$old" down >/dev/null 2>&1 || true
		if ! ip link set dev "$old" name "$target"; then
			ewarn "cannot restore interface name $target"
			return 1
		fi
		[ "$target_up" -eq 0 ] || ip link set dev "$target" up
	}
	for address in /sys/class/net/*/address; do
		[ -r "$address" ] || continue
		IFS= read -r found < "$address"
		[ "$found" = "$wanted" ] || continue
		current=${address%%%%/address}
		current=${current##*/}
		break
	done
	if [ -z "$current" ]; then
		eend 1 "no interface has MAC $wanted"
		return 1
	fi
	if [ "$current" = "$target" ]; then
		eend 0
		return 0
	fi
	is_up "$current" && current_up=1
	if [ -e "/sys/class/net/$target" ]; then
		is_up "$target" && target_up=1
		n=0
		old=crampon-old$n
		while [ -e "/sys/class/net/$old" ]; do
			n=$((n + 1))
			old=crampon-old$n
		done
		if ! ip link set dev "$target" down; then
			eend 1 "cannot free interface name $target"
			return 1
		fi
		if ! ip link set dev "$target" name "$old"; then
			[ "$target_up" -eq 0 ] || ip link set dev "$target" up
			eend 1 "cannot free interface name $target"
			return 1
		fi
	fi
	if ! ip link set dev "$current" down; then
		[ "$current_up" -eq 0 ] || ip link set dev "$current" up
		restore_old || true
		eend 1 "cannot rename $current to $target"
		return 1
	fi
	if ! ip link set dev "$current" name "$target"; then
		[ "$current_up" -eq 0 ] || ip link set dev "$current" up
		restore_old || true
		eend 1 "cannot rename $current to $target"
		return 1
	fi
	eend 0
}
`, c.Network.Interface, sh(c.Network.Interface), sh(c.Network.MAC))
}

// renderResolvConf writes the configured name servers. It runs after the
// build hooks, which keep the build host's resolver until then: the image's
// servers (such as 10.0.2.3 under QEMU) are rarely reachable during a build.
func renderResolvConf(c *config.Config) string {
	if c.Network.Mode != "static" || len(c.Network.DNS) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("cat > /etc/resolv.conf <<'EOF'\n")
	for _, d := range c.Network.DNS {
		if ip := net.ParseIP(d); ip.To4() == nil && ip.IsLinkLocalUnicast() {
			d += "%" + c.Network.Interface // or no reply is taken as its
		}
		fmt.Fprintf(&b, "nameserver %s\n", d)
	}
	b.WriteString("EOF\n")
	return b.String()
}

func stageFirstBoot(root string, cfg *config.Config, inputs []Input) error {
	libexec := filepath.Join(root, "usr", "libexec", "crampon")
	initDir := filepath.Join(root, "etc", "init.d")
	if err := os.MkdirAll(initDir, 0o755); err != nil {
		return err
	}
	var runner strings.Builder
	runner.WriteString("#!/bin/sh\nset -eu\nstate=/var/lib/crampon/first-boot\nlog=/var/log/crampon-first-boot.log\ninstall -d -m 0700 \"$state\"\ntouch \"$log\"\nchmod 0600 \"$log\"\n")
	index := 0
	for _, in := range inputs {
		if in.Kind != "first_boot" {
			continue
		}
		marker := fmt.Sprintf("%03d-%s", index, in.SHA256)
		script := fmt.Sprintf("/usr/libexec/crampon/first-boot-%03d.sh", index)
		fmt.Fprintf(&runner, "if [ ! -e \"$state/%s\" ]; then\n  if timeout -k 5 %d /bin/sh %s >>\"$log\" 2>&1; then\n    tmp=\"$state/.%s.$$\"\n    : > \"$tmp\"\n    mv \"$tmp\" \"$state/%s\"\n  else\n    echo 'first-boot script %d failed; retrying next boot' >>\"$log\"\n    exit 1\n  fi\nfi\n", marker, cfg.FirstBoot.TimeoutSeconds, sh(script), marker, marker, index)
		index++
	}
	if err := os.WriteFile(filepath.Join(libexec, "first-boot-runner"), []byte(runner.String()), 0o700); err != nil {
		return err
	}
	depend := "\tafter localmount podman\n"
	if cfg.FirstBoot.NeedsNetwork {
		depend = "\tneed net\n\tafter localmount podman\n"
	}
	service := "#!/sbin/openrc-run\nname=\"Crampon first boot\"\ncommand=/usr/libexec/crampon/first-boot-runner\ncommand_background=no\n\ndepend() {\n" + depend + "}\n"
	return os.WriteFile(filepath.Join(initDir, "crampon-first-boot"), []byte(service), 0o755)
}

// growRootService grows the root partition to the end of its disk and the
// ext4 file system to fill it, online, at every boot; growpart reports
// NOCHANGE once there is nothing to grow. resize2fs runs every time too, as
// it does nothing on a file system that fills its partition: a resize cut
// short, by a power cut say, then finishes at the next boot.
const growRootService = `#!/sbin/openrc-run
description="Grow the root partition and file system to fill the disk"

depend() {
	need root
	before localmount
}

start() {
	ebegin "Growing the root file system"
	# The device mounted at /, by its device number: a UUID could also
	# match another attached copy of the image.
	sys=$(readlink -f "/sys/dev/block/$(mountpoint -d /)")
	# Encrypted by setup-disk, which made it fill the disk.
	if [ -d "$sys/dm" ]; then
		eend 0
		return 0
	fi
	name=$(basename "$sys")
	root=/dev/$name
	if [ ! -r "$sys/partition" ] || [ ! -b "$root" ]; then
		eend 1 "cannot find the root partition"
		return 1
	fi
	part=$(cat "$sys/partition")
	disk=/dev/$(basename "$(dirname "$sys")")
	out=$(growpart "$disk" "$part" 2>&1)
	case $? in
		0) ;;
		1) case "$out" in NOCHANGE*) ;; *) eend 1 "$out"; return 1 ;; esac ;;
		*) eend 1 "$out"; return 1 ;;
	esac
	if ! out=$(resize2fs "$root" 2>&1); then
		eend 1 "$out"
		return 1
	fi
	eend 0
}
`

const credentialsDir = "/run/credentials/@system"

// credentialsService imports the systemd credentials in SMBIOS type 11
// ("io.systemd.credential:NAME=VALUE", or ".binary:" with base64).
func credentialsService(c *config.Config) string {
	return `#!/sbin/openrc-run
description="Import the hypervisor's systemd credentials"

depend() {
	after localmount bootmisc hostname sysctl
	before net sshd crampon-first-boot
}

# tmpfiles writes the files in a tmpfiles.d file as systemd-tmpfiles does,
# for types f and f+ owned by root; it logs and skips other lines.
tmpfiles() {
	while read -r type path mode user group age arg || [ -n "$type" ]; do
		case $type in
			""|\#*) continue ;;
			f|f+|f~|f+~) ;;
			*) ewarn "tmpfiles.extra: $path: type $type is not supported"; continue ;;
		esac
		case $path in
			*/) ewarn "tmpfiles.extra: $path: not a file path"; continue ;;
			/*) ;;
			*) ewarn "tmpfiles.extra: $path: not an absolute path"; continue ;;
		esac
		case $mode in
			[0-7][0-7][0-7]|[0-7][0-7][0-7][0-7]) ;;
			*) ewarn "tmpfiles.extra: $path: mode $mode is not supported"; continue ;;
		esac
		if [ "$user" != root ] || [ "$group" != root ]; then
			ewarn "tmpfiles.extra: $path: only root ownership is supported"
			continue
		fi
		case $type in f|f~) if [ -e "$path" ] || [ -L "$path" ]; then continue; fi ;; esac
		if [ -d "$path" ] && [ ! -L "$path" ]; then
			ewarn "tmpfiles.extra: $path: is a directory"
			continue
		fi
		[ "$arg" != - ] || arg=
		parent=${path%/*}
		parent=${parent:-/}
		if ! mkdir -p "$parent" || ! tmp=$(mktemp "$parent/.crampon-XXXXXX"); then
			ewarn "tmpfiles.extra: $path: cannot create"
			continue
		fi
		# A symlink is removed first: mv would move into its target directory.
		if ! { case $type in *~) printf '%s' "$arg" | base64 -d 2>/dev/null ;; *) printf '%s' "$arg" ;; esac > "$tmp" &&
			chown root:root "$tmp" && chmod "$mode" "$tmp" &&
			{ [ ! -L "$path" ] || rm -f "$path"; } && mv -f "$tmp" "$path"; }; then
			rm -f "$tmp"
			ewarn "tmpfiles.extra: $path: not written"
		fi
	done < "$1"
}

start() {
	ebegin "Importing hypervisor credentials"
	umask 077
	dir=` + credentialsDir + `
	rm -rf "$dir"
	mkdir -p "$dir"
	for raw in /sys/firmware/dmi/entries/11-*/raw; do
		[ -r "$raw" ] || continue
		# The strings follow the formatted area, whose length is the second byte.
		len=$(od -An -j1 -N1 -tu1 "$raw" | tr -d ' ')
		tail -c "+$((len + 1))" "$raw" | tr '\0' '\n' | while IFS= read -r s; do
			case $s in
				io.systemd.credential:*=*) decode=cat ;;
				io.systemd.credential.binary:*=*) decode="base64 -d" ;;
				*) continue ;;
			esac
			s=${s#*:}
			name=${s%%=*}
			case $name in ""|.|..|*[!A-Za-z0-9_.@-]*) continue ;; esac
			printf '%s' "${s#*=}" | $decode > "$dir/$name" 2>/dev/null || rm -f "$dir/$name"
		done
	done
	if [ ! -s /etc/hostname ]; then
		name=$(cat "$dir/system.hostname" 2>/dev/null)
		hostname "${name:-` + c.System.Hostname + `}"
	fi
	[ -s "$dir/tmpfiles.extra" ] && (umask 022 && tmpfiles "$dir/tmpfiles.extra")
	[ -s "$dir/sysctl.extra" ] && sysctl -p "$dir/sysctl.extra" >/dev/null
	eend 0
}
`
}

// vsockSSHService serves sshd on vsock port 22, where spawnah exec and
// systemd-ssh-proxy connect; OpenSSH cannot listen on vsock itself.
const vsockSSHService = `#!/sbin/openrc-run
description="SSH on vsock port 22"
command=/usr/bin/socat
command_args="VSOCK-LISTEN:22,fork EXEC:'/usr/sbin/sshd -i'"
command_background=yes
pidfile=/run/$RC_SVCNAME.pid

depend() {
	need sshd
}

start() {
	# 0x0013 is a virtio socket device.
	if ! grep -qsx 0x0013 /sys/bus/virtio/devices/*/device; then
		einfo "No vsock device"
		return 0
	fi
	modprobe -q vmw_vsock_virtio_transport
	default_start
}
`

// providedScript records which requested packages are installed under
// another package's name, as openssh-client is by openssh-client-default.
func providedScript(c *config.Config) string {
	var names []string
	for _, request := range c.EffectivePackages() {
		if name, _, pinned := strings.Cut(request, "="); !pinned {
			names = append(names, sh(name))
		}
	}
	return "for p in " + strings.Join(names, " ") + "; do apk --no-network --repositories-file /dev/null info -e \"$p\" >/dev/null && echo \"$p\"; done > /mnt/provided.txt\n"
}
