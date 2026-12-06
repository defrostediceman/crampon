package backend

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ContainerOptions describes the OCI image written instead of a disk.
type ContainerOptions struct {
	Name       string   `json:"name"` // repository name; the reference is Name:Tag
	Tag        string   `json:"tag"`
	Cmd        []string `json:"cmd,omitempty"`
	Entrypoint []string `json:"entrypoint,omitempty"`
	Env        []string `json:"env,omitempty"`
	WorkingDir string   `json:"working_dir,omitempty"`
	User       string   `json:"user,omitempty"`
}

// ociPlatforms maps Alpine architectures to OCI platform architecture and
// variant.
var ociPlatforms = map[string][2]string{"x86_64": {"amd64", ""}, "aarch64": {"arm64", "v8"}}

const (
	mediaManifest = "application/vnd.oci.image.manifest.v1+json"
	mediaConfig   = "application/vnd.oci.image.config.v1+json"
	mediaLayer    = "application/vnd.oci.image.layer.v1.tar+gzip"
)

type ociDescriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// blob is a file in the image's blobs/sha256 directory: inline data, or the
// local file at path.
type blob struct {
	data   []byte
	path   string
	digest string // hex SHA-256
	size   int64
}

// writeOCI packs the root file system in dir into an OCI image archive at
// out: an OCI image layout (oci-layout, index.json, blobs) holding one layer,
// plus Docker's manifest.json, which older Docker needs to load it.
func (b *builder) writeOCI(dir, out string) error {
	c := b.o.Container
	platform, ok := ociPlatforms[b.o.Arch]
	if !ok || c == nil {
		return fmt.Errorf("cannot write an OCI image for %s", b.o.Arch)
	}
	layer, diffID, err := b.writeLayer(dir, filepath.Join(b.o.Work, "layer.tar.gz"))
	if err != nil {
		return err
	}
	created := time.Now().UTC()
	config := map[string]any{
		"created":      created,
		"architecture": platform[0],
		"os":           "linux",
		"config": map[string]any{
			"Env":        containerEnv(c.Env),
			"Cmd":        c.Cmd,
			"Entrypoint": c.Entrypoint,
			"WorkingDir": c.WorkingDir,
			"User":       c.User,
		},
		"rootfs":  map[string]any{"type": "layers", "diff_ids": []string{"sha256:" + diffID}},
		"history": []map[string]any{{"created": created, "created_by": "crampon"}},
	}
	if platform[1] != "" {
		config["variant"] = platform[1]
	}
	configBlob, err := jsonBlob(config)
	if err != nil {
		return err
	}
	manifestBlob, err := jsonBlob(map[string]any{
		"schemaVersion": 2,
		"mediaType":     mediaManifest,
		"config":        ociDescriptor{MediaType: mediaConfig, Digest: "sha256:" + configBlob.digest, Size: configBlob.size},
		"layers":        []ociDescriptor{{MediaType: mediaLayer, Digest: "sha256:" + layer.digest, Size: layer.size}},
	})
	if err != nil {
		return err
	}
	ref := c.Name + ":" + c.Tag
	index, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.index.v1+json",
		"manifests": []ociDescriptor{{
			MediaType: mediaManifest, Digest: "sha256:" + manifestBlob.digest, Size: manifestBlob.size,
			// Podman reads ref.name; Docker and containerd read image.name.
			Annotations: map[string]string{"org.opencontainers.image.ref.name": c.Tag, "io.containerd.image.name": "docker.io/library/" + ref},
		}},
	})
	if err != nil {
		return err
	}
	docker, err := json.Marshal([]map[string]any{{
		"Config":   "blobs/sha256/" + configBlob.digest,
		"RepoTags": []string{ref},
		"Layers":   []string{"blobs/sha256/" + layer.digest},
	}})
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(layer.path) }()
	return writeArchive(out, []archiveEntry{
		{name: "oci-layout", data: []byte(`{"imageLayoutVersion":"1.0.0"}`)},
		{name: "index.json", data: index},
		{name: "manifest.json", data: docker},
		{name: "blobs/sha256/" + configBlob.digest, data: configBlob.data},
		{name: "blobs/sha256/" + manifestBlob.digest, data: manifestBlob.data},
		{name: "blobs/sha256/" + layer.digest, file: layer.path},
	})
}

// containerEnv is the image's environment: a default PATH, unless env sets
// one, then env.
func containerEnv(env []string) []string {
	for _, e := range env {
		if strings.HasPrefix(e, "PATH=") {
			return env
		}
	}
	return append([]string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}, env...)
}

// jsonBlob encodes v as a blob.
func jsonBlob(v any) (*blob, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	return &blob{data: data, digest: hex.EncodeToString(sum[:]), size: int64(len(data))}, nil
}

// writeLayer writes dir as a gzipped tar layer and returns it with its
// diff ID, the digest of the uncompressed tar. Run in the helper, owners are
// the guest's own IDs even in a rootless build.
func (b *builder) writeLayer(dir, path string) (*blob, string, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	compressed := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(f, compressed))
	uncompressed := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(gz, uncompressed))
	if err := walkLayer(b, dir, tw, int64(b.o.Size)); err != nil {
		return nil, "", err
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return nil, "", err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	return &blob{path: path, digest: sum(compressed), size: info.Size()}, sum(uncompressed), f.Close()
}

func sum(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// walkLayer adds every entry beneath dir to tw in lexical order, keeping
// owners, modes, hard links, device nodes and extended attributes (such as
// file capabilities). Sockets are left out, as other image builders do. The
// files' total size may not exceed limit (image.size), so a huge sparse file
// fails the build rather than filling the disk.
func walkLayer(b *builder, dir string, tw *tar.Writer, limit int64) error {
	links := map[[2]uint64]string{}
	var total int64
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := b.ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSocket != 0 {
			return nil
		}
		// Runtimes read .wh. names as deletions in a lower layer.
		if strings.HasPrefix(d.Name(), ".wh.") {
			return fmt.Errorf("%s: a file named .wh.* would be read as a layer whiteout", rel)
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%s: no file status", rel)
		}
		target := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			if target, err = os.Readlink(p); err != nil {
				return err
			}
		}
		hdr, err := tar.FileInfoHeader(info, target)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			hdr.Name += "/"
		}
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = int(st.Uid), int(st.Gid), "", ""
		// Whole seconds: sub-second times would add a PAX record to every entry.
		hdr.ModTime, hdr.AccessTime, hdr.ChangeTime = hdr.ModTime.Truncate(time.Second), time.Time{}, time.Time{}
		hdr.Format = tar.FormatPAX
		if info.Mode()&(fs.ModeDevice|fs.ModeCharDevice) != 0 {
			hdr.Devmajor, hdr.Devminor = int64(unix.Major(st.Rdev)), int64(unix.Minor(st.Rdev))
		}
		if info.Mode().IsRegular() && st.Nlink > 1 {
			key := [2]uint64{st.Dev, st.Ino}
			if first, seen := links[key]; seen {
				hdr.Typeflag, hdr.Linkname, hdr.Size = tar.TypeLink, first, 0
			} else {
				links[key] = hdr.Name
			}
		}
		if err := addXattrs(p, hdr); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil
		}
		if total += hdr.Size; total > limit {
			return fmt.Errorf("the root file system exceeds image.size (%d bytes) at %s", limit, rel)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, ctxReader{b.ctx, f})
		return errors.Join(err, f.Close())
	})
}

// ctxReader stops reading once ctx is done, so cancelling a build does not
// wait for a large file to be copied.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// addXattrs records the entry's extended attributes as PAX records.
func addXattrs(p string, hdr *tar.Header) error {
	size, err := unix.Llistxattr(p, nil)
	if err != nil || size == 0 {
		if errors.Is(err, unix.ENOTSUP) {
			return nil
		}
		return err
	}
	buf := make([]byte, size)
	if size, err = unix.Llistxattr(p, buf); err != nil {
		return err
	}
	for _, name := range strings.Split(strings.TrimRight(string(buf[:size]), "\x00"), "\x00") {
		// security.selinux labels are the host's, not the guest's.
		if name == "" || name == "security.selinux" {
			continue
		}
		if strings.Contains(name, "=") {
			return fmt.Errorf("extended attribute %q cannot be stored in an image layer", name)
		}
		vsize, err := unix.Lgetxattr(p, name, nil)
		if err != nil {
			return err
		}
		value := make([]byte, vsize)
		if vsize, err = unix.Lgetxattr(p, name, value); err != nil {
			return err
		}
		if hdr.PAXRecords == nil {
			hdr.PAXRecords = map[string]string{}
		}
		hdr.PAXRecords["SCHILY.xattr."+name] = string(value[:vsize])
	}
	return nil
}

// archiveEntry is a file in the image archive: inline data or a local file.
type archiveEntry struct {
	name string
	data []byte
	file string
}

// write adds the entry to tw.
func (e archiveEntry) write(tw *tar.Writer, now time.Time) error {
	var r io.Reader = bytes.NewReader(e.data)
	size := int64(len(e.data))
	if e.file != "" {
		in, err := os.Open(e.file)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		r, size = in, info.Size()
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: 0o644, Size: size, ModTime: now}); err != nil {
		return err
	}
	_, err := io.Copy(tw, r)
	return err
}

// writeArchive writes the image archive: the blobs directories, then entries.
func writeArchive(out string, entries []archiveEntry) error {
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	now := time.Now().UTC()
	for _, d := range []string{"blobs/", "blobs/sha256/"} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: d, Mode: 0o755, ModTime: now}); err != nil {
			return err
		}
	}
	for _, e := range entries {
		if err := e.write(tw, now); err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), f.Close())
}
