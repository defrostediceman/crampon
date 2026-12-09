# Security

Configurations, their files and hook scripts are trusted input: hooks run as
root in a chroot of the image, and a chroot is not a security boundary. Run
Crampon on a trusted host. A rootless build adds a user namespace, so the
image's root is you rather than host root, but it is still not a sandbox.

## What Crampon guards against

- **Bad input:** strict TOML; local paths that must stay in the
  configuration's directory, are not followed through symlinks, and are
  copied into a private work directory before use.
- **Untrusted downloads:** `apk.static` is pinned by checksum. Every package,
  for the image, the image tools and QEMU alike, is checked against Alpine's
  signing keys, which are embedded, never taken from the host. Cached
  packages are checked against a freshly fetched, signed index.
- **Harm to the host:** the image is never attached or mounted. Builds run in
  private mount and PID namespaces, so nothing they start or mount outlives
  them. Writes into the image go through `os.Root`, so a symlink in the image
  cannot redirect them, and nothing is deleted while anything is mounted
  beneath the work directory.
- **Damaged output:** an image is verified before it is published, and an
  existing output directory is never overwritten.

Crampon's own dependencies, GitHub Actions, the base container image and the
`alpine-make-vm-image` reference are pinned. Alpine's stable repositories still
move: `manifest.json` records what was built, but images are not
byte-for-byte reproducible.

## What images contain

- No SSH host keys, DHCP leases, random seed or first-boot markers; the guest
  creates its own.
- Root's password is locked (`*`) unless a build hook sets one, and SSH allows
  no root, password or keyboard-interactive logins, except root logins with
  the hypervisor's key credentials (`system.import_credentials`, on by default
  for disk images).
- `boot.console_autologin`, or spawnah's autologin credential under
  `system.import_credentials`, gives a root shell to anyone who reaches the
  console, including `virsh console` and cloud providers' serial consoles.

Inline file contents, keys and hook environments are not written to logs.

## Not supported

BIOS, Secure Boot, disk encryption, custom partitions, writing to physical
devices, and third-party repository keys. A cross-architecture build runs the
image's programs through the host's QEMU user-mode emulator, which is then
part of the trusted host.
