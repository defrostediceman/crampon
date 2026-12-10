# Configuration

A configuration is one strict TOML file: unknown fields are errors. Paths to
local files are relative to it and must stay inside its directory. Start from
[`examples/minimal.toml`](../examples/minimal.toml):

```toml
schema_version = 1

[image]
name = "alpine-minimal"
output_dir = "../dist/alpine-minimal"
format = "qcow2"
size = "2GiB"

[alpine]
branch = "v3.25"
repositories = ["main", "community"]
packages = ["qemu-guest-agent"]

[boot]
serial_console = true
virtio_console = true

[services]
default = ["qemu-guest-agent"]
```

## Composing configurations

A file can build on another with a top-level `extends`, naming a file
relative to it inside the configuration's directory:

```toml
extends = "full.toml"

[image]
name = "web-arm"
arch = "aarch64"
```

Tables merge key by key; every other value, arrays and `[[users]]` or
`[[files]]` included, replaces the base's. A base may extend another (cycles
are errors). Relative paths in every file are relative to the configuration
being built.

`validate`, `build` and `test` also take `--set table.key=value`, repeatable,
applied after `extends`:

```sh
crampon build --set image.arch=aarch64 --set image.name=web-arm image.toml
```

The value is read as TOML (`true`, `1000`, `["curl", "jq"]`) and otherwise as
a string, so `image.arch=aarch64` needs no quotes. Overrides are validated
like the file. `manifest.json` records the files and overrides used, and
`config_sha256` hashes the file, or the composed configuration when
`extends` or `--set` was used.

## Image

| Field | Default | Meaning |
| --- | --- | --- |
| `name` | required | Artefact name; for `oci`, the image name (lowercase, digits, `.` `_` `-`). |
| `output_dir` | `dist/<name>` | A new directory for the output. |
| `format` | `qcow2` | `qcow2`, `raw`, `vmdk`, `vhdx`, `vhd`, `vdi` or `oci`. |
| `size` | `2GiB` | Bytes, `MiB` or `GiB`; at least 1 GiB, a multiple of 512 bytes (of 1 MiB for `vhd`). |
| `arch` | `x86_64` | `x86_64` or `aarch64`; see [other architectures](installation.md#other-architectures). |

The formats suit QEMU/KVM and Proxmox (`qcow2`, `raw`), VMware (`vmdk`),
Hyper-V (`vhdx`), Azure (`vhd`, fixed size) and VirtualBox (`vdi`). The image
is `disk.<format>`, or `image.tar` for [`oci`](#container-images).

A disk is GPT with a 512 MiB EFI system partition and an ext4 root. GRUB is
at the removable-media path (`EFI/BOOT/BOOTX64.EFI` or `BOOTAA64.EFI`). BIOS
and Secure Boot are not supported.

## Alpine and kernel

`[alpine]` (branch, mirror, repositories, packages) and `[kernel]` (flavour,
version, initramfs features) are described in
[repositories and kernels](repositories-and-kernels.md).

## Boot

| Field | Default | Meaning |
| --- | --- | --- |
| `boot.serial_console` | `false` | Kernel console and a getty on the serial port: `ttyS0` on x86_64, `ttyAMA0` on aarch64. |
| `boot.virtio_console` | `false` | Kernel console and a getty on `hvc0`, the console of `systemd-vmspawn`, spawnah and libvirt's virtio console. Needs the `virt` kernel. |
| `boot.console_autologin` | `false` | Log root in on those consoles without a password. |

`boot.mode` (`uefi`) and `boot.loader` (`grub`) have one value each.

- With both consoles, `hvc0` is `/dev/console`: boot messages and anything
  written to `/dev/console` appear only there.
- Either option moves boot output off the screen (`tty0`), and a VM without
  the device then shows none.
- Root's password is locked. `console_autologin` gives a root shell to anyone
  who reaches the console, which includes `virsh console`, a QEMU serial port
  on the network and cloud providers' serial consoles. Otherwise, log in as a
  user with an SSH key and become root with `doas` or `sudo` configured
  without a password (users have none they know; see
  [`examples/ssh.toml`](../examples/ssh.toml)), or set a root password in a
  build hook.

## System

| Field | Default | Meaning |
| --- | --- | --- |
| `system.hostname` | the image name, when that is a valid hostname | Short hostname. |
| `system.timezone` | `UTC` | IANA timezone, such as `Europe/London` (adds `tzdata`). |
| `system.grow_root` | `false` | Grow the root partition and file system to the disk's size at every boot. Needs the `community` repository. |
| `system.import_credentials` | `true` (disk images) | Import the hypervisor's systemd credentials at every boot (see below). |

### Hypervisor credentials

`systemd-vmspawn` and spawnah pass settings to a VM as systemd credentials in
its SMBIOS tables, which Alpine's OpenRC does not read. A boot service in
disk images copies them to `/run/credentials/@system/NAME` (root only, gone at
shutdown), where first-boot scripts and services can read them, and applies
these. Without credentials nothing is applied; `import_credentials = false`
leaves the service, the vsock sshd and the console wrapper out.

| Credential | Effect |
| --- | --- |
| `system.hostname` | Hostname, unless the configuration sets `system.hostname` (as under systemd, an image's own hostname wins). |
| `sysctl.extra` | Kernel settings, applied at boot. |
| `tmpfiles.extra` | Files written at boot, as `systemd-tmpfiles` does: types `f` and `f+`, with `~` for base64 contents, owned by root. Other lines are logged and skipped. |
| `ssh.authorized_keys.root`, `ssh.ephemeral-authorized_keys-all` | Keys that, and only these, log root in over SSH. |
| `systemd.unit-dropin.serial-getty@PORT.service` | Logs root in on console `PORT` (spawnah's `console_autologin`); the contents are not read. |

For example, with `boot.virtio_console = true`:

```sh
sudo systemd-vmspawn --image=disk.qcow2 --image-format=qcow2 \
  --set-credential=system.hostname:web1
```

`systemd-vmspawn` takes a raw image unless told otherwise, hence
`--image-format`.

With SSH enabled, sshd also listens on vsock port 22, where `spawnah exec` and
`systemd-ssh-proxy` connect, and `setpriv` is installed for commands run as
another user.

## Networking

```toml
[network]
mode = "dhcp"         # or "static", or "none" for loopback only
interface = "eth0"
```

A static configuration adds an address, a gateway and name servers:

```toml
[network]
mode = "static"
interface = "eth0"
address = "192.0.2.10/24"
gateway = "192.0.2.1"
dns = ["192.0.2.53"]
```

## Users and SSH

```toml
[ssh]
enabled = true
port = 22

[[users]]
name = "operator"
uid = 1000
groups = ["wheel"]
authorized_keys_files = ["keys/operator.pub"]
```

- `uid` (1000 to 65533, unique) is required; `gid` defaults to it, `home` to
  `/home/<name>` and `shell` to `/bin/ash`.
- Users get a random password nobody knows: they log in with their keys.
- SSH needs a user with a key (unless `cloud.init` supplies keys) and adds
  `openssh-server`. Root, password and keyboard-interactive logins are off.
  Host keys are made by the guest when it first starts.

## Files

```toml
[[files]]
source = "files/agent.toml"           # a local file...
destination = "/etc/agent/config.toml"
mode = "0640"

[[files]]
content = "Built with Crampon.\n"     # ...or inline content
destination = "/etc/motd"
```

Each file has `source` or `content`, a clean absolute `destination`, and
optional `mode` (default `0644`), `uid` and `gid` (0 to 65535). Crampon
rejects:

- symlinked or special sources, and sources outside the configuration
  directory;
- destinations inside another file's, a user's home, or paths Crampon manages
  (`/boot`, `/etc/apk`, `/etc/ssh`, `/etc/default/grub`, `/dev`, `/proc`,
  `/run`, `/sys`, `/mnt`, and `/etc/resolv.conf` when `network.dns` is set);
- setuid, setgid and sticky bits.

A file under a user's home makes its directories that user's.

## Services

OpenRC services to enable (not started during the build):

```toml
[services]
boot = ["chronyd"]
default = ["nginx"]
```

Networking, SSH and first-boot scripts enable their own services. Disk
images also run BusyBox `acpid`, so a hypervisor's shutdown request (an ACPI
power button press, as sent by libvirt, Proxmox and spawnah) powers them off.

## Hooks

`[hooks]` runs scripts in the image during the build, and `[first_boot]` runs
them once when it first starts; see [hooks](hooks.md).

## Cloud initialisation

```toml
[cloud]
init = "tiny-cloud"              # or "cloud-init"
providers = ["aws", "nocloud"]   # tiny-cloud only; default: all
```

The image then takes its hostname, SSH keys and user-data from the cloud's
metadata. tiny-cloud is Alpine's small shell implementation; its providers
are `aws`, `azure`, `digitalocean`, `gcp`, `hetzner`, `incus`, `nocloud`,
`oci` and `scaleway`, and with several it detects the cloud at boot.
cloud-init needs the `community` repository. Metadata can replace what the
configuration set, such as the hostname or, with cloud-init, networking.

## Container images

`format = "oci"` builds the root file system alone (packages, users, files,
timezone, build hooks) and writes it as an OCI image archive, `image.tar`:

```toml
[image]
name = "web"
format = "oci"

[container]
tag = "1.0"                        # default "latest"
cmd = ["nginx", "-g", "daemon off;"]   # default ["/bin/sh"]
entrypoint = []
env = ["MODE=prod"]                # after a default PATH, unless one is set
working_dir = "/srv"
user = "app"                       # user, uid or user:group; default root
```

```sh
podman load -i dist/web/image.tar   # then: podman run web:1.0
docker load -i dist/web/image.tar   # then: docker run web:1.0
skopeo copy oci-archive:dist/web/image.tar docker://registry.example/web:1.0
```

- There is no kernel, boot loader, `fstab` or OpenRC base services. Boot
  settings, `grow_root` and `cloud.init` are rejected; the kernel settings are
  ignored.
- `image.size` caps the size of the image's files.
- Owners, modes, hard links, device nodes and file capabilities are kept,
  also from a rootless build. Sockets are left out.
- Services, first-boot scripts, SSH and networking only take effect if the
  container runs OpenRC as its init (`systemd-nspawn --boot`, for example).
- `crampon test` runs them with Podman or Docker (see [boot testing](testing.md)).
