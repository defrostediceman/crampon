package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

const repository = "defrostediceman/crampon"

// releaseWorkflows are the workflows whose signatures a release may carry: this
// repository's own, and the one its releases are moving to, which signs for
// every repository that calls it.
var releaseWorkflows = []string{
	"https://github.com/defrostediceman/crampon/.github/workflows/release-trusted.yaml@refs/heads/main",
	"https://github.com/defrostediceman/actions/.github/workflows/release.yaml@refs/heads/main",
}

// sysextRelease is the file by which a crampon sysext image is known (just
// sysext).
const sysextRelease = "/usr/lib/extension-release.d/extension-release.crampon"

var httpClient = &http.Client{Timeout: 5 * time.Minute}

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
	if _, code, ok := parseCommand(newFlags("update", "", stderr), args, 0, stdout); !ok {
		return code
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		fmt.Fprintf(stderr, "update: unsupported platform %s/%s\n", runtime.GOOS, runtime.GOARCH)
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
	// A sysext image is read-only, and replaced as a whole. It is looked for
	// first: it hides an RPM's binary.
	if _, err := os.Stat(sysextRelease); err == nil && executable == "/usr/bin/crampon" {
		fmt.Fprintf(stderr, "update: %s is in a systemd-sysext image: install the newer image instead\n", executable)
		return 1
	}
	// An RPM's files belong to the package manager.
	if exec.Command("rpm", "-qf", "--quiet", executable).Run() == nil {
		fmt.Fprintf(stderr, "update: %s was installed from an RPM: install the newer RPM instead\n", executable)
		return 1
	}
	o := updateOptions{
		Executable: executable,
		Arch:       runtime.GOARCH,
		Version:    version,
		Latest:     func() (string, error) { return latestRelease(strings.Contains(version, "-")) },
		Download: func(tag, dir, asset string) error {
			for _, name := range []string{asset, asset + ".sigstore.json", "checksums.txt"} {
				if err := download("https://github.com/"+repository+"/releases/download/"+tag+"/"+name, filepath.Join(dir, name)); err != nil {
					return err
				}
			}
			return nil
		},
		Attest: verifySignature,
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
		fmt.Fprintf(stdout, "crampon %s is already current (latest release %s)\n", version, tag)
		return 0
	}
	fmt.Fprintf(stdout, "updated crampon from %s to %s\n", version, tag)
	return 0
}

func updateBinary(o updateOptions) (string, bool, error) {
	if !isRelease(o.Version) {
		return "", false, fmt.Errorf("%s is built from source, not a release: rebuild it to update", o.Version)
	}
	tag, err := o.Latest()
	if err != nil {
		return "", false, err
	}
	if !releaseTag(tag) {
		return "", false, fmt.Errorf("GitHub returned an invalid release tag %q", tag)
	}
	if semver.Compare(tag, o.Version) <= 0 {
		return tag, false, nil
	}
	asset := "crampon-linux-" + o.Arch
	dir, err := os.MkdirTemp("", "crampon-update-")
	if err != nil {
		return tag, false, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := o.Download(tag, dir, asset); err != nil {
		return tag, false, fmt.Errorf("download %s: %w", tag, err)
	}
	path := filepath.Join(dir, asset)
	if err := verifyChecksum(path, filepath.Join(dir, "checksums.txt"), asset); err != nil {
		return tag, false, err
	}
	if err := o.Attest(tag, path); err != nil {
		return tag, false, fmt.Errorf("verify the signature of %s: %w", tag, err)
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

// latestRelease returns the newest final release, or with pre, the highest
// release of either kind among the most recent ones.
func latestRelease(pre bool) (string, error) {
	url := "https://api.github.com/repos/" + repository + "/releases/latest"
	if pre {
		url = "https://api.github.com/repos/" + repository + "/releases?per_page=30"
	}
	resp, err := get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && !pre {
		return "", errors.New("no final release is published yet, and a final build updates only to final releases; install a pre-release by hand (see docs/installation.md)")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("find the latest release: %s", resp.Status)
	}
	type release struct {
		Tag   string `json:"tag_name"`
		Draft bool   `json:"draft"`
	}
	var releases []release
	dec := json.NewDecoder(io.LimitReader(resp.Body, 4<<20))
	if pre {
		err = dec.Decode(&releases)
	} else {
		releases = make([]release, 1)
		err = dec.Decode(&releases[0])
	}
	if err != nil {
		return "", fmt.Errorf("find the latest release: %w", err)
	}
	best := ""
	for _, r := range releases {
		if !r.Draft && releaseTag(r.Tag) && (best == "" || semver.Compare(r.Tag, best) > 0) {
			best = r.Tag
		}
	}
	if best == "" {
		return "", errors.New("no releases found")
	}
	return best, nil
}

func get(url string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "crampon/"+version)
	return httpClient.Do(req)
}

func download(url, path string) error {
	resp, err := get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(resp.Body, 256<<20)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// verifySignature checks the Sigstore bundle published next to the binary:
// signed by a release workflow for this repository and exactly this tag, and
// recorded in the transparency log.
func verifySignature(tag, path string) error {
	trusted, err := root.FetchTrustedRoot()
	if err != nil {
		return fmt.Errorf("fetch the Sigstore trusted root: %w", err)
	}
	b, err := bundle.LoadJSONFromPath(path + ".sigstore.json")
	if err != nil {
		return err
	}
	v, err := verify.NewVerifier(trusted, verify.WithSignedCertificateTimestamps(1), verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return err
	}
	ids, err := releaseIdentities(tag)
	if err != nil {
		return err
	}
	// any one of them is enough
	var policy []verify.PolicyOption
	for _, id := range ids {
		policy = append(policy, verify.WithCertificateIdentity(id))
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = v.Verify(b, verify.NewPolicy(verify.WithArtifact(f), policy...))
	return err
}

// releaseIdentities are the identities that may sign the release of tag. Each
// names this repository as well as the workflow: a shared workflow's signature
// alone could be of another repository's release with the same tag.
func releaseIdentities(tag string) (verify.CertificateIdentities, error) {
	issuer, err := verify.NewIssuerMatcher("https://token.actions.githubusercontent.com", "")
	if err != nil {
		return nil, err
	}
	var ids verify.CertificateIdentities
	for _, workflow := range releaseWorkflows {
		san, err := verify.NewSANMatcher(workflow, "")
		if err != nil {
			return nil, err
		}
		id, err := verify.NewCertificateIdentity(san, issuer, certificate.Extensions{
			SourceRepositoryURI: "https://github.com/" + repository,
			SourceRepositoryRef: "refs/tags/" + tag,
		})
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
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
