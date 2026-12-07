# Hooks

Hooks are trusted shell scripts that run as root in the image. Their paths
are relative to the configuration, and their checksums are in `manifest.json`.

## Build hooks

```toml
[hooks]
build = ["scripts/configure.sh", "scripts/install-agent.sh"]
timeout_seconds = 300
```

Build hooks run in order, through `/bin/sh`, chrooted into the image once its
packages and files are in place. A failing or timed-out hook fails the build.

- A hook over its timeout gets SIGTERM, then SIGKILL five seconds later.
  Anything a hook leaves running is killed before the image is assembled, so
  hooks should not start daemons.
- Hooks have the build host's network and DNS, so they can `apk add` or
  download files. Static `network.dns` servers are written after the hooks,
  replacing any `/etc/resolv.conf` a hook wrote.
- Root's password is locked after the hooks, unless a hook set one.
- Hooks can undo what Crampon configured; prefer a built-in setting where one
  exists.

## First-boot scripts

```toml
[first_boot]
scripts = ["scripts/first-boot.sh"]
needs_network = false
timeout_seconds = 120
```

An OpenRC service runs the scripts in order when the image first boots.
`needs_network` orders it after networking (it does not wait for the
internet) and is invalid with `network.mode = "none"`.

Each script that succeeds is recorded, by order and checksum, and skipped on
later boots. A failure or timeout stops the sequence, is logged to
`/var/log/crampon-first-boot.log`, and the script runs again at the next boot,
so scripts must tolerate a half-finished earlier attempt. Boot copies of an
image, so the image itself stays unbooted.
