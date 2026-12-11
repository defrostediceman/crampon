package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledPackageRecord(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "lib", "apk", "db")
	if err := os.MkdirAll(db, 0o755); err != nil {
		t.Fatal(err)
	}
	installed := "P:busybox\nV:1.0-r0\n\nP:busybox-suid\nV:1.0-r0\nF:bin\nR:bbsuid\n\n"
	if err := os.WriteFile(filepath.Join(db, "installed"), []byte(installed), 0o644); err != nil {
		t.Fatal(err)
	}
	record, err := installedPackageRecord(root, "busybox-suid")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(record, "R:bbsuid") || strings.Contains(record, "P:busybox\n") {
		t.Fatalf("wrong package record: %q", record)
	}
	if _, err := installedPackageRecord(root, "missing"); err == nil {
		t.Fatal("missing package record succeeded")
	}
}

func TestParseOwnership(t *testing.T) {
	data := []byte("dev=1a,ino=42,mode=100640,uid=1000,gid=1001,nlink=1,rdev=0\n")
	stats, err := parseOwnership(data)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := stats[fakeFileID{dev: 0x1a, ino: 42}]
	if !ok || got.mode != 0o100640 || got.uid != 1000 || got.gid != 1001 {
		t.Fatalf("ownership record = %+v, present %v", got, ok)
	}
	if _, err := parseOwnership(append(data, []byte("dev=1a,ino=")...)); err == nil {
		t.Fatal("partial ownership database accepted")
	}
}
