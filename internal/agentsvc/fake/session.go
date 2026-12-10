//go:build !ios && !android

package fake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"strings"

	"kong/internal/agentsvc"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
)

// Session translates one fakeagent.Session to and from Kong ProviderSession semantics.
type Session struct {
	driver             *Driver
	sdkSess            *fakeagent.Session
	sessionID          string
	providerInstanceID string
	serverID           string
	onEvent            func(agentproto.SessionEvent)
	onStep             func(agentsvc.StepEvent)
	onApproval         func(context.Context, agentsvc.ApprovalRequest) (agentproto.RequestDecision, error)
}

func (s *Session) Driver() string             { return agentproto.DriverFake }
func (s *Session) ProviderInstanceID() string { return s.providerInstanceID }
func (s *Session) ServerID() string           { return s.serverID }
func (s *Session) NativeThreadID() string     { return s.sdkSess.ThreadID() }
func (s *Session) Cwd() string                { return s.sdkSess.Cwd() }
func (s *Session) RuntimeMode() string        { return s.sdkSess.RuntimeMode() }
func (s *Session) CurrentModel() string       { return s.sdkSess.Model() }
func (s *Session) CurrentEffort() string      { return s.sdkSess.Effort() }
func (s *Session) Alive() bool                { return s.sdkSess != nil && s.sdkSess.Alive() }

// RunningBackgroundTaskCount returns the active background command count managed by fakeagent.
func (s *Session) RunningBackgroundTaskCount() int {
	if s.sdkSess == nil {
		return 0
	}
	return s.sdkSess.RunningBackgroundCount()
}

func (s *Session) SwitchModelInSession(_ context.Context, model, effort, _ string) error {
	if err := s.sdkSess.SwitchModel(model, effort); err != nil {
		if errors.Is(err, fakeagent.ErrUnsupported) {
			return agentsvc.ErrUnsupportedCapability
		}
		return err
	}
	return nil
}

func (s *Session) AttachMCP(_ context.Context, _, _ string) error {
	if !s.driver.Capabilities().SupportsDynamicMCP {
		return agentsvc.ErrDynamicMCPNotSupported
	}
	return nil
}

func toSDKTurnInput(req agentsvc.ProviderTurnRequest) fakeagent.TurnInput {
	media := make([]fakeagent.MediaItem, 0, len(req.Media))
	for _, m := range req.Media {
		media = append(media, fakeagent.MediaItem{
			Kind:       m.Kind,
			Path:       m.Path,
			URL:        m.URL,
			Name:       m.Name,
			MimeType:   m.MimeType,
			DurationMs: m.DurationMs,
		})
	}
	skills := make([]string, 0, len(req.Skills))
	for _, sk := range req.Skills {
		skills = append(skills, sk.Name)
	}
	mentions := make([]string, 0, len(req.Mentions))
	for _, mt := range req.Mentions {
		mentions = append(mentions, mt.Path)
	}
	return fakeagent.TurnInput{
		SessionID:      req.SessionID,
		TurnID:         req.TurnIDHint,
		Prompt:         req.Prompt,
		Model:          req.Model,
		Effort:         req.Effort,
		ServiceTier:    req.ServiceTier,
		ContextWindow:  req.ContextWindow,
		AlwaysThinking: req.AlwaysThinking,
		Ultracode:      req.Ultracode,
		RuntimeMode:    req.RuntimeMode,
		Media:          media,
		Skills:         skills,
		Mentions:       mentions,
	}
}

func (s *Session) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	return s.sdkSess.StartTurn(ctx, toSDKTurnInput(req))
}

func (s *Session) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	id, steered, err := s.sdkSess.SteerTurn(ctx, toSDKTurnInput(req))
	if errors.Is(err, fakeagent.ErrUnsupported) {
		return "", false, agentsvc.ErrUnsupportedCapability
	}
	return id, steered, err
}

func (s *Session) InterruptTurn(_ context.Context, turnID string) error {
	if err := s.sdkSess.InterruptTurn(turnID); err != nil {
		return err
	}
	if strings.TrimSpace(turnID) == "" && s.sdkSess != nil && s.sdkSess.RunningBackgroundCount() > 0 {
		s.sdkSess.StopBackgroundTask("", "Stopped from UI.")
	}
	return nil
}

func (s *Session) ForkSession(_ context.Context, opts agentsvc.ProviderForkOptions) (string, error) {
	forked, err := s.sdkSess.Fork("", opts.Model, opts.Effort, opts.RuntimeMode)
	if err != nil {
		if errors.Is(err, fakeagent.ErrUnsupported) {
			return "", agentsvc.ErrUnsupportedCapability
		}
		return "", err
	}
	return forked.ThreadID(), nil
}

func (s *Session) Close() error {
	if s.sdkSess != nil {
		_ = s.sdkSess.Close()
	}
	if s.driver != nil {
		s.driver.mu.Lock()
		delete(s.driver.sessions, s)
		s.driver.mu.Unlock()
	}
	return nil
}

func (s *Session) emit(ev agentproto.SessionEvent) {
	if s.onEvent == nil {
		return
	}
	if ev.SessionID == "" {
		ev.SessionID = s.sessionID
	}
	if ev.ThreadID == "" && s.sdkSess != nil {
		ev.ThreadID = s.sdkSess.ThreadID()
	}
	s.onEvent(ev)
}

func (s *Session) handleSDKEvent(raw fakeagent.Event) {
	if evSID := fakeagent.EventSessionID(raw); evSID != "" && s.sessionID != "" && evSID != s.sessionID {
		return
	}
	switch ev := raw.(type) {
	case fakeagent.TurnStartedEvent:
		if s.driver != nil {
			s.driver.maybeSeedDefaultRateLimits()
		}
		s.emit(agentproto.SessionEvent{Type: "turn_started", TurnID: ev.TurnID})
	case fakeagent.ThoughtDeltaEvent:
		if ev.Summary != "" {
			s.emit(agentproto.SessionEvent{
				Type: "reasoning_summary_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Summary,
			})
		}
		if ev.Delta != "" {
			s.emit(agentproto.SessionEvent{
				Type: "reasoning_text_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Delta,
			})
		}
	case fakeagent.ThoughtCompletedEvent:
		s.emit(agentproto.SessionEvent{
			Type:           "item_completed",
			TurnID:         ev.TurnID,
			ItemID:         ev.ItemID,
			DurationMs:     ev.DurationMs,
			ThoughtSummary: ev.Summary,
			ThoughtText:    ev.Text,
			Status:         "completed",
			Item: &agentproto.TurnItem{
				ID:             ev.ItemID,
				Kind:           "thought",
				Status:         "completed",
				ThoughtSummary: ev.Summary,
				ThoughtText:    ev.Text,
				DurationMs:     ev.DurationMs,
			},
		})
	case fakeagent.TextDeltaEvent:
		status := ""
		if ev.Phase == "commentary" {
			status = "commentary"
		}
		s.emit(agentproto.SessionEvent{
			Type: "agent_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Phase: ev.Phase, Status: status, Delta: ev.Delta,
		})
	case fakeagent.TextCompletedEvent:
		kind := "assistant"
		if ev.Phase == "commentary" {
			kind = "commentary"
		}
		var cit *agentproto.MemoryCitationMeta
		if len(ev.Citations) > 0 {
			entries := make([]agentproto.MemoryCitationEntryMeta, 0, len(ev.Citations))
			for _, ce := range ev.Citations {
				entries = append(entries, agentproto.MemoryCitationEntryMeta{
					Path: ce.Path, LineStart: ce.LineStart, LineEnd: ce.LineEnd, Note: ce.Note,
				})
			}
			cit = &agentproto.MemoryCitationMeta{Entries: entries}
		}
		s.emit(agentproto.SessionEvent{
			Type: "item_completed", TurnID: ev.TurnID, ItemID: ev.ItemID, Phase: ev.Phase, Text: ev.Text, Status: "completed",
			Item: &agentproto.TurnItem{ID: ev.ItemID, Kind: kind, Phase: ev.Phase, Text: ev.Text, Status: "completed", Citations: cit},
		})
	case fakeagent.CommandEvent:
		s.emitCommandEvent(ev)
	case fakeagent.CommandOutputDeltaEvent:
		s.emit(agentproto.SessionEvent{
			Type: "command_output_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Delta,
		})
	case fakeagent.FileChangeEvent:
		s.emitFileChangeEvent(ev)
	case fakeagent.MCPToolEvent:
		s.emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &agentproto.TurnItem{
			ID: ev.ItemID, Kind: "mcp_tool", ToolServer: ev.Server, ToolName: ev.Tool, Query: ev.Query, Output: ev.Output, Status: ev.Status, DurationMs: ev.DurationMs,
		})
	case fakeagent.WebSearchEvent:
		s.emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &agentproto.TurnItem{
			ID: ev.ItemID, Kind: "web_search", Query: ev.Query, Output: ev.Output, Status: ev.Status, DurationMs: ev.DurationMs,
		})
	case fakeagent.PlanEvent:
		s.emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &agentproto.TurnItem{
			ID: ev.ItemID, Kind: "plan", Source: ev.Source, Text: ev.Text, Status: ev.Status,
		})
	case fakeagent.ImageViewEvent:
		s.emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &agentproto.TurnItem{
			ID: ev.ItemID, Kind: "image_view", Query: ev.Path, Status: ev.Status,
		})
	case fakeagent.MCPAuthRequiredEvent:
		s.emit(agentproto.SessionEvent{
			Type: "mcp_auth_required", TurnID: ev.TurnID, Text: ev.ServerName,
		})
	case fakeagent.SubagentEvent:
		childKongID := ev.ChildSessionID
		if s.driver != nil {
			if upsertedID := s.driver.upsertChildFromSubagentEvent(s.sessionID, s.NativeThreadID(), ev.TurnID, ev); upsertedID != "" {
				childKongID = upsertedID
			}
		}
		s.emit(agentproto.SessionEvent{
			Type: "subagent_updated", TurnID: ev.TurnID, ItemID: ev.ItemID, Status: ev.Status,
			Item: &agentproto.TurnItem{
				ID: ev.ItemID, Kind: "subagent", Status: ev.Status,
				Subagents: []agentproto.SubagentStateMeta{{
					SubagentID: "fake:" + ev.SubagentID, SessionID: childKongID, ThreadID: ev.ChildThreadID,
					AgentPath: ev.AgentPath, Title: ev.Title, TaskType: ev.TaskType, Role: ev.Role,
					Origin: agentproto.SubagentOriginProviderNative,
					Status: ev.Status, Message: ev.Prompt, Result: ev.Result, Model: ev.Model, ReasoningEffort: ev.Effort,
					StartedAtMs: ev.StartedAtMs, CompletedAtMs: ev.CompletedAtMs,
				}},
			},
		})
	case fakeagent.CompactionEvent:
		s.emit(agentproto.SessionEvent{
			Type: "item_completed", TurnID: ev.TurnID, ItemID: ev.ItemID, Status: "completed",
			Item: &agentproto.TurnItem{
				ID: ev.ItemID, Kind: "compaction", Status: "completed",
				CompactedFromTokens: ev.CompactedFromTokens, CompactedToTokens: ev.CompactedToTokens,
			},
		})
	case fakeagent.TokenUsageEvent:
		cw := ev.ContextWindow
		agentsvc.EmitTokenUsage(s.emit, s.onStep, agentsvc.TokenUsageEmitInput{
			TurnID: ev.TurnID,
			Usage: &agentproto.TokenUsageSnapshot{
				TotalTokens:        ev.InputTokens + ev.OutputTokens,
				InputTokens:        ev.InputTokens,
				OutputTokens:       ev.OutputTokens,
				CachedInputTokens:  ev.CachedInputTokens,
				ModelContextWindow: agentsvc.ResolveContextWindowPtr(cw),
				UsageStatus:        "complete",
			},
			TurnTotal: ev.InputTokens + ev.OutputTokens,
		})
	case fakeagent.PromptSuggestionEvent:
		s.emit(agentproto.SessionEvent{Type: "prompt_suggestion", TurnID: ev.TurnID, Text: ev.Text})
	case fakeagent.RateLimitWarningEvent:
		if s.driver != nil {
			s.driver.reportRateLimitWindow("5h window", 82, ev.ResetAt)
		}
		s.emit(agentproto.SessionEvent{Type: "warning", TurnID: ev.TurnID, Text: ev.Message, WarningKey: ev.WarningKey, ResetAt: ev.ResetAt})
	case fakeagent.BackgroundTasksChangedEvent:
		s.emit(agentproto.SessionEvent{
			Type: "background_tasks_changed", TurnID: ev.TurnID, BackgroundTaskCount: ev.RunningCount,
		})
	case fakeagent.InteractionCancelledEvent:
		s.emit(agentproto.SessionEvent{
			Type: "request_resolved", TurnID: ev.TurnID, ItemID: ev.ItemID,
			RequestID: ev.RequestID, RequestKind: agentproto.PendingRequestKind(ev.Kind), Outcome: "cancelled",
		})
	case fakeagent.TurnCompletedEvent:
		s.emit(agentproto.SessionEvent{
			Type: "turn_completed", TurnID: ev.TurnID, Status: ev.Status, Error: ev.ErrorMessage, VerificationURL: ev.ErrorActionURL,
		})
	}
}

func (s *Session) emitItemStatus(turnID, itemID, status string, item *agentproto.TurnItem) {
	evType := "item_started"
	if status != "" && status != "running" {
		evType = "item_completed"
	}
	s.emit(agentproto.SessionEvent{
		Type:   evType,
		TurnID: turnID,
		ItemID: itemID,
		Status: status,
		Item:   item,
	})
}

func (s *Session) emitCommandEvent(ev fakeagent.CommandEvent) {
	actions := make([]agentproto.CommandActionMeta, 0, len(ev.Actions))
	for _, act := range ev.Actions {
		actions = append(actions, agentproto.CommandActionMeta{
			Kind: act.Kind, Path: act.Path, Name: act.Name, Query: act.Query, Command: act.Command,
		})
	}
	item := agentproto.TurnItem{
		ID: ev.ItemID, Kind: "command", ProcessID: ev.ProcessID, Command: ev.Command, Cwd: ev.Cwd, Output: ev.Output,
		Status: ev.Status, ExitCode: ev.ExitCode, DurationMs: ev.DurationMs, Actions: actions,
	}
	s.emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &item)
	if ev.Background && ev.Status != "" && ev.Status != "running" && s.driver != nil && s.driver.svc != nil {
		s.driver.svc.UpdatePersistedLocalItem(agentsvc.LocalHistoryNamespaceFake, s.sessionID, ev.TurnID, item)
	}
	if ev.Status != "" && ev.Status != "running" && s.onStep != nil {
		s.onStep(agentsvc.StepEvent{
			TurnID: ev.TurnID, ItemID: ev.ItemID, Kind: agentsvc.StepKindCommand,
			Command: ev.Command, Cwd: ev.Cwd, ExitCode: ev.ExitCode, Output: ev.Output, DurationMs: ev.DurationMs,
		})
	}
}

func (s *Session) emitFileChangeEvent(ev fakeagent.FileChangeEvent) {
	changes := make([]agentproto.FileChangeMeta, 0, len(ev.Changes))
	for _, ch := range ev.Changes {
		changes = append(changes, agentproto.FileChangeMeta{
			Path: ch.Path, Kind: ch.Kind, MovePath: ch.MovePath, Additions: ch.Additions, Deletions: ch.Deletions, Diff: ch.Diff,
		})
	}
	s.emitItemStatus(ev.TurnID, ev.ItemID, ev.Status, &agentproto.TurnItem{
		ID: ev.ItemID, Kind: "file_change", Status: ev.Status, Changes: changes,
	})
}

func (s *Session) handleSDKInteraction(ctx context.Context, req fakeagent.InteractionRequest) (fakeagent.InteractionDecision, error) {
	if s.onApproval == nil {
		return fakeagent.InteractionDecision{Action: "decline"}, nil
	}
	aReq := agentsvc.ApprovalRequest{
		RequestID:               req.ID,
		TurnID:                  req.TurnID,
		ItemID:                  req.ItemID,
		Kind:                    agentproto.PendingRequestKind(req.Kind),
		ToolName:                req.ToolName,
		Command:                 req.Command,
		Cwd:                     req.Cwd,
		DecisionReason:          req.Reason,
		IsUserInput:             req.Kind == fakeagent.InteractionUserInput,
		BypassOverride:          true,
		SuppressAlwaysAllowRule: !req.AllowSessionScope,
	}
	if len(req.Changes) > 0 {
		for _, ch := range req.Changes {
			aReq.Changes = append(aReq.Changes, agentproto.FileChangeMeta{
				Path: ch.Path, Kind: ch.Kind, MovePath: ch.MovePath, Additions: ch.Additions, Deletions: ch.Deletions, Diff: ch.Diff,
			})
		}
	}
	if len(req.Questions) > 0 {
		type wireOpt struct {
			Label       string `json:"label"`
			Description string `json:"description,omitempty"`
			Preview     string `json:"preview,omitempty"`
		}
		type wireQ struct {
			ID          string    `json:"id"`
			Header      string    `json:"header,omitempty"`
			Question    string    `json:"question"`
			MultiSelect bool      `json:"multiSelect,omitempty"`
			Options     []wireOpt `json:"options,omitempty"`
		}
		wqs := make([]wireQ, 0, len(req.Questions))
		for _, q := range req.Questions {
			opts := make([]wireOpt, 0, len(q.Options))
			for _, o := range q.Options {
				opts = append(opts, wireOpt{Label: o.Label, Description: o.Description, Preview: o.Preview})
			}
			wqs = append(wqs, wireQ{
				ID: q.ID, Header: q.Header, Question: q.Question, MultiSelect: q.IsMultiSelect, Options: opts,
			})
		}
		raw, _ := json.Marshal(struct {
			Questions []wireQ `json:"questions"`
		}{Questions: wqs})
		aReq.Arguments = raw
	} else if req.Kind == fakeagent.InteractionMCPElicitation {
		aReq.Arguments = buildMCPElicitationArgumentsJSON(req)
	}
	dec, err := s.onApproval(ctx, aReq)
	if err != nil {
		return fakeagent.InteractionDecision{}, err
	}
	return fakeagent.InteractionDecision{
		Action:     dec.Action,
		GrantScope: dec.GrantScope,
		Answers:    dec.Answers,
	}, nil
}

func buildMCPElicitationArgumentsJSON(req fakeagent.InteractionRequest) json.RawMessage {
	type oneOfItem struct {
		Const string `json:"const"`
		Title string `json:"title"`
	}
	var (
		propsBuf bytes.Buffer
		required []string
	)
	propsBuf.WriteByte('{')
	for i, f := range req.ElicitationFields {
		if i > 0 {
			propsBuf.WriteByte(',')
		}
		if f.Required {
			required = append(required, f.Name)
		}
		prop := map[string]any{
			"type":        f.Type,
			"title":       f.Title,
			"description": f.Description,
		}
		if f.Format != "" {
			prop["format"] = f.Format
		}
		if f.IsSecret {
			prop["writeOnly"] = true
		}
		if len(f.Options) > 0 {
			oneOf := make([]oneOfItem, 0, len(f.Options))
			for _, o := range f.Options {
				lbl := o.Label
				if lbl == "" {
					lbl = o.Value
				}
				oneOf = append(oneOf, oneOfItem{Const: o.Value, Title: lbl})
			}
			if strings.EqualFold(f.Type, "array") {
				prop["items"] = map[string]any{
					"type":  "string",
					"oneOf": oneOf,
				}
			} else {
				prop["oneOf"] = oneOf
			}
		}
		keyRaw, _ := json.Marshal(f.Name)
		valRaw, _ := json.Marshal(prop)
		propsBuf.Write(keyRaw)
		propsBuf.WriteByte(':')
		propsBuf.Write(valRaw)
	}
	propsBuf.WriteByte('}')

	schemaObj := struct {
		Type       string          `json:"type"`
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required,omitempty"`
	}{
		Type:       "object",
		Properties: json.RawMessage(propsBuf.Bytes()),
		Required:   required,
	}
	schemaRaw, _ := json.Marshal(schemaObj)
	env, _ := json.Marshal(struct {
		ServerName      string          `json:"serverName,omitempty"`
		Message         string          `json:"message,omitempty"`
		Mode            string          `json:"mode,omitempty"`
		URL             string          `json:"url,omitempty"`
		RequestedSchema json.RawMessage `json:"requestedSchema"`
	}{
		ServerName:      req.ServerName,
		Message:         req.Reason,
		Mode:            req.ElicitationMode,
		URL:             req.ElicitationURL,
		RequestedSchema: json.RawMessage(schemaRaw),
	})
	return env
}
