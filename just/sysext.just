# The systemd-sysext images

# A systemd-sysext image of each binary, for image-based hosts such as bootc:
# for any distribution, and one architecture, built by the shared sysext
# recipe. It needs the binaries of just release. The images are added to
# checksums.txt, and listed alone in a SHA256SUMS that only sysext-check reads:
# a release's lists every file.
[doc("Build a systemd-sysext image of each binary, after release")]
[group('release')]
sysext:
    #!/usr/bin/env bash
    set -euo pipefail
    v=$({{ just_executable() }} _package-version)
    for a in amd64 arm64; do
        [[ -s dist/crampon-linux-$a ]] || { echo "dist/crampon-linux-$a is missing: run just release first" >&2; exit 1; }
    done
    rm -f dist/crampon-*.raw dist/SHA256SUMS
    actions=$({{ just_executable() }} _actions)
    stage=$(mktemp -d dist/.sysext.XXXXXX)
    trap 'rm -rf -- "$stage"' EXIT
    for pair in amd64:x86-64 arm64:arm64; do
        a=${pair%:*} arch=${pair#*:}
        install -D -m 0755 "dist/crampon-linux-$a" "$stage/$arch/usr/bin/crampon"
        install -D -m 0644 LICENSE "$stage/$arch/usr/share/licenses/crampon/LICENSE"
        SYSEXT_NAME=crampon SYSEXT_VERSION="$v" SYSEXT_ARCH="$arch" SYSEXT_TREE="$stage/$arch" \
            SOURCE_DATE_EPOCH=$(git log -1 --format=%ct) GITHUB_OUTPUT= \
            {{ just_executable() }} --justfile "$actions/just/shared.just" --working-directory "{{ root }}" sysext dist
    done
    (cd dist && sha256sum crampon-*.raw > SHA256SUMS)
    just _checksums

# Each sysext image holds its binary, the licence and an extension-release for
# its architecture, with their SELinux labels, and this machine's binary runs. Given a release's tag, the
# images must be that release's.
[doc("Check the sysext images, as TAG's if given")]
[group('release')]
[positional-arguments]
sysext-check tag="":
    #!/usr/bin/env bash
    set -euo pipefail
    tag=${1:-}
    if [[ -n $tag ]]; then
        want=$(printf '%s\n' "dist/crampon-${tag#v}-arm64.raw" "dist/crampon-${tag#v}-x86-64.raw")
        [[ $(ls dist/crampon-*.raw) == "$want" ]] || { echo "dist does not hold exactly the sysext images of $tag" >&2; exit 1; }
    fi
    {{ runtime }} run --rm -e "RELEASE=$tag" -v "{{ root }}/dist:/dist:ro,z" -v "{{ root }}/LICENSE:/LICENSE:ro,z" {{ fedora_image }} bash -euo pipefail -c '
        dnf -q install -y squashfs-tools >/dev/null
        fail() { echo "sysext-check: $1" >&2; exit 1; }
        id=usr/lib/extension-release.d/extension-release.crampon
        want=$(printf "%s\n" usr/bin/crampon "$id" usr/share/licenses/crampon/LICENSE)
        labels=$(for l in usr:usr_t usr/bin:bin_t usr/bin/crampon:bin_t usr/lib:lib_t usr/lib/extension-release.d:lib_t "$id:lib_t" \
            usr/share:usr_t usr/share/licenses:usr_t usr/share/licenses/crampon:usr_t usr/share/licenses/crampon/LICENSE:usr_t; do
            echo "${l%:*} x security.selinux=system_u:object_r:${l#*:}:s0"
        done; echo "$id x user.extension-release.strict=false")
        case $(uname -m) in x86_64) native=x86-64 ;; aarch64) native=arm64 ;; esac
        cd /dist
        sha256sum --quiet -c SHA256SUMS
        [[ $(awk "{print \$2}" SHA256SUMS) == "$(ls crampon-*.raw)" ]] || fail "SHA256SUMS does not list exactly the images"
        for pair in amd64:x86-64 arm64:arm64; do
            a=${pair%:*} arch=${pair#*:}
            raw=(crampon-*-"$arch".raw)
            (( ${#raw[@]} == 1 )) && [[ -s ${raw[0]} ]] || fail "not one image for $arch"
            grep -q " ${raw[0]}\$" checksums.txt || fail "checksums.txt does not list ${raw[0]}"
            out=$(mktemp -d)
            unsquashfs -q -n -no-xattrs -d "$out/root" "${raw[0]}"
            got=$(cd "$out/root" && find . ! -type d -printf "%P\n" | LC_ALL=C sort)
            [[ $got == "$want" ]] || fail "${raw[0]} holds: $got"
            [[ $(<"$out/root/$id") == "ID=_any"$'\''\n'\''"ARCHITECTURE=$arch"$'\''\n'\''"SYSEXT_SCOPE=system" ]] || fail "${raw[0]}: $id says: $(<"$out/root/$id")"
            [[ $(sha256sum < "$out/root/usr/bin/crampon") == "$(sha256sum < "crampon-linux-$a")" ]] || fail "${raw[0]} does not hold crampon-linux-$a"
            [[ $(stat -c %u:%g:%a "$out/root/usr/bin/crampon" "$out/root/usr" | sort -u) == 0:0:755 ]] || fail "${raw[0]}: wrong owner or mode"
            [[ $(sha256sum < "$out/root/usr/share/licenses/crampon/LICENSE") == "$(sha256sum < /LICENSE)" ]] || fail "${raw[0]} does not hold LICENSE"
            got=$(unsquashfs -pf /dev/stdout "${raw[0]}" | grep -aE "^usr[^ ]* x (security|user)\." | LC_ALL=C sort)
            [[ $got == "$(LC_ALL=C sort <<<"$labels")" ]] || fail "${raw[0]} has the extended attributes: $got"
            [[ $arch == "$native" ]] || continue
            version=$("$out/root/usr/bin/crampon" --version)
            echo "$version"
            [[ -z $RELEASE || $version == "crampon $RELEASE "* ]] || fail "${raw[0]} holds $version, not $RELEASE"
        done
        echo "sysext-check: $(ls crampon-*.raw | wc -l) images"'

# GitHub's runners only: merges this machine's sysext image into /usr with
# systemd-sysext, runs crampon from it, and unmerges it.
[doc("GitHub's runners only: merge this machine's sysext image into /usr & run crampon from it")]
[group('ci')]
sysext-merge-test:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ "${RUNNER_ENVIRONMENT:-}" == github-hosted ]] || { echo "sysext-merge-test changes /usr: GitHub's runners only" >&2; exit 1; }
    [[ "${ACT:-}" != true ]] || { echo "sysext-merge-test changes /usr: not under act, which runs on this host" >&2; exit 1; }
    case {{ arch }} in amd64) arch=x86-64 ;; arm64) arch=arm64 ;; esac
    shopt -s failglob
    raw=(dist/crampon-*-"$arch".raw)
    command -v systemd-sysext >/dev/null || { sudo apt-get update -qq && sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq systemd-container; }
    [[ ! -e /usr/bin/crampon ]] || { echo "/usr/bin/crampon is there already" >&2; exit 1; }
    sudo install -D -m 0644 "${raw[0]}" "/run/extensions.d/${raw[0]##*/}"
    sudo mkdir -p /run/extensions
    sudo ln -s "../extensions.d/${raw[0]##*/}" /run/extensions/crampon.raw
    trap 'sudo systemd-sysext unmerge || true; sudo rm -f /run/extensions/crampon.raw "/run/extensions.d/${raw[0]##*/}"' EXIT
    sudo systemd-sysext refresh
    systemd-sysext status
    /usr/bin/crampon --version
    /usr/bin/crampon validate examples/minimal.toml
    if out=$(/usr/bin/crampon update 2>&1) || [[ $out != *sysext* ]]; then echo "crampon update did not leave the sysext image alone: $out" >&2; exit 1; fi
    echo "sysext-merge-test: $out"

# In a release's run: the draft's SHA256SUMS is signed with the key that the docs
# tell a host's systemd-sysupdate to trust, and lists both sysext images.
[doc("Check the signed SHA256SUMS of the draft release TAG")]
[group('release')]
[positional-arguments]
sums-draft-check tag:
    #!/usr/bin/env bash
    set -euo pipefail
    dir=$(mktemp -d)
    trap 'rm -rf -- "$dir"' EXIT
    gh release download "$1" --repo {{ repo }} --dir "$dir" --pattern SHA256SUMS --pattern SHA256SUMS.gpg
    [[ -s $dir/SHA256SUMS.gpg ]] || { echo "sums-draft-check: $1 has no SHA256SUMS.gpg: was SUMS_SIGNING_KEY empty?" >&2; exit 1; }
    actions=$({{ just_executable() }} _actions)
    gpg --homedir "$dir" --batch --yes -o "$dir/key" --dearmor "$actions/SUMS-GPG-KEY-defrostediceman"
    gpgv --homedir "$dir" --keyring "$dir/key" "$dir/SHA256SUMS.gpg" "$dir/SHA256SUMS"
    [[ $(grep -cE '[-_](x86-64|arm64)\.raw$' "$dir/SHA256SUMS") == 2 ]] || { echo "sums-draft-check: SHA256SUMS does not list both sysext images" >&2; exit 1; }
    echo "sums-draft-check: ok"
