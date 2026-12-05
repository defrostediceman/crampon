# Architecture

This document describes the implementation boundary. For user-facing settings,
see the [configuration reference](configuration.md).

```text
image.toml
    │ strict decode, defaults, offline validation
    ▼
normalised configuration ──► effective summary
    │
    ├─ host preflight (read-only)
    ├─ resolve latest-stable once
    ├─ snapshot local inputs
    ├─ stage filesystem skeleton + guest hook
    ▼
pinned alpine-make-vm-image
    │ disk/GPT/filesystems/APK/mount lifecycle
    ▼
guest hook
    │ users/network/SSH/services/hooks/GRUB/report
    ▼
cleanup ──► verify ──► manifest/checksums ──► atomic publication
```

Package resolution remains APK's job. Disk and mount lifecycle remain the
upstream backend's job. The Go frontend does not contain a second rootfs or disk
builder.

The generated hook installs GRUB at the x86_64 removable-media fallback path,
uses the root filesystem UUID, disables os-prober and removes upstream's
`startup.nsh`. The published image has no SSH host private keys, DHCP lease,
random seed, or first-boot completion marker.

## Trust boundaries

- TOML and declared files are data, validated and snapshotted before use.
- Build and first-boot scripts are explicitly trusted code.
- Mirror metadata and guest reports are untrusted structured input.
- The backend, Alpine signing keys and APK bootstrap are pinned release inputs.
- A chroot is an installation mechanism, not a security boundary.
