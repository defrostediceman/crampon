#!/usr/bin/env bash
# Verifies the vendored alpine-make-vm-image reference against upstream and
# the apk-tools bootstrap it pins.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
vendor="$root/third_party/alpine-make-vm-image"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

value() { sed -n "s/^$1 = \"\(.*\)\"/\1/p" "$vendor/provenance.toml"; }
repository=$(value repository)
tag=$(value tag)
commit=$(value commit)
upstream_sha1=$(value upstream_sha1)
upstream_sha=$(value upstream_sha256)
license_sha=$(value license_sha256)

(cd "$vendor" && sha256sum --check --status SHA256SUMS)

refs=$(git ls-remote "$repository" "refs/tags/$tag" "refs/tags/$tag^{}")
resolved=$(printf '%s\n' "$refs" | awk '$2 ~ /\^\{\}$/ {print $1}')
if [[ -z "$resolved" ]]; then
    resolved=$(printf '%s\n' "$refs" | awk 'NR == 1 {print $1}')
fi
if [[ "$resolved" != "$commit" ]]; then
    echo "dependency pin mismatch: $tag resolves to ${resolved:-nothing}, expected $commit" >&2
    exit 1
fi

raw="https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit"
curl --fail --silent --show-error --location "$raw/alpine-make-vm-image" -o "$tmp/upstream"
curl --fail --silent --show-error --location "$raw/LICENSE" -o "$tmp/LICENSE"
printf '%s  %s\n' "$upstream_sha" "$tmp/upstream" "$license_sha" "$tmp/LICENSE" | sha256sum --check --status
printf '%s  %s\n' "$upstream_sha1" "$tmp/upstream" | sha1sum --check --status
cmp "$tmp/upstream" "$vendor/alpine-make-vm-image"
cmp "$tmp/LICENSE" "$vendor/LICENSE"

# The apk-tools bootstrap the backend downloads is the one upstream pins.
apk_url=$(sed -n 's/^: ${APK_TOOLS_URI:="\(.*\)"}$/\1/p' "$vendor/alpine-make-vm-image" | sed 's/\$HOST_ARCH/x86_64/')
apk_sha=$(sed -n 's/^[[:space:]]*x86_64) : ${APK_TOOLS_SHA256:="\([0-9a-f]\{64\}\)"};;$/\1/p' "$vendor/alpine-make-vm-image")
[[ -n "$apk_url" && -n "$apk_sha" ]] || { echo "apk-tools pin not found in the upstream script" >&2; exit 1; }
curl --fail --silent --show-error --location "$apk_url" -o "$tmp/apk.static"
printf '%s  %s\n' "$apk_sha" "$tmp/apk.static" | sha256sum --check --status

echo "dependency pins verified"
