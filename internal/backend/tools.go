package backend

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// systemPath is searched before the invoking PATH for every host command the
// backend runs, so the usual system tools win over anything earlier in PATH.
const systemPath = "/usr/sbin:/usr/bin:/sbin:/bin"

// Tools are the host commands an image build needs.
var Tools = []string{"qemu-img", "sfdisk", "mkfs.ext4", "mkfs.fat", "mcopy"}

// CheckTools reports host commands the backend cannot find.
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
	return nil
}

// searchPath is the PATH the backend uses: the system directories, then the
// invoking PATH (where, for example, NixOS keeps its tools).
func searchPath() string {
	if p := os.Getenv("PATH"); p != "" {
		return systemPath + ":" + p
	}
	return systemPath
}

// LookPath finds a host command the way the backend does; "" if absent.
func LookPath(name string) string { return lookPath(name) }

func lookPath(name string) string {
	for _, dir := range filepath.SplitList(searchPath()) {
		if dir == "" {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path
		}
	}
	return ""
}
