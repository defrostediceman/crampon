package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
		ready := os.NewFile(3, "ready")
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
		return helperBuild(args[1])
	case "remove":
		if len(args) != 2 || !filepath.IsAbs(args[1]) {
			return errors.New("usage: remove ABSOLUTE-DIR")
		}
		if err := ensureNoMounts(args[1]); err != nil {
			return err
		}
		return os.RemoveAll(args[1])
	default:
		return fmt.Errorf("unknown helper command %q", args[0])
	}
}

func helperBuild(optionsPath string) error {
	if os.Getpid() != 1 {
		return errors.New("the backend helper must run as PID 1 of its own PID namespace")
	}
	// Mounts made from here on must not propagate to the host.
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	b, err := os.ReadFile(optionsPath)
	if err != nil {
		return err
	}
	var o Options
	if err := json.Unmarshal(b, &o); err != nil {
		return fmt.Errorf("read options: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return build(ctx, &o, os.Stderr)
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
func mountsUnder(dir string) ([]string, error) {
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
// dir. It guards every deletion: removing a directory with the host's /sys
// bound inside it would delete host files.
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
