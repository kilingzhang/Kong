//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package fake

import (
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
)

type childSubagentRecord struct {
	sdkSessionID  string
	sdkThreadID   string
	kongSessionID string
	turnID        string
	turnStatus    string
	startedAtMs   int64
	completedAtMs int64
	prompt        string
	itemOrder     []string
	itemsByID     map[string]*agentproto.TurnItem
}

func (r *childSubagentRecord) ensureItem(id, kind string) *agentproto.TurnItem {
	if id == "" {
		id = "item"
	}
	if r.itemsByID == nil {
		r.itemsByID = make(map[string]*agentproto.TurnItem)
	}
	if it := r.itemsByID[id]; it != nil {
		if it.Kind == "" {
			it.Kind = kind
		}
		return it
	}
	it := &agentproto.TurnItem{ID: id, Kind: kind}
	r.itemsByID[id] = it
	r.itemOrder = append(r.itemOrder, id)
	return it
}

func (r *childSubagentRecord) buildTurnSnapshot() agentproto.HydrateTurn {
	items := make([]agentproto.TurnItem, 0, len(r.itemOrder))
	for _, id := range r.itemOrder {
		if it := r.itemsByID[id]; it != nil {
			cp := *it
			cp.Actions = slices.Clone(it.Actions)
			cp.Changes = slices.Clone(it.Changes)
			items = append(items, cp)
		}
	}
	turnID := r.turnID
	if turnID == "" {
		turnID = "sub-turn-" + r.sdkSessionID
	}
	status := r.turnStatus
	if status == "" {
		status = "inProgress"
	}
	return agentproto.HydrateTurn{
		TurnID:        turnID,
		Status:        status,
		StartedAtMs:   r.startedAtMs,
		CompletedAtMs: r.completedAtMs,
		Items:         items,
	}
}

func (d *Driver) upsertChildFromSubagentEvent(parentSessionID, parentThreadID, parentTurnID string, ev fakeagent.SubagentEvent) string {
	if d == nil || d.svc == nil || ev.ChildSessionID == "" {
		return ""
	}
	d.childMu.Lock()
	rec := d.children[ev.ChildSessionID]
	if rec == nil {
		rec = &childSubagentRecord{
			sdkSessionID: ev.ChildSessionID,
			sdkThreadID:  ev.ChildThreadID,
			itemsByID:    make(map[string]*agentproto.TurnItem),
		}
		d.children[ev.ChildSessionID] = rec
	}
	if rec.prompt == "" && strings.TrimSpace(ev.Prompt) != "" {
		rec.prompt = strings.TrimSpace(ev.Prompt)
	}
	if rec.startedAtMs == 0 && ev.StartedAtMs > 0 {
		rec.startedAtMs = ev.StartedAtMs
	}
	d.childMu.Unlock()

	subID := ev.SubagentID
	if subID == "" {
		subID = ev.ChildSessionID
	}
	upserted, _, _, err := d.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parentSessionID,
		ParentThreadID:  parentThreadID,
		ParentTurnID:    parentTurnID,
		ThreadID:        ev.ChildThreadID,
		SubagentID:      "fake:" + subID,
		TaskType:        ev.TaskType,
		AgentPath:       ev.AgentPath,
		Role:            ev.Role,
		Title:           ev.Title,
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          ev.Status,
		Model:           ev.Model,
		ReasoningEffort: ev.Effort,
		Prompt:          ev.Prompt,
		Result:          ev.Result,
		StartedAtMs:     ev.StartedAtMs,
		CompletedAtMs:   ev.CompletedAtMs,
		AllowReopen:     true,
	})
	if err != nil || upserted.ID == "" {
		return ""
	}

	d.childMu.Lock()
	rec.kongSessionID = upserted.ID
	var initialTurns []agentproto.HydrateTurn
	var live []agentproto.SessionEvent
	if rec.prompt != "" && rec.turnID != "" && rec.itemsByID[rec.turnID+"-user"] == nil {
		userItem := rec.ensureItem(rec.turnID+"-user", "user")
		userItem.Text = rec.prompt
		userItem.Status = "completed"
		userItem.StartedAtMs = rec.startedAtMs
		uCopy := *userItem
		live = append(live, agentproto.SessionEvent{
			Type:   "item_completed",
			TurnID: rec.turnID,
			ItemID: userItem.ID,
			Text:   userItem.Text,
			Status: "user",
			Item:   &uCopy,
		})
		initialTurns = []agentproto.HydrateTurn{rec.buildTurnSnapshot()}
	}
	d.childMu.Unlock()

	if len(initialTurns) > 0 {
		d.svc.SyncSubagentChildTranscript(upserted.ID, initialTurns, live)
	}
	return upserted.ID
}

func (d *Driver) handleChildSessionEvent(parent fakeagent.ParentSubagentMeta, childSess *fakeagent.Session, raw fakeagent.Event) {
	if d == nil || d.svc == nil || childSess == nil {
		return
	}
	sdkChildID := childSess.SessionID()
	d.childMu.Lock()
	rec := d.children[sdkChildID]
	if rec == nil {
		rec = &childSubagentRecord{
			sdkSessionID: sdkChildID,
			sdkThreadID:  childSess.ThreadID(),
			itemsByID:    make(map[string]*agentproto.TurnItem),
		}
		d.children[sdkChildID] = rec
	}
	kongID := rec.kongSessionID
	d.childMu.Unlock()

	if kongID == "" {
		subID := parent.SubagentID
		if subID == "" {
			subID = sdkChildID
		}
		upserted, _, _, err := d.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
			ParentSessionID: parent.ParentSessionID,
			ParentTurnID:    parent.ParentTurnID,
			ThreadID:        childSess.ThreadID(),
			SubagentID:      "fake:" + subID,
			TaskType:        parent.TaskType,
			AgentPath:       parent.AgentPath,
			Role:            parent.Role,
			Title:           parent.Title,
			Origin:          agentproto.SubagentOriginProviderNative,
			Status:          agentproto.SubagentStatusRunning,
			Model:           childSess.Model(),
			ReasoningEffort: childSess.Effort(),
			StartedAtMs:     time.Now().UnixMilli(),
			AllowReopen:     true,
		})
		if err != nil || upserted.ID == "" {
			return
		}
		kongID = upserted.ID
		d.childMu.Lock()
		rec.kongSessionID = kongID
		d.childMu.Unlock()
	}

	d.childMu.Lock()
	live := applyChildEventToRecordLocked(rec, raw)
	turn := rec.buildTurnSnapshot()
	d.childMu.Unlock()

	d.svc.SyncSubagentChildTranscript(kongID, []agentproto.HydrateTurn{turn}, live)
}

func applyChildEventToRecordLocked(rec *childSubagentRecord, raw fakeagent.Event) []agentproto.SessionEvent {
	nowMs := time.Now().UnixMilli()
	var live []agentproto.SessionEvent

	switch ev := raw.(type) {
	case fakeagent.TurnStartedEvent:
		if ev.TurnID != "" {
			rec.turnID = ev.TurnID
		}
		if rec.startedAtMs == 0 {
			rec.startedAtMs = nowMs
		}
		rec.turnStatus = "inProgress"
		if strings.TrimSpace(ev.Prompt) != "" {
			rec.prompt = strings.TrimSpace(ev.Prompt)
		}
		if rec.turnID != "" {
			live = append(live, agentproto.SessionEvent{Type: "turn_started", TurnID: rec.turnID})
			if rec.prompt != "" && rec.itemsByID[rec.turnID+"-user"] == nil {
				u := rec.ensureItem(rec.turnID+"-user", "user")
				u.Text = rec.prompt
				u.Status = "completed"
				u.StartedAtMs = rec.startedAtMs
				cp := *u
				live = append(live, agentproto.SessionEvent{
					Type: "item_completed", TurnID: rec.turnID, ItemID: u.ID, Text: u.Text, Status: "user", Item: &cp,
				})
			}
		}

	case fakeagent.ThoughtDeltaEvent:
		it := rec.ensureItem(ev.ItemID, "thought")
		it.Status = "running"
		if ev.Summary != "" {
			it.ThoughtSummary = ev.Summary
			live = append(live, agentproto.SessionEvent{
				Type: "reasoning_summary_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Summary,
			})
		}
		if ev.Delta != "" {
			it.ThoughtText += ev.Delta
			live = append(live, agentproto.SessionEvent{
				Type: "reasoning_text_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Delta,
			})
		}

	case fakeagent.ThoughtCompletedEvent:
		it := rec.ensureItem(ev.ItemID, "thought")
		it.Status = "completed"
		it.ThoughtSummary = ev.Summary
		it.ThoughtText = ev.Text
		it.DurationMs = ev.DurationMs
		cp := *it
		live = append(live, agentproto.SessionEvent{
			Type: "item_completed", TurnID: ev.TurnID, ItemID: ev.ItemID,
			DurationMs: ev.DurationMs, ThoughtSummary: ev.Summary, ThoughtText: ev.Text, Status: "completed", Item: &cp,
		})

	case fakeagent.CommandEvent:
		it := rec.ensureItem(ev.ItemID, "command")
		it.ProcessID = ev.ProcessID
		it.Command = ev.Command
		it.Cwd = ev.Cwd
		if ev.Output != "" {
			it.Output = ev.Output
		}
		it.Status = ev.Status
		it.ExitCode = ev.ExitCode
		it.DurationMs = ev.DurationMs
		if len(ev.Actions) > 0 {
			actions := make([]agentproto.CommandActionMeta, 0, len(ev.Actions))
			for _, act := range ev.Actions {
				actions = append(actions, agentproto.CommandActionMeta{
					Kind: act.Kind, Path: act.Path, Name: act.Name, Query: act.Query, Command: act.Command,
				})
			}
			it.Actions = actions
		}
		cp := *it
		cp.Actions = slices.Clone(it.Actions)
		evType := "item_started"
		if ev.Status != "" && ev.Status != "running" {
			evType = "item_completed"
		}
		live = append(live, agentproto.SessionEvent{
			Type: evType, TurnID: ev.TurnID, ItemID: ev.ItemID, Status: ev.Status, Item: &cp,
		})

	case fakeagent.CommandOutputDeltaEvent:
		it := rec.ensureItem(ev.ItemID, "command")
		it.Output += ev.Delta
		live = append(live, agentproto.SessionEvent{
			Type: "command_output_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Delta: ev.Delta,
		})

	case fakeagent.FileChangeEvent:
		it := rec.ensureItem(ev.ItemID, "file_change")
		it.Status = ev.Status
		changes := make([]agentproto.FileChangeMeta, 0, len(ev.Changes))
		for _, ch := range ev.Changes {
			changes = append(changes, agentproto.FileChangeMeta{
				Path: ch.Path, Kind: ch.Kind, MovePath: ch.MovePath, Additions: ch.Additions, Deletions: ch.Deletions, Diff: ch.Diff,
			})
		}
		it.Changes = changes
		cp := *it
		cp.Changes = slices.Clone(it.Changes)
		evType := "item_started"
		if ev.Status != "" && ev.Status != "running" {
			evType = "item_completed"
		}
		live = append(live, agentproto.SessionEvent{
			Type: evType, TurnID: ev.TurnID, ItemID: ev.ItemID, Status: ev.Status, Item: &cp,
		})

	case fakeagent.TextDeltaEvent:
		kind := "assistant"
		status := ""
		if ev.Phase == "commentary" {
			kind = "commentary"
			status = "commentary"
		}
		it := rec.ensureItem(ev.ItemID, kind)
		it.Phase = ev.Phase
		it.Text += ev.Delta
		if it.Status == "" {
			it.Status = "running"
		}
		live = append(live, agentproto.SessionEvent{
			Type: "agent_delta", TurnID: ev.TurnID, ItemID: ev.ItemID, Phase: ev.Phase, Status: status, Delta: ev.Delta,
		})

	case fakeagent.TextCompletedEvent:
		kind := "assistant"
		if ev.Phase == "commentary" {
			kind = "commentary"
		}
		it := rec.ensureItem(ev.ItemID, kind)
		it.Phase = ev.Phase
		it.Text = ev.Text
		it.Status = "completed"
		cp := *it
		live = append(live, agentproto.SessionEvent{
			Type: "item_completed", TurnID: ev.TurnID, ItemID: ev.ItemID, Phase: ev.Phase, Text: ev.Text, Status: "completed", Item: &cp,
		})

	case fakeagent.TurnCompletedEvent:
		status := ev.Status
		if status == "" {
			status = "completed"
		}
		rec.turnStatus = status
		rec.completedAtMs = nowMs
		live = append(live, agentproto.SessionEvent{
			Type: "turn_completed", TurnID: ev.TurnID, Status: status, Error: ev.ErrorMessage,
		})
	}
	return live
}
