package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mupt-ai/dari-link/internal/state"
)

func TestLaunchdRunsDlinkUntilItIsStopped(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DLINK_PORT", "1")
	t.Setenv("DLINK_CONFIG_DIR", "/a&b")
	var calls []string
	real := launchctl
	launchctl = func(args ...string) ([]byte, error) { calls = append(calls, args[0]); return nil, nil }
	t.Cleanup(func() { launchctl = real })
	if err := launch(t.Context(), state.State{}, "/opt/a&b/dlink", "/tmp/dlink.log"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "Library", "LaunchAgents", "dev.dari.link.plist")
	read := func(key string) string {
		out, err := exec.Command("plutil", "-extract", key, "json", "-o", "-", path).Output()
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := read("ProgramArguments"); got != `["\/opt\/a&b\/dlink","run"]` {
		t.Fatalf("ProgramArguments = %s", got)
	}
	if got := read("EnvironmentVariables"); !strings.Contains(got, `"DLINK_CONFIG_DIR":"\/a&b"`) {
		t.Fatalf("EnvironmentVariables = %s", got)
	}
	for range 2 {
		if err := Stop(t.Context(), state.State{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the login item is still there")
	}
	if strings.Join(calls, " ") != "bootout bootstrap bootout" {
		t.Fatalf("launchctl %q", calls)
	}
}
