# Hooks

Hooks are trusted shell scripts that run as root in the image. Paths are
relative to the configuration; checksums are in `manifest.json`.

## Build hooks

```toml
[hooks]
build = ["scripts/configure.sh", "scripts/install-agent.sh"]
timeout_seconds = 300   # the default, for each script
```

Build hooks run in order through `/bin/sh` (a shebang is ignored), chrooted
into the image once its packages and files are in place. A failure or timeout
fails the build.

- Anything a hook leaves running is killed, so hooks should not start daemons.
- Hooks have the host's network, so they can `apk add` or download files.
- Root's password is locked afterwards, unless a hook set one.

## First-boot scripts

```toml
[first_boot]
scripts = ["scripts/first-boot.sh"]
needs_network = false   # the default
timeout_seconds = 120   # the default, for each script
```

The scripts run in order when the image first boots; `needs_network` orders
them after networking. Each success is recorded and skipped on later boots.

Output goes to `/var/log/crampon-first-boot.log`. To show a line on the console,
or match it with `crampon test --expect`, write it to `/dev/console`.

A failure stops the sequence, and is logged there. The script runs again at the next
boot, so it must tolerate a half-finished attempt.
