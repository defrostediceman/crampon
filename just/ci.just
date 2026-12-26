# What CI checks, & tests that need a runner of their own

golangci := "go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0"

[group('ci')]
check: verify-upstream test
    just go go vet ./...
    just go {{ golangci }} run ./...

[group('ci')]
ci: verify-upstream-remote pins check vuln build release-dry-run rpm-sign-test
    just go sh -c 'cd tools/nfpm && go mod tidy -diff && go mod verify'
    for config in examples/*.toml; do just go dist/crampon validate "$config"; done
    headers=$(just go readelf -l dist/crampon) && ! grep -q "Requesting program interpreter" <<<"$headers"

[group('ci')]
[positional-arguments]
test *args:
    just go go test "$@" ./...

[group('ci')]
vuln:
    just go go tool govulncheck ./...

# GitHub's runners only: takes this host's subordinate IDs away and lets every
# user open /dev/fuse, so that a build must use the single-ID fallback.
[doc("GitHub's runners only: remove this host's subordinate IDs, to force the fallback")]
[group('ci')]
rootless-setup:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ "${RUNNER_ENVIRONMENT:-}" == github-hosted && "${ACT:-}" != true ]] || { echo "rootless-setup removes this host's subordinate IDs: GitHub's runners only" >&2; exit 1; }
    sudo modprobe fuse
    [[ -e /dev/fuse ]] || sudo mknod -m 0666 /dev/fuse c 10 229
    sudo chmod 0666 /dev/fuse
    sudo sed -i "/^${USER}:/d" /etc/subuid /etc/subgid

# After rootless-setup: an image built with the fallback gives its files the
# owners and modes the guest set.
[doc("After rootless-setup: build an OCI image & check its file owners")]
[group('ci')]
rootless-oci-test:
    #!/usr/bin/env bash
    set -euo pipefail
    dist/crampon build tests/integration/oci.toml
    image=dist/crampon-oci/image.tar
    layer=$(tar -xOf "$image" manifest.json | jq -r '.[0].Layers[0]')
    rootfs=$(mktemp -d)
    trap 'sudo rm -rf -- "$rootfs"' EXIT
    tar -xOf "$image" "$layer" | gzip -dc | sudo tar --numeric-owner -xpf - -C "$rootfs"
    check() { local got; got=$(sudo stat -c '%u:%g:%a' "$rootfs/$1"); [[ $got == "$2" ]] || { echo "/$1 is $got, not $2" >&2; exit 1; }; }
    check home/app/config 1000:1000:640
    check bin/bbsuid 0:0:4111
    # the fallback's fakeroot is gone from the image, and so from its manifest
    ! sudo test -e "$rootfs/usr/bin/fakeroot" || { echo "fakeroot is still in the image" >&2; exit 1; }
    jq -e '[.packages[] | select(startswith("fakeroot-"))] == []' dist/crampon-oci/manifest.json >/dev/null \
        || { echo "the manifest lists the fallback's fakeroot, which the image no longer has" >&2; exit 1; }
    echo "rootless-oci-test: ok"

# After rootless-setup: a UKI and a live ISO, which check their own files' owners,
# and a disk, each built with the fallback and booted.
[doc("After rootless-setup: build & boot a UKI, a live ISO and a disk")]
[group('ci')]
rootless-boot-test:
    dist/crampon build tests/integration/uki.toml
    dist/crampon test --expect 'CRAMPON-UKI-OK x86_64' tests/integration/uki.toml
    dist/crampon build tests/integration/iso.toml
    dist/crampon test --expect 'CRAMPON-ISO-OK memory' tests/integration/iso.toml
    dist/crampon build examples/minimal.toml
    dist/crampon test examples/minimal.toml

[doc("Make the throwaway Secure Boot key pair the integration tests sign with")]
[group('ci')]
test-keys:
    #!/usr/bin/env bash
    set -euo pipefail
    cd {{ quote(root) }}/tests/integration/assets
    [[ ! -e secure-boot.key ]] || exit 0
    openssl req -x509 -newkey rsa:2048 -noenc -days 3650 -subj "/CN=crampon integration test" \
        -keyout secure-boot.key -out secure-boot.crt

[doc("Try crampon flash in a VM, on simulated removable drives")]
[group('ci')]
flash-test: build
    cp dist/crampon tests/integration/assets/crampon
    rm -rf dist/crampon-flash
    dist/crampon build tests/integration/flash.toml
    dist/crampon test --timeout 600 --expect CRAMPON-FLASH-OK tests/integration/flash.toml

[doc("Boot CONFIG's image as a USB drive, install it to a blank disk with setup-disk OPTIONS & boot that")]
[group('ci')]
[positional-arguments]
install-test config="tests/integration/physical.toml" options="": vm-container
    #!/usr/bin/env bash
    set -euo pipefail
    cd {{ quote(root) }}
    config=$1 options=$2
    crampon=$(command -v crampon || echo dist/crampon)
    output=$("$crampon" validate "$config" | sed -n 's/^output: //p')
    work=$(mktemp -d "$PWD/dist/install-test.XXXXXX")
    trap 'rm -rf -- "$work"' EXIT # after a failure, install-vm.sh has printed the log
    cp --sparse=always "$output/disk.raw" "$work/usb.raw"
    truncate -s 12G "$work/target.raw"
    certificate=$(jq -r '.image.secure_boot_certificate // empty' "$output/manifest.json")
    if [[ $certificate ]]; then
        echo "$certificate" > "$work/db.crt"
        {{ runtime }} run --rm {{ vm_image }} cat /usr/share/qemu/edk2-i386-vars.fd > "$work/empty.fd"
        {{ runtime }} build -q --target enrol -f tools/Containerfile -t crampon-enrol:dev . > /dev/null
        id=$(cat /proc/sys/kernel/random/uuid) c=/work/db.crt
        {{ runtime }} run --rm -v "$work:/work:z" crampon-enrol:dev virt-fw-vars --input /work/empty.fd --output /work/vars.fd \
            --secure-boot --set-pk "$id" $c --add-kek "$id" $c --add-db "$id" $c
    fi
    devices=(); [[ ! -r /dev/kvm ]] || devices+=(--device /dev/kvm)
    timeout 1500 {{ runtime }} run --rm "${devices[@]}" -v "$work:/work:z" -v "$PWD/tests/integration/assets:/assets:ro,z" \
        {{ vm_image }} sh /assets/install-vm.sh "$options"

[doc("Boot the built tests/integration/iso.toml as a USB drive: keep changes across a restart, then none")]
[group('ci')]
iso-test: vm-container
    #!/usr/bin/env bash
    set -euo pipefail
    cd {{ quote(root) }}
    work=$(mktemp -d "$PWD/dist/iso-test.XXXXXX")
    trap 'rm -rf -- "$work"' EXIT # after a failure, iso-vm.sh has printed the log
    cp dist/crampon-iso/disk.iso "$work/usb.raw"
    truncate -s 2G "$work/usb.raw"
    devices=(); [[ ! -r /dev/kvm ]] || devices+=(--device /dev/kvm)
    timeout 1500 {{ runtime }} run --rm "${devices[@]}" -v "$work:/work:z" -v "$PWD/tests/integration/assets:/assets:ro,z" \
        {{ vm_image }} sh /assets/iso-vm.sh

[doc("Boot CONFIG's image as the SD card of emulated Raspberry Pis, upgrade it & boot that")]
[group('ci')]
[positional-arguments]
raspberry-pi-test config="tests/integration/raspberry-pi.toml": vm-container
    #!/usr/bin/env bash
    set -euo pipefail
    cd {{ quote(root) }}
    crampon=$(command -v crampon || echo dist/crampon)
    output=$("$crampon" validate "$1" | sed -n 's/^output: //p')
    loader=$(jq -r '.effective.boot | sub("uefi/"; "")' "$output/manifest.json")
    work=$(mktemp -d "$PWD/dist/raspberry-pi-test.XXXXXX")
    trap 'rm -rf -- "$work"' EXIT # after a failure, raspberry-pi-vm.sh has printed the log
    pids=()
    for model in 3b 4b; do
        cp --sparse=always "$output/disk.raw" "$work/$model.raw"
        truncate -s 4G "$work/$model.raw"
        {{ runtime }} run --rm -v "$work:/work:z" -v "$PWD/tests/integration/assets:/assets:ro,z" \
            {{ vm_image }} sh /assets/raspberry-pi-vm.sh $model "$loader" & pids+=($!)
    done
    failed=0
    for pid in "${pids[@]}"; do wait "$pid" || failed=1; done
    exit $failed

# A pull request's workflow under act, on this host, with the shared recipe:
# JOB is all, list or a job's name. Nothing in PR validation changes the host;
# Integration would, with sudo & Docker.
[doc("Run a workflow's JOB (or all, or list them) on this machine with act")]
[group('ci')]
[positional-arguments]
act job="all" workflow=".github/workflows/pr-validation.yaml" event="pull_request":
    #!/usr/bin/env bash
    set -euo pipefail
    actions=$({{ just_executable() }} _actions)
    # the shared actions at the same commit as the recipe
    ACTIONS=$actions exec {{ just_executable() }} --justfile "$actions/just/shared.just" --working-directory "{{ root }}" act "$@"

[doc("Check a pull request TITLE as CI does")]
[group('ci')]
[positional-arguments]
lint-title title:
    #!/usr/bin/env bash
    set -euo pipefail
    actions=$({{ just_executable() }} _actions)
    TITLE=$1 exec {{ just_executable() }} --justfile "$actions/just/shared.just" --working-directory "{{ root }}" lint
