//go:build !ios && !android

package acp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	acpSDK "github.com/kilingzhang/acp-sdk-go/acp"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

var (
	_ agentsvc.SessionRewindDriver = (*Driver)(nil)
	_ agentsvc.SessionBranchDriver = (*Driver)(nil)
	_ agentsvc.TurnAnchorReporter  = (*Session)(nil)
)

// grokCall sends one of Grok Build's ACP extensions. The method names and
// fields come from its source; they have not been run against a real Grok.
func grokCall(ctx context.Context, client *acpSDK.Client, method string, params map[string]any, out any) error {
	var raw json.RawMessage
	if err := client.Call(ctx, "_x.ai/"+method, params, &raw); err != nil {
		return err
	}
	var wrapped struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Result) > 0 {
		raw = wrapped.Result
	}
	return json.Unmarshal(raw, out)
}

func grokPrompts(ctx context.Context, client *acpSDK.Client, threadID string) ([]int, error) {
	var res struct {
		Points []struct {
			Index int `json:"prompt_index"`
		} `json:"rewind_points"`
	}
	if err := grokCall(ctx, client, "rewind/points", map[string]any{"sessionId": threadID}, &res); err != nil {
		return nil, err
	}
	out := make([]int, len(res.Points))
	for i, p := range res.Points {
		out[i] = p.Index
	}
	return out, nil
}

// recordTurnAnchor asks Grok for the number of the prompt that just finished.
func (s *Session) recordTurnAnchor(client *acpSDK.Client, threadID, turnID string) {
	if s.backend != BackendGrok || client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	prompts, err := grokPrompts(ctx, client, threadID)
	if err != nil || len(prompts) == 0 {
		return
	}
	s.mu.Lock()
	s.anchor.turnID = turnID
	s.anchor.at = agentproto.NativeAnchor{ThreadID: threadID, Start: strconv.Itoa(prompts[len(prompts)-1])}
	s.mu.Unlock()
}

// TurnAnchor returns where turnID stands in the agent's own session.
func (s *Session) TurnAnchor(turnID string) (agentproto.NativeAnchor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.anchor.at, turnID != "" && s.anchor.turnID == turnID
}

// openGrokThread opens a Grok conversation apart from the chat's live session.
func (d *Driver) openGrokThread(ctx context.Context, sess agentproto.Session, cwd, threadID string) (*Session, error) {
	profile := sess.UserSelection.Clone()
	if agentproto.EngineForProfile(profile) != agentproto.EngineGrok { // the chat has moved on to another agent
		driver, instance := agentproto.DriverAndInstanceForEngine(agentproto.EngineGrok)
		profile = agentproto.ExecutionProfile{Driver: driver, ProviderInstanceID: instance}
	}
	ps, err := d.OpenSession(ctx, agentsvc.ProviderSessionConfig{
		SessionID:            sess.ID + "-branch-tmp",
		ProviderInstanceID:   profile.ProviderInstanceID,
		Cwd:                  cwd,
		RuntimeMode:          sess.RuntimeMode,
		Profile:              profile,
		ResumeNativeThreadID: threadID,
	})
	if err != nil {
		return nil, err
	}
	if ps.NativeThreadID() != threadID {
		_ = ps.Close()
		return nil, errors.New("grok could not open the conversation")
	}
	return ps.(*Session), nil
}

// grokTarget is the prompt number a rollback starts at. Only Grok has them.
func grokTarget(sess agentproto.Session, at agentsvc.BranchPoint) (int, error) {
	target, err := strconv.Atoi(at.Drop.Start)
	if err != nil || !slices.Contains(sess.DistinctProviderEngines(), agentproto.EngineGrok) {
		return 0, agentsvc.ErrUnsupportedCapability
	}
	return target, nil
}

// RewindTo takes the prompts from the first removed one on out of a Grok
// conversation. Without the mode, Grok would also overwrite project files.
func (d *Driver) RewindTo(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at agentsvc.BranchPoint) error {
	target, err := grokTarget(sess, at)
	if err != nil {
		return err
	}
	ps, err := d.openGrokThread(ctx, sess, d.svc.ResolveSessionCwd(sess, proj), at.ThreadID)
	if err != nil {
		return err
	}
	defer func() { _ = ps.Close() }()
	var res struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := grokCall(ctx, ps.client, "rewind/execute", map[string]any{
		"sessionId": at.ThreadID, "targetPromptIndex": target, "force": true, "mode": "conversation_only",
	}, &res); err != nil {
		return err
	}
	if !res.Success {
		return errors.New("grok rewind failed: " + res.Error)
	}
	prompts, err := grokPrompts(ctx, ps.client, at.ThreadID)
	if err != nil {
		return err
	}
	if len(prompts) != target {
		return errors.New("grok rewind does not end at the kept message")
	}
	return nil
}

// BranchAt forks a Grok session just before the first removed prompt. The other
// ACP agents fork only the whole conversation.
func (d *Driver) BranchAt(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at agentsvc.BranchPoint) (string, error) {
	target, err := grokTarget(sess, at)
	if err != nil {
		return "", err
	}
	cwd := d.svc.ResolveSessionCwd(sess, proj)
	ps, err := d.openGrokThread(ctx, sess, cwd, at.ThreadID)
	if err != nil {
		return "", err
	}
	defer func() { _ = ps.Close() }()
	client := ps.client
	var res struct {
		NewSessionID string `json:"newSessionId"`
	}
	if err := grokCall(ctx, client, "session/fork", map[string]any{
		"sourceSessionId": at.ThreadID, "sourceCwd": cwd, "newCwd": cwd, "targetPromptIndex": target,
	}, &res); err != nil {
		return "", err
	}
	id := strings.TrimSpace(res.NewSessionID)
	if id == "" {
		return "", errors.New("grok fork returned no session")
	}
	// Load the branch and count its prompts: a Grok that ignored the target
	// would hand back the removed turns.
	if _, err := client.ResumeOrLoadSession(ctx, id, cwd, nil); err != nil {
		return "", err
	}
	prompts, err := grokPrompts(ctx, client, id)
	if err != nil {
		return "", err
	}
	if len(prompts) != target {
		return "", errors.New("grok fork does not end at the kept message")
	}
	return id, nil
}
