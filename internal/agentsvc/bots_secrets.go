//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botsecrets"
	"kong/internal/sealedfile"
	"kong/locales"
)

// An API key comes through a card in the chat, and reaches only the commands
// a bot runs with secret_run. Package botsecrets keeps it. A website's sign-in
// is the user's own, in the bot's browser: see bots_handover.go.

const (
	secretsFile = "secrets.sealed"

	secretRunTimeout    = 2 * time.Minute
	maxSecretRunTimeout = 10 * time.Minute
	maxSecretRunRunes   = 60000
)

// openBotSecrets reads the names of the secrets in the background, because
// the system's key store may have to ask the user first.
func (s *Service) openBotSecrets() {
	m := s.bots
	path := filepath.Join(m.files.root, secretsFile)
	m.secrets = botsecrets.New(sealedfile.Open(path, sealedfile.NewKeys(s.stateDir)), s.currentTime)
	if _, err := os.Stat(path); err != nil {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if _, err := m.secrets.List(); err != nil {
			s.diagEvent("agent", "bots.secrets_load_failed", map[string]any{"error": err.Error()})
			return
		}
		s.notifyBotsChanged()
	}()
}

type secretRequestArgs struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Replace     bool   `json:"replace"`
}

// HandleSecretRequest shows the card that asks the user for a secret.
func (s *Service) HandleSecretRequest(sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(sessionID, "secret_request")
	if err != nil {
		return nil, err
	}
	var args secretRequestArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	ask := agentproto.BotSecretAsk{ID: newBotRandomID(agentproto.BotSecretIDPrefix, 10), CreatedAtMs: s.currentTime().UnixMilli()}
	if ask.Name, err = agentproto.NormalizeSecretName(args.Name); err != nil {
		return nil, err
	}
	if ask.Description, err = agentproto.NormalizeSecretDescription(args.Description); err != nil {
		return nil, err
	}
	if u, err := url.Parse(strings.TrimSpace(args.URL)); err == nil && u.Scheme == "https" && u.Hostname() != "" {
		ask.URL = u.String()
	}
	have, err := s.bots.secrets.List()
	if err != nil {
		return nil, err
	}
	if !args.Replace && slices.ContainsFunc(have, func(x agentproto.BotSecret) bool { return x.Name == ask.Name }) {
		return json.Marshal(map[string]any{"state": "saved", "note": "The user saved it already. Use it with secret_run. When it no longer works, ask again with replace."})
	}
	m := s.bots
	m.mu.Lock()
	waiting := slices.ContainsFunc(m.meta.SecretAsks[b.ID], func(a agentproto.BotSecretAsk) bool { return a.Name == ask.Name && !a.Saved })
	if !waiting {
		if m.meta.SecretAsks == nil {
			m.meta.SecretAsks = map[string][]agentproto.BotSecretAsk{}
		}
		list := append(slices.Clone(m.meta.SecretAsks[b.ID]), ask)
		m.meta.SecretAsks[b.ID] = list[max(0, len(list)-agentproto.MaxBotSecretAsks):]
		err = s.saveBotsLocked()
	}
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if waiting {
		return json.Marshal(map[string]any{"state": "waiting", "note": "The card is in your chat already. End your turn; you go on when the user has saved it."})
	}
	s.emitSecretAsk(b, ask)
	if !s.TurnUserDirected(b.ChatSessionID) {
		s.noteBotMessage(b, botMessageNote{text: locales.In(b.Language).BotsSecretAskNote(ask.Name), unread: true, tell: true})
	}
	return json.Marshal(map[string]any{"state": "waiting", "note": "The user sees a card below your message to enter it. Say in a sentence where they find the key and what you will do with it, then end your turn. You go on when they have saved it."})
}

func (s *Service) emitSecretAsk(b agentproto.Bot, ask agentproto.BotSecretAsk) {
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:      agentproto.SchedulerModuleBot,
		EventKind:   agentproto.BotEventSecret,
		Title:       ask.Name,
		CreatedAtMs: s.currentTime().UnixMilli(),
		Bot:         &agentproto.BotEventDetail{BotID: b.ID, Secret: &ask},
	})
	s.notifyBotsChangedSoon()
}

// SaveBotSecret saves a secret the user entered, marks the cards that asked
// for it, and lets the bots that wait for it go on.
func (s *Service) SaveBotSecret(ctx context.Context, in agentproto.BotSecretSaveInput) (agentproto.BotSecret, error) {
	saved, err := s.bots.secrets.Save(in)
	if err != nil {
		return saved, err
	}
	if in.Value != nil {
		type done struct {
			botID string
			ask   agentproto.BotSecretAsk
		}
		var answered []done
		m := s.bots
		m.mu.Lock()
		for botID, list := range m.meta.SecretAsks {
			for i := range list {
				if list[i].Name == saved.Name && !list[i].Saved {
					list[i].Saved = true
					answered = append(answered, done{botID, list[i]})
				}
			}
		}
		if len(answered) > 0 {
			err = s.saveBotsLocked()
		}
		m.mu.Unlock()
		for _, d := range answered {
			if b, ok := s.Bot(d.botID); ok {
				s.emitSecretAsk(b, d.ask)
				s.botGoesOn(ctx, b, d.ask.ID, d.ask.CreatedAtMs, locales.In(b.Language).BotsSecretSavedMessage(saved.Name))
			}
		}
	}
	s.notifyBotsChanged()
	return saved, err
}

// RemoveBotSecret deletes a secret.
func (s *Service) RemoveBotSecret(name string) error {
	err := s.bots.secrets.Remove(name)
	s.notifyBotsChanged()
	return err
}

type secretRunArgs struct {
	Command        string   `json:"command"`
	Secrets        []string `json:"secrets"`
	Reason         string   `json:"reason"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}

func (s *Service) parseSecretRun(raw json.RawMessage) (secretRunArgs, botsecrets.Use, error) {
	var args secretRunArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return args, botsecrets.Use{}, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	if strings.TrimSpace(args.Command) == "" || len(args.Secrets) == 0 {
		return args, botsecrets.Use{}, &agentproto.BotInvalidError{Field: "args", Reason: "give the command and the names of the secrets it needs"}
	}
	use, missing, err := s.bots.secrets.Use(args.Secrets)
	if err == nil && len(missing) > 0 {
		err = &agentproto.BotInvalidError{Field: "secrets", Reason: "there is no " + strings.Join(missing, ", ") + ". Ask the user for it with secret_request"}
	}
	return args, use, err
}

// HandleSecretRun runs a command with secrets in its environment and takes
// their values out of what it printed.
func (s *Service) HandleSecretRun(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	if _, err := s.botOfSession(sessionID, "secret_run"); err != nil {
		return nil, err
	}
	args, use, err := s.parseSecretRun(raw)
	if err != nil {
		return nil, err
	}
	timeout := secretRunTimeout
	if args.TimeoutSeconds > 0 {
		timeout = min(time.Duration(args.TimeoutSeconds)*time.Second, maxSecretRunTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := s.botShell(ctx, args.Command)
	if err != nil {
		return nil, err
	}
	cmd.Env = use.Env(cmd.Env)
	var printed limitedBotOutput
	cmd.Stdout, cmd.Stderr = &printed, &printed
	err = cmd.Run()
	// Output that was cut may end in the middle of a value, so its end goes too.
	text := printed.String()
	if printed.Len() >= maxBotWatchRead {
		text = use.ScrubCut(text)
	} else {
		text = use.Scrub(text)
	}
	out := map[string]any{"output": agentproto.TruncateRunes(text, maxSecretRunRunes), "exit_code": 0}
	if err != nil {
		if ctx.Err() != nil {
			out["problem"] = fmt.Sprintf("it was stopped after %s", timeout)
		}
		out["exit_code"] = -1
		if cmd.ProcessState != nil {
			out["exit_code"] = cmd.ProcessState.ExitCode()
		} else {
			return nil, errors.New(use.Scrub(err.Error()))
		}
	}
	return json.Marshal(out)
}

// reviewSecretRun describes a command with secrets to Auto Review.
func (s *Service) reviewSecretRun(raw json.RawMessage) (shown json.RawMessage, err error) {
	args, use, err := s.parseSecretRun(raw)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(use.Secrets))
	for _, x := range use.Secrets {
		if x.Description != "" {
			x.Name += " (" + x.Description + ")"
		}
		names = append(names, x.Name)
	}
	in := map[string]any{"command": args.Command, "secrets": strings.Join(names, ", ")}
	if args.Reason != "" {
		in["reason"] = args.Reason
	}
	return json.Marshal(in)
}

// botSecretsNote lists the secrets a bot can use, one line each.
func botSecretsNote(list []agentproto.BotSecret) []string {
	var out []string
	for _, x := range list {
		line := "- " + x.Name
		if x.Description != "" {
			line += ": " + x.Description
		}
		out = append(out, line)
	}
	return out
}
