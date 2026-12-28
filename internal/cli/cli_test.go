package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mupt-ai/dari-link/internal/dari"
	"github.com/mupt-ai/dari-link/internal/state"
)

func command(args ...string) (string, error) {
	root := newRoot()
	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

// computer stands in for the dari CLI and the background dlink.
func computer(t *testing.T, info dari.Info) (service *string) {
	t.Setenv("DLINK_CONFIG_DIR", t.TempDir())
	t.Setenv("DLINK_PORT", "1")
	service = new(string)
	read, start, stop := readInfo, startService, stopService
	readInfo = func(context.Context) (dari.Info, error) { return info, nil }
	startService = func(context.Context, state.State) error { *service += "start "; return nil }
	stopService = func(context.Context, state.State) error { *service += "stop "; return nil }
	t.Cleanup(func() { readInfo, startService, stopService = read, start, stop })
	return service
}

func TestPairPauseAndUnpair(t *testing.T) {
	service := computer(t, dari.Info{ID: "gw_1", Name: "Ada's Mac"})
	unpaired := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/link/devices/pair":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] != "K7Q-4XP" {
				http.Error(w, `{"error":{"message":"wrong"}}`, http.StatusBadRequest)
				return
			}
			if body["gateway_id"] != "gw_1" || body["name"] != "Ada's Mac" || body["platform"] == "" {
				t.Errorf("pair body = %v", body)
			}
			_, _ = io.WriteString(w, `{"device_token":"ldv_1","user":{"email":"ada@example.com"},"relay_url":"https://relay.example"}`)
		case "/v1/link/devices/unpair":
			unpaired = r.Header.Get("Authorization")
		}
	}))
	defer server.Close()

	if _, err := command("pair", "zzz-zzz", "--url", server.URL); err == nil || !strings.Contains(err.Error(), "expired or was already used") {
		t.Fatalf("bad code: %v", err)
	}
	if s, _ := state.Load(); s.Paired() || *service != "" {
		t.Fatalf("a refused code changed this computer: %+v %q", s, *service)
	}
	if _, err := command("resume"); err == nil {
		t.Fatal("resumed without a pairing")
	}
	if out, err := command("pair", "k7q-4xp", "--url", server.URL+"/"); err != nil || !strings.Contains(out, "Paired with ada@example.com") {
		t.Fatalf("pair: %v %s", err, out)
	}
	s, err := state.Load()
	if err != nil || s.DeviceToken != "ldv_1" || s.RelayURL != "https://relay.example" || s.URL != server.URL || s.DeviceID != "gw_1" || s.Key == "" {
		t.Fatalf("state = %+v, %v", s, err)
	}
	// Windows has no such modes: there the user's own profile keeps it private.
	if file, err := os.Stat(filepath.Join(os.Getenv("DLINK_CONFIG_DIR"), "state.json")); err != nil || (runtime.GOOS != "windows" && file.Mode().Perm()&0o077 != 0) {
		t.Fatalf("state file = %v, %v", file.Mode(), err)
	}
	status := func() Status {
		out, err := command("status", "--json")
		var status Status
		if err != nil || json.Unmarshal([]byte(out), &status) != nil || strings.Contains(out, "ldv_1") {
			t.Fatalf("status: %v %s", err, out)
		}
		return status
	}
	if got := status(); !got.Paired || got.Paused || got.Relay != "off" || got.UserEmail != "ada@example.com" || got.AddPlanURL != server.URL+"/v1/link/connections/add" {
		t.Fatalf("status = %+v", got)
	}
	for _, step := range []string{"pause", "restart", "resume", "restart"} {
		if out, err := command(step); err != nil {
			t.Fatalf("%s: %v %s", step, err, out)
		}
		if step == "pause" && !status().Paused {
			t.Fatal("not paused")
		}
	}
	if out, err := command("unpair"); err != nil || !strings.Contains(out, "Unpaired") || unpaired != "Bearer ldv_1" {
		t.Fatalf("unpair: %v %s %q", err, out, unpaired)
	}
	if got := status(); got.Paired {
		t.Fatalf("status = %+v", got)
	}
	// Paused, a restart starts nothing.
	if *service != "start stop start start stop " {
		t.Fatalf("service = %q", *service)
	}
}

func TestComputersActOnTheAccountDariIsSignedInTo(t *testing.T) {
	info := dari.Info{ID: "gw_1"}
	computer(t, info)
	if _, err := command("computers"); err == nil || !strings.Contains(err.Error(), "dari auth login") {
		t.Fatalf("signed out: %v", err)
	}
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Header.Get("Authorization")+" "+r.Method+" "+r.URL.String()+" "+string(body))
		_, _ = io.WriteString(w, `{"name":"Desk"}`)
	}))
	defer server.Close()
	if err := json.Unmarshal([]byte(`{"hosted":{"url":"`+server.URL+`","key":"hk"}}`), &info); err != nil {
		t.Fatal(err)
	}
	readInfo = func(context.Context) (dari.Info, error) { return info, nil }
	for _, args := range [][]string{{"computers"}, {"computers", "rename", "gw_2", "Desk"}, {"computers", "remove", "gw_2"}} {
		if out, err := command(args...); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	want := []string{"Bearer hk GET /v1/link/devices ", `Bearer hk PUT /v1/link/devices/gw_2 {"name":"Desk"}`, "Bearer hk DELETE /v1/link/devices/gw_2 "}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls = %q", calls)
	}
}
