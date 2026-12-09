package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// HelperMain runs the backend helper. args are the arguments after
// HelperCommand; the return value is the process exit status.
func HelperMain(args []string) int {
	if err := helper(args); err != nil {
		fmt.Fprintf(os.Stderr, "backend: %v\n", err)
		return 1
	}
	return 0
}

func helper(args []string) error {
	if len(args) == 0 {
		return errors.New("missing helper command")
	}
	switch args[0] {
	case "mapped":
		// First stage of a rootless helper: wait until the parent has written
		// the ID mappings, then re-execute as the mapped root.
		ready := os.NewFile(4, "ready")
		var b [1]byte
		if _, err := ready.Read(b[:]); err != nil {
			return fmt.Errorf("waiting for ID mappings: %w", err)
		}
		_ = ready.Close()
		return syscall.Exec("/proc/self/exe", append([]string{os.Args[0], HelperCommand}, args[1:]...), os.Environ())
	case "build":
		if len(args) != 2 {
			return errors.New("usage: build OPTIONS-FILE")
		}
		var o Options
		return helperRun(args[1], &o, func(ctx context.Context) error { return build(ctx, &o, os.Stderr) })
	case "test":
		if len(args) != 2 {
			return errors.New("usage: test OPTIONS-FILE")
		}
		var o TestOptions
		return helperRun(args[1], &o, func(ctx context.Context) error { return bootTest(ctx, &o, os.Stderr) })
	case "remove":
		if len(args) != 2 || !filepath.IsAbs(args[1]) {
			return errors.New("usage: remove ABSOLUTE-DIR")
		}
		return removeTree(args[1])
	default:
		return fmt.Errorf("unknown helper command %q", args[0])
	}
}

// helperRun prepares the helper (PID 1, umask, private mounts), reads its
// JSON options into o and runs work with a context that ends on SIGTERM,
// SIGINT or when the crampon process that started the helper exits.
func helperRun(optionsPath string, o any, work func(context.Context) error) error {
	if os.Getpid() != 1 {
		return errors.New("the backend helper must run as PID 1 of its own PID namespace")
	}
	// Modes in the image must not depend on the invoking user's umask.
	unix.Umask(0o022)
	// Mounts made from here on must not propagate to the host.
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	b, err := os.ReadFile(optionsPath)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, o); err != nil {
		return fmt.Errorf("read options: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// fd 3 reaches end-of-file when the crampon process that started this
	// helper exits, however it exits; stop then.
	alive := os.NewFile(3, "alive")
	syscall.CloseOnExec(3)
	go func() {
		var b [1]byte
		_, _ = alive.Read(b[:])
		fmt.Fprintln(os.Stderr, "backend: crampon exited; stopping")
		cancel()
	}()
	return work(ctx)
}

// killStrays kills every other process in this PID namespace (anything a
// package script or hook left running) and reaps it. Only PID 1 may do this.
func killStrays() {
	if os.Getpid() != 1 {
		return
	}
	_ = unix.Kill(-1, unix.SIGKILL)
	for {
		if _, err := unix.Wait4(-1, nil, 0, nil); err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return
		}
	}
}

// mountsUnder lists the mount points at or beneath dir, deepest first.
// mountinfo holds resolved paths, so dir is resolved before comparing.
func mountsUnder(dir string) ([]string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dir = resolved
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		p := unescapeMountPath(fields[4])
		if p == dir || strings.HasPrefix(p, dir+"/") {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out, nil
}

// unescapeMountPath decodes the octal escapes (\040 and so on) in mountinfo.
func unescapeMountPath(p string) string {
	if !strings.Contains(p, `\`) {
		return p
	}
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] == '\\' && i+3 < len(p) {
			if n, err := strconv.ParseUint(p[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(p[i])
	}
	return b.String()
}

// unmountAll detaches every mount at or beneath dir.
func unmountAll(dir string) error {
	mounts, err := mountsUnder(dir)
	if err != nil {
		return err
	}
	for _, m := range mounts {
		if err := unix.Unmount(m, unix.MNT_DETACH); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("unmount %s: %w", m, err)
		}
	}
	return ensureNoMounts(dir)
}

// ensureNoMounts refuses to continue while anything is mounted at or beneath
// dir. Removing a directory with the host's /sys bound inside it would delete
// host files.
func ensureNoMounts(dir string) error {
	mounts, err := mountsUnder(dir)
	if err != nil {
		return err
	}
	if len(mounts) > 0 {
		return fmt.Errorf("refusing to continue: %s is still mounted", mounts[0])
	}
	return nil
}

// removeTree removes path and everything beneath it, like os.RemoveAll, but
// never crosses into a mount: it fails, leaving the rest in place, if path or
// any entry beneath it is a mount point. This holds even if the mountinfo
// check were to miss a mount.
func removeTree(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := ensureNoMounts(path); err != nil {
		return err
	}
	parent, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return err
	}
	return removeEntry(path, info, deviceOf(parent))
}

func removeEntry(path string, info fs.FileInfo, parentDev uint64) error {
	mounted, err := isMountPoint(path, info, parentDev)
	if err != nil {
		return err
	}
	if mounted {
		return fmt.Errorf("refusing to remove %s: it is a mount point", path)
	}
	if info.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, e := range entries {
			child := filepath.Join(path, e.Name())
			childInfo, err := os.Lstat(child)
			if err != nil {
				return err
			}
			if err := removeEntry(child, childInfo, deviceOf(info)); err != nil {
				return err
			}
		}
	}
	return os.Remove(path)
}

// isMountPoint reports whether path is the root of a mount. statx reports
// every mount, including a bind of a directory on the same file system; a
// kernel without that (before 5.8) falls back to comparing devices.
func isMountPoint(path string, info fs.FileInfo, parentDev uint64) (bool, error) {
	var st unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS, &st)
	if err == nil && st.Attributes_mask&unix.STATX_ATTR_MOUNT_ROOT != 0 {
		return st.Attributes&unix.STATX_ATTR_MOUNT_ROOT != 0, nil
	}
	if err != nil && !errors.Is(err, unix.ENOSYS) {
		return false, err
	}
	return deviceOf(info) != parentDev, nil
}

func deviceOf(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Dev
	}
	return 0
}
