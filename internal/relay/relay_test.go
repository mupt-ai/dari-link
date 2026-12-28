package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeRelay stands in for the Dari Link relay: it takes a computer's
// connections, records their handshakes and frames, and sends frames back.
type fakeRelay struct {
	t      *testing.T
	server *httptest.Server
	mu     sync.Mutex
	sent   sync.Mutex
	shakes []http.Header
	frames []map[string]any
	conns  []*websocket.Conn
	open   int
	// refuse closes each new connection with this code.
	refuse int
	// hold delays each handshake after the first until it is closed.
	hold chan struct{}
	// mute never answers a ping.
	mute bool
}

func newRelay(t *testing.T) *fakeRelay {
	f := &fakeRelay{t: t}
	upgrader := websocket.Upgrader{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.shakes = append(f.shakes, r.Header)
		hold, refuse, first := f.hold, f.refuse, len(f.shakes) == 1
		f.mu.Unlock()
		if hold != nil && !first {
			<-hold
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		if refuse != 0 {
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(refuse, ""), time.Now().Add(time.Second))
			conn.Close()
			return
		}
		f.mu.Lock()
		index := len(f.conns)
		f.conns = append(f.conns, conn)
		f.open++
		f.mu.Unlock()
		for {
			_, text, err := conn.ReadMessage()
			if err != nil {
				f.mu.Lock()
				f.open--
				f.mu.Unlock()
				return
			}
			var frame map[string]any
			_ = json.Unmarshal(text, &frame)
			frame["conn"] = index
			f.mu.Lock()
			f.frames = append(f.frames, frame)
			mute := f.mute
			f.mu.Unlock()
			if frame["type"] == "ping" && !mute {
				f.send(index, map[string]any{"type": "pong"})
			}
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeRelay) send(conn int, frame map[string]any) {
	f.mu.Lock()
	c := f.conns[conn]
	f.mu.Unlock()
	f.sent.Lock()
	defer f.sent.Unlock()
	_ = c.WriteJSON(frame)
}

func (f *fakeRelay) close(conn, code int) {
	f.mu.Lock()
	c := f.conns[conn]
	f.mu.Unlock()
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
	c.Close()
}

func (f *fakeRelay) find(match func(map[string]any) bool) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []map[string]any
	for _, frame := range f.frames {
		if match(frame) {
			found = append(found, frame)
		}
	}
	return found
}

func ofType(kind string) func(map[string]any) bool {
	return func(frame map[string]any) bool { return frame["type"] == kind }
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 500 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never happened: %s", what)
}

type answer struct {
	conn    int
	status  int
	headers map[string]any
	body    string
	broken  string
}

func (f *fakeRelay) answer(id string) answer {
	f.t.Helper()
	of := func(kind string) func(map[string]any) bool {
		return func(frame map[string]any) bool { return frame["type"] == kind && frame["id"] == id }
	}
	eventually(f.t, "the end of "+id, func() bool { return len(f.find(of("end"))) > 0 })
	var a answer
	end := f.find(of("end"))[0]
	a.broken, _ = end["error"].(string)
	a.conn = end["conn"].(int)
	for _, response := range f.find(of("response")) {
		a.status, a.headers = int(response["status"].(float64)), response["headers"].(map[string]any)
	}
	for _, data := range f.find(of("data")) {
		raw, _ := base64.StdEncoding.DecodeString(data["data"].(string))
		a.body += string(raw)
	}
	return a
}

func request(id, method, path string, headers map[string]string, body string) map[string]any {
	frame := map[string]any{"type": "request", "id": id, "method": method, "path": path, "headers": headers, "body": nil}
	if body != "" {
		frame["body"] = base64.StdEncoding.EncodeToString([]byte(body))
	}
	return frame
}

const (
	device = "gw_ada"
	claude = "anthropic/claude-sonnet-5-5"
	call   = `{"model":"dari/model/` + claude + `","max_tokens":16}`
)

func signed(at attempt, path, body string) string {
	at.Request = digest(path, []byte(body))
	raw, _ := json.Marshal(at)
	return base64.RawURLEncoding.EncodeToString(raw)
}

var serial int

func goodAttempt(plan string) attempt {
	serial++
	return attempt{Owner: "hosted", ID: fmt.Sprint("a", serial), Expires: time.Now().Add(time.Minute).UnixMilli(), Device: device, Plan: plan, Model: claude}
}

func callFrame(id, plan string) map[string]any {
	return request(id, "POST", "/v1/messages", map[string]string{
		"X-Dari-Device-Plan": plan, "X-Dari-Device-Attempt": signed(goodAttempt(plan), "/v1/messages", call),
		"Content-Type": "application/json", "Authorization": "Bearer relay-secret", "X-Api-Key": "relay-secret", "User-Agent": "claude-cli/2.1.300",
	}, call)
}

// fakeGateway is the dari gateway: its plans, and an answer to every call.
type fakeGateway struct {
	mu     sync.Mutex
	plans  string
	calls  []*http.Request
	handle func(*http.Request) (*http.Response, error)
}

func (g *fakeGateway) setPlans(plans string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.plans = plans
}

func (g *fakeGateway) Plans(context.Context) (json.RawMessage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.plans == "" {
		return nil, errors.New("the gateway is starting")
	}
	return json.RawMessage(g.plans), nil
}

func (g *fakeGateway) Do(ctx context.Context, method, path string, header http.Header, body []byte) (*http.Response, error) {
	r := httptest.NewRequest(method, path, strings.NewReader(string(body))).WithContext(ctx)
	r.Header = header
	g.mu.Lock()
	g.calls = append(g.calls, r)
	handle := g.handle
	g.mu.Unlock()
	if handle != nil {
		return handle(r)
	}
	return respond(200, "served"), nil
}

func (g *fakeGateway) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

func respond(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader(body))}
}

// stream answers with a body the test writes.
func stream() (*io.PipeWriter, func(*http.Request) (*http.Response, error)) {
	read, write := io.Pipe()
	return write, func(r *http.Request) (*http.Response, error) {
		// As an HTTP body, a read ends when the call is canceled.
		context.AfterFunc(r.Context(), func() { read.CloseWithError(r.Context().Err()) })
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: read}, nil
	}
}

func computer(t *testing.T, f *fakeRelay, timing Timing) (*Relay, *fakeGateway) {
	if timing == (Timing{}) {
		timing = Timing{Ping: 20 * time.Millisecond, Dead: 5 * time.Second, Plans: 20 * time.Millisecond, BackoffMin: 10 * time.Millisecond, BackoffMax: 40 * time.Millisecond}
	}
	gateway := &fakeGateway{plans: `[{"id":"cred_1"}]`}
	r := New(Options{URL: f.server.URL + "/", Credential: "ldv_secret", DeviceID: device, Name: "Ada’s MacBook", Version: "1.2.3", Gateway: gateway, Timing: &timing})
	r.Start()
	t.Cleanup(r.Stop)
	return r, gateway
}

func (f *fakeRelay) plansSeen(n int) func() bool {
	return func() bool { return len(f.find(ofType("plans"))) >= n }
}

func TestIntroducesItselfAndReportsPlansWhenTheyChange(t *testing.T) {
	f := newRelay(t)
	r, gateway := computer(t, f, Timing{})
	eventually(t, "plans", f.plansSeen(1))
	shake := f.shakes[0]
	for name, want := range map[string]string{
		"Authorization": "Bearer ldv_secret", "X-Dari-Gateway-Accepts": "move", "X-Dari-Gateway-Id": device,
		"X-Dari-Gateway-Name": "Ada%E2%80%99s%20MacBook", "X-Dari-Gateway-Version": "1.2.3",
	} {
		if shake.Get(name) != want {
			t.Errorf("%s = %q, want %q", name, shake.Get(name), want)
		}
	}
	eventually(t, "pings", func() bool { return len(f.find(ofType("ping"))) > 3 })
	if n := len(f.find(ofType("plans"))); n != 1 {
		t.Fatalf("unchanged plans reported %d times", n)
	}
	gateway.setPlans(`[]`)
	eventually(t, "the change", f.plansSeen(2))
	if r.Status().Relay != "connected" {
		t.Fatalf("status = %+v", r.Status())
	}
}

func TestPlansTheGatewayCouldNotListAreReportedOnceItCan(t *testing.T) {
	f := newRelay(t)
	_, gateway := computer(t, f, Timing{})
	eventually(t, "plans", f.plansSeen(1))
	gateway.setPlans("")
	f.close(0, 1012)
	eventually(t, "the reconnect", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.conns) == 2 })
	time.Sleep(50 * time.Millisecond)
	gateway.setPlans(`[{"id":"cred_1"}]`)
	eventually(t, "plans on the new connection", func() bool {
		return len(f.find(func(frame map[string]any) bool { return frame["type"] == "plans" && frame["conn"] == 1 })) == 1
	})
}

func TestReconnectsUntilItIsRevoked(t *testing.T) {
	f := newRelay(t)
	r, _ := computer(t, f, Timing{})
	eventually(t, "plans", f.plansSeen(1))
	f.close(0, 1012)
	eventually(t, "the reconnect", f.plansSeen(2))
	f.close(1, closeRevoked)
	eventually(t, "refused", func() bool { return r.Status().Relay == "refused" })
	time.Sleep(100 * time.Millisecond)
	if len(f.shakes) != 2 {
		t.Fatalf("%d handshakes after revocation", len(f.shakes))
	}
}

func TestWaitsItsLongestAfterAnotherConnectionTakesTheComputer(t *testing.T) {
	f := newRelay(t)
	computer(t, f, Timing{Ping: time.Second, Dead: 5 * time.Second, Plans: time.Second, BackoffMin: time.Millisecond, BackoffMax: 400 * time.Millisecond})
	eventually(t, "plans", f.plansSeen(1))
	f.close(0, closeReplaced)
	start := time.Now()
	eventually(t, "the reconnect", f.plansSeen(2))
	if waited := time.Since(start); waited < 350*time.Millisecond {
		t.Fatalf("reconnected after %v", waited)
	}
}

func TestServesACallOnItsPlan(t *testing.T) {
	f := newRelay(t)
	r, gateway := computer(t, f, Timing{})
	gateway.handle = func(*http.Request) (*http.Response, error) {
		response := respond(200, "served")
		for _, name := range []string{"X-Codex-Primary-Used-Percent", "Anthropic-Ratelimit-Unified-Reset", "X-RateLimit-Reset", "Retry-After", "Content-Length"} {
			response.Header.Set(name, "42")
		}
		response.Header.Set("X-Dari-Usage", "{}")
		return response, nil
	}
	eventually(t, "plans", f.plansSeen(1))
	frame := callFrame("r1", "cred_1")
	f.send(0, frame)
	a := f.answer("r1")
	if a.status != 200 || a.body != "served" || a.broken != "" {
		t.Fatalf("answer = %+v", a)
	}
	if len(a.headers) != 2 || a.headers["content-type"] != "text/plain" || a.headers["x-dari-usage"] != "{}" {
		t.Fatalf("headers = %v", a.headers)
	}
	got := gateway.calls[0]
	body, _ := io.ReadAll(got.Body)
	if got.Method != "POST" || got.URL.Path != "/v1/device/plans/cred_1/v1/messages" || string(body) != call {
		t.Fatalf("call = %s %s %s", got.Method, got.URL, body)
	}
	if got.Header.Get("User-Agent") != "claude-cli/2.1.300" {
		t.Fatalf("user agent = %q", got.Header.Get("User-Agent"))
	}
	for _, name := range []string{"Authorization", "X-Api-Key", planHeader, attemptHeader} {
		if got.Header.Get(name) != "" {
			t.Errorf("%s reached the gateway", name)
		}
	}
	// The same attempt again never spends the plan twice.
	frame["id"] = "replay"
	f.send(0, frame)
	if a := f.answer("replay"); a.status != 403 || gateway.count() != 1 {
		t.Fatalf("replay = %+v, %d calls", a, gateway.count())
	}
	if s := r.Status(); s.Serving.Active != 0 || s.Serving.LastAt == nil {
		t.Fatalf("status = %+v", s)
	}
}

func TestRefusesEveryOtherCall(t *testing.T) {
	f := newRelay(t)
	_, gateway := computer(t, f, Timing{})
	eventually(t, "plans", f.plansSeen(1))
	plan := map[string]string{"X-Dari-Device-Plan": "cred_1"}
	with := func(at attempt, path, body string) map[string]string {
		return map[string]string{"X-Dari-Device-Plan": "cred_1", "X-Dari-Device-Attempt": signed(at, path, body)}
	}
	change := func(edit func(*attempt)) map[string]string {
		at := goodAttempt("cred_1")
		edit(&at)
		return with(at, "/v1/messages", call)
	}
	doubled := `{"model":"dari/model/openai/gpt-5.5","Model":"dari/model/` + claude + `"}`
	for id, frame := range map[string]map[string]any{
		"no plan":      request("no plan", "POST", "/v1/messages", nil, call),
		"no attempt":   request("no attempt", "POST", "/v1/messages", plan, call),
		"expired":      request("expired", "POST", "/v1/messages", change(func(a *attempt) { a.Expires = 1 }), call),
		"far ahead":    request("far ahead", "POST", "/v1/messages", change(func(a *attempt) { a.Expires += 60_000 }), call),
		"owner":        request("owner", "POST", "/v1/messages", change(func(a *attempt) { a.Owner = "device" }), call),
		"device":       request("device", "POST", "/v1/messages", change(func(a *attempt) { a.Device = "other" }), call),
		"other plan":   request("other plan", "POST", "/v1/messages", change(func(a *attempt) { a.Plan = "other" }), call),
		"model":        request("model", "POST", "/v1/messages", change(func(a *attempt) { a.Model = "openai/gpt-5.5" }), call),
		"body":         request("body", "POST", "/v1/messages", with(goodAttempt("cred_1"), "/v1/messages", call), strings.Replace(call, "16", "1024", 1)),
		"path":         request("path", "POST", "/v1/responses", with(goodAttempt("cred_1"), "/v1/messages", call), call),
		"second model": request("second model", "POST", "/v1/messages", with(goodAttempt("cred_1"), "/v1/messages", doubled), doubled),
		"chatgpt": request("chatgpt", "POST", "/v1/messages", map[string]string{
			"X-Dari-Device-Plan": "siwc_1", "X-Dari-Device-Attempt": signed(goodAttempt("siwc_1"), "/v1/messages", call),
		}, call),
		"models":        request("models", "GET", "/v1/models", plan, ""),
		"get":           request("get", "GET", "/v1/messages", plan, ""),
		"keys":          request("keys", "GET", "/v1/organizations/current/credentials", nil, ""),
		"status":        request("status", "GET", "/v1/device/status", nil, ""),
		"nested":        request("nested", "DELETE", "/v1/subscriptions/a%2Fb", nil, ""),
		"elsewhere":     request("elsewhere", "POST", "http://example.com/v1/messages", plan, call),
		"attempt reuse": request("attempt reuse", "DELETE", "/v1/subscriptions/cred_1", with(goodAttempt("cred_1"), "/v1/messages", call), ""),
	} {
		f.send(0, frame)
		if a := f.answer(id); a.status != 403 && a.status != 400 {
			t.Errorf("%s: %+v", id, a)
		}
	}
	if gateway.count() != 0 {
		t.Fatalf("%d calls reached the gateway", gateway.count())
	}
}

func TestSignsInAndOutOfPlansAndReportsThemFirst(t *testing.T) {
	f := newRelay(t)
	_, gateway := computer(t, f, Timing{Ping: time.Second, Dead: 5 * time.Second, Plans: time.Hour, BackoffMin: time.Millisecond, BackoffMax: time.Second})
	eventually(t, "plans", f.plansSeen(1))
	gateway.handle = func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/complete") {
			gateway.setPlans(`[{"id":"cred_1"},{"id":"cred_2"}]`)
		}
		return respond(200, r.Method+" "+r.URL.String()), nil
	}
	for _, step := range []struct{ id, method, path, want string }{
		{"start", "POST", "/v1/subscriptions/oauth/sessions", "POST /v1/device/sign-ins"},
		{"done", "POST", "/v1/subscriptions/oauth/sessions/complete", "POST /v1/device/sign-ins/complete"},
		{"out", "DELETE", "/v1/subscriptions/siwc_1?scope=user", "DELETE /v1/device/plans/siwc_1"},
	} {
		f.send(0, request(step.id, step.method, step.path, nil, ""))
		if a := f.answer(step.id); a.status != 200 || a.body != step.want {
			t.Fatalf("%s = %+v", step.id, a)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	reported := false
	for _, frame := range f.frames {
		if frame["type"] == "plans" && len(frame["plans"].([]any)) == 2 {
			reported = true
		}
		if frame["type"] == "response" && frame["id"] == "done" && !reported {
			t.Fatal("the sign-in was answered before its plan was reported")
		}
	}
	if !reported {
		t.Fatal("the new plan was never reported")
	}
}

func TestACanceledCallStopsAtTheGateway(t *testing.T) {
	f := newRelay(t)
	r, gateway := computer(t, f, Timing{})
	body, handle := stream()
	gateway.handle = handle
	eventually(t, "plans", f.plansSeen(1))
	f.send(0, callFrame("held", "cred_1"))
	_, _ = body.Write([]byte("one"))
	eventually(t, "the first chunk", func() bool { return len(f.find(ofType("data"))) == 1 })
	if r.Status().Serving.Active != 1 {
		t.Fatalf("status = %+v", r.Status())
	}
	f.send(0, map[string]any{"type": "cancel", "id": "held"})
	eventually(t, "the cancellation", func() bool { return gateway.calls[0].Context().Err() != nil && r.Status().Serving.Active == 0 })
}

func TestAStreamThatBreaksSaysSo(t *testing.T) {
	f := newRelay(t)
	_, gateway := computer(t, f, Timing{})
	body, handle := stream()
	gateway.handle = handle
	eventually(t, "plans", f.plansSeen(1))
	f.send(0, callFrame("broken", "cred_1"))
	_, _ = body.Write([]byte("part"))
	body.CloseWithError(errors.New("provider hung up"))
	if a := f.answer("broken"); a.body != "part" || !strings.Contains(a.broken, "provider hung up") {
		t.Fatalf("answer = %+v", a)
	}
	gateway.handle = func(*http.Request) (*http.Response, error) { return nil, errors.New("no gateway") }
	f.send(0, callFrame("down", "cred_1"))
	if a := f.answer("down"); a.status != 500 || strings.Contains(a.body, "no gateway") {
		t.Fatalf("answer = %+v", a)
	}
}

// The relay asks a computer to move before it ends a connection. Calls under
// way finish on the old socket, and new ones come over the new one.
func TestMovesWhileACallFinishes(t *testing.T) {
	f := newRelay(t)
	f.hold = make(chan struct{})
	_, gateway := computer(t, f, Timing{})
	body, handle := stream()
	gateway.handle = handle
	eventually(t, "plans", f.plansSeen(1))
	f.send(0, callFrame("long", "cred_1"))
	_, _ = body.Write([]byte("one"))
	f.send(0, map[string]any{"type": "move"})
	f.send(0, map[string]any{"type": "move"})
	eventually(t, "the second dial", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.shakes) == 2 })
	if len(f.find(ofType("moved"))) != 0 {
		t.Fatal("moved before the new connection was up")
	}
	close(f.hold)
	eventually(t, "moved", func() bool { return len(f.find(ofType("moved"))) == 1 })
	if moved := f.find(ofType("moved"))[0]; moved["conn"] != 0 {
		t.Fatalf("moved on %v", moved["conn"])
	}
	gateway.mu.Lock()
	gateway.handle = nil
	gateway.mu.Unlock()
	f.send(1, callFrame("new", "cred_1"))
	if a := f.answer("new"); a.conn != 1 || a.body != "served" {
		t.Fatalf("answer = %+v", a)
	}
	_, _ = body.Write([]byte("two"))
	body.Close()
	if a := f.answer("long"); a.conn != 0 || a.body != "onetwo" {
		t.Fatalf("answer = %+v", a)
	}
	f.close(0, 1000)
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.shakes) != 2 {
		t.Fatalf("closing the old connection dialed again: %d handshakes", len(f.shakes))
	}
}

func TestACandidateThatNeverAnswersIsGivenUp(t *testing.T) {
	f := newRelay(t)
	computer(t, f, Timing{Ping: 20 * time.Millisecond, Dead: 200 * time.Millisecond, Plans: time.Second, BackoffMin: 10 * time.Millisecond, BackoffMax: 20 * time.Millisecond})
	eventually(t, "plans", f.plansSeen(1))
	f.hold = make(chan struct{})
	f.send(0, map[string]any{"type": "move"})
	eventually(t, "a second try", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.shakes) >= 3 })
	f.close(0, 1012)
	close(f.hold)
	eventually(t, "the reconnect", f.plansSeen(2))
}

func TestLeavingFinishesCallsAndDoesNotReconnect(t *testing.T) {
	f := newRelay(t)
	r, gateway := computer(t, f, Timing{})
	body, handle := stream()
	gateway.handle = handle
	eventually(t, "plans", f.plansSeen(1))
	f.send(0, callFrame("last", "cred_1"))
	_, _ = body.Write([]byte("one"))
	r.Leave()
	eventually(t, "leaving", func() bool { return len(f.find(ofType("leaving"))) == 1 })
	_, _ = body.Write([]byte("two"))
	body.Close()
	if a := f.answer("last"); a.body != "onetwo" {
		t.Fatalf("answer = %+v", a)
	}
	f.close(0, 1012)
	time.Sleep(100 * time.Millisecond)
	if len(f.shakes) != 1 {
		t.Fatal("reconnected after leaving")
	}
}
