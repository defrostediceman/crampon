package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteChecksums(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "disk.raw"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteChecksums(d, []string{"manifest.json", "disk.raw"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(d, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "disk.raw") || !strings.Contains(string(b), "manifest.json") {
		t.Fatalf("bad checksums: %s", b)
	}
}
