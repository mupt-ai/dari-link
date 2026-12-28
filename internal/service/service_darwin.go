package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mupt-ai/dari-link/internal/state"
)

const label = "dev.dari.link"

// launchctl runs launchctl; tests replace it so none touches this computer's
// launchd.
var launchctl = func(args ...string) ([]byte, error) {
	return exec.Command("launchctl", args...).CombinedOutput()
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), err
}

func text(s string) string {
	var out bytes.Buffer
	_ = xml.EscapeText(&out, []byte(s))
	return "<string>" + out.String() + "</string>"
}

// launch has launchd run dlink from now on: at login, and again if it exits.
func launch(ctx context.Context, s state.State, executable, logPath string) error {
	path, err := plistPath()
	if err != nil {
		return err
	}
	environment := ""
	for _, name := range []string{"PATH", "DLINK_CONFIG_DIR", "DLINK_PORT", "DLINK_DARI", "DARI_CONFIG_DIR", "DARI_GATEWAY_PORT", "DARI_ROUTING_URL"} {
		if value := os.Getenv(name); value != "" {
			environment += "<key>" + name + "</key>" + text(value) + "\n"
		}
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
<key>Label</key>` + text(label) + `
<key>ProgramArguments</key><array>` + text(executable) + text("run") + `</array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ThrottleInterval</key><integer>10</integer>
<key>ProcessType</key><string>Background</string>
<key>StandardOutPath</key>` + text(logPath) + `
<key>StandardErrorPath</key>` + text(logPath) + `
<key>EnvironmentVariables</key><dict>
` + environment + `</dict>
</dict>
</plist>
`
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		return err
	}
	_, _ = launchctl("bootout", domain()+"/"+label)
	// bootout returns before the old job is gone, and bootstrap fails until it is.
	var out []byte
	for range 50 {
		if out, err = launchctl("bootstrap", domain(), path); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("launchctl bootstrap: %s: %w", trimmed(out), err)
}

// Stop ends the background dlink, which no longer starts at login.
func Stop(ctx context.Context, s state.State) error {
	path, err := plistPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err == nil {
		_, _ = launchctl("bootout", domain()+"/"+label)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return halt(ctx, s)
}

// Relaunch is for a dlink that exits because its program was replaced:
// launchd starts the new one.
func Relaunch() error { return nil }
