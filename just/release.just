# The release binaries, their signatures & the GitHub release

[group('release')]
release:
    rm -f dist/crampon-*.rpm dist/crampon-*.raw dist/SHA256SUMS
    for a in amd64 arm64; do CGO_ENABLED=0 GOOS=linux GOARCH=$a just go go build -trimpath -buildvcs=false -ldflags {{ quote(ldflags) }} -o dist/crampon-linux-$a ./cmd/crampon; done
    just _checksums

# checksums.txt lists the binaries and whichever packages of them are built.
[private]
_checksums:
    just go sh -c 'cd dist && sha256sum crampon-linux-amd64 crampon-linux-arm64 $(ls crampon-*.rpm crampon-*.raw 2>/dev/null) > checksums.txt'

# The version a package carries: the release's, or 0.0.0-dev between releases.
[private]
_package-version:
    #!/usr/bin/env bash
    set -euo pipefail
    v={{ version }}
    v=${v#v}
    [[ $v =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ && ! $v =~ (-[0-9]+-g[0-9a-f]+|-dirty)$ ]] || v=0.0.0-dev
    echo "$v"

# In a release's run: checks out the commit that the shared verify-tag action
# found the run's tag to name. The tag the release was asked for must be it.
[doc("In a release's run: check out the commit of its verified tag")]
[group('release')]
[positional-arguments]
release-checkout tag verified commit:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ -n $1 && $1 == "$2" ]] || { echo "::error::the release is of $1, but this run's tag is $2" >&2; exit 1; }
    git checkout -q --detach "$3"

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

[group('release')]
sign-release:
    shopt -s failglob; for artifact in dist/crampon-linux-amd64 dist/crampon-linux-arm64 dist/crampon-*.rpm dist/crampon-*.raw dist/checksums.txt dist/SHA256SUMS; do cosign sign-blob --yes --bundle "$artifact.sigstore.json" "$artifact"; done

[group('release')]
[positional-arguments]
verify-release-signatures identity:
    for artifact in dist/crampon-linux-amd64 dist/crampon-linux-arm64 dist/crampon-*.rpm dist/crampon-*.raw dist/checksums.txt dist/SHA256SUMS; do cosign verify-blob --bundle "$artifact.sigstore.json" --certificate-identity "$1" --certificate-oidc-issuer https://token.actions.githubusercontent.com "$artifact"; done

[group('release')]
[positional-arguments]
publish tag commit provenance:
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$1 commit=$2
    cp -- "$3" "dist/crampon-$tag-provenance.sigstore.json"
    now=$(gh api "repos/{{ repo }}/commits/$tag" --jq .sha)
    [[ $now == "$commit" ]] || { echo "::error::$tag now names $now, not the $commit that was built"; exit 1; }
    gh release create "$tag" dist/crampon-linux-{amd64,arm64}{,.sigstore.json} dist/crampon-*.rpm{,.sigstore.json} dist/crampon-*.raw{,.sigstore.json} dist/{checksums.txt,SHA256SUMS}{,.sigstore.json} "dist/crampon-$tag-provenance.sigstore.json" --verify-tag --generate-notes --draft

[group('release')]
[positional-arguments]
promote tag:
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$1
    if [[ $tag == *-* ]]; then gh release edit "$tag" --draft=false --prerelease=true; exit 0; fi
    # only the highest final release is latest, which crampon update follows
    newest=$( (gh release list --repo {{ repo }} --exclude-pre-releases --exclude-drafts --limit 1000 --json tagName --jq '.[].tagName'; echo "$tag") | sort -V | tail -1)
    gh release edit "$tag" --draft=false --prerelease=false --latest="$([[ $newest == "$tag" ]] && echo true || echo false)"
