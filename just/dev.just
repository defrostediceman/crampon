# Build and try Crampon on this machine

go_volume := "crampon-go"
vm_image := "crampon-vm:dev"
ldflags := "-s -w -X main.version=" + version
config := env("CONFIG", "examples/minimal.toml")
guest_arch := if arch() == "aarch64" { "aarch64" } else { "x86_64" }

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

[group('dev')]
fmt:
    just go {{ golangci }} fmt ./...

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

[group('dev')]
clean:
    rm -rf dist
