# The container image

[group('dev')]
container: release
    {{ runtime }} build -f Containerfile --build-arg TARGETARCH={{ arch }} -t crampon:dev .

[group('release')]
[positional-arguments]
container-image image version="source" target=arch:
    #!/usr/bin/env bash
    set -euo pipefail
    image=$1 version=$2 target=$3
    bin=dist/crampon-linux-$target
    if [[ $version == source ]]; then
        CGO_ENABLED=0 GOOS=linux GOARCH=$target just go go build -trimpath -buildvcs=false -ldflags {{ quote(ldflags) }} -o "$bin" ./cmd/crampon
    else
        # a draft, which could have been changed since it was signed: the image made
        # of this is signed too, so first prove the binary is the release's
        gh release download "$version" --repo {{ repo }} --clobber --dir dist --pattern "crampon-linux-$target"
        gh attestation verify "$bin" --repo {{ repo }} --source-ref "refs/tags/$version" \
            --cert-identity https://github.com/defrostediceman/actions/.github/workflows/release.yaml@refs/heads/main
        chmod 0755 "$bin"
    fi
    {{ runtime }} build -f Containerfile --build-arg "TARGETARCH=$target" \
        --label "org.opencontainers.image.source=https://github.com/{{ repo }}" \
        --label "org.opencontainers.image.version=$version" \
        --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
        -t "$image" .

[group('release')]
[positional-arguments]
container-test image config:
    #!/usr/bin/env bash
    set -euo pipefail
    image=$1 config=$2
    mode_out=$PWD/dist/container-mode-$ARCH
    "dist/crampon-linux-$ARCH" build --image "$image" --container --runtime {{ runtime }} --no-cache --set "image.output_dir=$mode_out" "$config"
    [[ -f $mode_out/manifest.json ]]
    run=({{ runtime }} run --rm --privileged -v "$PWD:/work" "$image")
    out=$("${run[@]}" validate --json "$config" | jq -r .effective.output_dir)
    "${run[@]}" build "$config"
    host=$PWD/${out#/work/}
    owner=$(stat -c %u:%g "$host" "$host"/* | sort -u)
    [[ $owner == "$(id -u):$(id -g)" ]] || { echo "output is owned by $owner, not the caller" >&2; exit 1; }
    "${run[@]}" test --expect CRAMPON-FIRST-BOOT-OK "${out#/work/}"

[group('release')]
[positional-arguments]
container-push image:
    echo "$GH_TOKEN" | {{ runtime }} login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
    {{ runtime }} push "$1"

[group('release')]
[positional-arguments]
image-outputs image:
    #!/usr/bin/env bash
    set -euo pipefail
    digest=$({{ just_executable() }} container-digest "$1")
    [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "no digest for $1" >&2; exit 1; }
    echo "name=ghcr.io/{{ repo }}" >> "$GITHUB_OUTPUT"
    echo "digest=$digest" >> "$GITHUB_OUTPUT"

[group('release')]
[positional-arguments]
container-digest image:
    #!/usr/bin/env bash
    set -euo pipefail
    # The registry may not serve an image for a moment after it is pushed.
    raw=$(mktemp)
    trap 'rm -f -- "$raw"' EXIT
    for try in 1 2 3 4 5; do
        if docker buildx imagetools inspect "$1" --raw > "$raw" && [[ -s $raw ]]; then
            sha256sum < "$raw" | awk '{print "sha256:" $1}'
            exit 0
        fi
        sleep $((try * 5))
    done
    echo "could not read $1 from its registry" >&2
    exit 1

[group('release')]
[positional-arguments]
sign-container image digest:
    #!/usr/bin/env bash
    set -euo pipefail
    image=$1 digest=$2
    [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "invalid image digest: $digest" >&2; exit 2; }
    cosign sign --yes "$image@$digest"

[group('release')]
[positional-arguments]
container-manifest tag:
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$1 image=ghcr.io/{{ repo }}
    echo "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
    docker buildx imagetools create -t "$image:$tag" "$image:$tag-amd64" "$image:$tag-arm64"

# latest, once the release of TAG is published, and only if it is the newest
# release: a pre-release, a release that fails before then, or a run of an older
# tag, such as a re-run, leaves it where it was
[group('release')]
[positional-arguments]
container-latest tag:
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$1 image=ghcr.io/{{ repo }}
    [[ $tag != *-* ]] || { echo "container-latest: $tag is a pre-release, so latest stays"; exit 0; }
    newest=$(gh release list --repo {{ repo }} --exclude-drafts --exclude-pre-releases --limit 100 --json tagName --jq '.[].tagName' | sort -V | tail -n 1)
    [[ $newest == "$tag" ]] || { echo "container-latest: $newest is newer than $tag, so latest stays"; exit 0; }
    echo "$GH_TOKEN" | docker login ghcr.io -u "$GITHUB_ACTOR" --password-stdin
    docker buildx imagetools create -t "$image:latest" "$image:$tag"
    [[ $({{ just_executable() }} container-digest "$image:latest") == "$({{ just_executable() }} container-digest "$image:$tag")" ]] \
        || { echo "container-latest: latest is not $tag's image" >&2; exit 1; }
