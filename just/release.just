# The release binaries & the files of a release, which the shared release
# workflow of defrostediceman/actions signs & publishes

[group('release')]
release:
    rm -f dist/crampon-*.rpm dist/crampon-*.raw dist/SHA256SUMS
    for a in amd64 arm64; do CGO_ENABLED=0 GOOS=linux GOARCH=$a just go go build -trimpath -buildvcs=false -ldflags {{ quote(ldflags) }} -o dist/crampon-linux-$a ./cmd/crampon; done
    just _checksums

# checksums.txt lists the binaries and the sysext images that are built. Not the
# RPMs: a release signs them afterwards, which changes them.
[private]
_checksums:
    just go sh -c 'cd dist && sha256sum crampon-linux-amd64 crampon-linux-arm64 $(ls crampon-*.raw 2>/dev/null) > checksums.txt'

# The version a package carries: the release's, or 0.0.0-dev between releases.
[private]
_package-version:
    #!/usr/bin/env bash
    set -euo pipefail
    v={{ version }}
    v=${v#v}
    [[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ && ! $v =~ (-[0-9]+-g[0-9a-f]+|-dirty)$ ]] || v=0.0.0-dev
    echo "$v"

[group('release')]
install-cosign:
    #!/usr/bin/env bash
    set -euo pipefail
    case {{ arch }} in
        amd64) sum=318a99ade4156a0c4113aa983b46c0a0830fa7896a096c63121ee47b610a94c6 ;;
        arm64) sum=bbb2ebc765f483cf9fac42da8763dddc2b55b350ee12ea0c44a520a6d6d52334 ;;
    esac
    tmp=$(mktemp)
    trap 'rm -f -- "$tmp"' EXIT
    curl -fsSLo "$tmp" https://github.com/sigstore/cosign/releases/download/v3.1.6/cosign-linux-{{ arch }}
    echo "$sum  $tmp" | sha256sum --check --quiet
    sudo install -m 0755 "$tmp" /usr/local/bin/cosign

# Every file of the release TAG, unsigned, in DIR, which is empty: the shared
# release workflow calls it, then signs them and writes SHA256SUMS.
[doc("Build & check every file of the release TAG, unsigned, into DIR")]
[group('release')]
[positional-arguments]
release-assets tag dir: release rpm sysext
    #!/usr/bin/env bash
    set -euo pipefail
    [[ {{ quote(version) }} == "$1" ]] || { echo "this commit builds {{ version }}, not $1" >&2; exit 1; }
    {{ just_executable() }} _release-files "$2" "$1"

[private]
[positional-arguments]
_release-files dir tag="":
    #!/usr/bin/env bash
    set -euo pipefail
    v=$({{ just_executable() }} _package-version)
    {{ just_executable() }} rpm-check
    {{ just_executable() }} sysext-check "${2:-}"
    cp -- dist/crampon-linux-{amd64,arm64} "dist/crampon-$v-1."{x86_64,aarch64}.rpm "dist/crampon-$v-"{x86-64,arm64}.raw dist/checksums.txt "$1/"

# The files a release would have, signed as it signs them but with keys made
# for the occasion, and published nowhere.
[doc("Build a release's files & sign them with throwaway keys")]
[group('release')]
release-dry-run: release rpm sysext
    #!/usr/bin/env bash
    set -euo pipefail
    dir=$(mktemp -d)
    trap 'rm -rf -- "$dir"' EXIT
    {{ just_executable() }} _release-files "$dir"
    actions=$({{ just_executable() }} _actions)
    {{ just_executable() }} --justfile "$actions/just/shared.just" --working-directory "{{ root }}" release-dry-run "$dir"
