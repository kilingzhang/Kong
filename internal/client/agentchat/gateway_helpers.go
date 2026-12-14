package agentchat

import (
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
)

// SwarmBoardDeltaNotification matches kongd's dirty-checked cursor-paged `agent/swarmBoardDelta` event frame.
type SwarmBoardDeltaNotification struct {
	SessionID string                     `json:"session_id"`
	Delta     agentproto.SwarmBoardDelta `json:"delta"`
}

// RemoteStatEntry caches existence and retry backoff metadata for a remote file path.
type RemoteStatEntry struct {
	Exists      bool
	Loaded      bool
	Loading     bool
	CheckedAt   time.Time
	NextCheckAt time.Time
	FailCount   int
}

// QualifySwarmDeltaNotification qualifies session IDs inside a swarm board delta event for remote servers.
func QualifySwarmDeltaNotification(serverID string, notif SwarmBoardDeltaNotification) SwarmBoardDeltaNotification {
	if serverID == "" || serverID == pathfmt.LocalServerID {
		return notif
	}
	if notif.SessionID != "" {
		notif.SessionID = pathfmt.QualifyServerEntityID(serverID, notif.SessionID)
	}
	for i := range notif.Delta.Members {
		if notif.Delta.Members[i].SessionID != "" {
			notif.Delta.Members[i].SessionID = pathfmt.QualifyServerEntityID(serverID, notif.Delta.Members[i].SessionID)
		}
	}
	for i := range notif.Delta.Messages {
		if notif.Delta.Messages[i].SenderSessionID != "" {
			notif.Delta.Messages[i].SenderSessionID = pathfmt.QualifyServerEntityID(serverID, notif.Delta.Messages[i].SenderSessionID)
		}
	}
	return notif
}

// UnqualifyComposerDraftKey strips remote `@serverID/` prefixes from persisted draft keys.
func UnqualifyComposerDraftKey(key string) string {
	k := strings.TrimSpace(key)
	if strings.HasPrefix(k, "sess:") {
		_, raw := pathfmt.SplitServerEntityID(strings.TrimPrefix(k, "sess:"))
		if raw != "" {
			return "sess:" + raw
		}
	}
	if strings.HasPrefix(k, "draft:") {
		rest := strings.TrimPrefix(k, "draft:")
		if rest == "_default" {
			return "draft:_default"
		}
		_, raw := pathfmt.SplitServerEntityID(rest)
		if raw != "" {
			return "draft:" + raw
		}
	}
	return k
}

// QualifyComposerDraftKey namespaces a composer draft key with `@<serverID>/` when non-local.
func QualifyComposerDraftKey(serverID, key string) string {
	k := strings.TrimSpace(key)
	sid := pathfmt.NormalizeServerID(serverID)
	if k == "" || sid == pathfmt.LocalServerID {
		return UnqualifyComposerDraftKey(k)
	}
	if strings.HasPrefix(k, "sess:") {
		_, raw := pathfmt.SplitServerEntityID(strings.TrimPrefix(k, "sess:"))
		if raw != "" {
			return "sess:" + pathfmt.QualifyServerEntityID(sid, raw)
		}
	}
	if strings.HasPrefix(k, "draft:") {
		rest := strings.TrimPrefix(k, "draft:")
		if rest == "_default" {
			return "draft:_default"
		}
		_, raw := pathfmt.SplitServerEntityID(rest)
		if raw != "" {
			return "draft:" + pathfmt.QualifyServerEntityID(sid, raw)
		}
	}
	return k
}

// CloneSchedulerEventMeta returns a shallow copy of ev or nil.
func CloneSchedulerEventMeta(ev *agentproto.SchedulerEventMeta) *agentproto.SchedulerEventMeta {
	if ev == nil {
		return nil
	}
	cp := *ev
	return &cp
}

// CloneAnsweredInputRecord deep-copies an answered-input record for render/cache isolation.
func CloneAnsweredInputRecord(rec *agentproto.AnsweredInputRecord) *agentproto.AnsweredInputRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	if len(rec.Questions) > 0 {
		cp.Questions = make([]agentproto.PendingQuestion, len(rec.Questions))
		for i, q := range rec.Questions {
			qc := q
			if len(q.Options) > 0 {
				qc.Options = slices.Clone(q.Options)
			}
			cp.Questions[i] = qc
		}
	}
	if len(rec.Answers) > 0 {
		cp.Answers = make(map[string][]string, len(rec.Answers))
		for k, vals := range rec.Answers {
			cp.Answers[k] = slices.Clone(vals)
		}
	}
	cp.ExtensionOverlays = agentproto.CloneOverlayMap(rec.ExtensionOverlays)
	return &cp
}

// CloneCitations copies memory citation metadata.
func CloneCitations(c *agentproto.MemoryCitationMeta) *agentproto.MemoryCitationMeta {
	if c == nil {
		return nil
	}
	out := &agentproto.MemoryCitationMeta{
		ThreadIDs: append([]string(nil), c.ThreadIDs...),
	}
	if len(c.Entries) > 0 {
		out.Entries = append([]agentproto.MemoryCitationEntryMeta(nil), c.Entries...)
	}
	return out
}

// CloneSubagents copies subagent metadata slices including nested Workflow pointers.
func CloneSubagents(in []agentproto.SubagentStateMeta) []agentproto.SubagentStateMeta {
	if len(in) == 0 {
		return nil
	}
	out := append([]agentproto.SubagentStateMeta(nil), in...)
	for i := range out {
		if out[i].Workflow != nil {
			out[i].Workflow = out[i].Workflow.Clone()
		}
	}
	return out
}

// CloneThreadGoal delegates to GoalState.Clone while remaining nil-safe.
func CloneThreadGoal(g *agentproto.GoalState) *agentproto.GoalState {
	return g.Clone()
}

// ShouldApplyBinaryRPCState guards against older/in-flight RPC status overwriting finished states.
func ShouldApplyBinaryRPCState(cur, incoming agentproto.ProviderBinaryState) bool {
	if incoming.Driver == "" {
		return false
	}
	if incoming.OperationID != "" && incoming.OperationID == cur.OperationID &&
		agentproto.BinaryPhaseActive(incoming.Phase) && !agentproto.BinaryPhaseActive(cur.Phase) {
		return false
	}
	return true
}
