// Package staging snapshots trusted inputs and renders backend build assets.
package staging

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/defrostediceman/crampon/internal/config"
)

type Input struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Staged string `json:"-"`
	SHA256 string `json:"sha256"`
}
type Result struct {
	Root, Skeleton, HookDir, Repositories, GuestScript string
	Inputs                                             []Input
}

func Prepare(root string, cfg *config.Config, branch string) (*Result, error) {
	r := &Result{Root: root, Skeleton: filepath.Join(root, "skeleton"), HookDir: filepath.Join(root, "hook")}
	for _, d := range []string{r.Skeleton, r.HookDir} {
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
	r.Repositories = filepath.Join(root, "repositories")
	var repos strings.Builder
	for _, name := range cfg.Alpine.Repositories {
		fmt.Fprintf(&repos, "%s/%s/%s\n", strings.TrimSuffix(cfg.Alpine.Mirror, "/"), branch, name)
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

// hookRunner runs a build hook in its own process group with a timeout. It
// replaces busybox timeout, whose watchdog outlives the hook by up to a second
// with its cwd and stdio inside the chroot; the backend unmounts the image as
// soon as the guest script exits, and that watchdog made the unmount fail. Here
// the watchdog is reaped before returning, and anything left in the hook's
// process group is killed, so no process remains inside the image.
const hookRunner = `crampon_run_hook() {
	setsid /bin/sh "$2" &
	hook=$!
	(
		trap 'kill "$timer" 2>/dev/null || true; wait "$timer" 2>/dev/null || true; exit 0' TERM
		sleep "$1" &
		timer=$!
		wait "$timer"
		echo "Crampon: $2 timed out after $1 seconds" >&2
		kill -TERM -"$hook" 2>/dev/null || true
		sleep 5
		kill -KILL -"$hook" 2>/dev/null || true
	) &
	watch=$!
	status=0
	wait "$hook" || status=$?
	kill -TERM "$watch" 2>/dev/null || true
	wait "$watch" || true
	kill -KILL -"$hook" 2>/dev/null || true
	return "$status"
}
`

func sh(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
func renderGuestScript(c *config.Config) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\nset -eu\n")
	for _, u := range c.Users {
		password := rand.Text()
		fmt.Fprintf(&b, "addgroup -g %d %s\nadduser -D -u %d -G %s -h %s -s %s %s\nprintf '%%s:%%s\\n' %s %s | chpasswd\n", u.GID, sh(u.Name), u.UID, sh(u.Name), sh(u.Home), sh(u.Shell), sh(u.Name), sh(u.Name), sh(password))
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
	fmt.Fprintf(&b, "printf '%%s\\n' %s > /etc/hostname\n", sh(c.System.Hostname))
	if c.System.Timezone != "UTC" {
		fmt.Fprintf(&b, "ln -sf %s /etc/localtime\nprintf '%%s\\n' %s > /etc/timezone\n", sh("/usr/share/zoneinfo/"+c.System.Timezone), sh(c.System.Timezone))
	}
	b.WriteString(renderNetwork(c))
	if c.SSH.Enabled {
		fmt.Fprintf(&b, "cat > /etc/ssh/sshd_config.d/50-crampon.conf <<'EOF'\nPort %d\nPermitRootLogin no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nEOF\n", c.SSH.Port)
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
		b.WriteString("rc-update add networking boot\n")
	}
	if c.SSH.Enabled {
		b.WriteString("rc-update add sshd default\n")
	}
	if len(c.Hooks.Build) > 0 {
		b.WriteString(hookRunner)
	}
	for i := range c.Hooks.Build {
		fmt.Fprintf(&b, "crampon_run_hook %d /mnt/build-%03d.sh || { echo 'Crampon: build hook %d failed or timed out' >&2; exit 1; }\n", c.Hooks.TimeoutSeconds, i, i)
	}
	b.WriteString("echo 'Crampon: configuring boot loader'\nroot_uuid=$(awk '$2 == \"/\" { sub(/^UUID=/, \"\", $1); print $1; exit }' /etc/fstab)\n[ -n \"$root_uuid\" ] || { echo 'Crampon: root UUID missing from /etc/fstab' >&2; exit 1; }\n")
	serial := ""
	if c.Boot.SerialConsole {
		serial = " console=ttyS0,115200"
	}
	fmt.Fprintf(&b, "printf 'GRUB_TIMEOUT=1\\nGRUB_DISABLE_OS_PROBER=true\\nGRUB_CMDLINE_LINUX_DEFAULT=\"root=UUID=%%s modules=%s%s\"\\n' \"$root_uuid\" > /etc/default/grub\n", strings.Join(c.Kernel.InitramfsFeatures, ","), serial)
	b.WriteString("grub-install --target=x86_64-efi --efi-directory=/boot --boot-directory=/boot --removable --no-nvram\necho 'Crampon: generating GRUB configuration'\ngrub-mkconfig -o /boot/grub/grub.cfg\nrm -f /boot/startup.nsh\n[ -s /boot/EFI/BOOT/BOOTX64.EFI ]\necho 'Crampon: recording guest metadata'\napk info -v > /mnt/packages.txt\nuname_kernel=$(ls /lib/modules | head -n1)\nprintf '{\"kernel_release\":\"%s\",\"root_uuid\":\"%s\"}\\n' \"$uname_kernel\" \"$root_uuid\" > /mnt/guest-report.json\nrm -f /etc/ssh/ssh_host_* /var/lib/dhcpcd/*.lease /var/lib/misc/random-seed\n")
	return b.String()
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
	switch c.Network.Mode {
	case "dhcp":
		fmt.Fprintf(&b, "auto %s\niface %s inet dhcp\n", c.Network.Interface, c.Network.Interface)
	case "static":
		fmt.Fprintf(&b, "auto %s\niface %s inet static\n  address %s\n", c.Network.Interface, c.Network.Interface, c.Network.Address)
		if c.Network.Gateway != "" {
			fmt.Fprintf(&b, "  gateway %s\n", c.Network.Gateway)
		}
	}
	b.WriteString("EOF\n")
	if c.Network.Mode == "static" && len(c.Network.DNS) > 0 {
		b.WriteString("cat > /etc/resolv.conf <<'EOF'\n")
		for _, d := range c.Network.DNS {
			fmt.Fprintf(&b, "nameserver %s\n", d)
		}
		b.WriteString("EOF\n")
	}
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
	depend := "\tafter localmount\n"
	if cfg.FirstBoot.NeedsNetwork {
		depend = "\tneed net\n\tafter localmount\n"
	}
	service := "#!/sbin/openrc-run\nname=\"Crampon first boot\"\ncommand=/usr/libexec/crampon/first-boot-runner\ncommand_background=no\n\ndepend() {\n" + depend + "}\n"
	return os.WriteFile(filepath.Join(initDir, "crampon-first-boot"), []byte(service), 0o755)
}
