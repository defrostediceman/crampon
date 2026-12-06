// Package backend builds a bootable UEFI Alpine disk image without attaching
// or mounting it, following alpine-make-vm-image step by step (see facts.go).
//
// The root file system is installed into a directory by a helper process (this
// executable re-run with HelperCommand) inside new mount and PID namespaces,
// plus a user namespace when the build is not run as root. The partitions are
// then built from that directory with mkfs.ext4 -d and mtools and written into
// a GPT disk file; those tools are installed from Alpine into their own root
// for each build (tools.go), so the host needs none of them. Nothing is attached or mounted on the host, every process
// the build starts dies with its PID namespace, and every mount with its mount
// namespace, so a failed or killed build leaves only files in its work
// directory.
package backend

import (
	"bufio"
	"bytes"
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
	Work         string `json:"work"`         // private work directory; must exist
	Output       string `json:"output"`       // image file to create, in Work
	Format       string `json:"format"`       // --image-format: qcow2 or raw
	Size         uint64 `json:"size"`         // --image-size in bytes
	ESPSize      uint64 `json:"esp_size"`     // EFI system partition size in bytes
	Arch         string `json:"arch"`         // --arch
	APK          string `json:"apk"`          // APK: path of a verified apk.static
	KeysDir      string `json:"keys_dir"`     // --keys-dir
	Repositories string `json:"repositories"` // --repositories-file
	// ToolsRepositories is the repositories file for the tools root; it must
	// provide the image tools (main and community).
	ToolsRepositories string `json:"tools_repositories"`
	// ToolsCache and GuestCache are apk cache directories for the tools root
	// and the guest; "" for none.
	ToolsCache       string   `json:"tools_cache"`
	GuestCache       string   `json:"guest_cache"`
	KernelFlavour    string   `json:"kernel_flavour"`    // --kernel-flavor
	KernelPackage    string   `json:"kernel_package"`    // APK constraint for the kernel package
	KernelArgs       string   `json:"kernel_args"`       // kernel arguments after root=UUID=...
	InitfsFeatures   []string `json:"initfs_features"`   // --initfs-features
	Consoles         []string `json:"consoles"`          // devices that get a getty, such as ttyS0 (--serial-console) or hvc0
	ConsoleAutologin bool     `json:"console_autologin"` // root is logged in on the consoles without a password
	Packages         []string `json:"packages"`          // --packages
	SkeletonDir      string   `json:"skeleton_dir"`      // --fs-skel-dir
	Script           string   `json:"script"`            // <script>, run in the chroot (--script-chroot)
	// Container, when set, makes the build an OCI image at Output instead of
	// a disk: no kernel, boot loader or disk is built.
	Container *ContainerOptions `json:"container,omitempty"`
}

// RunOptions controls how Run reports a build.
type RunOptions struct {
	Stderr io.Writer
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
	// /etc/subgid, like /etc/subuid, is keyed by the user's name or UID.
	if iso.subGID, err = subordinate("/etc/subgid", u.Username, iso.uid); err != nil {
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
	if !filepath.IsAbs(o.Work) || !filepath.IsAbs(o.Output) {
		return errors.New("backend: work and output paths must be absolute")
	}
	return runHelper(ctx, iso, "build", o.Work, o, ro)
}

// runHelper writes options as JSON into work and runs the helper command
// with it, waiting for it to finish.
func runHelper(ctx context.Context, iso Isolation, command, work string, options any, ro RunOptions) error {
	if ro.Stderr == nil {
		ro.Stderr = io.Discard
	}
	b, err := json.Marshal(options)
	if err != nil {
		return err
	}
	optionsPath := filepath.Join(work, "backend-options.json")
	if err := os.WriteFile(optionsPath, b, 0o600); err != nil {
		return err
	}
	cmd, alive, err := startHelper(iso, []string{command, optionsPath}, ro.Stderr)
	if err != nil {
		return err
	}
	defer alive.Close()
	if err := wait(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("backend %s failed: %w", command, err)
	}
	return nil
}

// RemoveAll deletes a work directory. A rootless build leaves files owned by
// subordinate IDs that the invoking user cannot delete directly, so those are
// removed from inside the same user namespace.
func RemoveAll(iso Isolation, dir string) error {
	err := removeTree(dir)
	if err == nil || !iso.Rootless {
		return err
	}
	var out bytes.Buffer
	cmd, alive, startErr := startHelper(iso, []string{"remove", dir}, &out)
	if startErr != nil {
		return errors.Join(err, startErr)
	}
	defer alive.Close()
	if waitErr := cmd.Wait(); waitErr != nil {
		return fmt.Errorf("%w: %s", waitErr, strings.TrimSpace(out.String()))
	}
	return nil
}

// startHelper runs this executable as the backend helper in new mount and PID
// namespaces (and a user namespace when rootless). The helper inherits the
// read end of a pipe whose write end only this process holds; when this
// process exits, however it exits, the helper reads end-of-file and stops the
// build. (A parent-death signal would not survive the rootless helper's
// re-exec.) The caller closes the returned write end once the helper is done.
func startHelper(iso Isolation, args []string, stderr io.Writer) (*exec.Cmd, *os.File, error) {
	aliveR, aliveW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer aliveR.Close()
	attr := &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS | syscall.CLONE_NEWPID, Setpgid: true}
	argv := append([]string{HelperCommand}, args...)
	extra := []*os.File{aliveR} // fd 3
	var ready *os.File
	if iso.Rootless {
		attr.Cloneflags |= syscall.CLONE_NEWUSER
		r, w, err := os.Pipe()
		if err != nil {
			_ = aliveW.Close()
			return nil, nil, err
		}
		defer r.Close()
		ready, extra = w, append(extra, r) // fd 4
		// The first stage waits until its ID mappings exist, then re-executes
		// itself: only an exec as the mapped root gains capabilities.
		argv = append([]string{HelperCommand, "mapped"}, args...)
	}
	fail := func(cmd *exec.Cmd, err error) (*exec.Cmd, *os.File, error) {
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if ready != nil {
			_ = ready.Close()
		}
		_ = aliveW.Close()
		return nil, nil, err
	}
	cmd := exec.Command("/proc/self/exe", argv...)
	cmd.Stdout = stderr
	cmd.Stderr = stderr
	cmd.Env = []string{"PATH=" + searchPath(), "LANG=C", "LC_ALL=C", "HOME=/root", "TMPDIR=/tmp"}
	cmd.SysProcAttr = attr
	cmd.ExtraFiles = extra
	if err := cmd.Start(); err != nil {
		return fail(nil, fmt.Errorf("start backend helper: %w", err))
	}
	if ready == nil {
		return cmd, aliveW, nil
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	maps := [][]string{
		{"newuidmap", pid, "0", strconv.Itoa(iso.uid), "1", "1", strconv.Itoa(iso.subUID), strconv.Itoa(guestIDs - 1)},
		{"newgidmap", pid, "0", strconv.Itoa(iso.gid), "1", "1", strconv.Itoa(iso.subGID), strconv.Itoa(guestIDs - 1)},
	}
	for _, m := range maps {
		if out, err := exec.Command(lookPath(m[0]), m[1:]...).CombinedOutput(); err != nil {
			return fail(cmd, fmt.Errorf("%s: %v: %s", m[0], err, strings.TrimSpace(string(out))))
		}
	}
	if _, err := ready.Write([]byte{1}); err != nil {
		return fail(cmd, err)
	}
	_ = ready.Close()
	return cmd, aliveW, nil
}

// wait waits for the helper. When ctx is cancelled it asks the helper to stop
// (SIGTERM) and kills it after 30 seconds. Killing the helper, PID 1 of its
// namespace, kills every process the build started.
func wait(ctx context.Context, cmd *exec.Cmd) error {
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
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			return fmt.Errorf("backend did not stop after cancellation: %w", ctx.Err())
		}
	}
}
