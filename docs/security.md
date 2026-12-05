# Security model

Configuration, declared files, and hook scripts are trusted build inputs. Build
hooks run as guest root while the image is mounted; a chroot is an installation
mechanism, not a boundary for hostile code. Run Crampon only on a trusted build
host.

The frontend limits unexpected input from the host by:

- strictly validating TOML and local paths;
- copying inputs into a private work directory;
- using a backend pinned to an exact commit and checking its source hashes;
- verifying the pinned APK bootstrap before execution;
- supplying explicit Alpine signing keys and repository files;
- passing only a defined set of environment variables to the backend;
- retaining upstream mount and NBD cleanup;
- moving completed output into place only after verification, without
  overwriting an existing directory.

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
