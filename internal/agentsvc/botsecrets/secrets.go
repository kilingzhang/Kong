//go:build !ios && !android

// Package botsecrets keeps the API keys and tokens the user gives their bots
// for commands. Their values go in and are never listed again.
package botsecrets

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/sealedfile"
)

// Store is the secrets of one computer. It is safe for concurrent use.
type Store struct {
	file *sealedfile.File
	now  func() time.Time
	mu   sync.Mutex
	all  map[string]secret // nil until read
}

// New prepares a store. Nothing is read yet.
func New(file *sealedfile.File, now func() time.Time) *Store { return &Store{file: file, now: now} }

// secret is a secret with its value.
type secret struct {
	agentproto.BotSecret
	Value string `json:"value"`
}

type secretsFile struct {
	Secrets map[string]secret `json:"secrets"`
}

// read returns the secrets. A file whose key is gone is set aside, so the
// user can start again instead of being stuck.
func (s *Store) read() (map[string]secret, error) {
	if s.all != nil {
		return s.all, nil
	}
	var doc secretsFile
	if err := s.file.Load(&doc); errors.Is(err, sealedfile.ErrUnreadable) {
		doc = secretsFile{}
		if err := s.file.SetAside(); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if s.all = doc.Secrets; s.all == nil {
		s.all = map[string]secret{}
	}
	return s.all, nil
}

// List returns the secrets by name, without their values.
func (s *Store) List() ([]agentproto.BotSecret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return nil, err
	}
	return list(all), nil
}

// Known lists what was read so far, without waiting for the key store.
func (s *Store) Known() []agentproto.BotSecret {
	s.mu.Lock()
	defer s.mu.Unlock()
	return list(s.all)
}

func list(all map[string]secret) []agentproto.BotSecret {
	out := make([]agentproto.BotSecret, 0, len(all))
	for _, x := range all {
		out = append(out, x.BotSecret)
	}
	slices.SortFunc(out, func(a, b agentproto.BotSecret) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Save adds a secret or replaces what is given.
func (s *Store) Save(in agentproto.BotSecretSaveInput) (agentproto.BotSecret, error) {
	name, err := agentproto.NormalizeSecretName(in.Name)
	if err != nil {
		return agentproto.BotSecret{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return agentproto.BotSecret{}, err
	}
	x, had := all[name]
	x.Name = name
	if in.Value != nil {
		if x.Value, err = agentproto.NormalizeSecretValue(*in.Value); err != nil {
			return x.BotSecret, err
		}
	}
	if x.Value == "" {
		return x.BotSecret, &agentproto.BotInvalidError{Field: "value", Reason: "enter the value"}
	}
	if in.Description != nil {
		if x.Description, err = agentproto.NormalizeSecretDescription(*in.Description); err != nil {
			return x.BotSecret, err
		}
	}
	if !had && len(all) >= agentproto.MaxBotSecrets {
		return x.BotSecret, &agentproto.BotInvalidError{Field: "name", Reason: "there are too many secrets"}
	}
	x.UpdatedAtMs = s.now().UnixMilli()
	return x.BotSecret, s.keep(all, func(next map[string]secret) { next[name] = x })
}

// Remove deletes a secret.
func (s *Store) Remove(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return err
	}
	if _, ok := all[name]; !ok {
		return agentproto.ErrBotSecretNotFound
	}
	return s.keep(all, func(next map[string]secret) { delete(next, name) })
}

func (s *Store) keep(all map[string]secret, change func(map[string]secret)) error {
	next := make(map[string]secret, len(all)+1)
	for name, x := range all {
		next[name] = x
	}
	change(next)
	if err := s.file.Save(secretsFile{Secrets: next}); err != nil {
		return err
	}
	s.all = next
	return nil
}

// Use is the secrets one command gets.
type Use struct {
	Secrets []agentproto.BotSecret
	values  map[string]string
}

// Use returns the named secrets. missing has the names there is no secret for.
func (s *Store) Use(names []string) (u Use, missing []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.read()
	if err != nil {
		return u, nil, err
	}
	u.values = map[string]string{}
	for _, raw := range names {
		name := strings.ToUpper(strings.TrimSpace(raw))
		x, ok := all[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		if _, twice := u.values[name]; !twice {
			u.values[name] = x.Value
			u.Secrets = append(u.Secrets, x.BotSecret)
		}
	}
	return u, missing, nil
}

// Env adds the secrets to a command's environment.
func (u Use) Env(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		_, ours := u.values[strings.ToUpper(name)]
		return ours
	})
	for name, value := range u.values {
		out = append(out, name+"="+value)
	}
	return out
}

// ScrubCut is Scrub for output that was cut off, where the end can hold the
// beginning of a value.
func (u Use) ScrubCut(text string) string {
	text = u.Scrub(text)
	longest := 0
	for _, value := range u.values {
		longest = max(longest, len(value)*3) // the longest form, percent-encoded
	}
	return strings.ToValidUTF8(text[:max(0, len(text)-longest)], "")
}

// minScrubbed is the shortest part of a value that is looked for by itself.
const minScrubbed = 8

// Scrub takes the values out of a text, also in the forms commands commonly
// print them in. It keeps an honest command from leaking a secret into the
// chat; it cannot stop one that sets out to hide it.
func (u Use) Scrub(text string) string {
	type form struct{ text, name string }
	var forms []form
	for name, value := range u.values {
		forms = append(forms, form{value, name})
		for line := range strings.Lines(value) { // a key file is often shown line by line
			if line = strings.TrimSpace(line); len(line) >= minScrubbed && line != value {
				forms = append(forms, form{line, name})
			}
		}
		if len(value) < minScrubbed {
			continue
		}
		quoted, _ := json.Marshal(value)
		for _, enc := range []string{
			strings.Trim(string(quoted), `"`), url.QueryEscape(value), url.PathEscape(value), hex.EncodeToString([]byte(value)),
			strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(value)), "="), base64.RawURLEncoding.EncodeToString([]byte(value)),
		} {
			if enc != value {
				forms = append(forms, form{enc, name})
			}
		}
	}
	// The longest first, so that no part of a value is left over.
	slices.SortFunc(forms, func(a, b form) int {
		if len(a.text) != len(b.text) {
			return len(b.text) - len(a.text)
		}
		return strings.Compare(a.text+a.name, b.text+b.name)
	})
	for _, f := range forms {
		text = strings.ReplaceAll(text, f.text, "["+f.name+"]")
	}
	return text
}
