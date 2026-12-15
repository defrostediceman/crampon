set shell := ["bash", "-euo", "pipefail", "-c"]
set ignore-comments

root := justfile_directory()
_pin := 'v=$(sed -nE "s/^FROM[[:space:]]+([^[:space:]]+)[[:space:]]+AS[[:space:]]+$2[[:space:]]*\r?$/\1/Ip" "$1"); [ -n "$v" ] && [ "$(printf "%s\n" "$v" | wc -l)" -eq 1 ] || { echo "$1: need exactly one FROM ... AS $2" >&2; exit 1; }; printf %s "$v"'
go_image := shell(_pin, root / "tools/Containerfile", "go")
fedora_image := shell(_pin, root / "tools/Containerfile", "fedora")
go_volume := "crampon-go"
rpm_key := "packaging/RPM-GPG-KEY-defrostediceman"
nfpm := "go tool -modfile=tools/nfpm/go.mod nfpm"
vm_image := "crampon-vm:dev"
version := `git describe --tags --always --dirty 2>/dev/null || echo dev`
ldflags := "-s -w -X main.version=" + version
golangci := "go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0"
config := env("CONFIG", "examples/minimal.toml")
arch := if arch() == "aarch64" { "arm64" } else { "amd64" }
guest_arch := if arch() == "aarch64" { "aarch64" } else { "x86_64" }
runtime := env("CONTAINER_RUNTIME", "podman")
vendor := "third_party/alpine-make-vm-image"
repo := env("GITHUB_REPOSITORY", "defrostediceman/crampon")

[private]
default:
    @just --list --unsorted

[group('dev')]
[positional-arguments]
go *args:
    #!/usr/bin/env bash
    set -euo pipefail
    root={{ quote(root) }}
    mounts=(-v "$root:$root:z")
    if [[ -n "${GO_OUT:-}" ]]; then out=$(realpath "$GO_OUT"); [[ $out == "$root" || $out == "$root"/* ]] || mounts+=(-v "$out:$out:z"); fi
    envs=(-e HOME=/tmp -e GOTOOLCHAIN=local -e CGO_ENABLED="${CGO_ENABLED:-0}")
    for name in GOOS GOARCH; do [[ -z "${!name:-}" ]] || envs+=(-e "$name=${!name}"); done
    podman run --rm -i --hostname crampon-build --userns=keep-id "${envs[@]}" \
        -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -v {{ go_volume }}:/cache:U \
        "${mounts[@]}" -w "$root" {{ go_image }} "$@"

[group('dev')]
build:
    CGO_ENABLED=0 just go go build -trimpath -buildvcs=false -ldflags {{ quote(ldflags) }} -o dist/crampon ./cmd/crampon

[group('dev')]
install dir="/usr/local/bin": build
    sudo install -d "{{ dir }}"
    sudo install -m 0755 dist/crampon "{{ dir }}/crampon"

[group('ci')]
check: verify-upstream test
    just go go vet ./...
    just go {{ golangci }} run ./...

[group('ci')]
ci: verify-upstream-remote check vuln build rpm rpm-check rpm-sign-test sysext sysext-check
    just go sh -c 'cd tools/nfpm && go mod tidy -diff && go mod verify'
    for config in examples/*.toml; do just go dist/crampon validate "$config"; done
    headers=$(just go readelf -l dist/crampon) && ! grep -q "Requesting program interpreter" <<<"$headers"

[group('ci')]
[positional-arguments]
test *args:
    just go go test "$@" ./...

[group('dev')]
fmt:
    just go {{ golangci }} fmt ./...

[group('ci')]
vuln:
    just go go tool govulncheck ./...

[group('dev')]
[positional-arguments]
image config=config target=guest_arch: container
    #!/usr/bin/env bash
    set -euo pipefail
    root={{ quote(root) }}
    config=$1 target=$2
    [[ $config == /* ]] || config=$root/$config
    config=$(realpath "$config")
    [[ $config == "$root"/* ]] || { echo "config must be inside $root" >&2; exit 2; }
    relative=${config#"$root"/}
    output=$({{ runtime }} run --rm -v "$root:/source:ro,z" -w /source crampon:dev validate --set "image.arch=$target" "$relative" | sed -n 's/^output: //p')
    [[ $output == /source/* ]] || { echo "output must be inside $root" >&2; exit 2; }
    destination=$root/${output#/source/}
    [[ ! -e $destination ]] || { echo "output directory already exists: $destination" >&2; exit 2; }
    parent=$(dirname "$destination") base=$(basename "$destination")
    mkdir -p "$parent"
    trap 'status=$?; [[ $status == 0 ]] || rm -rf -- "$destination"; exit $status' EXIT
    {{ runtime }} run --rm --privileged -v "$root:/source:ro,z" -v "$parent:/publish:z" --entrypoint /bin/sh crampon:dev -euc '
        /usr/local/bin/crampon build --set "image.arch=$1" --set image.output_dir=/workspace/output "$2"
        cp -a /workspace/output "/publish/$3"
    ' sh "$target" "/source/$relative" "$base"

[group('dev')]
[positional-arguments]
boot config=config target=guest_arch: container
    #!/usr/bin/env bash
    set -euo pipefail
    root={{ quote(root) }}
    config=$1 target=$2
    [[ $config == /* ]] || config=$root/$config
    config=$(realpath "$config")
    [[ $config == "$root"/* ]] || { echo "config must be inside $root" >&2; exit 2; }
    relative=${config#"$root"/}
    output=$({{ runtime }} run --rm -v "$root:/source:ro,z" -w /source crampon:dev validate --set "image.arch=$target" "$relative" | sed -n 's/^output: //p')
    [[ $output == /source/* ]] || { echo "output must be inside $root" >&2; exit 2; }
    destination=$root/${output#/source/}
    [[ -d $destination ]] || just image "$config" "$target"
    {{ runtime }} run --rm --privileged -v "$root:/work:z" crampon:dev test "${output#/source/}"

[private]
vm-container:
    {{ runtime }} build --target vm -f tools/Containerfile -t {{ vm_image }} .

[group('dev')]
[positional-arguments]
vm disk target=guest_arch memory="2G" cpus="2": vm-container
    #!/usr/bin/env bash
    set -euo pipefail
    disk=$(realpath "$1") target=$2 memory=$3 cpus=$4
    [[ -f $disk ]] || { echo "not a disk image: $disk" >&2; exit 2; }
    [[ $target == x86_64 || $target == aarch64 ]] || { echo "architecture must be x86_64 or aarch64" >&2; exit 2; }
    directory=$(dirname "$disk") name=$(basename "$disk")
    devices=() accel=tcg
    if [[ $target == {{ guest_arch }} && -r /dev/kvm ]]; then devices+=(--device /dev/kvm); accel=kvm; fi
    echo "Booting $disk ($target, $accel); Ctrl-C stops the VM."
    {{ runtime }} run --rm -it --userns=keep-id "${devices[@]}" -v "$directory:/images:z" {{ vm_image }} sh -euc '
        arch=$1 disk=$2 memory=$3 cpus=$4 accel=$5
        case $arch in
            x86_64)
                qemu=qemu-system-x86_64 machine="q35,accel=$accel" cpu=max
                [[ $accel == kvm ]] && cpu=host
                code=/usr/share/qemu/edk2-x86_64-code.fd vars=/usr/share/qemu/edk2-i386-vars.fd
                ;;
            aarch64)
                qemu=qemu-system-aarch64 machine="virt,accel=$accel,gic-version=max" cpu=neoverse-n1
                [[ $accel == kvm ]] && { machine="virt,accel=kvm,gic-version=host"; cpu=host; }
                code=/usr/share/qemu/edk2-aarch64-code.fd vars=/usr/share/qemu/edk2-arm-vars.fd
                ;;
        esac
        cp "$vars" /tmp/efivars.fd
        set -- -machine "$machine" -cpu "$cpu" -smp "$cpus" -m "$memory" -nodefaults \
            -chardev stdio,id=serial0,signal=on
        if [[ $arch == x86_64 ]]; then set -- "$@" -device isa-serial,chardev=serial0; else set -- "$@" -serial chardev:serial0; fi
        exec "$qemu" "$@" \
            -drive "if=pflash,format=raw,unit=0,readonly=on,file=$code" \
            -drive if=pflash,format=raw,unit=1,file=/tmp/efivars.fd \
            -drive "if=virtio,format=qcow2,file=/images/$disk" \
            -device virtio-serial-pci -chardev socket,path=/tmp/qga.sock,server=on,wait=off,id=qga0 \
            -device virtserialport,chardev=qga0,name=org.qemu.guest_agent.0 \
            -chardev socket,path=/tmp/hvc0.sock,server=on,wait=off,id=hvc0 \
            -device virtconsole,chardev=hvc0,name=hvc0 \
            -device virtio-rng-pci -netdev user,id=net0 -device virtio-net-pci,netdev=net0 \
            -display none -monitor none -no-reboot \
            -sandbox on,obsolete=deny,spawn=deny,resourcecontrol=deny
    ' sh "$target" "$name" "$memory" "$cpus" "$accel"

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

# An RPM of each binary, added to checksums.txt.
[group('release')]
rpm: release
    #!/usr/bin/env bash
    set -euo pipefail
    v=$({{ just_executable() }} _package-version)
    epoch=$(git log -1 --format=%ct)
    rm -f dist/crampon-*.rpm
    # RPM_SIGNING_KEY is the armoured OpenPGP v6 private key, hybrid
    # ML-DSA-65+Ed25519 with no password, whose public half is {{ rpm_key }}.
    # The RPMs are signed once that file is in the repository, and a release's
    # must be.
    key=dist/.rpm-signing.key
    rm -f -- "$key"
    trap 'rm -f -- "$key" dist/.nfpm-*.yaml' EXIT
    if [[ -e {{ rpm_key }} && -n ${RPM_SIGNING_KEY:-} ]]; then
        (umask 077 && printf '%s\n' "$RPM_SIGNING_KEY" > "$key")
    elif [[ -e {{ rpm_key }} && $v != 0.0.0-dev ]]; then
        echo "RPM_SIGNING_KEY is not set: a release's RPMs are signed" >&2; exit 1
    fi
    for a in amd64 arm64; do
        case $a in amd64) rpmarch=x86_64 ;; arm64) rpmarch=aarch64 ;; esac
        sed -e "s|@ARCH@|$a|" -e "s|@VERSION@|$v|" -e "s|@BIN@|dist/crampon-linux-$a|" packaging/nfpm.yaml > "dist/.nfpm-$a.yaml"
        just go env SOURCE_DATE_EPOCH="$epoch" {{ nfpm }} package -f "dist/.nfpm-$a.yaml" -p rpm -t "dist/crampon-$v-1.$rpmarch.rpm"
    done
    # nfpm signs only with RSA in v4 signatures: rpm 6's rpmsign adds the v6
    # signature that a post-quantum key needs, through Sequoia's sq.
    if [[ -e $key ]]; then
        {{ runtime }} run --rm -v "{{ root }}/dist:/dist:z" -v "{{ root }}/$key:/key:ro,z" {{ fedora_image }} bash -euo pipefail -c '
            dnf -q install -y rpm-sign sequoia-sq >/dev/null
            export HOME=$(mktemp -d)
            sq key import /key >/dev/null
            fpr=$(sq inspect /key 2>/dev/null | sed -n "s/^ *Fingerprint: *//p" | head -1)
            [[ -n $fpr ]] || { echo "RPM_SIGNING_KEY is not an OpenPGP key" >&2; exit 1; }
            shopt -s failglob
            rpmsign --rpmv6 --define "_openpgp_sign sq" --define "_openpgp_sign_id $fpr" --addsign /dist/crampon-*.rpm >/dev/null'
    fi
    just _checksums

# The RPMs hold only files under /usr, and this machine's one installs with
# dnf, which resolves what it needs, and runs in a clean Fedora. A signed RPM
# must verify with {{ rpm_key }}, which dnf then checks it against. Given a
# release's tag, the RPMs must be that release's, and signed once that key is
# in the repository.
[group('release')]
[positional-arguments]
rpm-check tag="":
    #!/usr/bin/env bash
    set -euo pipefail
    tag=${1:-}
    if [[ -n $tag ]]; then
        want=$(printf '%s\n' "dist/crampon-${tag#v}-1.aarch64.rpm" "dist/crampon-${tag#v}-1.x86_64.rpm")
        [[ $(ls dist/crampon-*.rpm) == "$want" ]] || { echo "dist does not hold exactly the RPMs of $tag" >&2; exit 1; }
    fi
    keys=()
    [[ ! -e {{ rpm_key }} ]] || keys=(-v "{{ root }}/{{ rpm_key }}:/key:ro,z")
    {{ runtime }} run --rm -e "RELEASE=$tag" -v "{{ root }}/dist:/rpms:ro,z" "${keys[@]}" {{ fedora_image }} bash -euo pipefail -c '
        shopt -s failglob
        [[ ! -e /key ]] || rpm --import /key
        check=0
        for r in /rpms/crampon-*.rpm; do
            if rpm -qlp --nosignature "$r" | grep -v "^/usr/"; then echo "$r: files outside /usr" >&2; exit 1; fi
            signature=$(rpm -qp --nosignature --qf "%{RSAHEADER:pgpsig}%{DSAHEADER:pgpsig}%{OPENPGP}" "$r")
            if [[ ! $signature =~ ^(\(none\))*$ ]]; then
                [[ -e /key ]] || { echo "$r is signed, but there is no {{ rpm_key }} to check it with" >&2; exit 1; }
                rpmkeys --checksig "$r" | grep -q "signatures OK" || { echo "$r: its signature does not verify with {{ rpm_key }}" >&2; rpmkeys --checksig -v "$r" >&2 || true; exit 1; }
                # Every signature, and no legacy one, is post-quantum.
                algorithms=$(rpm -qp --nosignature --qf "[%{OPENPGP:pgpsig}\n]" "$r" | cut -d, -f1)
                legacy=$(rpm -qp --nosignature --qf "%{RSAHEADER:pgpsig}%{DSAHEADER:pgpsig}" "$r")
                if [[ -z $algorithms || $legacy != "(none)(none)" ]] || grep -qv "^ML-DSA-65+Ed25519/" <<<"$algorithms"; then
                    echo "$r: not signed with post-quantum keys only: $algorithms $legacy" >&2; exit 1
                fi
                check=1
            elif [[ -e /key && -n $RELEASE ]]; then
                echo "$r is a release RPM with no signature" >&2; exit 1
            fi
        done
        dnf -q install -y --setopt=localpkg_gpgcheck=$check /rpms/crampon-*."$(uname -m)".rpm
        crampon --version
        test -s /usr/share/licenses/crampon/LICENSE
        if out=$(crampon update 2>&1) || [[ $out != *RPM* ]]; then echo "crampon update did not leave the RPM alone: $out" >&2; exit 1; fi
        echo "rpm-check: $(ls /rpms/crampon-*.rpm | wc -l) RPMs"'

# The shared recipes of defrostediceman/actions: ACTIONS, if set, or a clone of
# its main, kept in the cache and brought up to date. Prints its path. Offline
# it is used as it is, but never in CI, where a release would be built by old
# recipes.
[private]
_actions:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ -n ${ACTIONS:-} ]]; then realpath -e -- "$ACTIONS"; exit 0; fi
    d=${XDG_CACHE_HOME:-$HOME/.cache}/defrostediceman-actions/repo
    mkdir -p "${d%/*}"
    exec 9> "$d.lock"
    flock 9
    if [[ ! -f $d/just/shared.just ]] || ! git --git-dir="$d/.git" rev-parse -q --verify HEAD >/dev/null 2>&1; then
        rm -rf "$d.new"
        git clone -q https://github.com/defrostediceman/actions "$d.new"
        rm -rf "$d"
        mv "$d.new" "$d"
    elif git -C "$d" fetch -q origin main; then
        git -C "$d" checkout -q --force --detach FETCH_HEAD
        git -C "$d" clean -qfdx
    elif [[ ${CI:-} == true ]]; then
        echo "could not fetch defrostediceman/actions" >&2; exit 1
    else
        echo "offline: using the cached defrostediceman/actions at $(git -C "$d" rev-parse --short HEAD)" >&2
    fi
    printf '%s\n' "$d"

# A systemd-sysext image of each binary, for image-based hosts such as bootc:
# for any distribution, and one architecture, built by the shared sysext
# recipe. It needs the binaries of just release. The images are added to
# checksums.txt and listed alone in SHA256SUMS, which systemd-sysupdate reads.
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

# CI runners only: merges this machine's sysext image into /usr with
# systemd-sysext, runs crampon from it, and unmerges it.
[group('ci')]
sysext-merge-test:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ "${CI:-}" == true ]] || { echo "sysext-merge-test changes /usr: it is for CI runners only" >&2; exit 1; }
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

# Signs the RPMs with a post-quantum key made for the occasion and checks them,
# as a release does with the real one.
[group('release')]
rpm-sign-test:
    #!/usr/bin/env bash
    set -euo pipefail
    dir=$(mktemp -d dist/.sign-test.XXXXXX)
    trap 'rm -rf -- "$dir"' EXIT
    {{ runtime }} run --rm -v "{{ root }}/$dir:/out:z" {{ fedora_image }} bash -euo pipefail -c '
        dnf -q install -y sequoia-sq >/dev/null
        export HOME=$(mktemp -d)
        sq key generate --batch --own-key --without-password --profile rfc9580 --cipher-suite mldsa65-ed25519 \
            --can-sign --cannot-encrypt --cannot-authenticate --name "crampon rpm-sign-test" --expiration 1d \
            --output /out/private --rev-cert "$HOME/rev" 2>/dev/null
        sq key delete --cert-file /out/private --output /out/public 2>/dev/null'
    RPM_SIGNING_KEY=$(<"$dir/private") {{ just_executable() }} rpm_key="$dir/public" rpm
    {{ just_executable() }} rpm_key="$dir/public" rpm-check
    # Signed with a key that is now gone.
    rm -f dist/crampon-*.rpm

[group('release')]
[positional-arguments]
validate-version tag:
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$1
    [[ $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]] || { echo "not a SemVer release tag: $tag" >&2; exit 2; }
    if [[ $tag == *-* ]]; then
        prerelease=${tag#*-}
        IFS=. read -ra identifiers <<< "$prerelease"
        for identifier in "${identifiers[@]}"; do
            [[ ! $identifier =~ ^0[0-9]+$ ]] || { echo "numeric prerelease identifier has a leading zero: $identifier" >&2; exit 2; }
        done
    fi

# The next release's tag, from the conventional commits since the last final
# release, or nothing.
[group('release')]
release-next:
    #!/usr/bin/env bash
    set -euo pipefail
    last=$(git describe --tags --abbrev=0 --match 'v[0-9]*' --exclude 'v*-*' 2>/dev/null) \
        || { echo "no release tag to count from" >&2; exit 1; }
    [[ $last =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || { echo "the last release tag, $last, is not vMAJOR.MINOR.PATCH" >&2; exit 1; }
    major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}
    # 1 a patch, 2 a minor, 3 a major
    bump=0 re='^([a-z]+)(\([^)]*\))?(!)?: '
    while IFS= read -r -d '' message; do
        [[ ${message%%$'\n'*} =~ $re ]] || continue
        b=0
        if [[ -n ${BASH_REMATCH[3]} ]] || grep -qE '^BREAKING[ -]CHANGE: ' <<<"$message"; then b=3
        elif [[ ${BASH_REMATCH[1]} == feat ]]; then b=2
        elif [[ ${BASH_REMATCH[1]} =~ ^(fix|perf|revert)$ ]]; then b=1
        fi
        (( b <= bump )) || bump=$b
    done < <(git log -z --format=%B "$last..HEAD")
    # GitHub's Revert button
    ! grep -q '^Revert "' < <(git log --format=%s "$last..HEAD") || (( bump >= 1 )) || bump=1
    # before 1.0 a breaking change is a minor
    (( major > 0 || bump < 3 )) || bump=2
    case $bump in
        3) echo "v$((major + 1)).0.0" ;;
        2) echo "v$major.$((minor + 1)).0" ;;
        1) echo "v$major.$minor.$((patch + 1))" ;;
    esac

# CI only: tags this commit with the next release's tag, if it calls for one,
# and starts Release on it. Run again, it starts Release on a final tag here
# that has neither a release nor a run.
[group('release')]
release-main:
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$(git tag --points-at HEAD --list 'v*' | grep -v -- - | sort -V | tail -1 || true)
    if [[ -n $tag ]]; then
        if gh release view "$tag" --repo {{ repo }} >/dev/null 2>&1; then echo "$tag is released"; exit 0; fi
        running=$(gh run list --repo {{ repo }} --workflow release.yaml --branch "$tag" --json status --jq '[.[] | select(.status != "completed")] | length')
        if (( running > 0 )); then echo "$tag is being released"; exit 0; fi
        gh workflow run release.yaml --repo {{ repo }} --ref "$tag"
        echo "started Release on $tag"
        exit 0
    fi
    tag=$({{ just_executable() }} release-next)
    [[ -n $tag ]] || { echo "nothing to release"; exit 0; }
    {{ just_executable() }} validate-version "$tag"
    commit=$(git rev-parse HEAD)
    object=$(gh api "repos/{{ repo }}/git/tags" -f tag="$tag" -f message="$tag" -f object="$commit" -f type=commit --jq .sha)
    # fails if the tag is there already
    gh api "repos/{{ repo }}/git/refs" -f ref="refs/tags/$tag" -f sha="$object" >/dev/null
    gh workflow run release.yaml --repo {{ repo }} --ref "$tag"
    echo "tagged $commit $tag; Release publishes it"

[group('release')]
[positional-arguments]
verify-tag tag: (validate-version tag)
    #!/usr/bin/env bash
    set -euo pipefail
    tag=$1
    object=$(gh api "repos/{{ repo }}/git/ref/tags/$tag" --jq 'select(.object.type == "tag") | .object.sha')
    [[ -n $object ]] || { echo "::error::$tag is not an annotated tag" >&2; exit 1; }
    info=$(gh api "repos/{{ repo }}/git/tags/$object")
    commit=$(jq -er --arg tag "$tag" 'select(.tag == $tag and .object.type == "commit") | .object.sha' <<<"$info") \
        || { echo "::error::$tag does not name a commit" >&2; exit 1; }
    # by its full name: a tag called origin/main would be found before the branch
    git merge-base --is-ancestor "$commit" refs/remotes/origin/main || { echo "::error::$tag is not on main" >&2; exit 1; }
    printf '%s\n' "$commit"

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
        gh release download "$version" --clobber --dir dist --pattern "crampon-linux-$target" --pattern checksums.txt
        just go sh -c 'cd dist && sha256sum --check --ignore-missing checksums.txt'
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
    tags=(-t "$image:$tag")
    [[ $tag == *-* ]] || tags+=(-t "$image:latest")
    docker buildx imagetools create "${tags[@]}" "$image:$tag-amd64" "$image:$tag-arm64"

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

[group('deps')]
[positional-arguments]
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
    curl -fsSL "$raw/alpine-make-vm-image" -o "$tmp/upstream"
    curl -fsSL "$raw/LICENSE" -o "$tmp/LICENSE"
    printf '%s  %s\n' "$(value upstream_sha256)" "$tmp/upstream" "$(value license_sha256)" "$tmp/LICENSE" | GO_OUT="$tmp" just go sha256sum --check --status
    printf '%s  %s\n' "$(value upstream_sha1)" "$tmp/upstream" | GO_OUT="$tmp" just go sha1sum --check --status
    cmp "$tmp/upstream" "$vendor/alpine-make-vm-image"
    cmp "$tmp/LICENSE" "$vendor/LICENSE"
    apk_url=$(sed -n 's/^: ${APK_TOOLS_URI:="\(.*\)"}$/\1/p' "$vendor/alpine-make-vm-image" | sed 's/\$HOST_ARCH/x86_64/')
    apk_sha=$(sed -n 's/^[[:space:]]*x86_64) : ${APK_TOOLS_SHA256:="\([0-9a-f]\{64\}\)"};;$/\1/p' "$vendor/alpine-make-vm-image")
    [[ -n $apk_url && -n $apk_sha ]] || { echo "apk-tools pin not found in the upstream script" >&2; exit 1; }
    curl -fsSL "$apk_url" -o "$tmp/apk.static"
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
    just go go test ./third_party/... ./internal/backend/... || { facts=false; title+=" (backend needs porting)"; }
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

[group('dev')]
clean:
    rm -rf dist
