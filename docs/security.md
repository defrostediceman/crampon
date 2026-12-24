# Security

Configurations, their files and hooks are trusted input: hooks run as root in a
chroot, which is not a security boundary. Run Crampon on a trusted host. A
rootless build maps the image's root to you, but is still not a sandbox.

## What Crampon guards against

- **Bad input:** strict TOML, and local paths are checked and copied before
  use.
- **Untrusted downloads:** `apk.static` is pinned, and every package is
  checked against Alpine's embedded signing keys.
- **Harm to the host:** disk images are never mounted, builds run in private
  namespaces, and image writes cannot follow symlinks out. The single-ID
  rootless fallback mounts `fuse-overlayfs` only inside the private mount
  namespace.
- **Damaged output:** images are verified, and output is never overwritten.

Images are not byte-for-byte reproducible, as Alpine's repositories move;
`manifest.json` records what was built.

## What images contain

- No SSH host keys, DHCP leases or random seed; the guest creates its own.
- Root's password is locked, and SSH allows no root or password logins.
- The exception is the hypervisor's key credentials, which can log root in
  (`system.import_credentials`, on by default for disk images).
- A disk image signed for [Secure Boot](configuration.md#secure-boot) holds the
  signing key, so keep the image secret.
- `boot.console_autologin`, or spawnah's autologin credential, gives a root
  shell to anyone who reaches the console.

Inline file contents, keys and hook environments are not logged.

## Not supported

BIOS, custom partitions and third-party repository keys. Crampon does not
encrypt disks itself, but `setup-disk` can when it
[installs an image](physical.md#encrypt-the-disk). For cross-architecture builds, the host's QEMU
user-mode emulator is part of the trusted host.
