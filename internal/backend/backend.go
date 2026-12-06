// Package backend builds a bootable UEFI Alpine disk image without attaching
// or mounting it, following alpine-make-vm-image step by step (see facts.go).
//
// The root file system is installed into a directory by a helper process (this
// executable re-run with HelperCommand) inside new mount and PID namespaces,
// plus a user namespace when the build is not run as root. The partitions are
// then built from that directory with mkfs.ext4 -d and mtools and written into
// a GPT disk file. Nothing is attached or mounted on the host, every process
// the build starts dies with its PID namespace, and every mount with its mount
// namespace, so a failed or killed build leaves only files in its work
// directory.
package backend

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// HelperCommand is the hidden first argument that runs this executable as the
// backend helper. The CLI must dispatch it to HelperMain before anything else.
const HelperCommand = "__crampon-backend"

// guestIDs is how many user and group IDs a rootless build maps; it covers
// every ordinary ID an Alpine guest uses, including nobody (65534).
const guestIDs = 65536

// Options describes one image build. The fields follow alpine-make-vm-image's
// options where one exists.
type Options struct {
	Work           string   `json:"work"`            // private work directory; must exist
	Output         string   `json:"output"`          // image file to create
	Format         string   `json:"format"`          // --image-format: qcow2 or raw
	Size           uint64   `json:"size"`            // --image-size in bytes
	ESPSize        uint64   `json:"esp_size"`        // EFI system partition size in bytes
	Arch           string   `json:"arch"`            // --arch
	APK            string   `json:"apk"`             // APK: path of a verified apk.static
	KeysDir        string   `json:"keys_dir"`        // --keys-dir
	Repositories   string   `json:"repositories"`    // --repositories-file
	KernelFlavour  string   `json:"kernel_flavour"`  // --kernel-flavor
	KernelPackage  string   `json:"kernel_package"`  // APK constraint for the kernel package
	KernelArgs     string   `json:"kernel_args"`     // kernel arguments after root=UUID=...
	InitfsFeatures []string `json:"initfs_features"` // --initfs-features
	SerialConsole  bool     `json:"serial_console"`  // --serial-console
	Packages       []string `json:"packages"`        // --packages
	SkeletonDir    string   `json:"skeleton_dir"`    // --fs-skel-dir
	Script         string   `json:"script"`          // <script>, run in the chroot (--script-chroot)
}

// RunOptions controls how Run reports and stops a build.
type RunOptions struct {
	Stderr io.Writer
	// Abort, when closed after ctx is cancelled, kills the build at once
	// instead of giving it time to stop.
	Abort <-chan struct{}
}

// Isolation describes how the build is isolated on this host.
type Isolation struct {
	Rootless bool
	uid, gid int
	subUID   int
	subGID   int
}

func (i Isolation) String() string {
	if i.Rootless {
		return "rootless (user namespace)"
	}
	return "root"
}

// Detect reports how a build can run on this host: as root, or rootless in a
// user namespace with the invoking user's subordinate ID ranges.
func Detect() (Isolation, error) {
	if os.Geteuid() == 0 {
		return Isolation{}, nil
	}
	var problems []string
	for _, tool := range []string{"newuidmap", "newgidmap"} {
		if lookPath(tool) == "" {
			problems = append(problems, tool+" is not installed")
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); err == nil && strings.TrimSpace(string(b)) == "1" {
		problems = append(problems, "AppArmor restricts unprivileged user namespaces (kernel.apparmor_restrict_unprivileged_userns=1)")
	}
	if b, err := os.ReadFile("/proc/sys/user/max_user_namespaces"); err == nil && strings.TrimSpace(string(b)) == "0" {
		problems = append(problems, "user namespaces are disabled (user.max_user_namespaces=0)")
	}
	u, err := user.Current()
	if err != nil {
		return Isolation{}, err
	}
	iso := Isolation{Rootless: true, uid: os.Getuid(), gid: os.Getgid()}
	if iso.subUID, err = subordinate("/etc/subuid", u.Username, iso.uid); err != nil {
		problems = append(problems, err.Error())
	}
	if iso.subGID, err = subordinate("/etc/subgid", u.Username, iso.gid); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		return Isolation{}, fmt.Errorf("a rootless build is not possible (%s); run the build as root instead", strings.Join(problems, "; "))
	}
	return iso, nil
}

// subordinate returns the start of the first range of at least guestIDs IDs
// that path grants to the user (by name or numeric ID).
func subordinate(path, name string, id int) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	defer f.Close()
	return parseSubordinate(f, path, name, id)
}

func parseSubordinate(r io.Reader, path, name string, id int) (int, error) {
	s := bufio.NewScanner(r)
	for s.Scan() {
		fields := strings.Split(strings.TrimSpace(s.Text()), ":")
		if len(fields) != 3 || (fields[0] != name && fields[0] != strconv.Itoa(id)) {
			continue
		}
		start, err1 := strconv.Atoi(fields[1])
		count, err2 := strconv.Atoi(fields[2])
		if err1 == nil && err2 == nil && start > 0 && count >= guestIDs {
			return start, nil
		}
	}
	if err := s.Err(); err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("%s grants %s no range of %d IDs", path, name, guestIDs)
}

// Run builds the image described by o. It returns ctx.Err() when cancelled.
func Run(ctx context.Context, iso Isolation, o Options, ro RunOptions) error {
	if ro.Stderr == nil {
		ro.Stderr = io.Discard
	}
	if !filepath.IsAbs(o.Work) || !filepath.IsAbs(o.Output) {
		return errors.New("backend: work and output paths must be absolute")
	}
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	optionsPath := filepath.Join(o.Work, "backend-options.json")
	if err := os.WriteFile(optionsPath, b, 0o600); err != nil {
		return err
	}
	cmd, err := startHelper(iso, []string{"build", optionsPath}, ro.Stderr)
	if err != nil {
		return err
	}
	if err := wait(ctx, cmd, ro.Abort); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("backend failed: %w", err)
	}
	return nil
}

// RemoveAll deletes a work directory. A rootless build leaves files owned by
// subordinate IDs that the invoking user cannot delete directly, so those are
// removed from inside the same user namespace.
func RemoveAll(iso Isolation, dir string) error {
	err := os.RemoveAll(dir)
	if err == nil || !iso.Rootless {
		return err
	}
	cmd, startErr := startHelper(iso, []string{"remove", dir}, io.Discard)
	if startErr != nil {
		return errors.Join(err, startErr)
	}
	return cmd.Wait()
}

// startHelper runs this executable as the backend helper in new mount and PID
// namespaces (and a user namespace when rootless).
func startHelper(iso Isolation, args []string, stderr io.Writer) (*exec.Cmd, error) {
	attr := &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWNS | syscall.CLONE_NEWPID,
		Setpgid:    true,
		Pdeathsig:  syscall.SIGKILL,
	}
	argv := append([]string{HelperCommand}, args...)
	var ready *os.File
	var extra []*os.File
	if iso.Rootless {
		attr.Cloneflags |= syscall.CLONE_NEWUSER
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		ready, extra = w, []*os.File{r}
		// The first stage waits until its ID mappings exist, then re-executes
		// itself: only an exec as the mapped root gains capabilities.
		argv = append([]string{HelperCommand, "mapped"}, args...)
	}
	cmd := exec.Command("/proc/self/exe", argv...)
	cmd.Stdin = nil
	cmd.Stdout = stderr
	cmd.Stderr = stderr
	cmd.Env = []string{"PATH=" + hostPath, "LANG=C", "LC_ALL=C", "HOME=/root", "TMPDIR=/tmp"}
	cmd.SysProcAttr = attr
	cmd.ExtraFiles = extra
	if err := cmd.Start(); err != nil {
		if ready != nil {
			_ = ready.Close()
		}
		return nil, fmt.Errorf("start backend helper: %w", err)
	}
	if ready == nil {
		return cmd, nil
	}
	defer ready.Close()
	pid := strconv.Itoa(cmd.Process.Pid)
	maps := [][]string{
		{"newuidmap", pid, "0", strconv.Itoa(iso.uid), "1", "1", strconv.Itoa(iso.subUID), strconv.Itoa(guestIDs - 1)},
		{"newgidmap", pid, "0", strconv.Itoa(iso.gid), "1", "1", strconv.Itoa(iso.subGID), strconv.Itoa(guestIDs - 1)},
	}
	for _, m := range maps {
		if out, err := exec.Command(lookPath(m[0]), m[1:]...).CombinedOutput(); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, fmt.Errorf("%s: %v: %s", m[0], err, strings.TrimSpace(string(out)))
		}
	}
	if _, err := ready.Write([]byte{1}); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	return cmd, nil
}

// wait waits for the helper. When ctx is cancelled it asks the helper to stop
// (SIGTERM) and waits up to 30 seconds, or until abort is closed, before
// killing it. Killing the helper, PID 1 of its namespace, kills every process
// the build started.
func wait(ctx context.Context, cmd *exec.Cmd, abort <-chan struct{}) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
			return ctx.Err()
		case <-abort:
			_ = cmd.Process.Kill()
			<-done
			return fmt.Errorf("backend killed: %w", ctx.Err())
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			return fmt.Errorf("backend did not stop after cancellation: %w", ctx.Err())
		}
	}
}
