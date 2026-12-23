//go:build !ios && !android

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

var (
	_ agentsvc.SessionBranchDriver = (*Driver)(nil)
	_ agentsvc.TurnAnchorReporter  = (*Session)(nil)
)

const piEntriesTimeout = 2 * time.Second

type piEntry struct {
	ID      string `json:"id"`
	Message *struct {
		Role string `json:"role"`
	} `json:"message"`
}

// piEntries lists the session's entries after since, oldest first.
func piEntries(ctx context.Context, client *rpcClient, since string) ([]piEntry, error) {
	var fields map[string]any
	if since != "" {
		fields = map[string]any{"since": since}
	}
	resp, err := client.Call(ctx, "get_entries", fields)
	if err != nil {
		return nil, err
	}
	var data struct {
		Entries []piEntry `json:"entries"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return nil, err
	}
	return data.Entries, nil
}

func (s *Session) loadLeafEntry(ctx context.Context, client *rpcClient) {
	ctx, cancel := context.WithTimeout(ctx, piEntriesTimeout)
	defer cancel()
	if entries, err := piEntries(ctx, client, ""); err == nil && len(entries) > 0 {
		s.mu.Lock()
		s.saved.leafID = entries[len(entries)-1].ID
		s.mu.Unlock()
	}
}

// recordTurnAnchor reads the entries the ending turn added. A resumed session
// whose earlier entries could not be read gets no anchor rather than a guess.
func (s *Session) recordTurnAnchor() {
	s.mu.Lock()
	client, turnID, since, thread := s.client, s.activeTurnID, s.saved.leafID, s.nativeThreadID
	skip := !s.alive || client == nil || turnID == "" || (s.saved.resumed && since == "")
	s.mu.Unlock()
	if skip {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), piEntriesTimeout)
	defer cancel()
	entries, err := piEntries(ctx, client, since)
	if err != nil || len(entries) == 0 {
		return
	}
	i := slices.IndexFunc(entries, func(e piEntry) bool { return e.Message != nil && e.Message.Role == "user" })
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved.leafID = entries[len(entries)-1].ID
	if i >= 0 {
		s.saved.anchorTurnID = turnID
		s.saved.anchor = agentproto.NativeAnchor{ThreadID: thread, Start: entries[i].ID, End: s.saved.leafID}
	}
}

// TurnAnchor returns where turnID stands in Pi's own session file.
func (s *Session) TurnAnchor(turnID string) (agentproto.NativeAnchor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saved.anchor, turnID != "" && s.saved.anchorTurnID == turnID
}

// BranchAt forks the session just before the first removed message, into a new
// session file.
func (d *Driver) BranchAt(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at agentsvc.BranchPoint) (string, error) {
	if at.Drop.Start == "" {
		return "", agentsvc.ErrUnsupportedCapability
	}
	ps, err := d.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:            sess.ID + "-branch-tmp",
		ProviderInstanceID:   sess.UserSelection.ProviderInstanceID,
		Cwd:                  d.svc.ResolveSessionCwd(sess, proj),
		RuntimeMode:          sess.RuntimeMode,
		ResumeNativeThreadID: at.ThreadID,
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = ps.Close() }()
	client := ps.(*Session).client
	resp, err := client.Call(ctx, "fork", map[string]any{"entryId": at.Drop.Start})
	if err != nil {
		return "", err
	}
	if !resp.Success {
		return "", fmt.Errorf("pi fork: %s", resp.Error)
	}
	var fork struct {
		Cancelled bool `json:"cancelled"`
	}
	if json.Unmarshal(resp.Data, &fork) == nil && fork.Cancelled {
		return "", errors.New("a Pi extension cancelled the fork")
	}
	resp, err = client.Call(ctx, "get_state", nil)
	if err != nil {
		return "", err
	}
	var st piStateData
	if err := json.Unmarshal(resp.Data, &st); err != nil {
		return "", err
	}
	file := strings.TrimSpace(st.SessionFile)
	if file == "" || file == at.ThreadID {
		return "", errors.New("pi fork did not make a new session file")
	}
	entries, err := piEntries(ctx, client, "")
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(entries, func(e piEntry) bool { return e.ID == at.Drop.Start }) {
		return "", errors.New("pi fork still holds the removed message")
	}
	return file, nil
}
