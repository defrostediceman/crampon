#!/usr/bin/env bash
set -euo pipefail

image=${1:-dist/alpine-minimal/disk.qcow2}
timeout_seconds=${CRAMPON_BOOT_TIMEOUT:-120}
# The image's architecture: x86_64 (q35, 16550 serial) or aarch64 (virt, PL011).
arch=${CRAMPON_BOOT_ARCH:-x86_64}
# first_file prints the first of its arguments that exists.
first_file() { for f; do [[ -e "$f" ]] && { echo "$f"; return; }; done; echo "$1"; }
case "$arch" in
    x86_64)
        qemu=${QEMU_SYSTEM:-qemu-system-x86_64}
        # Fedora, then Debian and Ubuntu.
        ovmf_code=${OVMF_CODE:-$(first_file /usr/share/edk2/ovmf/OVMF_CODE.fd /usr/share/OVMF/OVMF_CODE_4M.fd)}
        ovmf_vars=${OVMF_VARS:-$(first_file /usr/share/edk2/ovmf/OVMF_VARS.fd /usr/share/OVMF/OVMF_VARS_4M.fd)}
        machine=(-machine q35,accel=kvm:tcg -cpu max -chardev stdio,id=serial0,signal=off -device isa-serial,chardev=serial0)
        ;;
    aarch64)
        qemu=${QEMU_SYSTEM:-qemu-system-aarch64}
        # Fedora, Debian and Ubuntu, then Alpine.
        ovmf_code=${OVMF_CODE:-$(first_file /usr/share/edk2/aarch64/QEMU_EFI-pflash.raw /usr/share/AAVMF/AAVMF_CODE.fd /usr/share/qemu/edk2-aarch64-code.fd)}
        ovmf_vars=${OVMF_VARS:-$(first_file /usr/share/edk2/aarch64/vars-template-pflash.raw /usr/share/AAVMF/AAVMF_VARS.fd /usr/share/qemu/edk2-arm-vars.fd)}
        # KVM where the host is arm64; otherwise emulate a concrete CPU, as
        # Ubuntu's firmware barely progresses under emulation with -cpu max.
        if [[ "$(uname -m)" == aarch64 && -w /dev/kvm ]]; then
            cpu=(-machine virt,accel=kvm,gic-version=host -cpu host)
        else
            cpu=(-machine virt,accel=tcg,gic-version=max -cpu neoverse-n1)
        fi
        machine=("${cpu[@]}" -chardev stdio,id=serial0,signal=off -serial chardev:serial0)
        ;;
    *) echo "boot test: unsupported architecture $arch" >&2; exit 2 ;;
esac
login_prompt='[A-Za-z0-9-]+ login:'
# Optional extended regex that must also appear on the console, e.g. a
# first-boot script's output.
expect=${CRAMPON_BOOT_EXPECT:-}
# Optional directory (user-data, meta-data) attached as a NoCloud seed: QEMU
# presents it as a FAT disk labelled cidata.
cidata=${CRAMPON_BOOT_CIDATA:-}
case "$image" in
    *.raw) format=raw ;;
    *) format=qcow2 ;;
esac

seed=()
if [[ -n "$cidata" ]]; then
    [[ -d "$cidata" ]] || { echo "boot test: cannot read $cidata" >&2; exit 2; }
    seed=(-blockdev "driver=vvfat,node-name=cidata,dir=$cidata,label=cidata,read-only=on" -device virtio-blk-pci,drive=cidata)
fi
for required in "$image" "$ovmf_code" "$ovmf_vars"; do
    if [[ ! -r "$required" ]]; then
        echo "boot test: cannot read $required" >&2
        exit 2
    fi
done
command -v "$qemu" >/dev/null || { echo "boot test: $qemu is not installed" >&2; exit 2; }
command -v timeout >/dev/null || { echo "boot test: timeout is not installed" >&2; exit 2; }

work=$(mktemp -d -t crampon-boot.XXXXXXXX)
vm_pid=
cleanup() {
    if [[ -n "$vm_pid" ]] && kill -0 "$vm_pid" 2>/dev/null; then
        kill "$vm_pid" 2>/dev/null || true
        wait "$vm_pid" 2>/dev/null || true
    fi
    rm -rf -- "$work"
}
trap cleanup EXIT
cp --reflink=auto -- "$image" "$work/disk.img"
cp -- "$ovmf_vars" "$work/OVMF_VARS.fd"

set +e
timeout --signal=TERM --kill-after=10 "$timeout_seconds" \
    "$qemu" \
    "${machine[@]}" \
    -smp 2 \
    -m 512M \
    -nodefaults \
    -drive "if=pflash,format=raw,unit=0,readonly=on,file=$ovmf_code" \
    -drive "if=pflash,format=raw,unit=1,file=$work/OVMF_VARS.fd" \
    -drive "if=virtio,format=$format,file=$work/disk.img" \
    -device virtio-rng-pci \
    "${seed[@]}" \
    -display none \
    -monitor none \
    -no-reboot </dev/null >"$work/console.log" 2>&1 &
vm_pid=$!
while kill -0 "$vm_pid" 2>/dev/null; do
    if grep -Eq "$login_prompt" "$work/console.log" && { [[ -z "$expect" ]] || grep -Eq "$expect" "$work/console.log"; }; then
        kill "$vm_pid" 2>/dev/null || true
        break
    fi
    sleep 0.25
done
wait "$vm_pid"
status=$?
vm_pid=
set -e

if ! grep -Eq "Welcome to Alpine Linux|$login_prompt" "$work/console.log"; then
    echo "boot test: Alpine did not reach userspace (QEMU status $status)" >&2
    tail -n 120 "$work/console.log" >&2
    exit 1
fi
if ! grep -Eq "$login_prompt" "$work/console.log"; then
    echo "boot test: login prompt was not reached (QEMU status $status)" >&2
    tail -n 120 "$work/console.log" >&2
    exit 1
fi

if [[ -n "$expect" ]] && ! grep -Eq "$expect" "$work/console.log"; then
    echo "boot test: expected console output not found: $expect" >&2
    tail -n 120 "$work/console.log" >&2
    exit 1
fi

kernel=$(sed -n 's/.*Linux version \([^ ]*\).*/\1/p' "$work/console.log" | head -n1)
echo "boot test passed: UEFI fallback loader reached Alpine ${kernel:+(kernel $kernel)}"
