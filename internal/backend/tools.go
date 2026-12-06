package backend

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// hostPath is the PATH of every host command the backend runs.
const hostPath = "/usr/sbin:/usr/bin:/sbin:/bin"

// Tools are the host commands an image build needs.
var Tools = []string{"qemu-img", "sfdisk", "mkfs.ext4", "mkfs.fat", "mcopy"}

var mke2fsVersion = regexp.MustCompile(`mke2fs (\d+)\.(\d+)`)

// CheckTools reports missing host commands, looked up on the PATH the
// backend uses, and an mkfs.ext4 too old to build from a directory (-d needs
// e2fsprogs 1.43).
func CheckTools() error {
	var missing []string
	for _, t := range Tools {
		if lookPath(t) == "" {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing host utilities: %s", strings.Join(missing, ", "))
	}
	out, _ := exec.Command(lookPath("mkfs.ext4"), "-V").CombinedOutput()
	m := mke2fsVersion.FindSubmatch(out)
	if m == nil {
		return fmt.Errorf("cannot determine the mkfs.ext4 version")
	}
	major, _ := strconv.Atoi(string(m[1]))
	minor, _ := strconv.Atoi(string(m[2]))
	if major < 1 || (major == 1 && minor < 43) {
		return fmt.Errorf("mkfs.ext4 %d.%d is too old; e2fsprogs 1.43 or later is required", major, minor)
	}
	return nil
}

func lookPath(name string) string {
	for _, dir := range filepath.SplitList(hostPath) {
		p := filepath.Join(dir, name)
		if path, err := exec.LookPath(p); err == nil {
			return path
		}
	}
	return ""
}
