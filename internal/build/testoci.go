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
	"path/filepath"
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
	// The test loads a copy of the image under a name of its own, so that it
	// neither moves the image's own tag nor runs another test's image. The
	// copy goes where the VM tests work, not a /tmp that may be in memory.
	name, err := randomContainerName()
	if err != nil {
		return err
	}
	ref := name + ":test"
	tmp, err := os.MkdirTemp(testWorkParent(), "crampon-test-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	archive := filepath.Join(tmp, "image.tar")
	if sum, err := renameArchive(t.Image, archive, ref); err != nil {
		return err
	} else if sum != t.SHA256 {
		return fmt.Errorf("%s does not match its manifest's checksum", t.Image)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(o.Timeout)*time.Second)
	defer cancel()
	// Registered first: a load that fails part way may still leave the image.
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if images, err := exec.CommandContext(ctx, runtime, "images", "--quiet", ref).Output(); err != nil || len(strings.TrimSpace(string(images))) == 0 {
			return
		}
		if out, err := exec.CommandContext(ctx, runtime, "rmi", ref).CombinedOutput(); err != nil {
			fmt.Fprintf(stderr, "warning: remove test image %s: %v: %s\n", ref, err, strings.TrimSpace(string(out)))
		}
	}()
	out, err := exec.CommandContext(ctx, runtime, "load", "-i", archive).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s load: %w: %s", runtime, err, strings.TrimSpace(string(out)))
	}
	if loaded := loadedRef(string(out)); loaded != ref && !strings.HasSuffix(loaded, "/"+ref) {
		return fmt.Errorf("%s loaded the image as %q, not %s", runtime, loaded, ref)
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

// renameArchive copies the OCI image archive src to dst with ref, a
// name:tag, as the one name each runtime reads: Docker's manifest.json, and
// the index's annotations for Podman, Docker and containerd. It returns the
// SHA-256 of src as it read it, so the copy is of the file that was checked.
func renameArchive(src, dst, ref string) (string, error) {
	name, tag, ok := strings.Cut(ref, ":")
	if !ok {
		return "", fmt.Errorf("image reference %q has no tag", ref)
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer out.Close()
	h := sha256.New()
	read := io.TeeReader(in, h)
	tr, tw := tar.NewReader(read), tar.NewWriter(out)
	renamed := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if (hdr.Name != "manifest.json" && hdr.Name != "index.json") || hdr.Typeflag != tar.TypeReg {
			if err := tw.WriteHeader(hdr); err != nil {
				return "", err
			}
			if _, err := io.Copy(tw, tr); err != nil {
				return "", err
			}
			continue
		}
		if hdr.Size > 1<<20 {
			return "", fmt.Errorf("OCI image %s is too large", hdr.Name)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return "", err
		}
		if data, err = renameJSON(hdr.Name, data, name, tag); err != nil {
			return "", fmt.Errorf("OCI image %s: %w", hdr.Name, err)
		}
		renamed[hdr.Name] = true
		hdr.Size = int64(len(data))
		if err := tw.WriteHeader(hdr); err != nil {
			return "", err
		}
		if _, err := tw.Write(data); err != nil {
			return "", err
		}
	}
	if !renamed["manifest.json"] {
		return "", errors.New("OCI image has no Docker manifest.json")
	}
	// the end of the archive after its last entry, so the checksum is the whole file's
	if _, err := io.Copy(io.Discard, read); err != nil {
		return "", err
	}
	if err := errors.Join(tw.Close(), out.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// renameJSON names the one image of an archive's manifest.json or index.json
// name:tag, keeping every other field.
func renameJSON(file string, data []byte, name, tag string) ([]byte, error) {
	if file == "manifest.json" {
		var m []map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, err
		}
		if len(m) != 1 {
			return nil, errors.New("must describe exactly one image")
		}
		m[0]["RepoTags"] = []string{name + ":" + tag}
		return json.Marshal(m)
	}
	var index map[string]any
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, err
	}
	manifests, _ := index["manifests"].([]any)
	if len(manifests) != 1 {
		return nil, errors.New("must name exactly one manifest")
	}
	m, ok := manifests[0].(map[string]any)
	if !ok {
		return nil, errors.New("manifest is not an object")
	}
	m["annotations"] = map[string]string{"org.opencontainers.image.ref.name": tag, "io.containerd.image.name": "docker.io/library/" + name + ":" + tag}
	return json.Marshal(index)
}

func randomContainerName() (string, error) {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("make container name: %w", err)
	}
	return "crampon-test-" + hex.EncodeToString(value[:]), nil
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
