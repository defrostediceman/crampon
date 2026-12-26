// Package alpine resolves build-time Alpine release selectors.
package alpine

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Resolution struct {
	Requested      string    `json:"requested"`
	Branch         string    `json:"branch"`
	Version        string    `json:"version,omitempty"`
	MetadataURL    string    `json:"metadata_url,omitempty"`
	MetadataSHA256 string    `json:"metadata_sha256,omitempty"`
	ResolvedAt     time.Time `json:"resolved_at"`
}

var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

const (
	minimumLatestStableMajor = 3
	minimumLatestStableMinor = 25
)

// HTTPClient fetches release metadata and apk.static: it refuses to be
// redirected from HTTPS.
var HTTPClient = &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return errors.New("refusing HTTPS downgrade")
	}
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	return nil
}}

func Resolve(ctx context.Context, mirror, selector, arch string) (Resolution, error) {
	now := time.Now().UTC()
	if selector != "latest-stable" {
		return Resolution{Requested: selector, Branch: selector, ResolvedAt: now}, nil
	}
	metadataURL := strings.TrimSuffix(mirror, "/") + "/latest-stable/releases/" + arch + "/latest-releases.yaml"
	u, err := url.Parse(metadataURL)
	if err != nil || u.Scheme != "https" {
		return Resolution{}, errors.New("latest-stable metadata URL is not HTTPS")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
	if err != nil {
		return Resolution{}, err
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return Resolution{}, fmt.Errorf("fetch latest-stable metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Resolution{}, fmt.Errorf("fetch latest-stable metadata: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Resolution{}, err
	}
	branch, version, found := parseMetadata(body, arch)
	if !found {
		return Resolution{}, errors.New("latest-stable metadata has no matching minirootfs release")
	}
	if !supportedLatestStable(branch) {
		return Resolution{}, fmt.Errorf("latest-stable resolved to %s, older than the trusted minimum v%d.%d; select that branch explicitly if intended", branch, minimumLatestStableMajor, minimumLatestStableMinor)
	}
	sum := sha256.Sum256(body)
	return Resolution{Requested: selector, Branch: branch, Version: version, MetadataURL: metadataURL, MetadataSHA256: hex.EncodeToString(sum[:]), ResolvedAt: now}, nil
}

func supportedLatestStable(branch string) bool {
	return branch != "edge" && AtLeast(branch, minimumLatestStableMajor, minimumLatestStableMinor)
}

// AtLeast reports whether branch is edge, or a stable branch no older than
// vwantMajor.wantMinor.
func AtLeast(branch string, wantMajor, wantMinor int) bool {
	if branch == "edge" {
		return true
	}
	var major, minor int
	if _, err := fmt.Sscanf(branch, "v%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > wantMajor || major == wantMajor && minor >= wantMinor
}

func parseMetadata(body []byte, arch string) (string, string, bool) {
	var item map[string]string
	flush := func() (string, string, bool) {
		if item["flavor"] == "alpine-minirootfs" && item["arch"] == arch && releaseVersion.MatchString(item["version"]) {
			parts := strings.Split(item["version"], ".")
			branch := "v" + parts[0] + "." + parts[1]
			if item["branch"] != "" && item["branch"] != branch {
				return "", "", false
			}
			return branch, item["version"], true
		}
		return "", "", false
	}
	s := bufio.NewScanner(strings.NewReader(string(body)))
	item = map[string]string{}
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if strings.HasPrefix(line, "-") {
			if b, v, ok := flush(); ok {
				return b, v, true
			}
			item = map[string]string{}
			line = strings.TrimSpace(strings.TrimPrefix(line, "-"))
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		item[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), "'\"")
	}
	return flush()
}
