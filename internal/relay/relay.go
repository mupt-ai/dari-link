// Package relay is this computer's connection to the Dari Link relay. dlink
// keeps a WebSocket open to it, tells it which plans live here, and has the
// dari gateway serve the calls it forwards: a plan's tokens never leave the
// gateway. The protocol is JSON text frames:
//
//	device to relay: `plans` (on connect and when they change), `ping`, and a
//	request's `response` (status, headers), `data` (base64 chunks), `end`
//	(with `error` when the stream broke).
//	relay to device: `request` (id, method, path, headers, base64 body),
//	`cancel` (id), `pong`, `move`. On a move the computer opens another
//	socket and waits for its pong before sending `moved` on the first. Each
//	socket finishes the requests it received. A dlink that is stopping sends
//	`leaving` and finishes its requests.
package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mupt-ai/dari-link/internal/dari"
	"github.com/mupt-ai/dari-link/internal/service"
)

const (
	planHeader    = "x-dari-device-plan"
	attemptHeader = "x-dari-device-attempt"
	// The relay names sign-in and removal by these paths.
	subscriptions = "/v1/subscriptions"
	signIn        = subscriptions + "/oauth/sessions"
	// The relay's close codes: this computer is no longer paired, and another
	// connection took its place.
	closeRevoked  = 4001
	closeReplaced = 4002
)

// The calls a plan serves.
var inference = map[string]bool{"/v1/responses": true, "/v1/messages": true, "/v1/chat/completions": true}

// Headers of a relayed call that are the relay's own, or this hop's.
var dropped = []string{
	"host", "content-length", "connection", "authorization", "x-api-key", "dari-credentials", "accept-encoding",
	planHeader, attemptHeader,
}

// An answer's headers that stay here: this hop's, and the plan's limits.
var private = regexp.MustCompile(`(?i)rate-?limit|^x-codex-|^retry-after$|^(connection|keep-alive|content-length|transfer-encoding|date)$`)

// Gateway is the dari gateway on this computer.
type Gateway interface {
	Plans(ctx context.Context) (json.RawMessage, error)
	Do(ctx context.Context, method, path string, header http.Header, body []byte) (*http.Response, error)
}

type Timing struct {
	Ping time.Duration
	// Without a frame from the relay this long, a connection is dead.
	Dead time.Duration
	// How often plans are compared with what the relay was last told.
	Plans                  time.Duration
	BackoffMin, BackoffMax time.Duration
}

var defaultTiming = Timing{Ping: 25 * time.Second, Dead: 60 * time.Second, Plans: 5 * time.Second, BackoffMin: time.Second, BackoffMax: 30 * time.Second}

type Options struct {
	// URL is the relay's address, and Credential this computer's device token.
	URL, Credential string
	// The gateway id this computer paired as, its name, and dlink's version.
	DeviceID, Name, Version string
	Gateway                 Gateway
	Timing                  *Timing
}

type Relay struct {
	options  Options
	timing   Timing
	attempts attempts
	ctx      context.Context
	stop     context.CancelFunc

	mu sync.Mutex
	// primary serves new calls. candidate is a socket still being opened, or
	// one a move opened that the relay has not answered yet.
	primary, candidate *connection
	connections        map[*connection]bool
	// dialing includes waiting to retry a failed dial.
	dialing    bool
	state      string
	left       bool
	backoff    time.Duration
	reported   string
	lastServed *time.Time

	// reporting keeps plans frames in the order they were read.
	reporting sync.Mutex
}

type connection struct {
	socket *websocket.Conn
	// A WebSocket takes one writer at a time.
	writing sync.Mutex
	// The rest is the relay's, under its lock.
	lastFrame time.Time
	moveAgain bool
	active    map[string]context.CancelFunc
}

func New(options Options) *Relay {
	timing := defaultTiming
	if options.Timing != nil {
		timing = *options.Timing
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Relay{
		options: options, timing: timing, ctx: ctx, stop: stop,
		connections: map[*connection]bool{}, state: "connecting", backoff: timing.BackoffMin,
	}
}

func (r *Relay) Start() {
	r.mu.Lock()
	r.dialing = true
	r.mu.Unlock()
	go r.connect()
	go r.every(min(r.timing.Ping, r.timing.Dead/2), r.heartbeat)
	go r.every(r.timing.Plans, func() { r.reportPlans(false) })
}

func (r *Relay) every(period time.Duration, do func()) {
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
			do()
		}
	}
}

// Leave takes no new calls: the relay sends them to whoever connects next.
func (r *Relay) Leave() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.left = true
	if r.candidate != nil {
		r.candidate.socket.Close()
		r.candidate = nil
	}
	if r.primary != nil {
		go r.send(r.primary, map[string]any{"type": "leaving"})
	}
}

// Stop ends every connection and the calls on them.
func (r *Relay) Stop() {
	r.stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.connections {
		c.socket.Close()
	}
}

func (r *Relay) Status() service.Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return service.Status{Relay: r.state, Serving: service.Serving{Active: r.activeLocked(), LastAt: r.lastServed}}
}

func (r *Relay) activeLocked() int {
	active := 0
	for c := range r.connections {
		active += len(c.active)
	}
	return active
}

// retry dials again after a wait. The caller holds the lock.
func (r *Relay) retry() {
	if r.primary == nil {
		r.state = "connecting"
	}
	wait := r.backoff
	r.backoff = min(r.backoff*2, r.timing.BackoffMax)
	time.AfterFunc(wait, r.connect)
}

func (r *Relay) finished() bool { return r.left || r.ctx.Err() != nil }

// connect opens a socket. dialing is already set.
func (r *Relay) connect() {
	r.mu.Lock()
	if r.finished() {
		r.mu.Unlock()
		return
	}
	moving := r.primary != nil
	r.mu.Unlock()

	header := http.Header{}
	header.Set("Authorization", "Bearer "+r.options.Credential)
	header.Set("X-Dari-Gateway-Accepts", "move")
	header.Set("X-Dari-Gateway-Id", r.options.DeviceID)
	// Percent-encoded: a header holds only ASCII, and a computer's name, such
	// as "Ada’s MacBook", may not.
	header.Set("X-Dari-Gateway-Name", url.PathEscape(r.options.Name))
	header.Set("X-Dari-Gateway-Version", r.options.Version)
	address := strings.TrimRight(r.options.URL, "/") + "/v1/device/connect"
	if strings.HasPrefix(address, "http") {
		address = "ws" + strings.TrimPrefix(address, "http")
	}
	dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: r.timing.Dead}
	socket, response, err := dialer.DialContext(r.ctx, address, header)
	if err != nil {
		if response != nil {
			log.Printf("connect to the Dari Link relay: HTTP %d", response.StatusCode)
		} else if r.ctx.Err() == nil {
			log.Printf("connect to the Dari Link relay: %v", err)
		}
		r.mu.Lock()
		if !r.finished() {
			r.retry()
		}
		r.mu.Unlock()
		return
	}
	c := &connection{socket: socket, lastFrame: time.Now(), active: map[string]context.CancelFunc{}}
	r.mu.Lock()
	if r.finished() {
		r.mu.Unlock()
		socket.Close()
		return
	}
	r.connections[c] = true
	r.candidate = c
	// The primary may have closed while this one was opening: then nothing is moving.
	moving = moving && r.primary != nil
	r.mu.Unlock()
	if moving {
		// A pong means the relay finished its connect write and checked the pairing.
		r.send(c, map[string]any{"type": "ping"})
	} else {
		r.promote(c)
	}
	r.read(c)
}

func (r *Relay) promote(c *connection) {
	r.mu.Lock()
	if r.candidate != c {
		r.mu.Unlock()
		return
	}
	previous := r.primary
	r.primary, r.candidate = c, nil
	r.dialing = false
	r.state = "connected"
	r.backoff = r.timing.BackoffMin
	again := c.moveAgain
	r.dialing = again
	r.mu.Unlock()
	go func() {
		r.reportPlans(true)
		if previous != nil {
			r.send(previous, map[string]any{"type": "moved"})
		}
	}()
	if again {
		go r.connect()
	}
}

type frame struct {
	Type    string            `json:"type"`
	ID      string            `json:"id"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	Body    *string           `json:"body"`
}

// read handles a connection's frames until it closes.
func (r *Relay) read(c *connection) {
	for {
		_, text, err := c.socket.ReadMessage()
		if err != nil {
			r.closed(c, err)
			return
		}
		r.mu.Lock()
		c.lastFrame = time.Now()
		r.mu.Unlock()
		var f frame
		if json.Unmarshal(text, &f) != nil {
			continue
		}
		switch f.Type {
		case "request":
			r.mu.Lock()
			// A frame sent twice must not replace the live call's cancellation.
			if c.active[f.ID] == nil {
				ctx, cancel := context.WithCancel(r.ctx)
				c.active[f.ID] = cancel
				now := time.Now().UTC().Truncate(time.Millisecond)
				r.lastServed = &now
				go func() {
					defer cancel()
					r.serve(ctx, c, f)
				}()
			}
			r.mu.Unlock()
		case "cancel":
			r.mu.Lock()
			if cancel := c.active[f.ID]; cancel != nil {
				cancel()
			}
			r.mu.Unlock()
		case "pong":
			r.promote(c)
		case "move":
			r.mu.Lock()
			dial := false
			if c == r.candidate {
				c.moveAgain = true
			} else if c == r.primary && !r.dialing && !r.finished() {
				r.dialing, dial = true, true
			}
			r.mu.Unlock()
			if dial {
				go r.connect()
			}
		}
	}
}

func (r *Relay) closed(c *connection, err error) {
	c.socket.Close()
	code := 0
	var end *websocket.CloseError
	if errors.As(err, &end) {
		code = end.Code
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.connections, c)
	for _, cancel := range c.active {
		cancel()
	}
	if r.finished() {
		return
	}
	if code == closeRevoked {
		log.Print("the Dari Link relay says this computer is no longer paired")
		r.state = "refused"
		r.stop()
		for other := range r.connections {
			other.socket.Close()
		}
		return
	}
	switch c {
	case r.primary:
		r.primary = nil
		r.state = "connecting"
		if r.dialing {
			return
		}
	case r.candidate:
		r.candidate = nil
	default:
		return
	}
	r.dialing = true
	if code == closeReplaced {
		r.backoff = r.timing.BackoffMax
	}
	r.retry()
}

func (r *Relay) heartbeat() {
	r.mu.Lock()
	var live []*connection
	for c := range r.connections {
		if time.Since(c.lastFrame) > r.timing.Dead {
			c.socket.Close()
		} else {
			live = append(live, c)
		}
	}
	r.mu.Unlock()
	for _, c := range live {
		r.send(c, map[string]any{"type": "ping"})
	}
}

func (r *Relay) send(c *connection, f map[string]any) {
	text, err := json.Marshal(f)
	if err == nil {
		r.write(c, text)
	}
}

// write sends a frame. One that cannot be sent closes the connection, which
// its reader notices.
func (r *Relay) write(c *connection, text []byte) bool {
	c.writing.Lock()
	defer c.writing.Unlock()
	_ = c.socket.SetWriteDeadline(time.Now().Add(r.timing.Dead))
	if err := c.socket.WriteMessage(websocket.TextMessage, text); err != nil {
		c.socket.Close()
		return false
	}
	return true
}

// reportPlans tells the relay the plans here, when they differ from what it
// was last told.
func (r *Relay) reportPlans(force bool) {
	r.reporting.Lock()
	defer r.reporting.Unlock()
	r.mu.Lock()
	connected := r.primary != nil
	r.mu.Unlock()
	if !connected {
		return
	}
	plans, err := r.options.Gateway.Plans(r.ctx)
	if err != nil {
		if force && r.ctx.Err() == nil {
			log.Printf("read this computer's plans: %v", err)
			// The next check reports them.
			r.mu.Lock()
			r.reported = ""
			r.mu.Unlock()
		}
		return
	}
	text, err := json.Marshal(map[string]any{"type": "plans", "plans": plans})
	if err != nil {
		return
	}
	r.mu.Lock()
	primary := r.primary
	same := !force && string(text) == r.reported
	r.reported = string(text)
	r.mu.Unlock()
	if primary == nil || same {
		return
	}
	if !r.write(primary, text) {
		r.mu.Lock()
		r.reported = ""
		r.mu.Unlock()
	}
}

func (r *Relay) serve(ctx context.Context, c *connection, f frame) {
	defer func() {
		r.mu.Lock()
		delete(c.active, f.ID)
		r.mu.Unlock()
	}()
	response, managed, err := r.dispatch(ctx, f)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("serve a Dari Link call: %v", err)
		}
		response = refusal(http.StatusInternalServerError, "This computer could not serve the request.", "internal_error")
	}
	defer response.Body.Close()
	if managed {
		// The plan a sign-in just added, or one just removed, goes first.
		r.reportPlans(false)
	}
	headers := map[string]string{}
	for name, values := range response.Header {
		if !private.MatchString(name) {
			headers[strings.ToLower(name)] = strings.Join(values, ", ")
		}
	}
	r.send(c, map[string]any{"type": "response", "id": f.ID, "status": response.StatusCode, "headers": headers})
	chunk := make([]byte, 32<<10)
	for {
		n, err := response.Body.Read(chunk)
		if ctx.Err() != nil {
			return
		}
		if n > 0 {
			r.send(c, map[string]any{"type": "data", "id": f.ID, "data": base64.StdEncoding.EncodeToString(chunk[:n])})
		}
		if errors.Is(err, io.EOF) {
			r.send(c, map[string]any{"type": "end", "id": f.ID})
			return
		}
		if err != nil {
			r.send(c, map[string]any{"type": "end", "id": f.ID, "error": err.Error()})
			return
		}
	}
}

// dispatch makes the call a frame asks for. managed is whether it may have
// changed which plans are here.
func (r *Relay) dispatch(ctx context.Context, f frame) (response *http.Response, managed bool, err error) {
	target, err := url.Parse(f.Path)
	if err != nil || target.Host != "" || !strings.HasPrefix(target.Path, "/") {
		return refusal(http.StatusBadRequest, "Invalid path.", "invalid_request"), false, nil
	}
	var body []byte
	if f.Body != nil {
		if body, err = base64.StdEncoding.DecodeString(*f.Body); err != nil {
			return refusal(http.StatusBadRequest, "Invalid body.", "invalid_request"), false, nil
		}
	}
	header := http.Header{}
	for name, value := range f.Headers {
		header.Set(name, value)
	}
	plan, attempted, attempt := header.Get(planHeader), len(header.Values(attemptHeader)) > 0, header.Get(attemptHeader)
	for _, name := range dropped {
		header.Del(name)
	}
	do := r.options.Gateway.Do

	if f.Method == http.MethodPost && inference[target.Path] {
		if plan == "" {
			return refusal(http.StatusBadRequest, "A relayed call names the plan to serve it on.", "invalid_request"), false, nil
		}
		// A ChatGPT sign-in is used only by apps on this computer.
		if !r.attempts.accept(attempt, r.options.DeviceID, plan, f.Path, body) || strings.HasPrefix(plan, "siwc_") {
			return refusal(http.StatusForbidden, "Invalid device attempt.", "permission_denied"), false, nil
		}
		response, err = do(ctx, f.Method, dari.CallPath(plan, f.Path), header, body)
		return response, false, err
	}
	if !attempted {
		switch removing, named := strings.CutPrefix(target.Path, subscriptions+"/"); {
		case f.Method == http.MethodPost && target.Path == signIn:
			response, err = do(ctx, f.Method, "/v1/device/sign-ins", header, body)
			return response, true, err
		case f.Method == http.MethodPost && target.Path == signIn+"/complete":
			response, err = do(ctx, f.Method, "/v1/device/sign-ins/complete", header, body)
			return response, true, err
		case f.Method == http.MethodDelete && named && removing != "" && !strings.Contains(removing, "/"):
			response, err = do(ctx, f.Method, dari.CallPath(removing, ""), header, nil)
			return response, true, err
		}
	}
	return refusal(http.StatusForbidden, "The relay may not make that call.", "permission_denied"), false, nil
}

func refusal(status int, message, code string) *http.Response {
	body, _ := json.Marshal(map[string]any{"error": map[string]string{"message": message, "type": code, "code": code}})
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(body))),
	}
}
