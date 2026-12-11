package build

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestContainerRunResultRequiresSuccessfulExit(t *testing.T) {
	expect := regexp.MustCompile("READY")
	if err := containerRunResult(expect, []byte("READY\n"), errors.New("exit status 1")); err == nil {
		t.Fatal("matching output hid a failed container")
	}
	if err := containerRunResult(expect, []byte("not ready\n"), nil); err == nil {
		t.Fatal("missing expected output passed")
	}
	if err := containerRunResult(expect, []byte("READY\n"), nil); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveImageRef(t *testing.T) {
	path := filepath.Join(t.TempDir(), "image.tar")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	data := []byte(`[{"RepoTags":["example:test"]}]`)
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := bytes.NewReader(data).WriteTo(tw); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	if got, err := archiveImageRef(path); err != nil || got != "example:test" {
		t.Fatalf("reference %q, error %v", got, err)
	}
}

func TestRandomContainerName(t *testing.T) {
	a, err := randomContainerName()
	if err != nil {
		t.Fatal(err)
	}
	b, err := randomContainerName()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || !regexp.MustCompile(`^crampon-test-[0-9a-f]{24}$`).MatchString(a) {
		t.Fatalf("container names %q and %q", a, b)
	}
}
