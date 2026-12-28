package local

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mupt-ai/dari-link/internal/service"
)

type gateway struct{ calls []string }

func (g *gateway) Plans(context.Context) (json.RawMessage, error) { return nil, nil }

func (g *gateway) Do(_ context.Context, method, path string, header http.Header, body []byte) (*http.Response, error) {
	if len(header) != 1 {
		panic("the app's headers reached the gateway")
	}
	g.calls = append(g.calls, method+" "+path+" "+string(body))
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: hi\n\n"))}, nil
}

type m = map[string]any

func TestANativeAppIsServedWhatItsGrantAllows(t *testing.T) {
	const gpt, qwen = "dari/model/openai/gpt-5.6-sol", "dari/model/local/qwen"
	here := m{"id": "gw_mac", "online": true}
	account := func(change m) m {
		p := m{"kind": "openai_codex", "kept_by": "device", "state": "ready", "local_chatgpt": "siwc_1", "device": here, "models": []m{{"id": gpt}}}
		for key, value := range change {
			p[key] = value
		}
		return p
	}
	local := func(change m) m {
		p := m{"kind": "local", "kept_by": "device", "state": "ready", "device": here, "models": []m{{"id": qwen}}}
		for key, value := range change {
			p[key] = value
		}
		return p
	}
	var plans []m
	status, checks := 200, 0
	dari := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks++
		if body, _ := io.ReadAll(r.Body); r.Method != "GET" || len(body) > 0 || r.Header.Get("Authorization") != "Bearer dlk_at_app" {
			t.Errorf("grant check = %s %s %q", r.Method, r.Header.Get("Authorization"), body)
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(m{"scope": "route", "state": "ready", "plans": plans})
	}))
	defer dari.Close()
	g := &gateway{}
	server := httptest.NewServer(Server{GrantURL: dari.URL, DeviceID: "gw_mac", Gateway: g}.Handler())
	defer server.Close()
	ask := func(model string, headers map[string]string) int {
		body, _ := json.Marshal(m{"model": model, "input": "private"})
		req, _ := http.NewRequest("POST", server.URL+"/v1/link/local/responses", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer dlk_at_app")
		req.Header.Set("X-Api-Key", "ignored")
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if answer, _ := io.ReadAll(response.Body); response.StatusCode == 200 && string(answer) != "data: hi\n\n" {
			t.Errorf("answer = %q", answer)
		}
		return response.StatusCode
	}

	plans = []m{local(nil), account(nil)}
	if ask(gpt, nil) != 200 || ask(qwen, nil) != 200 || checks != 2 {
		t.Fatalf("a granted call was refused, or its grant not read each time (%d)", checks)
	}
	want := []string{
		`POST /v1/device/plans/siwc_1/v1/responses {"input":"private","model":"` + gpt + `"}`,
		`POST /v1/device/plans/local%2Fqwen/v1/responses {"input":"private","model":"` + qwen + `"}`,
	}
	if strings.Join(g.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls = %q", g.calls)
	}

	elsewhere := m{"device": m{"id": "gw_other", "online": true}}
	for name, test := range map[string]struct {
		model string
		plans []m
	}{
		"routing":             {"dari/routing", plans},
		"another maker":       {"dari/model/anthropic/claude-sonnet-5-5", plans},
		"not granted":         {"dari/model/openai/other", plans},
		"no such local":       {"dari/model/local/other", plans},
		"no account":          {qwen, []m{local(nil)}},
		"two accounts":        {gpt, []m{account(nil), account(m{"local_chatgpt": "siwc_2"})}},
		"another computer":    {gpt, []m{account(elsewhere)}},
		"local elsewhere":     {gpt, []m{account(nil), local(elsewhere)}},
		"offline":             {gpt, []m{account(m{"device": m{"id": "gw_mac", "online": false}})}},
		"kept by Dari":        {gpt, []m{account(m{"kept_by": "dari"})}},
		"not a local sign-in": {gpt, []m{account(m{"local_chatgpt": nil})}},
		"another kind too":    {gpt, []m{account(nil), local(m{"kind": "api_key"})}},
		"account not ready":   {gpt, []m{local(nil), account(m{"state": "unavailable"})}},
		"local not ready":     {qwen, []m{local(m{"state": "unavailable"}), account(nil)}},
	} {
		plans = test.plans
		if got := ask(test.model, nil); got != 403 {
			t.Errorf("%s: %d", name, got)
		}
	}
	plans = []m{account(nil)}
	checks = 0
	if ask(gpt, map[string]string{"Origin": "https://evil.example"}) != 403 || ask(gpt, map[string]string{"Authorization": "Bearer other"}) != 403 || checks != 0 {
		t.Error("a web page or a foreign token got as far as the grant")
	}
	status = 401
	if ask(gpt, nil) != 403 {
		t.Error("a revoked token was served")
	}
	if len(g.calls) != 2 {
		t.Fatalf("%d calls reached the gateway", len(g.calls))
	}
}

func TestOnlyDlinkReadsStatusAndStops(t *testing.T) {
	stopped := false
	server := httptest.NewServer(Server{Key: "k", Status: func() service.Status { return service.Status{Relay: "connected"} }, Stop: func() { stopped = true }}.Handler())
	defer server.Close()
	do := func(method, path, key string) int {
		req, _ := http.NewRequest(method, server.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	if do("GET", "/v1/status", "") != 401 || do("POST", "/v1/stop", "x") != 401 || stopped {
		t.Fatal("answered without the key")
	}
	if do("GET", "/v1/status", "k") != 200 || do("POST", "/v1/stop", "k") != 200 || !stopped {
		t.Fatal("refused dlink")
	}
}
