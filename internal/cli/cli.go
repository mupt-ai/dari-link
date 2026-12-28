// Package cli is the dlink command.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mupt-ai/dari-link/internal/dari"
	"github.com/mupt-ai/dari-link/internal/service"
	"github.com/mupt-ai/dari-link/internal/state"
)

const defaultURL = "https://routing.dari.dev"

var version = "dev"

// What touches the rest of this computer; tests replace them.
var (
	readInfo     = dari.ReadInfo
	startService = service.Start
	stopService  = service.Stop
)

func Execute(v string) int {
	version = v
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	return 0
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "dlink",
		Short: "Let apps you approve in Dari Link use the plans on this computer",
		Long: "Pair this computer with your Dari account, and apps you approve in Dari Link can use the\n" +
			"subscriptions and local models that the dari CLI has here. Their sign-ins stay on this\n" +
			"computer, which serves the apps while it is on.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("dlink {{.Version}}\n")
	var pairURL string
	var foreground bool
	pair := &cobra.Command{
		Use:   "pair CODE",
		Short: "Pair this computer with the code Dari Link shows",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPair(cmd.Context(), args[0], pairURL, !foreground, cmd.OutOrStdout())
		},
	}
	pair.Flags().StringVar(&pairURL, "url", defaultURL, "Dari service to pair with")
	pair.Flags().BoolVar(&foreground, "no-start", false, "Pair without starting dlink in the background")
	_ = pair.Flags().MarkHidden("no-start")
	var asJSON bool
	status := &cobra.Command{
		Use:   "status",
		Short: "Show whether this computer serves Dari Link",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runStatus(cmd.Context(), asJSON, cmd.OutOrStdout()) },
	}
	status.Flags().BoolVar(&asJSON, "json", false, "Print JSON")
	root.AddCommand(pair, status, newComputers(),
		&cobra.Command{
			Use:   "pause",
			Short: "Stop serving Dari Link until you resume",
			Args:  cobra.NoArgs,
			RunE:  func(cmd *cobra.Command, _ []string) error { return setPaused(cmd.Context(), true, cmd.OutOrStdout()) },
		},
		&cobra.Command{
			Use:   "resume",
			Short: "Serve Dari Link again, after a pause or a restart",
			Args:  cobra.NoArgs,
			RunE:  func(cmd *cobra.Command, _ []string) error { return setPaused(cmd.Context(), false, cmd.OutOrStdout()) },
		},
		&cobra.Command{
			Use:   "unpair",
			Short: "Stop serving Dari Link and forget the pairing",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return runUnpair(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
			},
		},
		&cobra.Command{
			Use:    "run",
			Short:  "Serve Dari Link in the foreground (what runs in the background)",
			Hidden: true,
			Args:   cobra.NoArgs,
			RunE:   func(cmd *cobra.Command, _ []string) error { return run(cmd.Context()) },
		},
		&cobra.Command{
			Use:    "stop",
			Short:  "Stop the dlink running in the background, until it is started again",
			Hidden: true,
			Args:   cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				s, err := state.Load()
				if err != nil {
					return err
				}
				return stopService(cmd.Context(), s)
			},
		},
		&cobra.Command{
			// The desktop apps and the installer run this dlink in place of an
			// earlier one, and only on a computer that serves Dari Link.
			Use:    "restart",
			Short:  "Run this dlink in the background, if this computer is paired and not paused",
			Hidden: true,
			Args:   cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				s, err := state.Load()
				if err != nil || !s.Paired() || s.Paused {
					return err
				}
				return startService(cmd.Context(), s)
			},
		},
	)
	return root
}

func runPair(ctx context.Context, code, base string, start bool, out io.Writer) error {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" {
		return errors.New("enter the pairing code Dari Link shows")
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if parsed, err := url.Parse(base); err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fmt.Errorf("--url: %q is not an http or https URL", base)
	}
	info, err := readInfo(ctx)
	if err != nil {
		return err
	}
	var pairing struct {
		DeviceToken string `json:"device_token"`
		RelayURL    string `json:"relay_url"`
		User        struct {
			Email string `json:"email"`
		} `json:"user"`
	}
	err = call(ctx, http.MethodPost, base+"/v1/link/devices/pair", "", map[string]string{
		"code": code, "gateway_id": info.ID, "name": info.Name, "platform": runtime.GOOS, "version": version,
	}, &pairing)
	var refused *httpError
	if errors.As(err, &refused) && (refused.status == http.StatusBadRequest || refused.status == http.StatusNotFound || refused.status == http.StatusGone) {
		return errors.New("that code is expired or was already used; get a new one from Dari Link")
	}
	if err != nil {
		return fmt.Errorf("pair this computer: %w", err)
	}
	if pairing.DeviceToken == "" || pairing.RelayURL == "" {
		return errors.New("pair this computer: the response has no device token or relay URL")
	}
	s, err := state.Load()
	if err != nil {
		return err
	}
	if err := state.Save(state.State{
		URL: base, RelayURL: pairing.RelayURL, DeviceToken: pairing.DeviceToken, UserEmail: pairing.User.Email,
		DeviceID: info.ID, DeviceName: info.Name, Key: s.Key,
	}); err != nil {
		return err
	}
	if start {
		if s, err = state.Load(); err != nil {
			return err
		}
		if err := startService(ctx, s); err != nil {
			return err
		}
	}
	with := ""
	if pairing.User.Email != "" {
		with = " with " + pairing.User.Email
	}
	fmt.Fprintf(out, "Paired%s. This computer serves your Dari Link apps while it is on.\n", with)
	if runtime.GOOS != "darwin" {
		fmt.Fprintln(out, "After a restart, run `dlink resume`.")
	}
	return nil
}

// Status is `dlink status --json`, which the desktop apps read.
type Status struct {
	Paired bool `json:"paired"`
	Paused bool `json:"paused"`
	// Relay is "connected", "connecting", "refused" (this computer was removed
	// from Dari Link), or "off" when dlink is not running.
	Relay     string `json:"relay"`
	UserEmail string `json:"user_email,omitempty"`
	// AddPlanURL is Dari Link's page for adding a plan to this computer.
	AddPlanURL string          `json:"add_plan_url"`
	Serving    service.Serving `json:"serving"`
}

func readStatus(ctx context.Context) (Status, error) {
	s, err := state.Load()
	if err != nil {
		return Status{}, err
	}
	base := s.URL
	if base == "" {
		base = defaultURL
	}
	status := Status{Paired: s.Paired(), Paused: s.Paused, Relay: "off", UserEmail: s.UserEmail, AddPlanURL: base + "/v1/link/connections/add"}
	if s.Paired() && !s.Paused {
		if running, err := service.Read(ctx, s); err == nil {
			status.Relay, status.Serving = running.Relay, running.Serving
		}
	}
	return status, nil
}

func runStatus(ctx context.Context, asJSON bool, out io.Writer) error {
	status, err := readStatus(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, status)
	}
	switch {
	case !status.Paired:
		fmt.Fprintln(out, "Not paired. Run `dlink pair CODE` with the code Dari Link shows.")
		return nil
	case status.Paused:
		fmt.Fprintln(out, "Link:      paused (`dlink resume` to serve again)")
	case status.Relay == "off":
		fmt.Fprintln(out, "Link:      off (dlink is not running; `dlink resume`)")
	case status.Relay == "refused":
		fmt.Fprintln(out, "Link:      off (this computer was removed from Dari Link; `dlink pair CODE` to bring it back)")
	default:
		fmt.Fprintf(out, "Link:      %s\n", status.Relay)
	}
	if status.UserEmail != "" {
		fmt.Fprintf(out, "Account:   %s\n", status.UserEmail)
	}
	return nil
}

func setPaused(ctx context.Context, paused bool, out io.Writer) error {
	s, err := state.Load()
	if err != nil {
		return err
	}
	if !s.Paired() {
		return errors.New("this computer is not paired; run `dlink pair CODE` with the code Dari Link shows")
	}
	s.Paused = paused
	if err := state.Save(s); err != nil {
		return err
	}
	if paused {
		if err := stopService(ctx, s); err != nil {
			return err
		}
		fmt.Fprintln(out, "Paused. This computer no longer serves Dari Link until you resume.")
		return nil
	}
	if err := startService(ctx, s); err != nil {
		return err
	}
	fmt.Fprintln(out, "Resumed. This computer serves Dari Link again.")
	return nil
}

func runUnpair(ctx context.Context, out, stderr io.Writer) error {
	s, err := state.Load()
	if err != nil {
		return err
	}
	if !s.Paired() {
		fmt.Fprintln(out, "This computer is not paired.")
		return nil
	}
	if err := stopService(ctx, s); err != nil {
		return err
	}
	err = call(ctx, http.MethodPost, s.URL+"/v1/link/devices/unpair", s.DeviceToken, nil, nil)
	var refused *httpError
	if err != nil && !(errors.As(err, &refused) && (refused.status == http.StatusUnauthorized || refused.status == http.StatusForbidden)) {
		// Forget it here anyway: Dari Link can remove the computer too.
		fmt.Fprintf(stderr, "Could not tell Dari this computer left (%v); remove it at %s/v1/link/connections\n", err, s.URL)
	}
	if err := state.Save(state.State{Key: s.Key}); err != nil {
		return err
	}
	fmt.Fprintln(out, "Unpaired. This computer no longer serves Dari Link.")
	return nil
}

// newComputers manages the computers paired to the Dari account the dari CLI
// is signed in to.
func newComputers() *cobra.Command {
	account := func(cmd *cobra.Command, method, path string, body, out any) error {
		info, err := readInfo(cmd.Context())
		if err != nil {
			return err
		}
		if info.Hosted == nil {
			return errors.New("sign in with `dari auth login` to manage your computers")
		}
		return call(cmd.Context(), method, info.Hosted.URL+"/v1/link/devices"+path, info.Hosted.Key, body, out)
	}
	computers := &cobra.Command{
		Use:   "computers",
		Short: "List the computers that serve your apps",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var listed map[string]any
			if err := account(cmd, http.MethodGet, "", nil, &listed); err != nil {
				return err
			}
			return printJSON(cmd.OutOrStdout(), listed)
		},
	}
	computers.AddCommand(&cobra.Command{
		Use:   "rename COMPUTER_ID NAME",
		Short: "Name a computer; \"\" goes back to the computer's own name",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var device struct {
				Name string `json:"name"`
			}
			if err := account(cmd, http.MethodPut, "/"+url.PathEscape(args[0]), map[string]string{"name": args[1]}, &device); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Named %s\n", device.Name)
			return nil
		},
	}, &cobra.Command{
		Use:   "remove COMPUTER_ID",
		Short: "Remove a computer from Dari Link; one that is on has its plans signed out",
		Long: "Removes one of your computers from Dari Link. A computer that is on has its plans signed out,\n" +
			"so they stop serving your apps and the agents you run there. One that is off keeps its plans\n" +
			"signed in; they stop serving your apps until you pair it again.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := account(cmd, http.MethodDelete, "/"+url.PathEscape(args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s\n", args[0])
			return nil
		},
	})
	return computers
}

func printJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

// httpError is a Dari service's refusal, in its own words.
type httpError struct {
	status  int
	message string
}

func (e *httpError) Error() string { return e.message }

// call sends JSON to the Dari service and decodes its answer into out.
func call(ctx context.Context, method, address, token string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "dlink/"+version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= 400 {
		var refusal struct {
			Detail any `json:"detail"`
			Error  struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &refusal)
		message := refusal.Error.Message
		if detail, ok := refusal.Detail.(string); message == "" && ok {
			message = detail
		}
		if message == "" {
			message = "Dari answered " + response.Status
		}
		return &httpError{response.StatusCode, message}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}
