package relay

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// A relayed call to a plan names the one attempt it is, so a frame sent twice
// never spends a plan twice. The relay's connection authenticates it; its
// digest binds the path and exact body, including output limits.
const (
	attemptLifetime = 60 * time.Second
	clockSkew       = 5 * time.Second
	// ModelPrefix starts the name of a call's exact catalog model.
	ModelPrefix = "dari/model/"
)

type attempt struct {
	Owner   string `json:"owner"`
	ID      string `json:"id"`
	Expires int64  `json:"expires"`
	Device  string `json:"device"`
	Plan    string `json:"plan"`
	Model   string `json:"model"`
	Request string `json:"request"`
}

func digest(path string, body []byte) string {
	hash := sha256.New()
	hash.Write([]byte(path + "\x00"))
	hash.Write(body)
	return base64.RawURLEncoding.EncodeToString(hash.Sum(nil))
}

// attempts are those already used, shared across connections.
type attempts struct {
	mu   sync.Mutex
	used map[string]int64
}

// accept uses up an attempt, and reports whether it is good for this call.
func (a *attempts) accept(encoded, device, plan, path string, body []byte) bool {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil {
		return false
	}
	var at attempt
	if json.Unmarshal(raw, &at) != nil {
		return false
	}
	now := time.Now().UnixMilli()
	if at.Owner != "hosted" || at.ID == "" || at.Expires <= now || at.Expires > now+(attemptLifetime+clockSkew).Milliseconds() ||
		device == "" || at.Device != device || at.Plan != plan || at.Model == "" || at.Request != digest(path, body) ||
		BodyModel(body) != ModelPrefix+at.Model {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, expires := range a.used {
		if expires <= now {
			delete(a.used, id)
		}
	}
	if _, used := a.used[at.ID]; used {
		return false
	}
	if a.used == nil {
		a.used = map[string]int64{}
	}
	a.used[at.ID] = at.Expires
	return true
}

// BodyModel is the model a JSON body names, "" for none. It reads the exact
// key, as the gateway does; decoding into a struct would also take "Model".
func BodyModel(body []byte) string {
	var fields map[string]json.RawMessage
	var model string
	if json.Unmarshal(body, &fields) != nil || json.Unmarshal(fields["model"], &model) != nil {
		return ""
	}
	return model
}
