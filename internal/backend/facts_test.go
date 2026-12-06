package backend

import (
	"regexp"
	"strings"
	"testing"

	upstream "github.com/defrostediceman/crampon/third_party/alpine-make-vm-image"
)

// TestFactsMatchUpstream fails when the vendored alpine-make-vm-image no
// longer contains a behaviour the native backend copies. Port the change in
// facts.go (and the step that uses it), then update the expectation here.
func TestFactsMatchUpstream(t *testing.T) {
	script := string(upstream.Script)
	squash := regexp.MustCompile(`\s+`)
	flat := squash.ReplaceAllString(script, " ")
	expect := map[string]string{
		"base package installed with --initdb":     "--update-cache --initdb " + basePackage,
		"ext4 tools package":                       "ext4) echo '" + fsProgs[0] + "';;",
		"ESP tools package":                        `fsprogs_pkgs="$fsprogs_pkgs ` + fsProgs[1] + `"`,
		"kernel without firmware only for virt":    `if [ "$KERNEL_FLAVOR" = '` + virtFlavour + `' ]; then`,
		"firmware package for other kernels":       firmwarePackage,
		"mkinitfs package":                         "_apk add --root . " + mkinitfsPackage,
		"mkinitfs features":                        `setup_mkinitfs . "base $ROOTFS $INITFS_FEATURES"`,
		"mkinitfs features line":                   `s|^[# ]*(features)=.*|\1=\"$features\"|`,
		"ext4 label":                               "mkfs.$ROOTFS -L " + ext4Label,
		"ext4 options":                             "mkfs_args='-O " + ext4Features + " -E " + ext4Extended + "'",
		"ESP file system":                          "mkfs.fat -F32 -n " + espLabel,
		"GPT ESP partition":                        "name=efi,type=U,",
		"GPT ESP bootable":                         ",bootable'",
		"GPT system partition":                     "'name=system,type=L'",
		"fstab root entry":                         "UUID=$root_uuid / $ROOTFS " + fstabRootOptions + " 0 1",
		"fstab ESP entry":                          "LABEL=" + espLabel + " /boot vfat",
		"fstab ESP options":                        fstabESPOptions,
		"resolv.conf mark":                         `RESOLVCONF_MARK="### created by $PROGNAME ###"`,
		"default nameservers":                      squash.ReplaceAllString(strings.TrimSpace(defaultResolvConf), " "),
		"default interfaces":                       squash.ReplaceAllString(strings.TrimSpace(defaultInterfaces), " "),
		"serial console in securetty":              `echo "$SERIAL_PORT" >> etc/securetty`,
		"serial console in inittab":                `sed -Ei "s|^[# ]*($SERIAL_PORT:.*)|\1|" etc/inittab`,
		"serial port":                              `SERIAL_PORT='` + serialPort + `'`,
		"chroot gets /proc":                        `mount -t proc none "$dest"/proc`,
		"chroot gets /sys":                         `mount_bind /sys "$dest"/sys`,
		"chroot gets the host resolv.conf":         `install -D -m 644 /etc/resolv.conf "$dest"/etc/resolv.conf`,
		"script runs in /mnt of the chroot":        `chroot . /bin/sh -c "cd /mnt && ./$script_name`,
		"apk cache removed at the end":             "rm -Rf var/cache/apk/*",
		"keys and repositories go into etc/apk":    "mkdir -p etc/apk/keys",
		"repositories file installed as provided":  `install -m 644 "$REPOS_FILE" etc/apk/repositories`,
		"base services are symlinks in runlevels":  "ln -s /etc/init.d/$svc etc/runlevels/$runlevel/$svc",
		"package installation after base services": `_apk add --root . $PACKAGES`,
	}
	for what, literal := range expect {
		if !strings.Contains(flat, squash.ReplaceAllString(literal, " ")) {
			t.Errorf("upstream no longer contains %s: %q", what, literal)
		}
	}
	if resolvConfMark != "### created by alpine-make-vm-image ###" || !strings.Contains(script, "readonly PROGNAME='alpine-make-vm-image'") {
		t.Error("resolv.conf mark no longer matches upstream's program name")
	}
	if got, want := upstreamServices(script), renderServices(baseServices); got != want {
		t.Errorf("base services differ from upstream:\n got (upstream): %s\nwant (backend):  %s", got, want)
	}
}

// upstreamServices renders upstream's rc_add calls in the same form as
// renderServices.
func upstreamServices(script string) string {
	rcAdd := regexp.MustCompile(`rc_add (\w+) ([\w -]+?)(?: \|\||$| ;)`)
	present := regexp.MustCompile(`^\[ -e etc/init\.d/([\w-]+) \] && `)
	var out []string
	for _, line := range strings.Split(script, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "rc_add ") || strings.HasPrefix(line, "rc_add()") || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSuffix(strings.TrimSpace(strings.Split(line, "#")[0]), "||:")
		line = strings.TrimSpace(line)
		calls := rcAdd.FindAllStringSubmatch(line, -1)
		if len(calls) == 0 {
			continue
		}
		if m := present.FindStringSubmatch(line); m != nil {
			s := calls[0][1] + ":" + calls[0][2] + "?"
			if len(calls) > 1 {
				s += "|" + calls[1][2]
			}
			out = append(out, s)
			continue
		}
		for _, svc := range strings.Fields(calls[0][2]) {
			out = append(out, calls[0][1]+":"+svc)
		}
	}
	return strings.Join(out, " ")
}

func renderServices(rules []serviceRule) string {
	var out []string
	for _, r := range rules {
		s := r.Runlevel + ":" + r.Service
		if r.IfPresent {
			s += "?"
			if r.Fallback != "" {
				s += "|" + r.Fallback
			}
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}
