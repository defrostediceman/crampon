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
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		errs = append(errs, fmt.Errorf("requires native Linux x86_64; host is %s/%s", runtime.GOOS, runtime.GOARCH))
	}
	if _, err := backend.Detect(); err != nil {
		errs = append(errs, err)
	}
	if err := backend.CheckTools(); err != nil {
		errs = append(errs, err)
	}
	if _, err := os.Stat(cfg.Image.OutputDir); err == nil {
		errs = append(errs, fmt.Errorf("output directory already exists: %s", cfg.Image.OutputDir))
	} else if !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("inspect output directory: %w", err))
	}
	return errors.Join(errs...)
}
