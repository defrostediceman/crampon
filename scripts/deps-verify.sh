#!/usr/bin/env bash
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
effective_sha=$(value effective_sha256)
license_sha=$(value license_sha256)
apk_url=$(value url_x86_64)
apk_sha=$(value sha256_x86_64)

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

curl --fail --silent --show-error --location "https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit/alpine-make-vm-image" -o "$tmp/upstream"
curl --fail --silent --show-error --location "https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit/LICENSE" -o "$tmp/LICENSE"
printf '%s  %s\n' "$upstream_sha" "$tmp/upstream" "$license_sha" "$tmp/LICENSE" | sha256sum --check --status
printf '%s  %s\n' "$upstream_sha1" "$tmp/upstream" | sha1sum --check --status
cmp "$tmp/upstream" "$vendor/alpine-make-vm-image.upstream"
cmp "$tmp/LICENSE" "$vendor/LICENSE"
cp "$tmp/upstream" "$tmp/effective"
(cd "$tmp" && mv effective alpine-make-vm-image && git apply "$vendor/crampon.patch" && mv alpine-make-vm-image effective)
printf '%s  %s\n' "$effective_sha" "$tmp/effective" | sha256sum --check --status
cmp "$tmp/effective" "$vendor/alpine-make-vm-image"
sh -n "$vendor/alpine-make-vm-image"

curl --fail --silent --show-error --location "$apk_url" -o "$tmp/apk.static"
printf '%s  %s\n' "$apk_sha" "$tmp/apk.static" | sha256sum --check --status

echo "dependency pins verified"
