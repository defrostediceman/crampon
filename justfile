set shell := ["bash", "-euo", "pipefail", "-c"]
set positional-arguments

version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
ldflags := "-s -w -X main.version=" + version
golangci := "GOTOOLCHAIN=go1.26.8 go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.0"
config := env("CONFIG", "examples/minimal.toml")
arch := if arch() == "aarch64" { "arm64" } else { "amd64" }
runtime := env("CONTAINER_RUNTIME", "podman")
vendor := "third_party/alpine-make-vm-image"
repo := env("GITHUB_REPOSITORY", "defrostediceman/crampon")

# List the recipes
default:
    @just --list --unsorted

# Build crampon for this host into dist/crampon
build:
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags {{ quote(ldflags) }} -o dist/crampon ./cmd/crampon

# The vendored reference, tests, vet and lint
check: verify-upstream test
    go vet ./...
    {{ golangci }} run ./...

# Everything the PR checks run
ci: verify-upstream-remote check vuln build
    dist/crampon validate examples/minimal.toml
    ! readelf -l dist/crampon | grep -q "Requesting program interpreter"

# Unit tests; extra arguments go to go test (just test -run Config -v)
test *args:
    go test "$@" ./...

# Format the code
fmt:
    {{ golangci }} fmt ./...

# Scan for known vulnerabilities
vuln:
    go tool govulncheck ./...

# Build an image from a configuration (rootless where the host allows it)
image config=config: build
    dist/crampon build "$1"

# Test the image a configuration built
boot config=config: build
    dist/crampon test "$1"

# Release binaries for amd64 and arm64, with checksums
release:
    for a in amd64 arm64; do CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -trimpath -buildvcs=false -ldflags {{ quote(ldflags) }} -o dist/crampon-linux-$a ./cmd/crampon; done
    cd dist && sha256sum crampon-linux-* > checksums.txt

# Container image crampon:dev for this host
container: release
    {{ runtime }} build --build-arg TARGETARCH={{ arch }} -t crampon:dev .

# Container image from this checkout or a release (version), for one architecture
container-image image version="source" target=arch:
    #!/usr/bin/env bash
    set -euo pipefail
    image=$1 version=$2 target=$3
    bin=dist/crampon-linux-$target
    if [[ $version == source ]]; then
        CGO_ENABLED=0 GOARCH=$target go build -trimpath -buildvcs=false -ldflags {{ quote(ldflags) }} -o "$bin" ./cmd/crampon
    else
        gh release download "$version" --clobber --dir dist --pattern "crampon-linux-$target" --pattern checksums.txt
        (cd dist && sha256sum --check --ignore-missing checksums.txt)
        chmod 0755 "$bin"
    fi
    {{ runtime }} build --build-arg "TARGETARCH=$target" \
        --label "org.opencontainers.image.source=https://github.com/{{ repo }}" \
        --label "org.opencontainers.image.version=$version" \
        --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
        -t "$image" .

# Build and test an image with a Crampon container image; the output must be the caller's
container-test image config:
    #!/usr/bin/env bash
    set -euo pipefail
    image=$1 config=$2
    run=({{ runtime }} run --rm --privileged -v "$PWD:/work" "$image")
    out=$("${run[@]}" validate --json "$config" | jq -r .effective.output_dir)
    "${run[@]}" build "$config"
    host=$PWD/${out#/work/}
    owner=$(stat -c %u:%g "$host" "$host"/* | sort -u)
    [[ $owner == "$(id -u):$(id -g)" ]] || { echo "output is owned by $owner, not the caller" >&2; exit 1; }
    "${run[@]}" test --expect CRAMPON-FIRST-BOOT-OK "${out#/work/}"

# Push a container image to ghcr.io
container-push image:
    echo "$GH_TOKEN" | {{ runtime }} login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
    {{ runtime }} push "$1"

# Publish the multi-architecture image of a release; final releases become latest
container-manifest tag:
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$1 image=ghcr.io/{{ repo }}
    echo "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
    tags=(-t "$image:$tag")
    [[ $tag == *-* ]] || tags+=(-t "$image:latest")
    docker buildx imagetools create "${tags[@]}" "$image:$tag-amd64" "$image:$tag-arm64"

# Publish the release binaries as a pre-release
publish tag: release
    gh release create "$1" dist/crampon-linux-* dist/checksums.txt --verify-tag --generate-notes --prerelease

# Make a final release the latest
promote tag:
    [[ "$1" == *-* ]] || gh release edit "$1" --prerelease=false --latest

# Auto-merge a Dependabot pull request whose updates are all patch or minor
dependabot-merge pr:
    #!/usr/bin/env bash
    set -euo pipefail
    pr=$(gh pr view "$1" --json author,commits)
    authors=$(jq -r '.author.login, .commits[].authors[].login' <<<"$pr" | sort -u)
    ! grep -qvxE 'app/dependabot|dependabot\[bot\]' <<<"$authors" || { echo "::notice::not only Dependabot's commits: merge by hand"; exit 0; }
    types=$(jq -r '.commits[].messageBody' <<<"$pr" | sed -n 's/^ *update-type: //p' | sort -u)
    if [[ -n $types ]] && ! grep -qvE '^version-update:semver-(patch|minor)$' <<<"$types"; then
        gh pr merge "$1" --auto --squash || echo "::warning::auto-merge is unavailable"
    fi

# Check the vendored alpine-make-vm-image against its recorded hashes
verify-upstream:
    cd {{ vendor }} && sha256sum --check --quiet SHA256SUMS

# Check the vendored reference and its pins against upstream (network)
verify-upstream-remote: verify-upstream
    #!/usr/bin/env bash
    set -euo pipefail
    vendor={{ vendor }}
    tmp=$(mktemp -d)
    trap 'rm -rf -- "$tmp"' EXIT
    value() { sed -n "s/^$1 = \"\(.*\)\"/\1/p" "$vendor/provenance.toml"; }
    repository=$(value repository) tag=$(value tag) commit=$(value commit)
    refs=$(git ls-remote "$repository" "refs/tags/$tag" "refs/tags/$tag^{}")
    resolved=$(awk '$2 ~ /\^\{\}$/ {print $1}' <<<"$refs")
    resolved=${resolved:-$(awk 'NR == 1 {print $1}' <<<"$refs")}
    [[ $resolved == "$commit" ]] || { echo "$tag resolves to ${resolved:-nothing}, expected $commit" >&2; exit 1; }
    raw=https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit
    curl -fsSL "$raw/alpine-make-vm-image" -o "$tmp/upstream"
    curl -fsSL "$raw/LICENSE" -o "$tmp/LICENSE"
    printf '%s  %s\n' "$(value upstream_sha256)" "$tmp/upstream" "$(value license_sha256)" "$tmp/LICENSE" | sha256sum --check --status
    printf '%s  %s\n' "$(value upstream_sha1)" "$tmp/upstream" | sha1sum --check --status
    cmp "$tmp/upstream" "$vendor/alpine-make-vm-image"
    cmp "$tmp/LICENSE" "$vendor/LICENSE"
    apk_url=$(sed -n 's/^: ${APK_TOOLS_URI:="\(.*\)"}$/\1/p' "$vendor/alpine-make-vm-image" | sed 's/\$HOST_ARCH/x86_64/')
    apk_sha=$(sed -n 's/^[[:space:]]*x86_64) : ${APK_TOOLS_SHA256:="\([0-9a-f]\{64\}\)"};;$/\1/p' "$vendor/alpine-make-vm-image")
    [[ -n $apk_url && -n $apk_sha ]] || { echo "apk-tools pin not found in the upstream script" >&2; exit 1; }
    curl -fsSL "$apk_url" -o "$tmp/apk.static"
    printf '%s  %s\n' "$apk_sha" "$tmp/apk.static" | sha256sum --check --status
    echo "upstream pins verified"

# Update the vendored alpine-make-vm-image (latest release, or a tag)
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
    tmp=$(mktemp -d)
    trap 'rm -rf -- "$tmp"' EXIT
    raw=https://raw.githubusercontent.com/alpinelinux/alpine-make-vm-image/$commit
    curl -fsSL "$raw/alpine-make-vm-image" -o "$tmp/alpine-make-vm-image"
    curl -fsSL "$raw/LICENSE" -o "$tmp/LICENSE"
    sh -n "$tmp/alpine-make-vm-image"
    sha1=$(sha1sum "$tmp/alpine-make-vm-image" | cut -d' ' -f1)
    sha=$(sha256sum "$tmp/alpine-make-vm-image" | cut -d' ' -f1)
    license=$(sha256sum "$tmp/LICENSE" | cut -d' ' -f1)
    install -m 0644 "$tmp/LICENSE" "$tmp/alpine-make-vm-image" "$vendor/"
    sed -i -e "s/^tag = .*/tag = \"$tag\"/" -e "s/^commit = .*/commit = \"$commit\"/" \
        -e "s/^upstream_sha1 = .*/upstream_sha1 = \"$sha1\"/" -e "s/^upstream_sha256 = .*/upstream_sha256 = \"$sha\"/" \
        -e "s/^license_sha256 = .*/license_sha256 = \"$license\"/" "$vendor/provenance.toml"
    sed -i -e "s/^\([[:space:]]*Tag[[:space:]]*= \).*/\1\"$tag\"/" -e "s/^\([[:space:]]*Commit[[:space:]]*= \).*/\1\"$commit\"/" \
        -e "s/^\([[:space:]]*SHA256[[:space:]]*= \).*/\1\"$sha\"/" "$vendor/embed.go"
    (cd "$vendor" && sha256sum LICENSE alpine-make-vm-image provenance.toml > SHA256SUMS)
    gofmt -w "$vendor/embed.go"
    echo "alpine-make-vm-image $tag ($commit); now run: go test ./third_party/... ./internal/backend/..."

# Open a pull request for a new alpine-make-vm-image release; it merges itself unless it needs a human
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
    go test ./third_party/... ./internal/backend/... || { facts=false; title+=" (backend needs porting)"; }
    [[ $(trust) == "$before" ]] || { trusted=false; title+=" (trust material changed)"; echo "::warning::$tag changes the signing keys or the apk-tools pin"; }
    { echo "## alpine-make-vm-image $tag"; echo '```diff'; diff -u "$old" "$script" || true; echo '```'; } >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
    git config user.name "github-actions[bot]"
    git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
    git switch -C "$branch"
    git commit -qam "chore(deps): update alpine-make-vm-image to $tag"
    git push -q --force origin "$branch"
    gh pr create -B main -H "$branch" -t "$title" -b ""
    gh workflow run pr-validation.yaml --ref "$branch"
    gh workflow run integration.yaml --ref "$branch"
    if $facts && $trusted; then gh pr merge "$branch" --auto --squash || echo "::warning::auto-merge is unavailable"; fi
    $facts || { echo "::error::TestFactsMatchUpstream failed: port the changes in internal/backend"; exit 1; }

# Remove build output
clean:
    rm -rf dist
