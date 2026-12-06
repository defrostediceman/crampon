#!/usr/bin/env bash
# Updates the vendored alpine-make-vm-image reference to a release tag
# (default: the latest). Run the tests afterwards: TestFactsMatchUpstream
# names every upstream behaviour the native backend must port.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
vendor="$root/third_party/alpine-make-vm-image"
provenance="$vendor/provenance.toml"
repository=$(sed -n 's/^repository = "\(.*\)"/\1/p' "$provenance")
tag=${1:-latest}
if [[ "$tag" == latest ]]; then
    tag=$(git ls-remote --tags --refs "$repository" 'v*' | sed 's#.*refs/tags/##' \
        | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n1)
fi
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "usage: $0 [latest|vMAJOR.MINOR.PATCH]" >&2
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

raw="https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit"
curl --fail --silent --show-error --location "$raw/alpine-make-vm-image" -o "$tmp/alpine-make-vm-image"
curl --fail --silent --show-error --location "$raw/LICENSE" -o "$tmp/LICENSE"
sh -n "$tmp/alpine-make-vm-image"

upstream_sha1=$(sha1sum "$tmp/alpine-make-vm-image" | awk '{print $1}')
upstream_sha=$(sha256sum "$tmp/alpine-make-vm-image" | awk '{print $1}')
license_sha=$(sha256sum "$tmp/LICENSE" | awk '{print $1}')

install -m 0644 "$tmp/LICENSE" "$vendor/LICENSE"
install -m 0644 "$tmp/alpine-make-vm-image" "$vendor/alpine-make-vm-image"
sed -i \
    -e "s/^tag = .*/tag = \"$tag\"/" \
    -e "s/^commit = .*/commit = \"$commit\"/" \
    -e "s/^upstream_sha1 = .*/upstream_sha1 = \"$upstream_sha1\"/" \
    -e "s/^upstream_sha256 = .*/upstream_sha256 = \"$upstream_sha\"/" \
    -e "s/^license_sha256 = .*/license_sha256 = \"$license_sha\"/" \
    "$provenance"
sed -i \
    -e "s/^\([[:space:]]*Tag[[:space:]]*= \).*/\1\"$tag\"/" \
    -e "s/^\([[:space:]]*Commit[[:space:]]*= \).*/\1\"$commit\"/" \
    -e "s/^\([[:space:]]*SHA256[[:space:]]*= \).*/\1\"$upstream_sha\"/" \
    "$vendor/embed.go"
(cd "$vendor" && sha256sum LICENSE alpine-make-vm-image provenance.toml > SHA256SUMS)
gofmt -w "$vendor/embed.go"

echo "updated alpine-make-vm-image reference to $tag at $commit"
echo "next: go test ./third_party/... ./internal/backend/... (TestFactsMatchUpstream lists anything to port)"
