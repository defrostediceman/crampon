package backend

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// TestMountSafety runs mountSafetyInNamespace in a fresh, unprivileged user
// and mount namespace, where it can mount without touching the host.
func TestMountSafety(t *testing.T) {
	if os.Getenv("CRAMPON_TEST_IN_NAMESPACE") == "1" {
		mountSafetyInNamespace(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMountSafety$", "-test.v")
	cmd.Env = append(os.Environ(), "CRAMPON_TEST_IN_NAMESPACE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "--- SKIP") || (err != nil && isNamespaceDenied(err)) {
		t.Skipf("user namespaces unavailable: %v\n%s", err, out)
	}
	if err != nil {
		t.Fatalf("namespace test failed: %v\n%s", err, out)
	}
}

func isNamespaceDenied(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EINVAL)
}

func mountSafetyInNamespace(t *testing.T) {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		t.Skipf("cannot mount in the namespace: %v", err)
	}
	base := t.TempDir()
	real := filepath.Join(base, "real")
	link := filepath.Join(base, "link")
	other := filepath.Join(base, "other")
	for _, d := range []string{filepath.Join(real, "rootfs", "sys"), filepath.Join(real, "rootfs", "mnt"), other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("real", link); err != nil {
		t.Fatal(err)
	}
	// A tmpfs stands in for the host's /sys; a bind of a directory on the same
	// file system stands in for /mnt (same st_dev as its parent).
	if err := unix.Mount("tmpfs", filepath.Join(real, "rootfs", "sys"), "tmpfs", 0, ""); err != nil {
		t.Skipf("cannot mount tmpfs: %v", err)
	}
	if err := unix.Mount(other, filepath.Join(real, "rootfs", "mnt"), "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	precious := []string{filepath.Join(real, "rootfs", "sys", "precious"), filepath.Join(other, "precious")}
	for _, p := range precious {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rootfs := filepath.Join(link, "rootfs") // reached through a symlink

	mounts, err := mountsUnder(rootfs)
	if err != nil || len(mounts) != 2 {
		t.Fatalf("mountsUnder through a symlink found %v, %v; want both mounts", mounts, err)
	}
	if err := ensureNoMounts(rootfs); err == nil {
		t.Fatal("ensureNoMounts missed mounts reached through a symlink")
	}
	if err := removeTree(rootfs); err == nil {
		t.Fatal("removeTree removed a tree with mounts inside it")
	}
	// A path that resolves to the mount itself must also be refused.
	if err := removeTree(filepath.Join(rootfs, "mnt")); err == nil {
		t.Fatal("removeTree removed a bind mount point")
	}
	for _, p := range precious {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("a file inside a mount was deleted: %v", err)
		}
	}

	if err := unmountAll(rootfs); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(rootfs); err != nil {
		t.Fatalf("removeTree after unmounting: %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, "rootfs")); !os.IsNotExist(err) {
		t.Fatalf("rootfs was not removed: %v", err)
	}
	if _, err := os.Stat(precious[1]); err != nil {
		t.Fatalf("the bind source was touched: %v", err)
	}
}
