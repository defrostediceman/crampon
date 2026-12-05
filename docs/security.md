# Security model

Configuration, declared files, and hook scripts are trusted build inputs. Build
hooks run as guest root while the image is mounted; a chroot is an installation
mechanism, not a boundary for hostile code. Run Crampon only on a trusted build
host.

The frontend limits ambient influence by:

- strictly validating TOML and local paths;
- snapshotting inputs into a private work directory;
- invoking a peeled-commit backend with original and effective source hashes;
- verifying the pinned APK bootstrap before execution;
- supplying explicit Alpine signing keys and repository files;
- using an allowlisted child environment;
- retaining upstream mount and NBD cleanup;
- publishing with an atomic no-replace rename only after verification.

The backend, container images, Go dependencies, and GitHub Actions are pinned.
Stable Alpine repositories are still moving package sets. `manifest.json`
records what was built, but it is not a package lockfile and Crampon does not
promise byte-for-byte reproducibility or offline builds.

Published base images contain no SSH host private keys, DHCP leases, Crampon
first-boot completion markers, or retained random seed. SSH host identity is
created by the running guest. Inline file contents, key files, and hook
environments are not copied into ordinary Crampon logs.

Version 1 does not support BIOS, Secure Boot, disk encryption, arbitrary
partitions, physical-device targets, cross-architecture emulation, or
third-party repository trust keys.
