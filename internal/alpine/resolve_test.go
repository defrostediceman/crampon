package alpine

import "testing"

func TestParseMetadata(t *testing.T) {
	body := []byte(`- title: Mini root filesystem
  desc: Minimal root filesystem
  branch: v3.25
  arch: x86_64
  version: 3.25.0
  flavor: alpine-minirootfs
  file: alpine-minirootfs-3.25.0-x86_64.tar.gz
`)
	b, v, ok := parseMetadata(body, "x86_64")
	if !ok || b != "v3.25" || v != "3.25.0" {
		t.Fatalf("got %q %q %v", b, v, ok)
	}
}

func TestParseMetadataRejectsInconsistentBranch(t *testing.T) {
	body := []byte(`- branch: v3.24
  arch: x86_64
  version: 3.25.0
  flavor: alpine-minirootfs
`)
	if _, _, ok := parseMetadata(body, "x86_64"); ok {
		t.Fatal("accepted inconsistent branch")
	}
}

func TestSupportedLatestStable(t *testing.T) {
	for branch, want := range map[string]bool{
		"v3.24": false,
		"v3.25": true,
		"v3.26": true,
		"v4.0":  true,
		"edge":  false,
	} {
		if got := supportedLatestStable(branch); got != want {
			t.Errorf("supportedLatestStable(%q) = %v, want %v", branch, got, want)
		}
	}
}
