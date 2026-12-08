package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/defrostediceman/crampon/internal/backend"
)

// testContainer loads an OCI image into Podman or Docker and runs it. With
// Expect, the image's own command runs and its output must match; otherwise a
// shell prints the Alpine release.
func testContainer(ctx context.Context, t *TestTarget, o backend.TestOptions, stderr io.Writer) error {
	if o.CIDATA != "" {
		return errors.New("a NoCloud seed is not used by an OCI image")
	}
	var expect *regexp.Regexp
	if o.Expect != "" {
		var err error
		if expect, err = regexp.Compile(o.Expect); err != nil {
			return fmt.Errorf("--expect: %w", err)
		}
	}
	runtime, err := containerRuntime()
	if err != nil {
		return err
	}
	if sum, err := sha256File(t.Image); err != nil {
		return err
	} else if sum != t.SHA256 {
		return fmt.Errorf("%s does not match its manifest's checksum", t.Image)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(o.Timeout)*time.Second)
	defer cancel()
	before, err := exec.CommandContext(ctx, runtime, "images", "--format", "{{.Repository}}:{{.Tag}}").Output()
	if err != nil {
		return fmt.Errorf("%s images: %w", runtime, err)
	}
	out, err := exec.CommandContext(ctx, runtime, "load", "-i", t.Image).Output()
	if err != nil {
		return fmt.Errorf("%s load: %w", runtime, err)
	}
	ref := loadedRef(string(out))
	if ref == "" {
		return fmt.Errorf("%s load named no image", runtime)
	}
	name := fmt.Sprintf("crampon-test-%d", os.Getpid())
	defer func() {
		_ = exec.Command(runtime, "rm", "-f", name).Run()
		if !slices.Contains(strings.Fields(string(before)), ref) {
			_ = exec.Command(runtime, "rmi", ref).Run()
		}
	}()
	args := []string{"run", "--rm", "--pull=never", "--network", "none", "--name", name}
	if expect == nil {
		args = append(args, "--entrypoint", "/bin/sh", ref, "-c", "cat /etc/alpine-release")
	} else {
		args = append(args, ref)
	}
	fmt.Fprintf(stderr, "running %s with %s\n", ref, runtime)
	cmd := exec.CommandContext(ctx, runtime, args...)
	cmd.WaitDelay = 10 * time.Second
	out, err = cmd.CombinedOutput()
	fmt.Fprintf(stderr, "%s", out)
	switch {
	case expect == nil && err != nil:
		return fmt.Errorf("the container did not run: %w", err)
	case expect != nil && !expect.Match(out):
		return fmt.Errorf("the container's output does not match %q", o.Expect)
	}
	return nil
}

// containerRuntime is Podman, or Docker where Podman is not installed.
func containerRuntime() (string, error) {
	for _, name := range []string{"podman", "docker"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("testing an OCI image needs podman or docker")
}

// loadedRef is the last image a podman or docker load reported.
func loadedRef(out string) string {
	ref := ""
	for line := range strings.Lines(out) {
		for _, prefix := range []string{"Loaded image: ", "Loaded image(s): ", "Loaded image ID: "} {
			if r, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
				ref = r
			}
		}
	}
	return ref
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
