package backend

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type fakeFileID struct {
	dev uint64
	ino uint64
}

type fakeStat struct {
	mode  uint32
	uid   uint32
	gid   uint32
	rdev  uint64
	nlink uint64
}

const scanelfWithoutFakeroot = "#!/bin/sh\nunset LD_PRELOAD FAKEROOTKEY FAKED_MODE FAKEROOTDONTTRYCHOWN\nexec /usr/bin/scanelf.crampon-real \"$@\"\n"

func findFakerootLibrary(root string) (string, error) {
	var found string
	err := filepath.WalkDir(filepath.Join(root, "usr", "lib"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || found != "" {
			return err
		}
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), "libfakeroot") && strings.Contains(entry.Name(), ".so") {
			found = path
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", errors.New("fakeroot package has no preload library")
	}
	return found, nil
}

func copyFakerootLibrary(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o755)
}

func (b *builder) prepareFakeroot() error {
	hostLibrary, err := findFakerootLibrary(b.ownershipTools)
	if err != nil {
		return err
	}
	previous := b.tools
	targetDir := filepath.Join(b.o.Work, "fakeroot-target")
	if err := os.Mkdir(targetDir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := unix.Mount("tmpfs", targetDir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0755"); err != nil {
		return fmt.Errorf("mount target fakeroot tools: %w", err)
	}
	if err := b.installRoot("fakeroot-target", []string{"busybox", "busybox-suid", "fakeroot", "apk-tools"}, false, b.o.Arch); err != nil {
		return fmt.Errorf("install target fakeroot: %w", err)
	}
	b.targetTools, b.tools = b.tools, previous
	targetRoot := b.targetTools
	targetLibrary, err := findFakerootLibrary(targetRoot)
	if err != nil {
		return err
	}
	if err := copyFakerootLibrary(hostLibrary, filepath.Join(b.o.Work, "fakeroot-host.so")); err != nil {
		return err
	}
	if err := copyFakerootLibrary(targetLibrary, filepath.Join(b.o.Work, "fakeroot-target.so")); err != nil {
		return err
	}

	return b.startFakeroot(false)
}

func (b *builder) startFakeroot(load bool) error {
	args := []string{"--foreground", "--save-file", "/work/fakeroot.state"}
	cmd, err := b.toolCmdIn(b.ownershipTools, nil, "faked", args...)
	if err != nil {
		return err
	}
	var state *os.File
	if load {
		state, err = os.Open(filepath.Join(b.o.Work, "fakeroot.state"))
		if err != nil {
			return err
		}
		defer state.Close()
		cmd.Args = append(cmd.Args, "--load")
		cmd.Stdin = state
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = b.log
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start fakeroot daemon: %w", err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("start fakeroot daemon: %w", err)
	}
	key, _, ok := strings.Cut(strings.TrimSpace(line), ":")
	if !ok {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("fakeroot daemon returned invalid key %q", strings.TrimSpace(line))
	}
	b.fakeKey, b.fakeDaemon, b.fakeDone = key, cmd, make(chan error, 1)
	go func() { b.fakeDone <- cmd.Wait() }()
	return nil
}

func (b *builder) fakeEnv(library string) []string {
	if b.fakeKey == "" {
		return nil
	}
	return []string{"FAKEROOTKEY=" + b.fakeKey, "FAKED_MODE=unknown-is-root", "FAKEROOTDONTTRYCHOWN=1", "LD_PRELOAD=" + library}
}

func (b *builder) virtualAPK(args ...string) error {
	cmd := b.virtualAPKCommand(args...)
	cmd.Stdout = b.log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("apk: %w", err)
	}
	return nil
}

func (b *builder) virtualAPKCommand(args ...string) *exec.Cmd {
	full := []string{"--no-progress", "--preserve-env", "--root", "/", "--arch", b.o.Arch}
	if b.o.GuestCache != "" {
		full = append(full, "--cache-dir", "/run/crampon-fakeroot/cache")
	}
	cmd := exec.CommandContext(b.ctx, "/sbin/apk", append(full, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: b.dir}
	cmd.Dir = "/"
	cmd.Env = append(append([]string{}, guestEnv...), b.fakeEnv("/run/crampon-fakeroot/libfakeroot.so")...)
	cmd.Stderr = b.log
	return cmd
}

// recordInventoryAgain rewrites the package inventory the guest script
// recorded, packages.txt and provided.txt beside the script, once the
// fakeroot tools are deleted: the script ran while they were installed.
func (b *builder) recordInventoryAgain() error {
	if b.o.Script == "" {
		return nil
	}
	dir := filepath.Dir(b.o.Script)
	local := []string{"--no-network", "--repositories-file", "/dev/null"}
	installed, err := b.virtualAPKCommand(append(local, "info", "-v")...).Output()
	if err != nil {
		return fmt.Errorf("apk info: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "packages.txt"), installed, 0o644); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dir, "provided.txt"))
	if err != nil {
		return err
	}
	var provided strings.Builder
	for name := range strings.Lines(string(data)) {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		err := b.virtualAPKCommand(append(local, "info", "-e", name)...).Run()
		// 1 is apk's "not installed"; anything else is an error, not an absence
		if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 {
			continue
		} else if err != nil {
			return fmt.Errorf("apk info -e %s: %w", name, err)
		}
		provided.WriteString(name + "\n")
	}
	return os.WriteFile(filepath.Join(dir, "provided.txt"), []byte(provided.String()), 0o644)
}

func (b *builder) bootstrapVirtualGuest() error {
	for _, dir := range []string{"etc/apk/keys", "run/crampon-fakeroot"} {
		if err := os.MkdirAll(filepath.Join(b.dir, dir), 0o755); err != nil {
			return err
		}
	}
	if err := b.seedAPK(b.o.Repositories, func(name string, data []byte) error {
		return os.WriteFile(filepath.Join(b.dir, name), data, 0o644)
	}); err != nil {
		return err
	}
	resolver, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(b.dir, "etc", "resolv.conf"), resolver, 0o644); err != nil {
		return err
	}
	args := []string{"--no-progress", "--root", b.dir, "--arch", b.o.Arch, "--no-chown"}
	if b.o.GuestCache != "" {
		args = append(args, "--cache-dir", b.o.GuestCache)
	}
	args = append(args, "add", "--update-cache", "--initdb", "--virtual", ".crampon-fakeroot", "busybox", "apk-tools", "fakeroot")
	if err := b.bootstrapAPK(args...); err != nil {
		return fmt.Errorf("bootstrap guest package tools: %w", err)
	}
	record, err := installedPackageRecord(b.targetTools, "busybox-suid")
	if err != nil {
		return err
	}
	installed := filepath.Join(b.dir, "lib", "apk", "db", "installed")
	db, err := os.OpenFile(installed, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	_, writeErr := io.WriteString(db, strings.TrimSpace(record)+"\n\n")
	if err := errors.Join(writeErr, db.Close()); err != nil {
		return err
	}
	if err := copyFakerootLibrary(filepath.Join(b.o.Work, "fakeroot-target.so"), filepath.Join(b.dir, "run", "crampon-fakeroot", "libfakeroot.so")); err != nil {
		return err
	}
	bbsuid, err := os.ReadFile(filepath.Join(b.targetTools, "bin", "bbsuid"))
	if err != nil {
		return err
	}
	bbsuidPath := filepath.Join(b.dir, "bin", "bbsuid")
	if err := os.WriteFile(bbsuidPath, bbsuid, 0o711); err != nil {
		return err
	}
	cmd := exec.CommandContext(b.ctx, "/bin/chmod", "4111", "/bin/bbsuid")
	cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: b.dir}
	cmd.Env = append(append([]string{}, guestEnv...), b.fakeEnv("/run/crampon-fakeroot/libfakeroot.so")...)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("record busybox-suid mode: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if err := os.Chmod(bbsuidPath, 0o711); err != nil {
		return err
	}
	if b.o.GuestCache != "" {
		cache := filepath.Join(b.dir, "run", "crampon-fakeroot", "cache")
		if err := os.Mkdir(cache, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := unix.Mount(b.o.GuestCache, cache, "", unix.MS_BIND, ""); err != nil {
			return fmt.Errorf("bind guest package cache: %w", err)
		}
	}
	return nil
}

func (b *builder) bootstrapAPK(args ...string) error {
	cmd := exec.CommandContext(b.ctx, b.o.APK, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C", "LC_ALL=C"}
	cmd.Stdout, cmd.Stderr = b.log, b.log
	return cmd.Run()
}

func installedPackageRecord(root, name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "lib", "apk", "db", "installed"))
	if err != nil {
		return "", err
	}
	for _, record := range strings.Split(string(data), "\n\n") {
		packageName := ""
		for _, line := range strings.Split(record, "\n") {
			if strings.HasPrefix(line, "P:") {
				packageName = strings.TrimPrefix(line, "P:")
			}
		}
		if packageName == name {
			return record, nil
		}
	}
	return "", fmt.Errorf("target package %s has no installed record", name)
}

func (b *builder) wrapScanelf() error {
	if !b.o.VirtualOwnership {
		return nil
	}
	if err := b.root.Rename("usr/bin/scanelf", "usr/bin/scanelf.crampon-real"); err != nil {
		return err
	}
	return b.writeFile("usr/bin/scanelf", []byte(scanelfWithoutFakeroot), 0o755)
}

func (b *builder) restoreScanelf() error {
	if !b.o.VirtualOwnership {
		return nil
	}
	data, err := b.root.ReadFile("usr/bin/scanelf")
	if err == nil && string(data) != scanelfWithoutFakeroot {
		return b.root.Remove("usr/bin/scanelf.crampon-real")
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if err := b.root.Remove("usr/bin/scanelf"); err != nil {
			return err
		}
	}
	return b.root.Rename("usr/bin/scanelf.crampon-real", "usr/bin/scanelf")
}

func (b *builder) snapshotOwnership() error {
	if b.fakeDaemon == nil {
		return nil
	}
	state := filepath.Join(b.o.Work, "fakeroot.state")
	before := time.Time{}
	if info, err := os.Stat(state); err == nil {
		before = info.ModTime()
	}
	if err := b.fakeDaemon.Process.Signal(unix.SIGUSR1); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		info, err := os.Stat(state)
		if err == nil && info.Size() > 0 && (before.IsZero() || info.ModTime().After(before)) {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("fakeroot did not save its ownership database")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Exiting the daemon is the completion barrier for its save. File-size
	// stability cannot prove that a writer paused between complete records.
	if err := b.stopFakeroot(); err != nil {
		return err
	}
	data, err := os.ReadFile(state)
	if err != nil {
		return err
	}
	b.fakeStats, err = parseOwnership(data)
	return err
}

func parseOwnership(data []byte) (map[fakeFileID]fakeStat, error) {
	stats := make(map[fakeFileID]fakeStat)
	for n, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var devHex, modeOct string
		var ino, uid, gid, nlink, rdev uint64
		fields := strings.Split(line, ",")
		if len(fields) != 7 {
			return nil, fmt.Errorf("fakeroot database line %d: invalid record %q", n+1, line)
		}
		value := func(field string) string {
			_, value, _ := strings.Cut(field, "=")
			return value
		}
		for _, field := range fields {
			if _, _, ok := strings.Cut(field, "="); !ok {
				return nil, fmt.Errorf("fakeroot database line %d: invalid field", n+1)
			}
		}
		devHex, modeOct = value(fields[0]), value(fields[2])
		parse := func(field string, base int, dst *uint64) error {
			v, err := strconv.ParseUint(value(field), base, 64)
			*dst = v
			return err
		}
		if err := errors.Join(parse(fields[1], 10, &ino), parse(fields[3], 10, &uid), parse(fields[4], 10, &gid), parse(fields[5], 10, &nlink), parse(fields[6], 10, &rdev)); err != nil {
			return nil, fmt.Errorf("fakeroot database line %d: %w", n+1, err)
		}
		dev, err1 := strconv.ParseUint(devHex, 16, 64)
		mode, err2 := strconv.ParseUint(modeOct, 8, 32)
		if err := errors.Join(err1, err2); err != nil {
			return nil, fmt.Errorf("fakeroot database line %d: %w", n+1, err)
		}
		stats[fakeFileID{dev: dev, ino: ino}] = fakeStat{mode: uint32(mode), uid: uint32(uid), gid: uint32(gid), rdev: rdev, nlink: nlink}
	}
	return stats, nil
}

func (b *builder) normalizeOwnership(restart bool) error {
	if err := b.snapshotOwnership(); err != nil {
		return err
	}
	live := make(map[fakeFileID]fakeStat)
	err := filepath.WalkDir(b.dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%s: no file status", name)
		}
		id := statIdentity(st)
		fake, ok := b.fakeStats[id]
		if !ok {
			return nil
		}
		fake.mode = fake.mode&^uint32(unix.S_IFMT) | st.Mode&uint32(unix.S_IFMT)
		live[id] = fake
		return nil
	})
	if err != nil {
		return err
	}
	b.fakeStats = live
	ids := make([]fakeFileID, 0, len(live))
	for id := range live {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return ids[i].dev < ids[j].dev || ids[i].dev == ids[j].dev && ids[i].ino < ids[j].ino
	})
	var state strings.Builder
	for _, id := range ids {
		fake := live[id]
		fmt.Fprintf(&state, "dev=%x,ino=%d,mode=%o,uid=%d,gid=%d,nlink=%d,rdev=%d\n",
			id.dev, id.ino, fake.mode, fake.uid, fake.gid, fake.nlink, fake.rdev)
	}
	if err := os.WriteFile(filepath.Join(b.o.Work, "fakeroot.state"), []byte(state.String()), 0o600); err != nil {
		return err
	}
	if restart {
		return b.startFakeroot(true)
	}
	return nil
}

func (b *builder) stopFakeroot() error {
	if b.fakeDaemon == nil {
		return nil
	}
	_ = b.fakeDaemon.Process.Signal(unix.SIGTERM)
	select {
	case err := <-b.fakeDone:
		b.fakeDaemon = nil
		b.fakeKey = ""
		return err
	case <-time.After(2 * time.Second):
		_ = b.fakeDaemon.Process.Kill()
		err := <-b.fakeDone
		b.fakeDaemon = nil
		b.fakeKey = ""
		return err
	}
}

func statIdentity(st *syscall.Stat_t) fakeFileID {
	return fakeFileID{dev: uint64(st.Dev), ino: st.Ino}
}

func fakeStatFor(b *builder, st *syscall.Stat_t) (fakeStat, bool) {
	value, ok := b.fakeStats[statIdentity(st)]
	return value, ok
}
