# Dependencies & the vendored alpine-make-vm-image

vendor := "third_party/alpine-make-vm-image"

[group('deps')]
verify-upstream:
    just go sh -c 'cd {{ vendor }} && sha256sum --check --quiet SHA256SUMS'

[group('deps')]
verify-upstream-remote: verify-upstream
    #!/usr/bin/env bash
    set -euo pipefail
    vendor={{ vendor }}
    tmp=$(mktemp -d "{{ root }}/.crampon-verify.XXXXXX")
    trap 'rm -rf -- "$tmp"' EXIT
    value() { sed -n "s/^$1 = \"\(.*\)\"/\1/p" "$vendor/provenance.toml"; }
    repository=$(value repository) tag=$(value tag) commit=$(value commit)
    refs=$(git ls-remote "$repository" "refs/tags/$tag" "refs/tags/$tag^{}")
    resolved=$(awk '$2 ~ /\^\{\}$/ {print $1}' <<<"$refs")
    resolved=${resolved:-$(awk 'NR == 1 {print $1}' <<<"$refs")}
    [[ $resolved == "$commit" ]] || { echo "$tag resolves to ${resolved:-nothing}, expected $commit" >&2; exit 1; }
    raw=https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit
    curl -fsSL --retry 6 "$raw/alpine-make-vm-image" -o "$tmp/upstream"
    curl -fsSL --retry 6 "$raw/LICENSE" -o "$tmp/LICENSE"
    printf '%s  %s\n' "$(value upstream_sha256)" "$tmp/upstream" "$(value license_sha256)" "$tmp/LICENSE" | GO_OUT="$tmp" just go sha256sum --check --status
    printf '%s  %s\n' "$(value upstream_sha1)" "$tmp/upstream" | GO_OUT="$tmp" just go sha1sum --check --status
    cmp "$tmp/upstream" "$vendor/alpine-make-vm-image"
    cmp "$tmp/LICENSE" "$vendor/LICENSE"
    apk_url=$(sed -n 's/^: ${APK_TOOLS_URI:="\(.*\)"}$/\1/p' "$vendor/alpine-make-vm-image" | sed 's/\$HOST_ARCH/x86_64/')
    apk_sha=$(sed -n 's/^[[:space:]]*x86_64) : ${APK_TOOLS_SHA256:="\([0-9a-f]\{64\}\)"};;$/\1/p' "$vendor/alpine-make-vm-image")
    [[ -n $apk_url && -n $apk_sha ]] || { echo "apk-tools pin not found in the upstream script" >&2; exit 1; }
    curl -fsSL --retry 6 "$apk_url" -o "$tmp/apk.static"
    printf '%s  %s\n' "$apk_sha" "$tmp/apk.static" | GO_OUT="$tmp" just go sha256sum --check --status
    echo "upstream pins verified"

[group('deps')]
[positional-arguments]
update-upstream tag="latest":
    #!/usr/bin/env bash
    set -euo pipefail
    vendor={{ vendor }} tag=$1
    repository=$(sed -n 's/^repository = "\(.*\)"/\1/p' "$vendor/provenance.toml")
    if [[ $tag == latest ]]; then
        tag=$(git ls-remote --tags --refs "$repository" 'v*' | sed 's#.*refs/tags/##' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n1)
    fi
    [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "usage: just update-upstream [latest|vX.Y.Z]" >&2; exit 2; }
    refs=$(git ls-remote "$repository" "refs/tags/$tag" "refs/tags/$tag^{}")
    commit=$(awk '$2 ~ /\^\{\}$/ {print $1}' <<<"$refs")
    commit=${commit:-$(awk 'NR == 1 {print $1}' <<<"$refs")}
    [[ -n $commit ]] || { echo "no such tag: $tag" >&2; exit 1; }
    tmp=$(mktemp -d "{{ root }}/.crampon-update.XXXXXX")
    trap 'rm -rf -- "$tmp"' EXIT
    raw=https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit
    curl -fsSL "$raw/alpine-make-vm-image" -o "$tmp/alpine-make-vm-image"
    curl -fsSL "$raw/LICENSE" -o "$tmp/LICENSE"
    sh -n "$tmp/alpine-make-vm-image"
    sha1=$(GO_OUT="$tmp" just go sha1sum "$tmp/alpine-make-vm-image" | cut -d' ' -f1)
    sha=$(GO_OUT="$tmp" just go sha256sum "$tmp/alpine-make-vm-image" | cut -d' ' -f1)
    license=$(GO_OUT="$tmp" just go sha256sum "$tmp/LICENSE" | cut -d' ' -f1)
    install -m 0644 "$tmp/LICENSE" "$tmp/alpine-make-vm-image" "$vendor/"
    sed -i -e "s/^tag = .*/tag = \"$tag\"/" -e "s/^commit = .*/commit = \"$commit\"/" \
        -e "s/^upstream_sha1 = .*/upstream_sha1 = \"$sha1\"/" -e "s/^upstream_sha256 = .*/upstream_sha256 = \"$sha\"/" \
        -e "s/^license_sha256 = .*/license_sha256 = \"$license\"/" "$vendor/provenance.toml"
    sed -i -e "s/^\([[:space:]]*Tag[[:space:]]*= \).*/\1\"$tag\"/" -e "s/^\([[:space:]]*Commit[[:space:]]*= \).*/\1\"$commit\"/" \
        -e "s/^\([[:space:]]*SHA256[[:space:]]*= \).*/\1\"$sha\"/" "$vendor/embed.go"
    just go sh -c "cd '$vendor' && sha256sum LICENSE alpine-make-vm-image provenance.toml > SHA256SUMS"
    just go gofmt -w "$vendor/embed.go"
    echo "alpine-make-vm-image $tag ($commit); now run: just test ./third_party/... ./internal/backend/..."

# Weekly, not on pull requests, which a fault at GitHub would then block
[doc("Check the vendored copy upstream, and fail if there is a newer release")]
[group('deps')]
upstream-check: verify-upstream-remote (update-upstream "latest")
    git diff --exit-code -- {{ vendor }} || { echo "a newer alpine-make-vm-image: run just update-upstream & see docs/development.md" >&2; exit 1; }
