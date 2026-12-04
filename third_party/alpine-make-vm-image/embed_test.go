package upstream

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEmbeddedAssets(t *testing.T) {
	if err := Verify(); err != nil {
		t.Fatal(err)
	}
	script, keys, err := Materialize(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(script); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("script mode: %v %v", info, err)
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
		if err != nil || len(b) < 100 {
			t.Fatalf("bad key %s", e.Name())
		}
	}
}
