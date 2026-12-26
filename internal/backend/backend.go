// Package backend builds an Alpine image in a directory, inside private
// namespaces, and assembles a disk or OCI image from it; see docs/architecture.md.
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

// Options describes one build, passed to the helper as JSON.
type Options struct {
	Name              string            // of the image
	SBOM              bool              // list the software in it, in SBOMFile
	Work              string            `json:"work"`   // private work directory; must exist
	Output            string            `json:"output"` // image to create, in Work
	Format            string            `json:"format"`
	Size              uint64            `json:"size"` // bytes
	Arch              string            `json:"arch"`
	APK               string            `json:"apk"`                // verified apk.static
	KeysDir           string            `json:"keys_dir"`           // Alpine's signing keys
	GuestKeysDir      string            `json:"guest_keys_dir"`     // keys that only the guest trusts too
	Repositories      string            `json:"repositories"`       // the guest's repositories file
	ToolsRepositories string            `json:"tools_repositories"` // main and community, for the tools root
	ToolsCache        string            `json:"tools_cache"`        // apk cache directories; "" for none
	GuestCache        string            `json:"guest_cache"`
	KernelFlavour     string            `json:"kernel_flavour"`
	KernelPackage     string            `json:"kernel_package"` // apk constraint, such as linux-virt=7.3.7-r1
	KernelArgs        string            `json:"kernel_args"`    // after root=UUID=...
	InitfsFeatures    []string          `json:"initfs_features"`
	BootUKI           bool              `json:"boot_uki,omitempty"`     // a disk that boots a UKI, not GRUB
	MBR               bool              `json:"mbr,omitempty"`          // partition the disk with an MBR, not GPT
	Persistence       bool              `json:"persistence,omitempty"`  // a live ISO keeps changes unless told otherwise
	SigningKey        string            `json:"signing_key,omitempty"`  // signs a UKI image; in Work
	SigningCert       string            `json:"signing_cert,omitempty"` // its certificate
	Consoles          []string          `json:"consoles"`               // devices that get a getty
	ConsoleAutologin  bool              `json:"console_autologin"`
	ImportCredentials bool              `json:"import_credentials"`
	Packages          []string          `json:"packages"`
	SkeletonDir       string            `json:"skeleton_dir"`        // files copied into the image
	Script            string            `json:"script"`              // run in the chroot
	Container         *ContainerOptions `json:"container,omitempty"` // an OCI image instead of a disk
	VirtualOwnership  bool              `json:"virtual_ownership,omitempty"`
}

// Isolation describes how the build is isolated on this host.
type Isolation struct {
	Rootless         bool
	virtualOwnership bool
	uid, gid         int
	subUID           int
	subGID           int
}

func (i Isolation) String() string {
	if i.Rootless {
		if i.virtualOwnership {
			return "rootless (user namespace, virtual ownership)"
		}
		return "rootless (user namespace)"
	}
	return "root"
}

// Detect reports how a build can run on this host: as root, or rootless in a
// user namespace. Rootless builds prefer subordinate IDs and fall back to a
// single-ID mapping backed by fuse-overlayfs when /dev/fuse is usable.
func Detect() (Isolation, error) {
	if os.Geteuid() == 0 {
		return Isolation{}, nil
	}
	var hostProblems []string
	if b, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); err == nil && strings.TrimSpace(string(b)) == "1" {
		hostProblems = append(hostProblems, "AppArmor restricts unprivileged user namespaces (kernel.apparmor_restrict_unprivileged_userns=1)")
	}
	if b, err := os.ReadFile("/proc/sys/user/max_user_namespaces"); err == nil && strings.TrimSpace(string(b)) == "0" {
		hostProblems = append(hostProblems, "user namespaces are disabled (user.max_user_namespaces=0)")
	}
	if len(hostProblems) > 0 {
		return Isolation{}, fmt.Errorf("a rootless build is not possible (%s); run the build as root instead", strings.Join(hostProblems, "; "))
	}
	u, err := user.Current()
	if err != nil {
		return Isolation{}, err
	}
	iso := Isolation{Rootless: true, uid: os.Getuid(), gid: os.Getgid()}
	var mappedProblems []string
	for _, tool := range []string{"newuidmap", "newgidmap"} {
		if lookPath(tool) == "" {
			mappedProblems = append(mappedProblems, tool+" is not installed")
		}
	}
	if iso.subUID, err = subordinate("/etc/subuid", u.Username, iso.uid); err != nil {
		mappedProblems = append(mappedProblems, err.Error())
	}
	// /etc/subgid, like /etc/subuid, is keyed by the user's name or UID.
	if iso.subGID, err = subordinate("/etc/subgid", u.Username, iso.uid); err != nil {
		mappedProblems = append(mappedProblems, err.Error())
	}
	if len(mappedProblems) == 0 {
		return iso, nil
	}
	fuse, fuseErr := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if fuseErr == nil {
		_ = fuse.Close()
		iso.virtualOwnership = true
		return iso, nil
	}
	return Isolation{}, fmt.Errorf("a rootless build is not possible (subordinate-ID mode: %s; single-ID fallback: /dev/fuse: %v); run the build as root instead",
		strings.Join(mappedProblems, "; "), fuseErr)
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
func Run(ctx context.Context, iso Isolation, o Options, log io.Writer) error {
	if !filepath.IsAbs(o.Work) || !filepath.IsAbs(o.Output) {
		return errors.New("backend: work and output paths must be absolute")
	}
	o.VirtualOwnership = iso.virtualOwnership
	return runHelper(ctx, iso, "build", o.Work, o, log)
}

// runHelper writes options as JSON into work and runs the helper command
// with it, waiting for it to finish.
func runHelper(ctx context.Context, iso Isolation, command, work string, options any, log io.Writer) error {
	b, err := json.Marshal(options)
	if err != nil {
		return err
	}
	optionsPath := filepath.Join(work, "backend-options.json")
	if err := os.WriteFile(optionsPath, b, 0o600); err != nil {
		return err
	}
	cmd, alive, err := startHelper(iso, []string{command, optionsPath}, log)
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
	// A session of its own: build code gets no controlling terminal through
	// which to type into the user's.
	attr := &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS | syscall.CLONE_NEWPID, Setsid: true}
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
	// A pipe, not the terminal itself, so build code cannot type into it.
	out := struct{ io.Writer }{stderr}
	cmd.Stdout, cmd.Stderr = out, out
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
	if iso.virtualOwnership {
		maps := []struct {
			name, value string
		}{
			{"uid_map", "0 " + strconv.Itoa(iso.uid) + " 1\n"},
			{"setgroups", "deny\n"},
			{"gid_map", "0 " + strconv.Itoa(iso.gid) + " 1\n"},
		}
		for _, m := range maps {
			if err := os.WriteFile(filepath.Join("/proc", pid, m.name), []byte(m.value), 0o600); err != nil {
				return fail(cmd, fmt.Errorf("write %s: %w", m.name, err))
			}
		}
	} else {
		maps := [][]string{
			{"newuidmap", pid, "0", strconv.Itoa(iso.uid), "1", "1", strconv.Itoa(iso.subUID), strconv.Itoa(guestIDs - 1)},
			{"newgidmap", pid, "0", strconv.Itoa(iso.gid), "1", "1", strconv.Itoa(iso.subGID), strconv.Itoa(guestIDs - 1)},
		}
		for _, m := range maps {
			if out, err := exec.Command(lookPath(m[0]), m[1:]...).CombinedOutput(); err != nil {
				return fail(cmd, fmt.Errorf("%s: %v: %s", m[0], err, strings.TrimSpace(string(out))))
			}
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
		case <-done: //nolint:errcheck // stopped by the signal; ctx.Err says why
			return ctx.Err()
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-done //nolint:errcheck // killed
			return fmt.Errorf("backend did not stop after cancellation: %w", ctx.Err())
		}
	}
}
