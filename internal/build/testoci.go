package build

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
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
	ref, err := archiveImageRef(t.Image)
	if err != nil {
		return err
	}
	previous, err := imageID(ctx, runtime, ref)
	if err != nil {
		return fmt.Errorf("inspect existing image %s: %w", ref, err)
	}
	defer func() {
		if err := restoreImage(runtime, ref, previous); err != nil {
			fmt.Fprintf(stderr, "warning: restore local image %s: %v\n", ref, err)
		}
	}()
	out, err := exec.CommandContext(ctx, runtime, "load", "-i", t.Image).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s load: %w: %s", runtime, err, strings.TrimSpace(string(out)))
	}
	if loaded := loadedRef(string(out)); loaded == "" {
		return fmt.Errorf("%s load named no image", runtime)
	}
	name, err := randomContainerName()
	if err != nil {
		return err
	}
	defer func() {
		_ = exec.Command(runtime, "rm", "-f", name).Run()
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
	return containerRunResult(expect, out, err)
}

func containerRunResult(expect *regexp.Regexp, out []byte, err error) error {
	switch {
	case err != nil:
		return fmt.Errorf("the container did not run: %w", err)
	case expect != nil && !expect.Match(out):
		return fmt.Errorf("the container's output does not match %q", expect.String())
	}
	return nil
}

func archiveImageRef(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return "", errors.New("OCI image has no Docker manifest.json")
		}
		if err != nil {
			return "", err
		}
		if hdr.Name != "manifest.json" || hdr.Typeflag != tar.TypeReg {
			continue
		}
		if hdr.Size > 1<<20 {
			return "", errors.New("OCI image manifest.json is too large")
		}
		var manifest []struct {
			RepoTags []string `json:"RepoTags"`
		}
		if err := json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&manifest); err != nil {
			return "", fmt.Errorf("OCI image manifest.json: %w", err)
		}
		if len(manifest) != 1 || len(manifest[0].RepoTags) != 1 || manifest[0].RepoTags[0] == "" {
			return "", errors.New("OCI image must name exactly one image reference")
		}
		return manifest[0].RepoTags[0], nil
	}
}

func randomContainerName() (string, error) {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("make container name: %w", err)
	}
	return "crampon-test-" + hex.EncodeToString(value[:]), nil
}

func imageID(ctx context.Context, runtime, ref string) (string, error) {
	out, err := exec.CommandContext(ctx, runtime, "images", "--quiet", "--no-trunc", ref).Output()
	if err != nil {
		return "", err
	}
	ids := strings.Fields(string(out))
	if len(ids) > 1 {
		return "", fmt.Errorf("%s names more than one image", ref)
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

func restoreImage(runtime, ref, previous string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	current, err := imageID(ctx, runtime, ref)
	if err != nil {
		return err
	}
	if current == previous {
		return nil
	}
	var removeErr error
	if current != "" {
		removeErr = exec.CommandContext(ctx, runtime, "rmi", ref).Run()
	}
	if previous == "" {
		return removeErr
	}
	if out, err := exec.CommandContext(ctx, runtime, "tag", previous, ref).CombinedOutput(); err != nil {
		return errors.Join(removeErr, fmt.Errorf("tag %s: %w: %s", previous, err, strings.TrimSpace(string(out))))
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
