# Hooks

Hooks are trusted guest-root shell scripts. They are extension points, not a
sandbox or a general provisioning framework. Local script paths are resolved
relative to the TOML file, must remain beneath its directory, and are included
in manifest input digests.

## Build hooks

```toml
[hooks]
build = ["./scripts/configure.sh", "./scripts/install-agent.sh"]
timeout_seconds = 300
```

Build hooks run in declaration order through `/bin/sh` inside the guest chroot,
after packages and staged files are present but before the final GRUB
configuration and build report. Each script has the configured timeout. A
failure or timeout fails the complete build and no artifact directory is
published.

Build hooks may invalidate structured Crampon settings, so use them only when a
typed option does not cover the requirement. They should not start background
daemons.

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

Each successful script receives an atomic marker derived from its order and
content digest. Completed scripts are skipped on later boots. Failure or timeout
stops the sequence, leaves the failed script incomplete, writes to
`/var/log/crampon-first-boot.log`, and retries it on the next boot or explicit
service invocation.

This is retry-until-success rather than exactly-once execution. First-boot
scripts must tolerate partial work. Always boot a copy of the published image so
the base artifact remains uninitialised.
