package backend

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func (b *builder) startVirtualOwnership() error {
	if err := b.installRoot("ownership-tools", ownershipToolPackages, true, HostArch()); err != nil {
		return fmt.Errorf("install virtual ownership tools: %w", err)
	}
	if err := b.prepareFakeroot(); err != nil {
		return fmt.Errorf("prepare virtual ownership metadata: %w", err)
	}
	for _, name := range []string{"rootfs-lower", "rootfs-upper", "rootfs-overlay-work", "rootfs"} {
		if err := os.Mkdir(filepath.Join(b.o.Work, name), 0o755); err != nil {
			return err
		}
	}
	options := "lowerdir=/work/rootfs-lower,upperdir=/work/rootfs-upper,workdir=/work/rootfs-overlay-work,xattr_permissions=2"
	cmd, err := b.toolCmdIn(b.ownershipTools, nil, "fuse-overlayfs", "-f", "-o", options, "/work/rootfs")
	if err != nil {
		return err
	}
	cmd.Env = append([]string{}, guestEnv...)
	cmd.Stdout, cmd.Stderr = b.log, b.log
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start fuse-overlayfs: %w", err)
	}
	b.ownership, b.ownershipDone = cmd, make(chan error, 1)
	b.ownershipMount = filepath.Join(b.ownershipTools, "work", "rootfs")
	go func() { b.ownershipDone <- cmd.Wait() }()

	deadline := time.NewTimer(10 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer deadline.Stop()
	defer tick.Stop()
	for {
		var stat unix.Statfs_t
		if err := unix.Statfs(b.ownershipMount, &stat); err == nil && uint64(stat.Type) == uint64(unix.FUSE_SUPER_MAGIC) {
			break
		}
		select {
		case err := <-b.ownershipDone:
			b.ownership = nil
			return fmt.Errorf("fuse-overlayfs exited before mounting: %w", err)
		case <-deadline.C:
			return errors.New("fuse-overlayfs did not mount the virtual ownership file system")
		case <-tick.C:
		}
	}
	if err := unix.Mount(b.ownershipMount, b.dir, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("bind virtual ownership mount: %w", err)
	}
	if err := b.bootstrapVirtualGuest(); err != nil {
		return err
	}

	probe := filepath.Join(b.dir, ".crampon-ownership-probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		return err
	}
	defer os.Remove(probe) //nolint:errcheck // best effort after a failed probe
	cmd = exec.CommandContext(b.ctx, "/bin/chown", "123:456", "/.crampon-ownership-probe")
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: b.dir}
	cmd.Env = append(append([]string{}, guestEnv...), b.fakeEnv("/run/crampon-fakeroot/libfakeroot.so")...)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("virtual ownership does not support guest IDs: %w: %s", err, strings.TrimSpace(string(output)))
	}
	cmd = exec.CommandContext(b.ctx, "/bin/stat", "-c", "%u:%g", "/.crampon-ownership-probe")
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: b.dir}
	cmd.Env = append(append([]string{}, guestEnv...), b.fakeEnv("/run/crampon-fakeroot/libfakeroot.so")...)
	output, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(output)) != "123:456" {
		return errors.New("virtual ownership did not preserve guest IDs")
	}
	return os.Remove(probe)
}

func (b *builder) stopVirtualOwnership() error {
	if b.ownership == nil {
		return nil
	}
	select {
	case err := <-b.ownershipDone:
		b.ownership = nil
		if err == nil {
			return errors.New("fuse-overlayfs exited unexpectedly")
		}
		return fmt.Errorf("fuse-overlayfs exited unexpectedly: %w", err)
	default:
	}
	if b.tools != "" {
		toolsRoot := filepath.Join(b.tools, strings.TrimPrefix(toolsWork, "/"), filepath.Base(b.dir))
		if err := unix.Unmount(toolsRoot, unix.MNT_DETACH); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	unmountErr := unix.Unmount(b.dir, unix.MNT_DETACH)
	if errors.Is(unmountErr, unix.EINVAL) || errors.Is(unmountErr, unix.ENOENT) {
		unmountErr = nil
	}
	if err := unix.Unmount(b.ownershipMount, unix.MNT_DETACH); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
		unmountErr = errors.Join(unmountErr, err)
	}
	select {
	case waitErr := <-b.ownershipDone:
		_ = waitErr
		b.ownership = nil
		return unmountErr
	case <-time.After(2 * time.Second):
		_ = b.ownership.Process.Signal(unix.SIGTERM)
	}
	select {
	case waitErr := <-b.ownershipDone:
		_ = waitErr
		b.ownership = nil
		return unmountErr
	case <-time.After(2 * time.Second):
		_ = b.ownership.Process.Kill()
		waitErr := <-b.ownershipDone
		_ = waitErr
		b.ownership = nil
		return unmountErr
	}
}

func (b *builder) killStrays() {
	if b.ownership == nil {
		killStrays()
		return
	}
	keep := map[int]bool{b.ownership.Process.Pid: true}
	if b.fakeDaemon != nil {
		keep[b.fakeDaemon.Process.Pid] = true
	}
	for range 100 {
		entries, err := os.ReadDir(b.controlProc)
		if err != nil {
			return
		}
		found := false
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil || pid == 1 || keep[pid] {
				continue
			}
			found = true
			_ = unix.Kill(pid, unix.SIGKILL)
		}
		if !found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (b *builder) unmountGuest() error {
	mounts, err := mountsUnder(b.dir)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(b.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, mount := range mounts {
		if mount == resolved {
			continue
		}
		if err := unix.Unmount(mount, unix.MNT_DETACH); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("unmount %s: %w", mount, err)
		}
	}
	return nil
}
