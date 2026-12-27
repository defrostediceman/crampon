# Configuration

`crampon new` writes a first configuration from your answers to a few questions:
what the image is for, Wi-Fi, SSH key, packages and container images. It copies
your public key beside the configuration, puts a Wi-Fi passphrase in a file only
you can read, and overwrites nothing.

A configuration is one TOML file, in which a misspelt setting is an error. Paths
are relative to it, and the files it names must be inside its directory. The
minimal example:

```toml
schema_version = 1

[image]
name = "alpine-minimal"
format = "qcow2"
size = "2GiB"

[alpine]
branch = "v3.25"
```

Nobody can log in to it until you add a [user with a key](#users-and-ssh) or
[`boot.console_autologin`](#boot). More are in [`examples/`](../examples/).

For libvirt or Proxmox, add `qemu-guest-agent`, from the `community`
repository, to `alpine.packages` and `services.default`.

## Composing configurations

`extends` builds on another file in the configuration's directory:

```toml
extends = "full.toml"

[image]
name = "web-arm"
arch = "aarch64"
```

Tables merge key by key; any other value, arrays included, replaces the
base's. Paths in the base are relative to the file you build.

Every command that takes a configuration also takes repeatable
`--set table.key=value` overrides, read as TOML or else as a string. Give `test`,
`flash` and `imager` the same ones as `build`:

```sh
crampon build --set image.arch=aarch64 --set image.name=web-arm image.toml
```

`manifest.json` records the files and overrides used.

## Image

`system.physical` changes some defaults: see
[what it changes](physical.md#what-it-changes).

| Field | Default | Meaning |
| --- | --- | --- |
| `name` | required | Artefact name; for `oci`, the image name (lowercase, digits, `.` `_` `-`). |
| `output_dir` | `dist/<name>` | A new directory for the output, which only you can open. It can be anywhere; a build stops if it exists. |
| `format` | `qcow2` | `qcow2`, `raw`, `vmdk`, `vhdx`, `vhd`, `vdi`, `iso`, `uki` or `oci`. |
| `size` | `2GiB` | Bytes, `MiB` or `GiB`; at least 1 GiB, a multiple of 512 bytes (1 MiB for `vhd`). |
| `arch` | `x86_64` | `x86_64` or `aarch64`, the default for a [Raspberry Pi](raspberry-pi.md); see [other architectures](installation.md#other-architectures). |

Beside the image are `manifest.json`, which records how it was built,
`SHA256SUMS` and, with Alpine 3.20 or newer, `sbom.cdx.json`, which lists
[the software in it](security.md#known-vulnerabilities).

The output is `disk.<format>`, `uki.efi` for [`uki`](#unified-kernel-images) or
`image.tar` for [`oci`](#container-images). `disk.iso` is a [live ISO](live-iso.md),
which has no `size`.

A disk is GPT with a 512 MiB EFI system partition, an ext4 root and GRUB, or a
[unified kernel image](#boot-loader), at the removable-media path. BIOS is not
supported. [Raspberry Pi](raspberry-pi.md) disks differ.

## Alpine and kernel

[Repositories and kernels](repositories-and-kernels.md) describes:

- `[alpine]`: `branch` (required), `mirror`, `repositories`, `packages` and
  `[[alpine.extra_repositories]]`;
- `[kernel]`: `flavour`, `version` and `initramfs_features`.

## Boot

| Field | Default | Meaning |
| --- | --- | --- |
| `boot.loader` | `grub` (disk images) | `grub` or `uki`: what the firmware starts; see [boot loader](#boot-loader). |
| `boot.secure_boot.key` | none | PEM private key (RSA, unencrypted) that signs the UKI; see [Secure Boot](#secure-boot). |
| `boot.secure_boot.certificate` | none | Its PEM certificate, alone in its file. |
| `boot.serial_console` | `true`, except in OCI images and with `system.physical` | Console and getty on `ttyS0` (x86_64) or `ttyAMA0` (aarch64). |
| `boot.virtio_console` | `true` (disk images and UKIs, `virt` kernel) | Console and getty on `hvc0`, used by `systemd-vmspawn`, spawnah and libvirt's virtio console. |
| `boot.console_autologin` | `false` | Log root in on those consoles without a password. |
| `boot.persistence` | `false` | Start a [live ISO](live-iso.md#in-memory-or-persistent) with its changes kept, unless the boot menu is told otherwise. |

Kernel messages go to every enabled console. Service output goes to
`/dev/console`: `hvc0` where the VM has it, otherwise the serial port. A
console the VM lacks is ignored, and the screen shows a login prompt.

Root's password is locked. `console_autologin` gives a root shell to anyone who
reaches the console, including `virsh console` and cloud serial consoles.

Otherwise, log in as a user with an SSH key and become root with `doas` or
`sudo` configured without a password (see
[`examples/ssh.toml`](../examples/ssh.toml)).

### Boot loader

With `boot.loader = "uki"`, a disk image has no GRUB. The firmware starts one
signed or unsigned EFI program holding the kernel, its command line and the
initramfs. It needs Alpine 3.22 or newer. In a [UKI image](#unified-kernel-images),
by contrast, the whole system runs from memory and there is no disk.

Both loaders keep working when `apk upgrade` brings a new kernel: Alpine's
`mkinitfs` and `update-grub`, or `secureboot-hook`, which also signs, rebuild what
the firmware starts.

- `apk` succeeds even if the rebuild fails. **Before you restart**, check its
  output for `kernel-hooks: ERROR`, and that `/boot` is not full.
- The kernel command line is in `/etc/default/grub` or
  `/etc/kernel-hooks.d/secureboot.conf`. A change takes effect with the next
  rebuild.
- `secureboot-hook` keeps the previous UKI beside the new one, as `.bak`.
- With `uki`, install one kernel flavour only: each writes to the same file. After
  removing a second, run `apk fix --reinstall linux-virt`.

### Secure Boot

Crampon signs a UKI with your own key, for `boot.loader = "uki"` and for
`image.format = "uki"`:

```toml
[boot]
loader = "uki"

[boot.secure_boot]
key = "keys/db.key"
certificate = "keys/db.crt"
```

Make a key pair once:

```sh
openssl req -x509 -newkey rsa:2048 -noenc -days 3650 -subj "/CN=my images" \
  -keyout keys/db.key -out keys/db.crt
```

The firmware must trust the certificate, which `manifest.json` also holds as
`image.secure_boot_certificate`. No shim signed by Microsoft is included, so
firmware with only its factory keys refuses the image.

For a virtual machine, make a variable store with `virt-fw-vars`, from the
`virt-firmware` package:

```sh
id=$(uuidgen)
virt-fw-vars --input OVMF_VARS.fd --output my-vars.fd --secure-boot \
  --set-pk "$id" keys/db.crt --add-kek "$id" keys/db.crt --add-db "$id" keys/db.crt
```

**A signed disk image contains the private key**, in `/etc/uefi-keys`, readable
by root only. Alpine needs it there to sign the UKI of each kernel upgrade.

- Keep the image as secret as the key, and use a key only for images that may
  sign for each other.
- Root in a guest can sign any kernel. Secure Boot here stops changes made
  from outside the running system.
- Only the UKI is verified, not the root file system.

An `image.format = "uki"` image is signed as it is built and never holds the
key.

## System

| Field | Default | Meaning |
| --- | --- | --- |
| `system.hostname` | the image name | Short hostname. Set it if the image name is not a valid one, such as `web_1`. |
| `system.timezone` | `UTC` | IANA timezone, such as `Europe/London`. |
| `system.grow_root` | `false` | Grow the root partition and file system to the disk at every boot. Needs `community`. |
| `system.physical` | `false` | Build for real hardware, such as a USB drive to install from; see [physical machines](physical.md). |
| `system.import_credentials` | `true`, except in OCI images and with `system.physical` | Import the hypervisor's systemd credentials at every boot. |

### Hypervisor credentials

`systemd-vmspawn` and spawnah pass settings as systemd credentials. Disk images
and UKIs copy them at boot to `/run/credentials/@system/NAME` (root only) and apply
these:

| Credential | Effect |
| --- | --- |
| `system.hostname` | Hostname, unless the configuration sets one. |
| `sysctl.extra` | Kernel settings. |
| `tmpfiles.extra` | Files written at boot: types `f` and `f+`, `~` for base64, owned by root. |
| `ssh.authorized_keys.root`, `ssh.ephemeral-authorized_keys-all` | The only keys that log root in over SSH. |
| `systemd.unit-dropin.serial-getty@PORT.service` | Logs root in on console `PORT` (spawnah's `console_autologin`). |

```sh
sudo systemd-vmspawn --image=disk.qcow2 --image-format=qcow2 \
  --set-credential=system.hostname:web1
```

With SSH enabled, sshd also listens on vsock port 22 for `spawnah exec` and
`systemd-ssh-proxy`.

## Networking

```toml
[network]
mode = "static"          # default "dhcp"; "none" for loopback only
interface = "eth0"
mac = "52:54:00:12:34:56" # optional: find this NIC and name it "eth0"
address = "192.0.2.10/24"
gateway = "192.0.2.1"
address6 = "2001:db8::10/64"
gateway6 = "fe80::1"
dns = ["192.0.2.53", "2001:db8::53"]
```

- With `mode = "static"`, give an IPv4 address, an IPv6 one, or both.
- With `mode = "dhcp"`, you can add `address6` and `gateway6`: IPv4 comes from
  DHCP, and so do the name servers.
- Without `address6`, a machine still gets IPv6 addresses by itself where the
  router announces the network.

Use `mac` when a VM has several NICs, whose order can change. Leave it out of a
shared image.

### Wi-Fi

```toml
[network.wifi]
ssid = "Home"
passphrase_file = "wifi-passphrase" # one line, beside the configuration
country = "GB"                      # whose radio rules apply
```

The image joins the network by itself at boot, with WPA2 or WPA3 (personal).

- **Keep the image secret:** it holds the passphrase, in
  `/etc/wpa_supplicant/wpa_supplicant.conf`, which only root can read.
- Wi-Fi replaces the wired port: `interface` defaults to `wlan0`, and the rest
  of `[network]` applies to it, except `mac`.
- It needs `kernel.flavour` `lts`, `stable` or `rpi`: `virt` has no Wi-Fi
  drivers. [Physical machines](physical.md) and [Raspberry Pis](raspberry-pi.md)
  get their radio's firmware too.
- Boot waits up to 30 seconds for the radio to appear, and 30 more to join. After
  that it goes on, and keeps trying to join in the background.
- A radio that is plugged in or switched on later needs a restart of the machine.
- It cannot be combined with `cloud.init`, which sets up the network itself.

## Users and SSH

```toml
[ssh]
enabled = true   # default false: keys alone do not turn it on
port = 22

[[users]]
name = "operator"
uid = 1000
groups = ["wheel"]
authorized_keys_files = ["keys/operator.pub"]
```

- `uid` (1000 to 65533) is required. By default `gid` is the same, `home` is
  `/home/<name>` and `shell` is `/bin/ash`.
- `groups` must exist already: Alpine's own, or those a package creates.
- Another `shell` must be in the image: add its package.
- Users get a random password nobody knows and log in with their keys.
- SSH needs a user with a key, unless `cloud.init` supplies keys. Root and
  password logins are off; host keys are made at first boot.

## Files

```toml
[[files]]
source = "files/agent.toml"           # a local file...
destination = "/etc/agent/config.toml"
mode = "0640"

[[files]]
content = "Built with Crampon.\n"     # ...or inline content
destination = "/etc/motd"

[[files]]
source = "files/site"                 # a directory: every file in it
destination = "/var/www/site"
```

`mode` (default `0644`), `uid` and `gid` are optional. A directory takes no `mode`:
its files get `0755` if their owner can execute them, `0644` otherwise.

Rejected: symlinked or special sources, empty directories, setuid, setgid and
sticky bits, and paths Crampon manages (`/boot`, `/etc/apk`, `/etc/ssh`, `/dev`,
`/proc`, `/run`, `/sys` and so on).

## Services

```toml
[services]
boot = ["chronyd"]
default = ["nginx"]
```

OpenRC services to enable. Features enable their own. Disk images also run
`acpid`, so a hypervisor's shutdown request powers them off.

## Hooks

[Hooks](hooks.md) describes:

- `[hooks]`, during the build: `build` and `timeout_seconds`;
- `[first_boot]`: `scripts`, `needs_network` and `timeout_seconds`.

## Cloud initialisation

```toml
[cloud]
init = "tiny-cloud"              # default "none"; or "cloud-init" (needs community)
providers = ["aws", "nocloud"]   # tiny-cloud only; default all
```

The image takes its hostname, SSH keys and user-data from the cloud's metadata,
which can replace what the configuration set, such as the hostname or, with
cloud-init, networking.

cloud-init [ignores EC2 metadata](troubleshooting.md#cloud-init-ignores-ec2-metadata)
on clouds it does not know. Neither tiny-cloud nor cloud-init installs `doas` or
`sudo`. Add one to `alpine.packages` if the users that the cloud creates should
become root.

## Containers with Podman

```toml
[alpine]
repositories = ["main", "community"]

[podman]
images = ["docker.io/library/nginx:1.29"]
kube = ["web.yaml"]
```

The image comes with [Podman](https://podman.io) and these container images. At
first boot it loads them and starts the kube files with `podman kube play`, all
without a network.

- Write image names in full, with a registry and a tag or digest. The build
  downloads them for the image's architecture, and `manifest.json` records each
  digest.
- For a private registry, log in with `podman login` before you build, or
  `sudo podman login` for a build with sudo. The login stays on your computer.
  `build --container` cannot use it.
- A kube file that fails to start is tried again at the next boot.
- Give the pods `restartPolicy: Always`, so that Alpine's `podman` service starts
  them at later boots.
- `image.size` must hold the container images as downloaded. The first boot also
  needs room to unpack them, before it deletes the downloads. `grow_root` helps.
- A container image that no kube file uses is there for `podman run`.
- The kube files are in `/etc/containers/kube`, for root only. Anyone with the
  image can read them, so keep secrets out.
- `sbom.cdx.json` does not list the software inside container images. Scan those
  by name, such as `grype docker.io/library/nginx:1.29`.

For computing on an AMD graphics card, such as with ROCm, a
[physical machine](physical.md) has the driver and firmware. Give a pod's container
the card's devices (tested with a simulated card only):

```yaml
      resources:
        limits:
          podman.io/device=/dev/kfd: 1
          podman.io/device=/dev/dri: 1
```

Containers run as root, and there is no systemd, so no Quadlet files. Update them
as on any Alpine machine, with `podman pull` and
`podman kube play --replace /etc/containers/kube/web.yaml`.

Only disk images can have `[podman]`, and `images` needs Alpine 3.22 or newer.

## Unified kernel images

`format = "uki"` writes one EFI program, `uki.efi`, holding the kernel, its
command line and the whole root file system as the initramfs. It boots with no
disk and no boot loader:

```toml
[image]
name = "appliance"
format = "uki"
```

```sh
systemd-vmspawn --linux=dist/appliance/uki.efi --directory="$(mktemp -d)" \
  --notify-ready=no
```

spawnah takes it as a VM's `uki`, QEMU as `-kernel` with UEFI firmware, and
firmware starts it from an EFI system partition as `EFI/BOOT/BOOTX64.EFI`
(`BOOTAA64.EFI` on aarch64).

- The root file system lives in memory, and may fill half of it. A minimal
  image needs 512 MiB of RAM; `manifest.json` gives the unpacked size as
  `virtual_size`.
- No file may be 4 GiB or larger, nor the image as a whole.
- Nothing written survives a power-off. Keep state on a data disk or over the
  network.
- First-boot scripts therefore run at every boot, and SSH host keys are new
  each time.
- Consoles, credentials, users, SSH, services and hooks work as in a disk
  image.
- File capabilities are not kept, and `/init` is Crampon's.
- `image.size` and `kernel.initramfs_features` are ignored, and `grow_root` is
  rejected.
- Secure Boot must be off, unless the image is [signed](#secure-boot).

## Container images

`format = "oci"` builds the root file system alone and writes it as an OCI
archive, `image.tar`:

```toml
[image]
name = "web"
format = "oci"

[container]
tag = "1.0"                            # default "latest"
cmd = ["nginx", "-g", "daemon off;"]   # default ["/bin/sh"]
entrypoint = []
env = ["MODE=prod"]
working_dir = "/srv"
user = "app"                           # default root
```

```sh
podman load -i dist/web/image.tar   # then: podman run web:1.0
```

- No kernel, boot loader or OpenRC base services. Boot settings, `grow_root`
  and `cloud.init` are rejected.
- `image.size` caps the size of the files.
- Owners, modes, hard links and file capabilities are kept, even rootless.
- Services, first-boot scripts, SSH and networking need OpenRC as the
  container's init.
