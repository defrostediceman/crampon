// Package preflight checks host requirements without mutating the build host.
package preflight

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/defrostediceman/crampon/internal/config"
)

func Check(cfg *config.Config) error {
	var errs []error
	if os.Geteuid() != 0 {
		errs = append(errs, errors.New("build must run as root; invoke it with sudo or an equivalent privilege mechanism"))
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		errs = append(errs, fmt.Errorf("requires native Linux x86_64; host is %s/%s", runtime.GOOS, runtime.GOARCH))
	}
	commands := []string{"sh", "qemu-img", "qemu-nbd", "sfdisk", "mkfs.ext4", "mkfs.fat", "rsync", "mount", "umount", "blkid", "blockdev"}
	var missing []string
	for _, command := range commands {
		if _, err := exec.LookPath(command); err != nil {
			missing = append(missing, command)
		}
	}
	if len(missing) > 0 {
		errs = append(errs, fmt.Errorf("missing host utilities: %s", strings.Join(missing, ", ")))
	}
	if _, err := os.Stat("/sys/module/nbd"); err != nil {
		errs = append(errs, errors.New("nbd kernel module is not loaded"))
	}
	if _, err := os.Stat(cfg.Image.OutputDir); err == nil {
		errs = append(errs, fmt.Errorf("output directory already exists: %s", cfg.Image.OutputDir))
	} else if !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("inspect output directory: %w", err))
	}
	return errors.Join(errs...)
}
