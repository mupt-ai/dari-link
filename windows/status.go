package main

import (
	"context"
	"encoding/json"
	"strings"
)

// linkStatus is the part of the CLIs' status the tray reads.
type linkStatus struct {
	Paired    bool   `json:"paired"`
	Paused    bool   `json:"paused"`
	Gateway   string `json:"gateway"`
	Relay     string `json:"relay"`
	UserEmail string `json:"user_email"`
	Plans     []struct {
		Provider     string `json:"provider"`
		Label        string `json:"label"`
		AccountEmail string `json:"account_email"`
	} `json:"plans"`
}

type linkState int

const (
	stateOff linkState = iota
	stateConnecting
	statePaused
	stateOnline
)

func (s linkStatus) state() linkState {
	switch {
	case s.Paused:
		return statePaused
	case s.Gateway != "running":
		return stateOff
	case s.Relay == "connected":
		return stateOnline
	case s.Relay == "connecting":
		return stateConnecting
	}
	return stateOff
}

// needsSignIn is whether "Sign In" is what this computer needs before apps can
// reach it. Dari turned it away when the relay refused it.
func (s linkStatus) needsSignIn() bool { return !s.Paired || s.Relay == "refused" }

func (state linkState) title() string {
	switch state {
	case stateOnline:
		return "Online"
	case stateConnecting:
		return "Connecting…"
	case statePaused:
		return "Paused"
	}
	return "Offline"
}

// kinds are the plans this computer can sign in to, as `dari accounts` calls them.
var kinds = map[string]string{
	"anthropic_claude_code": "Claude",
	"openai_codex":          "ChatGPT",
	"xai_grok":              "Grok",
	"meta_muse":             "Muse",
	"opencode_go":           "OpenCode Go",
	"vercel_token_pass":     "Token Pass",
}

// planTitle is a plan's kind, then which account it is: "ChatGPT · ada@example.com".
func planTitle(provider, label, email string) string {
	name := kinds[provider]
	if name == "" {
		words := strings.Split(provider, "_")
		for i, word := range words {
			if word != "" {
				words[i] = strings.ToUpper(word[:1]) + word[1:]
			}
		}
		name = strings.Join(words, " ")
	}
	for _, which := range []string{label, email} {
		if which != "" {
			return name + " · " + which
		}
	}
	return name
}

// readFields is `dari gateway status --json`, which has the plans on this
// computer, and `dlink status --json`, which has its Dari Link connection, as
// one. The account is Dari Link's: who dari is signed in as says nothing about
// which apps reach this computer.
func readFields(ctx context.Context, dari, dlink runner) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	out, err := dari(ctx, "gateway", "status", "--json")
	if err == nil {
		err = json.Unmarshal(out, &fields)
	}
	if err != nil {
		return nil, err
	}
	delete(fields, "user_email")
	delete(fields, "signed_in")
	if out, err = dlink(ctx, "status", "--json"); err != nil {
		return nil, err
	}
	return fields, json.Unmarshal(out, &fields)
}

// readStatus is the current status.
func readStatus(ctx context.Context, dari, dlink runner) (linkStatus, error) {
	var status linkStatus
	fields, err := readFields(ctx, dari, dlink)
	if err != nil {
		return status, err
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return status, err
	}
	return status, json.Unmarshal(raw, &status)
}
