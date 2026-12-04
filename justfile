set shell := ["bash", "-euc"]
set dotenv-load := false

root := justfile_directory()
dist := root / "dist"
binary := "crampon"
version := `git describe --tags --always --dirty 2>/dev/null || echo "dev"`
backend_revision := `sed -n 's/^commit = "\(.*\)"/\1/p' third_party/alpine-make-vm-image/provenance.toml 2>/dev/null || echo "not-vendored"`
ldflags := "-s -w -X main.version=" + version + " -X main.backendRevision=" + backend_revision
go_image := "docker.io/library/golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280"
host_arch := if arch() == "aarch64" { "arm64" } else if arch() == "x86_64" { "amd64" } else { arch() }
target_arch := env_var_or_default("ARCH", host_arch)
config := env_var_or_default("CONFIG", "examples/minimal.toml")

default: check build-local

[private]
run image +args:
    podman run --rm -e CGO_ENABLED=0 -e GOTOOLCHAIN=go1.27.4 -e HOME=/tmp -v "{{ root }}:/src:z" -w /src {{ image }} {{ args }}

[group('dev')]
[group('ci')]
build:
    mkdir -p {{ dist }}
    podman run --rm -e CGO_ENABLED=0 -e GOOS=linux -e GOARCH={{ target_arch }} -e GOTOOLCHAIN=go1.27.4 -e HOME=/tmp -v "{{ root }}:/src:z" -w /src {{ go_image }} go build -trimpath -buildvcs=false -ldflags "{{ ldflags }}" -o dist/{{ binary }}-linux-{{ target_arch }} ./cmd/crampon

[group('dev')]
[group('ci')]
build-all:
    ARCH=amd64 just build

[group('dev')]
build-local:
    mkdir -p {{ dist }}
    CGO_ENABLED=0 GOCACHE=/tmp/crampon-gocache go build -trimpath -buildvcs=false -ldflags "{{ ldflags }}" -o {{ dist }}/{{ binary }} ./cmd/crampon

[group('dev')]
[group('ci')]
test:
    GOCACHE=/tmp/crampon-gocache go test ./...

[group('dev')]
test-verbose:
    GOCACHE=/tmp/crampon-gocache go test -v ./...

[group('dev')]
test-cov:
    mkdir -p {{ dist }}
    GOCACHE=/tmp/crampon-gocache go test -coverprofile={{ dist }}/coverage.out ./...
    go tool cover -func={{ dist }}/coverage.out

[group('dev')]
[group('ci')]
vet:
    GOCACHE=/tmp/crampon-gocache go vet ./...

[group('dev')]
[group('ci')]
lint:
    GOTOOLCHAIN=go1.26.8 GOCACHE=/tmp/crampon-gocache go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.0 run ./...

[group('dev')]
fmt:
    GOTOOLCHAIN=go1.26.8 GOCACHE=/tmp/crampon-gocache go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.0 fmt ./...

[group('dev')]
[group('ci')]
security:
    just run {{ go_image }} go tool govulncheck ./...

[group('ci')]
check: deps-local-verify test vet lint

[group('ci')]
ci: check build

[group('deps')]
[group('ci')]
deps-local-verify:
    cd third_party/alpine-make-vm-image && sha256sum --check SHA256SUMS
    sh -n third_party/alpine-make-vm-image/alpine-make-vm-image
    GOCACHE=/tmp/crampon-gocache go test ./third_party/alpine-make-vm-image

[group('deps')]
deps-verify:
    scripts/deps-verify.sh

[group('deps')]
deps-update-upstream tag="":
    scripts/deps-update-backend.sh {{ tag }}

[group('integration')]
image-build config=config:
    sudo {{ dist }}/{{ binary }} build {{ config }}

[group('integration')]
boot-test artifact="dist/alpine-minimal/disk.qcow2":
    tests/integration/boot.sh {{ artifact }}

[private]
checksums:
    cd {{ dist }} && sha256sum {{ binary }}-linux-* > checksums.txt

[group('ci')]
release: build-all checksums

[group('clean')]
clean:
    rm -rf {{ dist }}
