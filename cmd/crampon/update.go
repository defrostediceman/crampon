package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const repository = "defrostediceman/crampon"
const releaseWorkflow = "defrostediceman/crampon/.github/workflows/release.yaml"

type updateOptions struct {
	Executable string
	Arch       string
	Version    string
	Latest     func() (string, error)
	Download   func(tag, dir, asset string) error
	Attest     func(tag, path string) error
	Install    func(destination, source string) error
}

func update(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: crampon update")
		return 2
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		fmt.Fprintf(stderr, "update: unsupported platform %s/%s\n", runtime.GOOS, runtime.GOARCH)
		return 2
	}
	if _, err := exec.LookPath("gh"); err != nil {
		fmt.Fprintln(stderr, "update: GitHub CLI (gh) is required")
		return 2
	}
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "update: find this executable: %v\n", err)
		return 1
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		fmt.Fprintf(stderr, "update: resolve this executable: %v\n", err)
		return 1
	}
	run := func(output io.Writer, args ...string) ([]byte, error) {
		cmd := exec.Command("gh", args...)
		cmd.Stdout = output
		cmd.Stderr = stderr
		if output == nil {
			return cmd.Output()
		}
		return nil, cmd.Run()
	}
	o := updateOptions{
		Executable: executable,
		Arch:       runtime.GOARCH,
		Version:    version,
		Latest: func() (string, error) {
			out, e := run(nil, "release", "view", "--repo", repository, "--json", "tagName", "--jq", ".tagName")
			return strings.TrimSpace(string(out)), e
		},
		Download: func(tag, dir, asset string) error {
			_, e := run(stderr, "release", "download", tag, "--repo", repository, "--dir", dir, "--pattern", asset, "--pattern", "checksums.txt")
			return e
		},
		Attest: func(tag, path string) error {
			_, e := run(stdout, "attestation", "verify", path, "--repo", repository,
				"--signer-workflow", releaseWorkflow, "--source-ref", "refs/tags/"+tag)
			return e
		},
		Install: func(destination, source string) error {
			e := replaceExecutable(destination, source)
			if !errors.Is(e, os.ErrPermission) {
				return e
			}
			info, statErr := os.Stat(destination)
			if statErr != nil {
				return statErr
			}
			cmd := exec.Command("sudo", "install", "-m", fmt.Sprintf("%04o", info.Mode().Perm()), source, destination)
			cmd.Stdout = stdout
			cmd.Stderr = stderr
			return cmd.Run()
		},
	}
	tag, changed, err := updateBinary(o)
	if err != nil {
		fmt.Fprintf(stderr, "update: %v\n", err)
		return 1
	}
	if !changed {
		fmt.Fprintf(stdout, "crampon %s is already current\n", tag)
		return 0
	}
	fmt.Fprintf(stdout, "updated crampon from %s to %s\n", version, tag)
	return 0
}

func updateBinary(o updateOptions) (string, bool, error) {
	tag, err := o.Latest()
	if err != nil {
		return "", false, fmt.Errorf("find latest release with gh: %w", err)
	}
	if tag == "" {
		return "", false, errors.New("GitHub returned an empty latest release tag")
	}
	if o.Version == tag {
		return tag, false, nil
	}
	asset := "crampon-linux-" + o.Arch
	dir, err := os.MkdirTemp("", "crampon-update-")
	if err != nil {
		return tag, false, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := o.Download(tag, dir, asset); err != nil {
		return tag, false, fmt.Errorf("download %s with gh: %w", tag, err)
	}
	path := filepath.Join(dir, asset)
	if err := verifyChecksum(path, filepath.Join(dir, "checksums.txt"), asset); err != nil {
		return tag, false, err
	}
	if err := o.Attest(tag, path); err != nil {
		return tag, false, fmt.Errorf("verify build provenance with gh: %w", err)
	}
	install := o.Install
	if install == nil {
		install = replaceExecutable
	}
	if err := install(o.Executable, path); err != nil {
		return tag, false, fmt.Errorf("install %s over %s: %w", tag, o.Executable, err)
	}
	return tag, true, nil
}

func verifyChecksum(path, checksums, name string) error {
	f, err := os.Open(checksums)
	if err != nil {
		return fmt.Errorf("open checksums: %w", err)
	}
	defer f.Close()
	var want string
	s := bufio.NewScanner(f)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			want = fields[0]
			break
		}
	}
	if err := s.Err(); err != nil {
		return fmt.Errorf("read checksums: %w", err)
	}
	if len(want) != sha256.Size*2 {
		return fmt.Errorf("checksums.txt has no SHA-256 for %s", name)
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	h := sha256.New()
	if _, err := io.Copy(h, in); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != strings.ToLower(want) {
		return fmt.Errorf("checksum mismatch for %s", name)
	}
	return nil
}

func replaceExecutable(destination, source string) error {
	info, err := os.Stat(destination)
	if err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(destination), ".crampon-update-")
	if err != nil {
		return err
	}
	tmp := out.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err := out.Chmod(info.Mode().Perm()); err != nil {
		out.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, destination)
}
