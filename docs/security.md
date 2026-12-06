# Security model

Configuration, declared files, and hook scripts are trusted build inputs. Build
hooks run as guest root in a chroot of the image's root file system; a chroot
is an installation mechanism, not a boundary for hostile code. Run Crampon only
on a trusted build host. A rootless build adds a user namespace, so guest root
is the invoking user rather than host root, but this is still not a sandbox.

The frontend limits unexpected input from the host by:

- strictly validating TOML and local paths;
- copying inputs into a private work directory;
- verifying the APK bootstrap pinned by the vendored `alpine-make-vm-image`
  reference, itself pinned to an exact commit and checked against its hashes;
- supplying explicit Alpine signing keys and repository files;
- running no image tools from the host: they are installed from Alpine,
  checked with the same signing keys, into a separate root for each build;
- re-checking cached packages: the package cache only saves downloads, and
  apk verifies each cached package against the freshly fetched, signed index;
- passing only a defined set of environment variables to the backend;
- never attaching or mounting the image: the build runs in private mount and
  PID namespaces (and a user namespace when not root), so its mounts and
  processes cannot outlive it;
- writing into the image through `os.Root`, so symlinks in the image cannot
  redirect writes to the host, and deleting nothing while anything is still
  mounted beneath the build directory;
- moving completed output into place only after verification, without
  overwriting an existing directory.

The backend reference, container images, Go dependencies, and GitHub Actions
are pinned.
Stable Alpine repositories are still moving package sets. `manifest.json`
records what was built, but it is not a package lockfile and Crampon does not
promise byte-for-byte reproducibility or offline builds.

Published base images contain no SSH host private keys, DHCP leases, Crampon
first-boot completion markers, or retained random seed. Root's password is
locked (`*`, as in Alpine's own cloud and container images) unless a build hook
sets one, and SSH does not permit root logins; `boot.console_autologin`
deliberately gives a root shell to anyone who can reach the VM's console,
including remote serial consoles such as `virsh console` or a cloud
provider's serial console. SSH host identity is
created by the running guest. Inline file contents, key files, and hook
environments are not copied into ordinary Crampon logs.

Crampon does not support BIOS, Secure Boot, disk encryption, arbitrary
partitions, physical-device targets, or third-party repository trust keys.
A cross-architecture build runs the guest's programs through the host's
registered binfmt_misc emulator, which is then part of the trusted build host.
