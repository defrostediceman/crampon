# systemd-sysext image

For an image-based host such as Fedora bootc, where `/usr` is read-only, each
release has a
[systemd-sysext](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysext.html)
image for x86_64 and aarch64. It adds `/usr/bin/crampon` and suits any
distribution.

[systemd-sysupdate](https://www.freedesktop.org/software/systemd/man/latest/systemd-sysupdate.html)
installs it and keeps it up to date, with systemd 257 or newer. It downloads
with `systemd-pull`, which Fedora packages in `systemd-container`.

## Trust the signing key

Each release signs its `SHA256SUMS` with an OpenPGP key. Fetch the public key, and
compare its fingerprint:

```sh
curl -fsSLo /tmp/sums-key.asc \
  https://raw.githubusercontent.com/defrostediceman/actions/main/SUMS-GPG-KEY-defrostediceman
gpg --show-keys --with-colons /tmp/sums-key.asc | awk -F: '/^fpr:/ {print $10; exit}'
# 8C6B7F56D40A521D14B12B90A119E03F2C621DB5
```

If it is the same, trust it on this host:

```sh
gpg --dearmor < /tmp/sums-key.asc | sudo tee -a /etc/systemd/import-pubring.pgp > /dev/null
```

- If you keep keys of your own in `/etc/systemd/import-pubring.gpg`, add them
  to the new file too: systemd reads it in place of that one.
- Before systemd 262 the file is `/etc/systemd/import-pubring.gpg`, which
  replaces the keyring that comes with systemd.

## Install

```sh
arch=$(uname -m | sed 's/^x86_64$/x86-64/;s/^aarch64$/arm64/')
sudo mkdir -p /etc/sysupdate.crampon.d /var/lib/extensions.d /var/lib/extensions
sudo tee /etc/sysupdate.crampon.d/crampon.transfer > /dev/null <<EOF
[Transfer]
Verify=yes

[Source]
Type=url-file
Path=https://github.com/defrostediceman/crampon/releases/latest/download/
MatchPattern=crampon-@v-$arch.raw

[Target]
Type=regular-file
Path=/var/lib/extensions.d/
MatchPattern=crampon-@v-$arch.raw
CurrentSymlink=/var/lib/extensions/crampon.raw
InstancesMax=2
EOF
sudo /usr/lib/systemd/systemd-sysupdate -C crampon update
sudo systemd-sysext refresh
```

- To update, run the last two commands again. `crampon update` leaves a
  sysext image's binary alone.
- To merge the image at every boot, run
  `sudo systemctl enable systemd-sysext.service`.
- To install one release by hand instead, download its image to
  `/var/lib/extensions/crampon.raw`, [check it](verification.md) and refresh.
- To remove it, delete `/etc/sysupdate.crampon.d`,
  `/var/lib/extensions/crampon.raw` and the images in
  `/var/lib/extensions.d`, and refresh again.

The image holds only the binary: see
[host requirements](installation.md#host-requirements) for what the host needs.
