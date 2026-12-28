// Package state is what dlink keeps on this computer: its pairing.
package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// State is this computer's pairing with Dari Link. DeviceToken is empty while
// it is not paired.
type State struct {
	// URL is the Dari service it paired with, and RelayURL where it connects.
	URL         string `json:"url,omitempty"`
	RelayURL    string `json:"relay_url,omitempty"`
	DeviceToken string `json:"device_token,omitempty"`
	UserEmail   string `json:"user_email,omitempty"`
	// DeviceID is the id of this computer's dari gateway, which it paired as.
	DeviceID   string `json:"device_id,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	Paused     bool   `json:"paused,omitempty"`
	// Key is what dlink's own commands show the running dlink.
	Key string `json:"key,omitempty"`
}

func (s State) Paired() bool { return s.DeviceToken != "" }

// Dir is dlink's directory: DLINK_CONFIG_DIR, else dari-link in the user's
// configuration directory.
func Dir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("DLINK_CONFIG_DIR")); dir != "" {
		return dir, nil
	}
	for _, name := range []string{"XDG_CONFIG_HOME", "APPDATA"} {
		if dir := strings.TrimSpace(os.Getenv(name)); dir != "" {
			return filepath.Join(dir, "dari-link"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".config", "dari-link"), nil
}

func path() (string, error) {
	dir, err := Dir()
	return filepath.Join(dir, "state.json"), err
}

func Load() (State, error) {
	var s State
	path, err := path()
	if err != nil {
		return s, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("read %s: %w", path, err)
	}
	return s, nil
}

// Save writes the state for this user only, making its key the first time.
func Save(s State) error {
	path, err := path()
	if err != nil {
		return err
	}
	if s.Key == "" {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		s.Key = "dlk_local_" + hex.EncodeToString(raw)
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// CreateTemp makes a file only this user reads.
	next, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(next.Name())
	_, err = next.Write(raw)
	if err := errors.Join(err, next.Close()); err != nil {
		return err
	}
	return os.Rename(next.Name(), path)
}
