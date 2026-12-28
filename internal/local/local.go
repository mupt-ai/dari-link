// Package local is what dlink answers on this computer, on loopback only: its
// own commands' status and stop, and the ChatGPT and local models a native app
// here was granted.
package local

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/mupt-ai/dari-link/internal/dari"
	"github.com/mupt-ai/dari-link/internal/relay"
	"github.com/mupt-ai/dari-link/internal/service"
)

const accessTokenPrefix = "dlk_at_"

var grantable = regexp.MustCompile(`^dari/model/(openai|local)/`)

type Server struct {
	// GrantURL is where Dari says what an app's token was granted.
	GrantURL string
	DeviceID string
	Gateway  relay.Gateway
	// Key is what dlink's own commands present.
	Key    string
	Status func() service.Status
	Stop   func()
}

func (s Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", s.own(func(w http.ResponseWriter) { reply(w, http.StatusOK, s.Status()) }))
	mux.HandleFunc("POST /v1/stop", s.own(func(w http.ResponseWriter) {
		reply(w, http.StatusOK, struct{}{})
		s.Stop()
	}))
	mux.HandleFunc("POST /v1/link/local/responses", s.respond)
	return mux
}

func (s Server) own(answer func(http.ResponseWriter)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Key == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.Key)) != 1 {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		answer(w)
	}
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

type grant struct {
	Scope string `json:"scope"`
	State string `json:"state"`
	Plans []plan `json:"plans"`
}

type plan struct {
	Kind         string `json:"kind"`
	KeptBy       string `json:"kept_by"`
	State        string `json:"state"`
	LocalChatGPT string `json:"local_chatgpt"`
	Device       *struct {
		ID     string `json:"id"`
		Online bool   `json:"online"`
	} `json:"device"`
	Models []struct {
		ID string `json:"id"`
	} `json:"models"`
}

// respond serves a native app's call on the ChatGPT account, or a local model,
// its user granted it on this computer. The grant is read again for every
// call. No prompt goes to Dari, and no Dari Link token to OpenAI.
func (s Server) respond(w http.ResponseWriter, r *http.Request) {
	denied := func() { reply(w, http.StatusForbidden, map[string]string{"error": "local_chatgpt_required"}) }
	authorization := r.Header.Get("Authorization")
	// A web page always sends its origin; a native app has none.
	if len(r.Header.Values("Origin")) > 0 || !strings.HasPrefix(authorization, "Bearer "+accessTokenPrefix) {
		denied()
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 100<<20))
	if err != nil {
		denied()
		return
	}
	model := relay.BodyModel(body)
	if !grantable.MatchString(model) {
		denied()
		return
	}
	granted, ok := s.granted(r.Context(), authorization, model)
	if !ok {
		denied()
		return
	}
	response, err := s.Gateway.Do(r.Context(), http.MethodPost, dari.CallPath(granted, "/v1/responses"),
		http.Header{"Content-Type": {"application/json"}}, body)
	if err != nil {
		reply(w, http.StatusBadGateway, map[string]string{"error": "gateway_unavailable"})
		return
	}
	defer response.Body.Close()
	for name, values := range response.Header {
		if name != "Connection" && name != "Content-Length" && name != "Date" {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(response.StatusCode)
	flusher := http.NewResponseController(w)
	chunk := make([]byte, 32<<10)
	for {
		n, err := response.Body.Read(chunk)
		if n > 0 {
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			_ = flusher.Flush()
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			// Cut the answer off rather than end it as if it were whole.
			panic(http.ErrAbortHandler)
		}
	}
}

var inspector = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// granted is the plan here that a token's grant lets serve model: exactly one
// ChatGPT account, bound to this computer, and local models beside it.
func (s Server) granted(ctx context.Context, authorization, model string) (string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.GrantURL, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Authorization", authorization)
	response, err := inspector.Do(req)
	if err != nil {
		return "", false
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	var g grant
	if err != nil || response.StatusCode != http.StatusOK || json.NewDecoder(bytes.NewReader(raw)).Decode(&g) != nil ||
		g.Scope != "route" || g.State != "ready" {
		return "", false
	}
	var account *plan
	for i := range g.Plans {
		p := &g.Plans[i]
		if p.KeptBy != "device" || p.Device == nil || p.Device.ID != s.DeviceID || !p.Device.Online {
			return "", false
		}
		switch {
		case p.Kind == "openai_codex" && account == nil && strings.HasPrefix(p.LocalChatGPT, "siwc_"):
			account = p
		case p.Kind == "local" && p.LocalChatGPT == "":
		default:
			return "", false
		}
	}
	if account == nil {
		return "", false
	}
	local := strings.HasPrefix(model, relay.ModelPrefix+"local/")
	for _, p := range g.Plans {
		if (p.Kind == "local") != local || p.State != "ready" {
			continue
		}
		for _, served := range p.Models {
			if served.ID != model {
				continue
			}
			if local {
				return strings.TrimPrefix(model, relay.ModelPrefix), true
			}
			return account.LocalChatGPT, true
		}
	}
	return "", false
}
