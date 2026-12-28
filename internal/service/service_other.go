//go:build !darwin

package service

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mupt-ai/dari-link/internal/state"
)

// launch starts dlink in the background until this computer restarts.
func launch(ctx context.Context, s state.State, executable, logPath string) error {
	if err := halt(ctx, s); err != nil {
		return err
	}
	return spawn(executable, logPath)
}

// Stop ends the background dlink.
func Stop(ctx context.Context, s state.State) error { return halt(ctx, s) }

// Relaunch is for a dlink that exits because its program was replaced: it
// starts the new one, which waits for the port.
func Relaunch() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	return spawn(executable, filepath.Join(dir, "dlink.log"))
}
