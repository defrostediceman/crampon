# Security

Configurations, their files and hooks are trusted input: hooks run as root in a
chroot, which is not a security boundary. Run Crampon on a trusted host. A
rootless build maps the image's root to you, but is still not a sandbox.

## What Crampon guards against

- **Bad input:** strict TOML; local paths stay in the configuration's
  directory, are not followed through symlinks, and are copied before use.
- **Untrusted downloads:** `apk.static` is pinned by checksum, and every
  package is checked against Alpine's embedded signing keys, cached ones
  included.
- **Harm to the host:** the image is never mounted, builds run in private
  namespaces, and writes into the image go through `os.Root`, so a symlink in
  the image cannot redirect them.
- **Damaged output:** images are verified before publishing, and existing
  output is never overwritten.

Images are not byte-for-byte reproducible, as Alpine's repositories move;
`manifest.json` records what was built.

## What images contain

- No SSH host keys, DHCP leases or random seed; the guest creates its own.
- Root's password is locked, and SSH allows no root or password logins except
  with the hypervisor's key credentials (`system.import_credentials`, on by
  default for disk images).
- `boot.console_autologin`, or spawnah's autologin credential, gives a root
  shell to anyone who reaches the console, including `virsh console` and cloud
  providers' serial consoles.

Inline file contents, keys and hook environments are not logged.

## Not supported

BIOS, Secure Boot, disk encryption, custom partitions, physical devices and
third-party repository keys. For cross-architecture builds, the host's QEMU
user-mode emulator is part of the trusted host.
