#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
vendor="$root/third_party/alpine-make-vm-image"
provenance="$vendor/provenance.toml"
repository=$(sed -n 's/^repository = "\(.*\)"/\1/p' "$provenance")
current_tag=$(sed -n 's/^tag = "\(.*\)"/\1/p' "$provenance")
tag=${1:-$current_tag}
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "usage: $0 [vMAJOR.MINOR.PATCH]" >&2
    exit 2
fi

tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
refs=$(git ls-remote "$repository" "refs/tags/$tag" "refs/tags/$tag^{}")
commit=$(printf '%s\n' "$refs" | awk '$2 ~ /\^\{\}$/ {print $1}')
if [[ -z "$commit" ]]; then
    commit=$(printf '%s\n' "$refs" | awk 'NR == 1 {print $1}')
fi
if [[ -z "$commit" ]]; then
    echo "backend tag does not exist: $tag" >&2
    exit 1
fi

curl --fail --silent --show-error --location \
    "https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit/alpine-make-vm-image" \
    -o "$tmp/alpine-make-vm-image.upstream"
curl --fail --silent --show-error --location \
    "https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit/LICENSE" \
    -o "$tmp/LICENSE"
cp "$tmp/alpine-make-vm-image.upstream" "$tmp/alpine-make-vm-image"
(cd "$tmp" && git apply "$vendor/crampon.patch") || {
    echo "the Crampon adapter patch needs to be refreshed for $tag" >&2
    exit 1
}
sh -n "$tmp/alpine-make-vm-image"

upstream_sha1=$(sha1sum "$tmp/alpine-make-vm-image.upstream" | awk '{print $1}')
upstream_sha=$(sha256sum "$tmp/alpine-make-vm-image.upstream" | awk '{print $1}')
effective_sha=$(sha256sum "$tmp/alpine-make-vm-image" | awk '{print $1}')
license_sha=$(sha256sum "$tmp/LICENSE" | awk '{print $1}')
patch_sha=$(sha256sum "$vendor/crampon.patch" | awk '{print $1}')
patch_id="crampon-v1-${patch_sha:0:12}"

install -m 0644 "$tmp/LICENSE" "$vendor/LICENSE"
install -m 0644 "$tmp/alpine-make-vm-image.upstream" "$vendor/alpine-make-vm-image.upstream"
install -m 0644 "$tmp/alpine-make-vm-image" "$vendor/alpine-make-vm-image"
sed -i \
    -e "s/^tag = .*/tag = \"$tag\"/" \
    -e "s/^commit = .*/commit = \"$commit\"/" \
    -e "s/^upstream_sha1 = .*/upstream_sha1 = \"$upstream_sha1\"/" \
    -e "s/^upstream_sha256 = .*/upstream_sha256 = \"$upstream_sha\"/" \
    -e "s/^effective_sha256 = .*/effective_sha256 = \"$effective_sha\"/" \
    -e "s/^patch_id = .*/patch_id = \"$patch_id\"/" \
    -e "s/^license_sha256 = .*/license_sha256 = \"$license_sha\"/" \
    "$provenance"
sed -i \
    -e "s/^\([[:space:]]*Tag[[:space:]]*= \).*/\1\"$tag\"/" \
    -e "s/^\([[:space:]]*Commit[[:space:]]*= \).*/\1\"$commit\"/" \
    -e "s/^\([[:space:]]*OriginalSHA256[[:space:]]*= \).*/\1\"$upstream_sha\"/" \
    -e "s/^\([[:space:]]*EffectiveSHA256[[:space:]]*= \).*/\1\"$effective_sha\"/" \
    -e "s/^\([[:space:]]*PatchID[[:space:]]*= \).*/\1\"$patch_id\"/" \
    "$vendor/embed.go"
(cd "$vendor" && sha256sum LICENSE alpine-make-vm-image.upstream alpine-make-vm-image crampon.patch provenance.toml > SHA256SUMS)
gofmt -w "$vendor/embed.go"

echo "updated backend to $tag at $commit"
echo "review crampon.patch, then run: just deps-verify && just image-build && just boot-test"
