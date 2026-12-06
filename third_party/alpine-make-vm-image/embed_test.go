package upstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedAssets(t *testing.T) {
	if err := Verify(); err != nil {
		t.Fatal(err)
	}
	keys := t.TempDir()
	if err := WriteKeys(keys); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 5 {
		t.Fatalf("got %d keys, want 5", len(entries))
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(keys, e.Name()))
		if err != nil || !strings.HasPrefix(string(b), "-----BEGIN PUBLIC KEY-----\n") || len(b) < 400 {
			t.Fatalf("bad key %s", e.Name())
		}
	}
}

func TestAPKToolsPin(t *testing.T) {
	for _, arch := range []string{"x86_64", "aarch64"} {
		apk, err := APKToolsFor(arch)
		if err != nil {
			t.Fatal(err)
		}
		if apk.Version == "" || len(apk.SHA256) != 64 || !strings.HasPrefix(apk.URL, "https://gitlab.alpinelinux.org/") ||
			!strings.HasSuffix(apk.URL, "/v"+apk.Version+"/"+arch+"/apk.static") {
			t.Fatalf("unexpected apk-tools pin: %+v", apk)
		}
	}
	if _, err := APKToolsFor("riscv64"); err == nil {
		t.Fatal("riscv64 has no upstream pin")
	}
}
