package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mupt-ai/dari-link/internal/dari"
	"github.com/mupt-ai/dari-link/internal/local"
	"github.com/mupt-ai/dari-link/internal/relay"
	"github.com/mupt-ai/dari-link/internal/service"
	"github.com/mupt-ai/dari-link/internal/state"
)

const (
	// How long calls under way get to finish once dlink stops. launchd ends a
	// program that takes over 20 seconds.
	stopGrace = 15 * time.Second
	// How often a running dlink looks whether its program was replaced, and
	// how long it then waits for a moment with no calls.
	replacedCheck = 15 * time.Second
	replacedLimit = time.Hour
)

// run serves Dari Link from this computer until it is stopped or replaced.
func run(ctx context.Context) error {
	s, err := state.Load()
	if err != nil {
		return err
	}
	if !s.Paired() || s.Paused {
		return errors.New("this computer is not paired, or paused; run `dlink pair CODE` or `dlink resume`")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	listener, err := listen(ctx)
	if err != nil {
		return err
	}
	defer listener.Close()

	// The gateway is asked for on its first use, which may take a download.
	gateway := dari.NewGateway()
	link := relay.New(relay.Options{
		URL: s.RelayURL, Credential: s.DeviceToken, DeviceID: s.DeviceID, Name: s.DeviceName, Version: version, Gateway: gateway,
	})
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: local.Server{
			GrantURL: s.URL + "/v1/link/grant", DeviceID: s.DeviceID, Gateway: gateway, Key: s.Key, Status: link.Status, Stop: stop,
		}.Handler(),
	}
	go func() { _ = server.Serve(listener) }()
	link.Start()
	defer link.Stop()

	replaced := waitUntilReplaced(ctx, link)
	link.Leave()
	grace, cancel := context.WithTimeout(context.Background(), stopGrace)
	defer cancel()
	// Frees the port at once, then waits for the calls on it.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		_ = server.Shutdown(grace)
	}()
	if replaced {
		log.Print("dlink was updated; starting the new one")
		if err := service.Relaunch(); err != nil {
			return err
		}
	}
	<-drained
	for link.Status().Serving.Active > 0 && grace.Err() == nil {
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

// listen takes dlink's port, which one it replaces may hold a moment longer.
func listen(ctx context.Context) (net.Listener, error) {
	for attempt := 0; ; attempt++ {
		listener, err := net.Listen("tcp", "127.0.0.1:"+service.Port())
		if err == nil {
			return listener, nil
		}
		if attempt == 50 {
			return nil, fmt.Errorf("another program, or another dlink, has port %s: %w", service.Port(), err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// waitUntilReplaced returns when ctx ends, or true once this program's file is
// another one and no call is under way.
func waitUntilReplaced(ctx context.Context, link *relay.Relay) bool {
	path, err := os.Executable()
	if err != nil {
		<-ctx.Done()
		return false
	}
	started, err := os.Stat(path)
	if err != nil {
		<-ctx.Done()
		return false
	}
	var since time.Time
	ticker := time.NewTicker(replacedCheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
		now, err := os.Stat(path)
		if err != nil || (os.SameFile(started, now) && now.ModTime().Equal(started.ModTime())) {
			// Gone for the moment, or the same.
			continue
		}
		if since.IsZero() {
			since = time.Now()
		}
		if link.Status().Serving.Active == 0 || time.Since(since) > replacedLimit {
			return true
		}
	}
}
