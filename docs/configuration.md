# Configuration reference

Crampon uses a strict, versioned TOML format. Unknown fields are errors. Paths
to local files and scripts are relative to the TOML file and must remain inside
the same directory tree.

Start with [`examples/minimal.toml`](../examples/minimal.toml):

```toml
schema_version = 1

[image]
name = "alpine-minimal"
output_dir = "./dist/alpine-minimal"
format = "qcow2"
size = "2GiB"
arch = "x86_64"

[alpine]
branch = "v3.25"
mirror = "https://dl-cdn.alpinelinux.org/alpine"
repositories = ["main", "community"]
packages = ["qemu-guest-agent"]

[kernel]
flavour = "virt"
version = "latest"
initramfs_features = ["scsi", "virtio"]

[boot]
mode = "uefi"
loader = "grub"
serial_console = true

[system]
hostname = "alpine-minimal"
timezone = "UTC"

[network]
mode = "dhcp"
interface = "eth0"

[ssh]
enabled = false

[services]
boot = []
default = ["qemu-guest-agent"]
```

## Image

| Field | Default | Meaning |
| --- | --- | --- |
| `name` | required | Filename-safe artefact name. |
| `output_dir` | `dist/<name>` | Fresh artefact directory; relative paths use the TOML directory. |
| `format` | `qcow2` | `qcow2` or `raw` (QEMU/KVM, Proxmox), `vmdk` (VMware), `vhdx` (Hyper-V), `vhd` (fixed size, for Azure) or `vdi` (VirtualBox), or `oci`, a container image (see [container images](#container-images)). The image file is `disk.<format>`, or `image.tar` for `oci`. |
| `size` | `2GiB` | Positive bytes, `MiB`, or `GiB`; minimum 1 GiB, a multiple of 512 bytes, and of 1 MiB for `vhd`. |
| `arch` | `x86_64` | `x86_64` or `aarch64`. Building for the other architecture than the host's needs binfmt_misc emulation; see [installation](installation.md#other-architectures). |

## Alpine and kernel

`alpine.branch`, repositories, package syntax, kernel flavours, and exact
kernel pins are documented in
[repositories-and-kernels.md](repositories-and-kernels.md).

## Boot and system

| Field | Default | Meaning |
| --- | --- | --- |
| `boot.mode` | `uefi` | Only `uefi` is supported. |
| `boot.loader` | `grub` | Only `grub` is supported. |
| `boot.serial_console` | `false` | Configure GRUB, the kernel, and a getty for the serial port: `ttyS0` on x86_64, `ttyAMA0` (QEMU `virt`'s PL011) on aarch64. |
| `boot.console_autologin` | `false` | Log root in on the enabled consoles (serial and virtio) without a password, for VMs reached through their console, such as with `spawnah console`. It reaches whatever reaches the console: `virsh console`, a QEMU serial port on the network, or a cloud provider's serial console. Needs a console. Root's password is otherwise locked: logging in as root needs this, a key for a user with `sudo`/`doas`, or a password a build hook sets (an empty one is locked again). |
| `boot.virtio_console` | `false` | A getty and the kernel console on the first virtio console, `hvc0`: the console `systemd-vmspawn` (and so spawnah) and libvirt's virtio console show. Needs the `virt` kernel, which builds the virtio console in. With `serial_console` too, both get a getty and `hvc0` is `/dev/console`, so boot messages and anything written to `/dev/console` (such as a first-boot script's output) appear only there. A VM without a virtio console device then has no console output, and setting either option stops output to the screen (`tty0`). |
| `system.hostname` | image name when valid | Short guest hostname. |
| `system.timezone` | `UTC` | IANA timezone, for example `Europe/London`; non-UTC adds `tzdata`. |
| `system.grow_root` | `false` | Grow the root partition and file system to fill the disk at every boot (adds `cloud-utils-growpart`, from the `community` repository, and `e2fsprogs-extra`), so one small image suits any disk size. |

The boot profile creates GPT with a 512 MiB FAT32 EFI System Partition and one
ext4 root partition. GRUB is installed at the removable-media fallback path
`EFI/BOOT/BOOTX64.EFI`; BIOS and Secure Boot are not supported.

## Networking

DHCP is the default:

```toml
[network]
mode = "dhcp"
interface = "eth0"
```

Static IPv4 configuration:

```toml
[network]
mode = "static"
interface = "eth0"
address = "192.0.2.10/24"
gateway = "192.0.2.1"
dns = ["192.0.2.53"]
```

Disable external networking while retaining loopback:

```toml
[network]
mode = "none"
interface = "eth0"
```

Static-only fields are rejected in `dhcp` and `none` modes.

## Users and SSH

```toml
[ssh]
enabled = true
port = 22

[[users]]
name = "operator"
uid = 1000
gid = 1000
home = "/home/operator"
shell = "/bin/ash"
groups = ["wheel"]
authorized_keys_files = ["./keys/operator.pub"]
```

UIDs and GIDs must be between 1000 and 65533 and unique. `gid` defaults to the UID;
`home` and `shell` default to `/home/<name>` and `/bin/ash` and must be clean
absolute guest paths. A user's home, and the directories created beneath it for
`[[files]]` entries, are owned by that user. Enabling SSH requires at least
one non-root user with an authorised-key file and automatically adds
`openssh-server`.

Declared users receive a build-randomised, undisclosed password. SSH root,
password, and keyboard-interactive authentication are disabled; users
authenticate with their configured keys. SSH host keys are removed from the
base image. The guest creates them when it starts.

## Files

Each file requires exactly one of `source` or `content`:

```toml
[[files]]
source = "./files/agent.toml"
destination = "/etc/example-agent/config.toml"
mode = "0640"
uid = 0
gid = 0

[[files]]
destination = "/etc/motd"
content = "Built with Crampon.\n"
mode = "0644"
```

Destinations must be clean absolute guest paths. Duplicate destinations, a
destination inside another file destination, a destination that would replace a
managed directory or a user's home, special local inputs, source
symlinks, traversal, and writes into managed paths such as `/boot`, `/etc/apk`,
`/etc/ssh`, `/etc/default/grub`, `/dev`, `/proc`, `/run`, `/sys`, and `/mnt` are
rejected, as is `/etc/resolv.conf` when `network.dns` is set. Symlinked
directories in a source path are followed only while the real path stays
inside the configuration directory. File `uid` and `gid` must be between 0 and
65535. Regular-file setuid, setgid, and sticky bits are not accepted.

## Services

Additional OpenRC services can be enabled without starting them during build:

```toml
[services]
boot = ["chronyd"]
default = ["qemu-guest-agent"]
```

Networking, SSH, and first-boot configuration automatically enable their own
required services.

## Cloud initialisation

`[cloud]` makes an image take its settings from cloud metadata at boot:

| Field | Default | Meaning |
| --- | --- | --- |
| `cloud.init` | `none` | `tiny-cloud`, Alpine's small shell implementation, or `cloud-init` (needs the `community` repository). |
| `cloud.providers` | every provider | tiny-cloud only: which of `aws`, `azure`, `digitalocean`, `gcp`, `hetzner`, `incus`, `nocloud`, `oci` and `scaleway` to install. With more than one, tiny-cloud detects the cloud at boot. |

```toml
[cloud]
init = "tiny-cloud"
providers = ["aws", "nocloud"]
```

Both read the instance's hostname, SSH keys and user-data (tiny-cloud runs a
user-data script or a subset of `#cloud-config`; cloud-init runs all of it).
tiny-cloud adds keys for its `alpine` user. What the metadata sets can replace
what the configuration set, such as the hostname or, with cloud-init,
networking. With `cloud.init`, `ssh.enabled` no longer needs a user with an
authorised key, since keys can come from the metadata.

## Container images

With `image.format = "oci"` Crampon builds the root file system alone, with the
same packages, users, files, timezone and build hooks, and writes it as an OCI
image archive, `image.tar`, instead of a disk. There is no kernel, initramfs,
boot loader, `fstab` or OpenRC base services, and the kernel settings are not
used. `image.size` caps the total size of the image's files. Root has no
empty password (`*`, as in Alpine's own images) unless a build hook sets one,
and sockets left in the file system are not included. Services, first-boot
scripts, SSH and networking are configured as for a disk but only take effect
in a container that runs OpenRC as its init (for example under
`systemd-nspawn --boot`); a runtime normally runs `container.cmd` instead. `boot.serial_console`, `boot.virtio_console`,
`system.grow_root` and `cloud.init` are rejected.

`image.name` is the image's name (lowercase letters, digits and `.` `_` `-`);
`[container]` sets the rest:

| Field | Default | Meaning |
| --- | --- | --- |
| `container.tag` | `latest` | The image's tag. |
| `container.cmd` | `["/bin/sh"]` (when no entrypoint) | The default command. |
| `container.entrypoint` | none | The entrypoint. |
| `container.env` | none | `KEY=value` entries; a default `PATH` comes first unless one is given. |
| `container.working_dir` | none | Absolute working directory. |
| `container.user` | root | User, UID or `user:group` the container runs as. |

The archive is an OCI image layout with one layer and also carries Docker's
`manifest.json`, so every common runtime loads it:

```sh
podman load -i dist/app/image.tar                 # then: podman run app:latest
docker load -i dist/app/image.tar                 # then: docker run app:latest
skopeo copy oci-archive:dist/app/image.tar docker://registry.example/app:1
```

Owners, modes, hard links, device nodes and file capabilities are kept, also
from a rootless build. `crampon test` does not run container images; the
GitHub Action loads and runs one with Docker instead.

## Hooks

Build and first-boot scripts are configured through `[hooks]` and
`[first_boot]`. See [hooks.md](hooks.md) for execution, timeout, failure, and
retry behaviour.

## Composing configurations

A configuration can build on another with a top-level `extends`, naming a file
relative to it and inside the configuration's directory tree:

```toml
# aarch64.toml
extends = "full.toml"

[image]
name = "crampon-aarch64"
arch = "aarch64"
```

The base is merged beneath the file that extends it, and a base may itself
extend another (cycles are errors). Tables merge key by key, so
`[image] arch` above keeps the base's other `[image]` settings. Every other
value replaces the base's, including arrays and arrays of tables such as
`[[files]]` and `[[users]]`: to add a file, repeat the base's list. Relative
paths in every file are relative to the configuration being built.

`crampon validate` and `crampon build` also take `--set table.key=value`,
repeatable, applied after `extends`:

```sh
crampon build --set image.arch=aarch64 --set image.name=web-arm image.toml
```

The value is read as TOML (`true`, `1000`, `["curl", "jq"]`, `"quoted"`) and
otherwise taken as a string, so `image.arch=aarch64` needs no quotes; quote a
string that would otherwise read as another type (`'system.hostname="1"'`).
Overrides go through the same strict validation as the file.

`manifest.json` records the files read (`config_files`), the overrides
(`config_overrides`) and `config_sha256`: the SHA-256 of the configuration
file itself, or of the composed configuration when `extends` or `--set` was
used.
