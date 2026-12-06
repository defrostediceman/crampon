package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/defrostediceman/crampon/internal/config"
	"github.com/defrostediceman/crampon/internal/staging"
)

func TestBackendArgsAreExplicit(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "examples", "minimal.toml"))
	if err != nil {
		t.Fatal(err)
	}
	args := backendArgs(cfg, &staging.Result{Repositories: "/repos", Skeleton: "/skel", GuestScript: "/hook"}, "/keys", "/image")
	joined := strings.Join(args, " ")
	for _, expected := range []string{"--boot-mode UEFI", "--image-size 2147483648", "--repositories-file /repos", "--keys-dir /keys", "--serial-console", "-- /image /hook"} {
		if !strings.Contains(joined, expected) {
			t.Errorf("backend arguments do not contain %q: %s", expected, joined)
		}
	}
	if got := kernelPackage(cfg); got != "linux-virt" {
		t.Fatalf("kernelPackage() = %q", got)
	}
	cfg.Kernel.Version = "7.3.7-r1"
	if got := kernelPackage(cfg); got != "linux-virt=7.3.7-r1" {
		t.Fatalf("pinned kernelPackage() = %q", got)
	}
}

func TestVerifyInventory(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "examples", "minimal.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Alpine.Packages = []string{"grub"}
	installed := []string{"grub-2.12-r9", "grub-efi-2.12-r9", "linux-virt-7.3.7-r1"}
	if err := verifyInventory(cfg, installed); err != nil {
		t.Fatal(err)
	}
	if err := verifyInventory(cfg, installed[1:]); err == nil {
		t.Fatal("grub-efi satisfied a request for grub")
	}
	cfg.Kernel.Version = "7.3.7-r1"
	if err := verifyInventory(cfg, installed); err != nil {
		t.Fatal(err)
	}
	cfg.Kernel.Version = "7.3.6-r0"
	if err := verifyInventory(cfg, installed); err == nil {
		t.Fatal("a different kernel version satisfied the pin")
	}
}

func TestRunBackendAbortKillsAtOnce(t *testing.T) {
	script := filepath.Join(t.TempDir(), "backend")
	// Ignore SIGTERM so only the abort path can stop it before the 30s grace period.
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntrap '' TERM\nwhile :; do sleep 0.1; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	abort := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- runBackend(ctx, abort, script, nil, []string{"PATH=/usr/bin:/bin"}, io.Discard, io.Discard)
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	time.Sleep(200 * time.Millisecond)
	close(abort)
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "killed") {
			t.Fatalf("unexpected result: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("abort did not kill the backend")
	}
}

func TestDownloadVerified(t *testing.T) {
	payload := []byte("verified dependency")
	sum := sha256.Sum256(payload)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "download")
	if err := downloadVerified(context.Background(), server.Client(), server.URL, hex.EncodeToString(sum[:]), destination); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("download changed: %q", got)
	}

	bad := filepath.Join(t.TempDir(), "bad")
	if err := downloadVerified(context.Background(), server.Client(), server.URL, strings.Repeat("0", 64), bad); err == nil {
		t.Fatal("checksum mismatch succeeded")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatalf("bad download was retained: %v", err)
	}
}

func TestPublishNoReplace(t *testing.T) {
	parent := t.TempDir()
	work, err := os.MkdirTemp(parent, ".work-")
	if err != nil {
		t.Fatal(err)
	}
	artefact := filepath.Join(work, "artefact")
	if err := os.Mkdir(artefact, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artefact, "marker"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(parent, "final")
	if err := publishNoReplace(work, artefact, final); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(final, "marker")); err != nil {
		t.Fatal(err)
	}

	secondWork, err := os.MkdirTemp(parent, ".work-")
	if err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(secondWork, "artefact")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := publishNoReplace(secondWork, second, final); err == nil {
		t.Fatal("publication replaced an existing destination")
	}
}
