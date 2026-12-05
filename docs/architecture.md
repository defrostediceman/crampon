# Architecture

This document explains which work Crampon performs and which work it leaves to
the image backend. For settings, see the
[configuration reference](configuration.md).

```text
image.toml
    | strict parsing, defaults, offline validation
    v
normalised configuration ---> effective summary
    |
    +-- check the host without changing it
    +-- resolve latest-stable once
    +-- snapshot local inputs
    +-- stage filesystem skeleton and guest hook
    v
pinned alpine-make-vm-image
    | disk/GPT/file systems/APK/mount setup and cleanup
    v
guest hook
    | users/network/SSH/services/hooks/GRUB/report
    v
cleanup ---> verify ---> manifest/checksums ---> publish completed output
```

APK resolves packages. The upstream backend creates disks, mounts file systems,
and cleans them up. The Go frontend does not contain another disk or root file
system builder.

The generated hook installs GRUB at the x86_64 removable-media fallback path,
uses the root filesystem UUID, disables os-prober and removes upstream's
`startup.nsh`. The published image has no SSH host private keys, DHCP lease,
random seed, or first-boot completion marker.

## Trust boundaries

- TOML and declared files are data, validated and copied before use.
- Build and first-boot scripts are explicitly trusted code.
- Crampon validates mirror metadata and guest reports before using them.
- The backend, Alpine signing keys and APK bootstrap are pinned release inputs.
- A chroot is an installation mechanism, not a security boundary.
