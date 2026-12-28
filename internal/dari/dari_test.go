package dari

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A gateway that stopped, or came back with another key, is asked for again.
func TestGatewayIsFoundAgain(t *testing.T) {
	key, seen := "one", []string{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Header.Get("Authorization")+" "+r.Header.Get("User-Agent")+" "+string(body))
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/plan-401" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = io.WriteString(w, `{"plans":[]}`)
	})
	first := httptest.NewServer(handler)
	reads := 0
	g := NewGateway()
	current := first.URL
	g.Read = func(context.Context) (Info, error) { reads++; return Info{URL: current, Key: key, ID: "gw_1"}, nil }

	if plans, err := g.Plans(t.Context()); err != nil || string(plans) != "[]" || reads != 1 {
		t.Fatalf("plans = %s, %v, %d reads", plans, err, reads)
	}
	call := func(path string, want int) {
		t.Helper()
		response, err := g.Do(t.Context(), "POST", path, nil, []byte("body"))
		if err != nil || response.StatusCode != want {
			t.Fatalf("%s = %v, %v", path, response, err)
		}
		response.Body.Close()
	}
	key = "two"
	call("/call", 200)
	if reads != 2 || seen[len(seen)-1] != "Bearer two  body" {
		t.Fatalf("%d reads, last call %q", reads, seen[len(seen)-1])
	}
	// A plan's own 401 is the answer, not a reason to call twice.
	calls := len(seen)
	call("/plan-401", 401)
	if len(seen) != calls+1 {
		t.Fatalf("a refused call was sent %d times", len(seen)-calls)
	}
	first.Close()
	second := httptest.NewServer(handler)
	defer second.Close()
	current = second.URL
	call("/call", 200)
}

func TestReadInfoRunsDari(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script")
	}
	script := filepath.Join(t.TempDir(), "dari")
	t.Setenv("DLINK_DARI", script)
	write := func(body string) {
		if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(`[ "$*" = "gateway info" ] && echo '{"url":"http://127.0.0.1:1","key":"k","id":"gw_1","name":"Ada","hosted":{"url":"https://h","key":"hk"}}'`)
	info, err := ReadInfo(t.Context())
	if err != nil || info.ID != "gw_1" || info.Hosted == nil || info.Hosted.Key != "hk" {
		t.Fatalf("info = %+v, %v", info, err)
	}
	write("echo 'Installing' >&2; echo 'Error: no network' >&2; exit 1")
	if _, err := ReadInfo(t.Context()); err == nil || err.Error() != "start the dari gateway: no network" {
		t.Fatalf("err = %v", err)
	}
}
