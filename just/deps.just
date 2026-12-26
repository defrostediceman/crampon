# Dependencies & the vendored alpine-make-vm-image

vendor := "third_party/alpine-make-vm-image"

# The checksums beside cosign's version, against the checksums its release publishes: check, or write them after
# Renovate moves the version, once each download matches
[group('deps')]
[positional-arguments]
pins mode="check":
    #!/usr/bin/env bash
    set -euo pipefail
    mode=$1
    [[ $mode =~ ^(check|write)$ ]] || { echo "pins: MODE is check or write" >&2; exit 2; }
    d=$(mktemp -d)
    trap 'rm -rf -- "$d"' EXIT
    v=$(sed -n 's#.*github\.com/sigstore/cosign/releases/download/\(v[0-9.]*\)/.*#\1#p' just/release.just)
    [[ -n $v ]] || { echo "pins: no cosign version in just/release.just" >&2; exit 1; }
    url=https://github.com/sigstore/cosign/releases/download/$v
    curl -fsSL --retry 3 -o "$d/sums" "$url/cosign_checksums.txt"
    # every checksum first, then one rewrite of the file: a failed download changes nothing
    declare -A want
    for arch in amd64 arm64; do
        want[$arch]=$(awk -v a="cosign-linux-$arch" '$2 == a { print $1 }' "$d/sums")
        [[ ${want[$arch]} =~ ^[0-9a-f]{64}$ ]] || { echo "pins: cosign_checksums.txt has no one checksum for cosign-linux-$arch" >&2; exit 1; }
        if [[ $mode == write ]]; then
            curl -fsSL --retry 3 -o "$d/f" "$url/cosign-linux-$arch"
            [[ $(sha256sum "$d/f" | cut -d' ' -f1) == "${want[$arch]}" ]] || { echo "pins: cosign-linux-$arch does not match cosign_checksums.txt" >&2; exit 1; }
        fi
    done
    if [[ $mode == write ]]; then
        cp just/release.just "$d/release.just"
        for arch in amd64 arm64; do
            sed -i -E "s/^( *$arch\) sum=)[^ ]*( ;;)$/\1${want[$arch]}\2/" "$d/release.just"
        done
        cat "$d/release.just" > just/release.just
    fi
    for arch in amd64 arm64; do
        # exactly one pin, and nothing more beside it than the case's end
        if [[ $(grep -cE "^ *$arch\) sum=" just/release.just) != 1 ]] || ! grep -qxE " *$arch\) sum=${want[$arch]} ;;" just/release.just; then
            echo "pins: just/release.just does not pin cosign-linux-$arch at ${want[$arch]} alone, as cosign_checksums.txt does: run just repin" >&2
            exit 1
        fi
    done
    echo "pins: cosign $v"

[group('deps')]
repin: (pins "write")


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

[group('deps')]
upstream-sync:
    #!/usr/bin/env bash
    set -euo pipefail
    script={{ vendor }}/alpine-make-vm-image
    trust() { sed -n "/^readonly ALPINE_KEYS='/,/^'\$/p; /APK_TOOLS_SHA256:=/p; /APK_TOOLS_URI:=/p" "$script" | sha256sum; }
    before=$(trust)
    old=$(mktemp)
    trap 'rm -f -- "$old"' EXIT
    cp "$script" "$old"
    just update-upstream latest
    git diff --quiet && exit 0
    tag=$(sed -n 's/^tag = "\(.*\)"/\1/p' {{ vendor }}/provenance.toml)
    branch=deps/alpine-make-vm-image-$tag
    [[ $(gh pr list --head "$branch" --state all --json number --jq length) == 0 ]] || { echo "$tag already handled"; exit 0; }
    title="chore(deps): update alpine-make-vm-image to $tag"
    facts=true trusted=true
    just go go test ./third_party/... ./internal/backend/... || { facts=false; title+=" (needs porting)"; }
    [[ $(trust) == "$before" ]] || { trusted=false; title+=" (new trust keys)"; echo "::warning::$tag changes the signing keys or the apk-tools pin"; }
    { echo "## alpine-make-vm-image $tag"; echo '```diff'; diff -u "$old" "$script" || true; echo '```'; } >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
    git config user.name "github-actions[bot]"
    git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
    git switch -C "$branch"
    git commit -qam "chore(deps): update alpine-make-vm-image to $tag"
    git push -q --force origin "$branch"
    gh pr create -B main -H "$branch" -t "$title" -b ""
    gh workflow run pr-title.yaml --ref "$branch" -f title="$title"
    gh workflow run pr-validation.yaml --ref "$branch"
    gh workflow run integration.yaml --ref "$branch"
    if $facts && $trusted; then gh pr merge "$branch" --auto --squash || echo "::warning::auto-merge is unavailable"; fi
    $facts || { echo "::error::TestFactsMatchUpstream failed: port the changes in internal/backend"; exit 1; }
