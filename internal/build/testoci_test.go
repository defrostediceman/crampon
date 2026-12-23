package build

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// A test loads its own copy of the image, under its own name, so that tests
// of images with one tag neither run each other's image nor move the tag.
func TestRenameArchive(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "image.tar")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for _, e := range [][2]string{
		{"oci-layout", `{"imageLayoutVersion":"1.0.0"}`},
		{"index.json", `{"schemaVersion":2,"manifests":[{"digest":"sha256:ab","annotations":{"org.opencontainers.image.ref.name":"test","io.containerd.image.name":"docker.io/library/example:test"}}]}`},
		{"manifest.json", `[{"Config":"blobs/sha256/cd","RepoTags":["example:test"],"Layers":["blobs/sha256/ef"]}]`},
		{"blobs/sha256/ef", "layer"},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: e[0], Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(e[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "renamed.tar")
	sum, err := renameArchive(src, dst, "crampon-test-1:test")
	if err != nil {
		t.Fatal(err)
	}
	if want, err := copyFile(src, filepath.Join(dir, "plain.tar")); err != nil || sum != want {
		t.Fatalf("checksum %s, want %s (%v)", sum, want, err)
	}
	got := map[string]string{}
	r, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		got[hdr.Name] = string(data)
	}
	if got["manifest.json"] != `[{"Config":"blobs/sha256/cd","Layers":["blobs/sha256/ef"],"RepoTags":["crampon-test-1:test"]}]` {
		t.Fatalf("manifest.json %s", got["manifest.json"])
	}
	if !strings.Contains(got["index.json"], `"io.containerd.image.name":"docker.io/library/crampon-test-1:test"`) || !strings.Contains(got["index.json"], `"digest":"sha256:ab"`) || strings.Contains(got["index.json"], "example") {
		t.Fatalf("index.json %s", got["index.json"])
	}
	if got["blobs/sha256/ef"] != "layer" || got["oci-layout"] == "" || len(got) != 4 {
		t.Fatalf("other files %v", got)
	}
	if _, err := renameArchive(src, dst, "crampon-test-2:test"); err == nil {
		t.Fatal("overwrote an existing file")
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
