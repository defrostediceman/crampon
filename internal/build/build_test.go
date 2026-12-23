package build

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/defrostediceman/crampon/internal/alpine"
	"github.com/defrostediceman/crampon/internal/config"
)

func TestVerifyInventory(t *testing.T) {
	cfg, err := config.Load(filepath.Join("..", "..", "examples", "minimal.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Alpine.Packages = []string{"grub"}
	installed := []string{"grub-2.12-r9", "grub-efi-2.12-r9", "linux-virt-7.3.7-r1"}
	if err := verifyInventory(cfg, installed, nil); err != nil {
		t.Fatal(err)
	}
	if err := verifyInventory(cfg, installed[1:], nil); err == nil {
		t.Fatal("grub-efi satisfied a request for grub")
	}
	cfg.Alpine.Packages = []string{"openssh-client"}
	if err := verifyInventory(cfg, installed, []string{"openssh-client"}); err != nil {
		t.Fatal(err)
	}
	cfg.Alpine.Packages = []string{"openssh-client=1-r0"}
	if err := verifyInventory(cfg, installed, []string{"openssh-client"}); err == nil {
		t.Fatal("a provider satisfied a pinned version")
	}
	cfg.Alpine.Packages = nil
	cfg.Kernel.Version = "7.3.7-r1"
	if err := verifyInventory(cfg, installed, nil); err != nil {
		t.Fatal(err)
	}
	cfg.Kernel.Version = "7.3.6-r0"
	if err := verifyInventory(cfg, installed, nil); err == nil {
		t.Fatal("a different kernel version satisfied the pin")
	}
}

func TestDownloadVerified(t *testing.T) {
	payload := []byte("verified dependency")
	sum := sha256.Sum256(payload)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defaultClient := alpine.HTTPClient
	alpine.HTTPClient = server.Client()
	t.Cleanup(func() { alpine.HTTPClient = defaultClient })
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "download")
	if err := downloadVerified(context.Background(), server.URL, hex.EncodeToString(sum[:]), destination); err != nil {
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
	if err := downloadVerified(context.Background(), server.URL, strings.Repeat("0", 64), bad); err == nil {
		t.Fatal("checksum mismatch succeeded")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatalf("bad download was retained: %v", err)
	}
}

func TestBootstrapRetries(t *testing.T) {
	calls := 0
	onCall := func() {}
	defaultClient := alpine.HTTPClient
	t.Cleanup(func() { alpine.HTTPClient = defaultClient })
	alpine.HTTPClient = &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
		calls++
		onCall()
		body := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(errors.New("timed out")))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
	})}
	if _, err := bootstrap(t.Context(), t.TempDir(), "https://mirror.example", "v3.25"); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("bootstrap: %v", err)
	}
	if calls != 3 {
		t.Fatalf("%d attempts, want 3", calls)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls, onCall = 0, cancel
	if _, err := bootstrap(ctx, t.TempDir(), "https://mirror.example", "v3.25"); err == nil || calls != 1 {
		t.Fatalf("cancelled bootstrap: %v after %d attempts, want 1", err, calls)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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

func TestSecureWorkParent(t *testing.T) {
	root := t.TempDir()
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	uid := info.Sys().(*syscall.Stat_t).Uid
	unsafe := filepath.Join(root, "unsafe")
	if err := os.Mkdir(unsafe, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafe, 0o777); err != nil {
		t.Fatal(err)
	}
	got, err := secureWorkParent(unsafe, uid)
	if err != nil {
		t.Fatal(err)
	}
	if got != root {
		t.Fatalf("work parent %s, want %s", got, root)
	}

	sticky := filepath.Join(root, "sticky")
	if err := os.Mkdir(sticky, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sticky, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	got, err = secureWorkParent(unsafe, uid, sticky)
	if err != nil {
		t.Fatal(err)
	}
	if got != sticky {
		t.Fatalf("sticky work parent %s, want %s", got, sticky)
	}

	if _, err := secureWorkParent(unsafe, ^uint32(0)); err == nil {
		t.Fatal("untrusted file system accepted")
	}
}

func TestVerifyImage(t *testing.T) {
	cfg := &config.Config{Image: config.Image{Format: "vhd", Size: "2GiB"}}
	p := filepath.Join(t.TempDir(), "image-info.json")
	for data, ok := range map[string]bool{
		`{"format": "vpc", "virtual-size": 2147483648}`: true,
		`{"format": "vpc", "virtual-size": 2147483136}`: false,
		`{"format": "raw", "virtual-size": 2147483648}`: false,
	} {
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := verifyImage(p, cfg); (err == nil) != ok {
			t.Fatalf("%s: got %v", data, err)
		}
	}
}

// peFile is a PE32+ program with the named sections, each one block of data.
func peFile(names ...string) []byte {
	le := binary.LittleEndian
	file := make([]byte, 0x400+0x200*len(names))
	copy(file, "MZ")
	le.PutUint32(file[0x3c:], 0x40)
	copy(file[0x40:], "PE\x00\x00")
	le.PutUint16(file[0x44:], 0x8664)
	le.PutUint16(file[0x46:], uint16(len(names)))
	le.PutUint16(file[0x54:], 0xf0)
	le.PutUint16(file[0x58:], 0x20b)
	le.PutUint32(file[0x58+108:], 16)
	for i, name := range names {
		h := file[0x148+40*i:]
		copy(h, name)
		le.PutUint32(h[8:], 0x200)
		le.PutUint32(h[12:], uint32(0x1000*(i+1)))
		le.PutUint32(h[16:], 0x200)
		le.PutUint32(h[20:], uint32(0x400+0x200*i))
	}
	return file
}

func TestVerifyUKI(t *testing.T) {
	p := filepath.Join(t.TempDir(), "uki.efi")
	for name, tc := range map[string]struct {
		data []byte
		ok   bool
	}{
		"a UKI":            {peFile(".text", ".osrel", ".cmdline", ".uname", ".initrd", ".linux"), true},
		"no command line":  {peFile(".text", ".osrel", ".uname", ".initrd", ".linux"), true},
		"no kernel":        {peFile(".text", ".osrel", ".cmdline", ".uname", ".initrd"), false},
		"no initramfs":     {peFile(".text", ".osrel", ".cmdline", ".uname", ".linux"), false},
		"the stub alone":   {peFile(".text"), false},
		"not a PE program": {[]byte("not a PE program"), false},
	} {
		if err := os.WriteFile(p, tc.data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := verifyUKI(p); (err == nil) != tc.ok {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

// apk may not share a package cache: a second build or test runs without it
// rather than with it, and the cache is free again once released.
func TestLockedCaches(t *testing.T) {
	opts := Options{CacheDir: t.TempDir()}
	var log strings.Builder
	first, release := lockedCaches(opts, &log, "x86_64", "x86_64", "aarch64")
	if first[0] == "" || first[0] != first[1] || first[2] == "" || first[2] == first[0] {
		t.Fatalf("first build's caches %q", first)
	}
	second, releaseSecond := lockedCaches(opts, &log, "x86_64")
	if second[0] != "" || !strings.Contains(log.String(), "another build or test is using the x86_64 package cache") {
		t.Fatalf("second build's cache %q while the first holds it; log %q", second, log.String())
	}
	releaseSecond()
	release()
	third, releaseThird := lockedCaches(opts, &log, "x86_64")
	defer releaseThird()
	if third[0] != first[0] {
		t.Fatalf("cache %q after release, want %q", third[0], first[0])
	}
	if none, _ := lockedCaches(Options{}, &log, "x86_64"); none[0] != "" {
		t.Fatalf("caching off but %q", none[0])
	}
}
