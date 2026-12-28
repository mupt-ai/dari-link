// Package dari reaches the dari gateway on this computer, which holds the
// plans and their tokens. dlink only asks it to use them.
package dari

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mupt-ai/dari-link/internal/service"
)

// Info is `dari gateway info`: how to reach this computer's gateway, and the
// Dari account signed in there, if any.
type Info struct {
	URL    string `json:"url"`
	Key    string `json:"key"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Hosted *struct {
		URL string `json:"url"`
		Key string `json:"key"`
	} `json:"hosted"`
}

// Find is the dari CLI: the one DLINK_DARI names, the one beside dlink (as the
// desktop apps ship them), else an installed one.
func Find() (string, error) {
	if path := os.Getenv("DLINK_DARI"); path != "" {
		return path, nil
	}
	name := "dari"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	var candidates []string
	if self, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(self), name))
	}
	if path, err := exec.LookPath("dari"); err == nil {
		candidates = append(candidates, path)
	}
	// Started at login, dlink may have none of the user's PATH.
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", name))
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		candidates = append(candidates, filepath.Join(local, "Programs", "dari", name))
	}
	candidates = append(candidates, "/usr/local/bin/dari", "/opt/homebrew/bin/dari")
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", errors.New("dlink serves the plans in the dari CLI, which is not installed; get it from https://dari.dev")
}

// ReadInfo starts this computer's gateway if it is not running.
func ReadInfo(ctx context.Context) (Info, error) {
	var info Info
	path, err := Find()
	if err != nil {
		return info, err
	}
	// A first start downloads the gateway.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "gateway", "info")
	service.Hide(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
		if last := strings.TrimPrefix(lines[len(lines)-1], "Error: "); last != "" {
			return info, fmt.Errorf("start the dari gateway: %s", last)
		}
		return info, fmt.Errorf("start the dari gateway: %w", err)
	}
	if err := json.Unmarshal(out, &info); err != nil || info.URL == "" || info.Key == "" || info.ID == "" {
		return info, fmt.Errorf("%s does not describe its gateway; update dari", path)
	}
	return info, nil
}

// Gateway calls this computer's gateway. It asks dari for it on the first call,
// and again when it has stopped or has another key.
type Gateway struct {
	mu   sync.Mutex
	info Info
	// Read is ReadInfo; tests replace it.
	Read func(context.Context) (Info, error)
}

func NewGateway() *Gateway { return &Gateway{Read: ReadInfo} }

// Nothing is added to a call or decoded from its answer on the way through.
var client = &http.Client{
	Transport:     &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Do sends a call to the gateway with its key. The caller closes the answer.
func (g *Gateway) Do(ctx context.Context, method, path string, header http.Header, body []byte) (*http.Response, error) {
	g.mu.Lock()
	info := g.info
	g.mu.Unlock()
	if info.URL == "" {
		var err error
		if info, err = g.refresh(ctx, info); err != nil {
			return nil, err
		}
	}
	response, err := send(ctx, info, method, path, header, body)
	// Neither reached a plan, so the call is safe to send again.
	refused := errors.Is(err, syscall.ECONNREFUSED) || isDial(err)
	if !refused && (err != nil || response.StatusCode != http.StatusUnauthorized || response.Header.Get("Content-Type") == "") {
		return response, err
	}
	next, infoErr := g.refresh(ctx, info)
	if infoErr != nil {
		if err != nil {
			return nil, infoErr
		}
		return response, nil
	}
	if err == nil {
		// The same key was refused: the answer is a plan's own 401.
		if next.Key == info.Key {
			return response, nil
		}
		response.Body.Close()
	}
	return send(ctx, next, method, path, header, body)
}

func isDial(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// refresh reads the gateway again unless another call already has.
func (g *Gateway) refresh(ctx context.Context, stale Info) (Info, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.info != stale {
		return g.info, nil
	}
	info, err := g.Read(ctx)
	if err == nil {
		g.info = info
	}
	return info, err
}

func send(ctx context.Context, info Info, method, path string, header http.Header, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, info.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if header != nil {
		req.Header = header.Clone()
	}
	// The gateway tells coding agents apart by this; never offer Go's own.
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "")
	}
	req.Header.Set("Authorization", "Bearer "+info.Key)
	return client.Do(req)
}

// Plans are the plans on this computer as an app elsewhere may know them.
func (g *Gateway) Plans(ctx context.Context) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := g.Do(ctx, http.MethodGet, "/v1/device/plans", nil, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	var listed struct {
		Plans json.RawMessage `json:"plans"`
	}
	if response.StatusCode != http.StatusOK || json.Unmarshal(raw, &listed) != nil || listed.Plans == nil {
		return nil, fmt.Errorf("the dari gateway listed no plans (HTTP %d); update dari", response.StatusCode)
	}
	return listed.Plans, nil
}

// CallPath is where the gateway serves path on one plan.
func CallPath(plan, path string) string {
	return "/v1/device/plans/" + url.PathEscape(plan) + path
}
