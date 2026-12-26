// Package preflight checks host requirements without mutating the build host.
package preflight

import (
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/defrostediceman/crampon/internal/backend"
	"github.com/defrostediceman/crampon/internal/config"
)

// Check reports every unmet host requirement for building cfg.
func Check(cfg *config.Config) error {
	var errs []error
	if runtime.GOOS != "linux" {
		errs = append(errs, fmt.Errorf("requires Linux; host is %s", runtime.GOOS))
	} else if err := backend.CheckArch(cfg.Image.Arch); err != nil {
		errs = append(errs, err)
	}
	if _, err := backend.Detect(); err != nil {
		errs = append(errs, err)
	}
	if _, err := os.Stat(cfg.Image.OutputDir); err == nil {
		errs = append(errs, fmt.Errorf("%s already exists: remove it, or set another image.output_dir", cfg.Image.OutputDir))
	} else if !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("inspect output directory: %w", err))
	}
	return errors.Join(errs...)
}
