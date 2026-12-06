# Hooks

Hooks are trusted guest-root shell scripts. They are extension points, not a
sandbox or a general provisioning framework. Local script paths are resolved
relative to the TOML file, must remain beneath its directory, and are included
in the input checksums in the manifest.

## Build hooks

```toml
[hooks]
build = ["./scripts/configure.sh", "./scripts/install-agent.sh"]
timeout_seconds = 300
```

Build hooks run in declaration order through `/bin/sh` inside the guest chroot,
after packages and staged files are present but before the final GRUB
configuration and build report. Each script has the configured timeout. A
failure or timeout fails the complete build and no artefact directory is
published.

A hook that exceeds its timeout gets SIGTERM, then SIGKILL five seconds later.
Anything a hook leaves running is killed when the guest script finishes,
before the image is assembled.

Hooks have the build host's network and name resolution, so they can install
packages with `apk add` (from the configured repositories) or download files.
Static `network.dns` servers are written to `/etc/resolv.conf` only after the
hooks have run, replacing any a hook wrote. GRUB's package trigger is disabled
through `/etc/update-grub.conf` while the image is built; Crampon removes that
file afterwards, so the guest runs `update-grub` on kernel upgrades.

Build hooks may undo Crampon settings, so use them only when a built-in setting
does not cover the requirement. They should not start background daemons.

## First-boot hooks

```toml
[first_boot]
scripts = ["./scripts/first-boot.sh"]
needs_network = false
timeout_seconds = 120
```

Crampon installs an OpenRC service and executes scripts in declaration order on
boot. When `needs_network` is true, the service declares a network dependency;
this orders it after networking but does not guarantee internet reachability.
It is invalid with `network.mode = "none"`.

After a script succeeds, Crampon writes a marker file whose name contains the
script order and SHA-256 hash. Completed scripts are skipped on later boots. A
failure or timeout stops the sequence and leaves the failed script incomplete.
Crampon writes the error to `/var/log/crampon-first-boot.log` and retries the
script on the next boot or explicit service invocation.

An incomplete script runs again on the next boot until it succeeds. It must
therefore tolerate partial work from an earlier attempt. Always boot a copy of
the published image so the base artefact remains uninitialised.
