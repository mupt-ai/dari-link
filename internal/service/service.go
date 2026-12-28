// Package service keeps `dlink run` going in the background.
package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mupt-ai/dari-link/internal/state"
)

// Port is where a running dlink listens, on loopback only: DLINK_PORT, else 7341.
func Port() string {
	if port := strings.TrimSpace(os.Getenv("DLINK_PORT")); port != "" {
		return port
	}
	return "7341"
}

func URL() string { return "http://127.0.0.1:" + Port() }

// Status is what a running dlink says of its connection.
type Status struct {
	// Relay is "connected", "connecting", or "refused": the relay ended the
	// connection for good, as this computer was removed from Dari Link.
	Relay   string  `json:"relay"`
	Serving Serving `json:"serving"`
}

type Serving struct {
	Active int        `json:"active"`
	LastAt *time.Time `json:"last_at,omitempty"`
}

func ask(ctx context.Context, s state.State, method, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, URL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.Key)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("port %s answered HTTP %d", Port(), response.StatusCode)
	}
	return json.NewDecoder(response.Body).Decode(out)
}

// Read is the running dlink's status, an error when none runs.
func Read(ctx context.Context, s state.State) (Status, error) {
	var status Status
	return status, errors.Join(ask(ctx, s, http.MethodGet, "/v1/status", &status))
}

// Start runs this dlink in the background in place of one already running, and
// waits until it answers.
func Start(ctx context.Context, s state.State) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := state.Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(dir, "dlink.log")
	if err := launch(ctx, s, executable, logPath); err != nil {
		return err
	}
	// The first run may download the dari gateway, which it does while answering.
	for range 100 {
		if _, err := Read(ctx, s); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("dlink did not start; see %s", logPath)
}

// halt asks a running dlink to stop, and waits until it has.
func halt(ctx context.Context, s state.State) error {
	var stopping struct{}
	if ask(ctx, s, http.MethodPost, "/v1/stop", &stopping) != nil {
		return nil
	}
	for range 200 {
		if _, err := Read(ctx, s); err != nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("dlink is still running")
}

// spawn starts `executable run` detached from this process.
func spawn(executable, logPath string) error {
	if info, err := os.Stat(logPath); err == nil && info.Size() > 5<<20 {
		_ = os.Rename(logPath, logPath+".1")
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(executable, "run")
	cmd.Stdout, cmd.Stderr = log, log
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start dlink: %w", err)
	}
	return cmd.Process.Release()
}

func trimmed(out []byte) string { return string(bytes.TrimSpace(out)) }
