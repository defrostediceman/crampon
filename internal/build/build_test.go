package build

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/defrostediceman/crampon/internal/config"
)

func TestKernelPackage(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "examples", "minimal.toml"))
	if err != nil {
		t.Fatal(err)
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

func TestImageInfo(t *testing.T) {
	dir := t.TempDir()
	qcow := make([]byte, 512)
	copy(qcow, qcow2Magic)
	binary.BigEndian.PutUint64(qcow[24:], 2<<30)
	raw := make([]byte, 4096)
	for name, tc := range map[string]struct {
		data   []byte
		format string
		size   uint64
	}{"a.qcow2": {qcow, "qcow2", 2 << 30}, "a.raw": {raw, "raw", 4096}} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, tc.data, 0o600); err != nil {
			t.Fatal(err)
		}
		format, size, err := imageInfo(p)
		if err != nil || format != tc.format || size != tc.size {
			t.Fatalf("%s: got %s %d %v, want %s %d", name, format, size, err, tc.format, tc.size)
		}
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := imageInfo(empty); err == nil {
		t.Fatal("an empty image must be rejected")
	}
}
