//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

const (
	// outboxBudgetBytes and outboxBudgetEvents bound what one client's
	// outbox holds, delivered events kept for resume included.
	outboxBudgetBytes  = 8 << 20
	outboxBudgetEvents = 4096
)

// stateEvents carry a full snapshot of one piece of state, so for a client
// that does not keep up only the newest of each (per node) is worth sending.
var stateEvents = map[string]bool{
	"state_changed":                     true,
	"agent_index_changed":               true,
	"terminal_index_changed":            true,
	"hosts_changed":                     true,
	"mesh_nodes_changed":                true,
	"server_settings_changed":           true,
	"network_changed":                   true,
	"node_config_changed":               true,
	"mesh_profile_changed":              true,
	"usage_settings_changed":            true,
	"device_state_changed":              true,
	"agent_scheduled_tasks_changed":     true,
	"agent_bots_changed":                true,
	"agent_experimental_changed":        true,
	"agent_archive_policy_changed":      true,
	"kong_cli_changed":                  true,
	"worktree_settings_changed":         true,
	"workspace_layout_changed":          true,
	"creation_changed":                  true,
	"paired_device_connections_changed": true,
	kongproto.EventMeshLinkChanged:      true,
}

// eventOutbox holds one client's events: those its events stream has not
// written yet, and recent ones it has, so a reopened stream resumes from its
// cursor. It never blocks the sender and never disconnects the client. When
// it is over budget it gives up, in order: delivered events, all but the
// newest snapshot of each piece of state, streamed text deltas of a session
// (replaced by one stream_resync_required for that session), and finally
// everything pending (replaced by a reset frame).
type eventOutbox struct {
	mu     sync.Mutex
	seq    uint64
	events []outboxEvent
	bytes  int
	// delivered is the newest seq handed to an events stream, and written
	// the newest one the stream wrote out.
	delivered uint64
	written   uint64
	// evictedThrough is the newest seq given up while a client could still
	// have needed it; a cursor older than this cannot resume.
	evictedThrough uint64
	// gap is set when pending events were given up; the stream sends a reset
	// frame before the next event.
	gap bool
	// resync names sessions whose streamed deltas are being dropped until
	// the client attaches to them again.
	resync map[string]bool
	wake   chan struct{}
}

type outboxEvent struct {
	seq   uint64
	frame []byte
	// key is set for a state event: node and type.
	key string
	// session is set for a streamed delta that may be dropped.
	session string
}

func newEventOutbox() *eventOutbox {
	return &eventOutbox{wake: make(chan struct{}, 1)}
}

func (o *eventOutbox) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// push adds one event.
func (o *eventOutbox) push(nodeID, evType string, raw json.RawMessage) {
	session, droppable := droppableSessionEventID(evType, raw)
	o.mu.Lock()
	defer o.mu.Unlock()
	if droppable && o.resync[session] {
		return
	}
	ev := outboxEvent{}
	if droppable {
		ev.session = session
	}
	if stateEvents[evType] {
		ev.key = nodeID + "\x00" + evType
		if evType == kongproto.EventMeshLinkChanged {
			ev.key += "\x00" + meshLinkEventKey(raw)
		}
	}
	o.appendLocked(nodeID, evType, raw, ev)
	o.trimLocked()
	o.signal()
}

func (o *eventOutbox) appendLocked(nodeID, evType string, raw json.RawMessage, ev outboxEvent) {
	o.seq++
	frame, err := json.Marshal(kongproto.EventMessage{
		Type:    kongproto.EventsFrameEvent,
		Seq:     o.seq,
		Payload: kongproto.ControlEvent{Type: evType, NodeID: nodeID, Payload: raw},
	})
	if err != nil {
		return
	}
	ev.seq = o.seq
	ev.frame = append(frame, '\n')
	o.events = append(o.events, ev)
	o.bytes += len(ev.frame)
}

func (o *eventOutbox) overLocked() bool {
	return o.bytes > outboxBudgetBytes || len(o.events) > outboxBudgetEvents
}

func (o *eventOutbox) trimLocked() {
	if !o.overLocked() {
		return
	}
	// 1. Delivered events, oldest first.
	n := 0
	for n < len(o.events) && o.events[n].seq <= o.delivered && o.overLocked() {
		o.bytes -= len(o.events[n].frame)
		o.evictedThrough = o.events[n].seq
		n++
	}
	o.events = o.events[n:]
	if !o.overLocked() {
		return
	}
	// 2. Older snapshots of the same state.
	seen := make(map[string]bool)
	kept := o.events[:0:0]
	for i := len(o.events) - 1; i >= 0; i-- {
		ev := o.events[i]
		if ev.key != "" && ev.seq > o.delivered {
			if seen[ev.key] {
				o.bytes -= len(ev.frame)
				continue
			}
			seen[ev.key] = true
		}
		kept = append(kept, ev)
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	o.events = kept
	if !o.overLocked() {
		return
	}
	// 3. Streamed deltas of sessions; the client refetches each session.
	var dropped []string
	kept = o.events[:0:0]
	for _, ev := range o.events {
		if ev.session != "" && ev.seq > o.delivered {
			o.bytes -= len(ev.frame)
			if !o.resync[ev.session] {
				if o.resync == nil {
					o.resync = make(map[string]bool)
				}
				o.resync[ev.session] = true
				dropped = append(dropped, ev.session)
			}
			continue
		}
		kept = append(kept, ev)
	}
	o.events = kept
	for _, sid := range dropped {
		raw, _ := json.Marshal(agentproto.SessionEvent{Type: "stream_resync_required", SessionID: sid})
		o.appendLocked("", "agent_session_event", raw, outboxEvent{})
	}
	if !o.overLocked() {
		return
	}
	// 4. Everything pending; the client fetches its state again.
	for _, ev := range o.events {
		o.evictedThrough = max(o.evictedThrough, ev.seq)
	}
	o.events = nil
	o.bytes = 0
	o.delivered = o.seq
	o.gap = true
}

// clearResync lets a session's deltas through again once the client attached
// to it and fetched what it missed.
func (o *eventOutbox) clearResync(sessionID string) {
	o.mu.Lock()
	delete(o.resync, sessionID)
	o.mu.Unlock()
}

// resume positions a new events stream after cursor. It reports where the
// stream continues and whether every event after cursor follows.
func (o *eventOutbox) resume(cursor uint64) (start uint64, resumed bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if cursor > o.seq || cursor < o.evictedThrough || o.gap {
		// The client must fetch its state; nothing pending is worth sending.
		for _, ev := range o.events {
			if ev.seq > o.delivered {
				o.bytes -= len(ev.frame)
			}
		}
		kept := o.events[:0]
		for _, ev := range o.events {
			if ev.seq <= o.delivered {
				kept = append(kept, ev)
			}
		}
		o.events = kept
		o.delivered = o.seq
		o.gap = false
		return o.seq, false
	}
	o.delivered = cursor
	return cursor, true
}

// next returns the frames after seq, the seq of the last one, and whether a
// reset frame must go first.
func (o *eventOutbox) next(after uint64) (frames [][]byte, last uint64, reset bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	reset = o.gap
	o.gap = false
	last = after
	for _, ev := range o.events {
		if ev.seq > after {
			frames = append(frames, ev.frame)
			last = ev.seq
		}
	}
	if reset && last < o.seq {
		last = o.seq
	}
	o.delivered = max(o.delivered, last)
	return frames, last, reset
}

// markWritten records that the stream wrote everything through seq.
func (o *eventOutbox) markWritten(seq uint64) {
	o.mu.Lock()
	o.written = max(o.written, seq)
	o.mu.Unlock()
}

// waitWritten waits, up to ctx, until what the outbox holds now is written.
func (o *eventOutbox) waitWritten(ctx context.Context) {
	o.mu.Lock()
	target := o.seq
	o.mu.Unlock()
	t := time.NewTicker(2 * time.Millisecond)
	defer t.Stop()
	for {
		o.mu.Lock()
		done := o.written >= target
		o.mu.Unlock()
		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pending reports whether events after seq are waiting.
func (o *eventOutbox) pending(after uint64) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.seq > after || o.gap
}

// outboxState is an outbox as a planned restart hands it to the next server
// process: every event it keeps, so a client resumes from any cursor it could
// have resumed from before.
type outboxState struct {
	Seq            uint64             `json:"seq"`
	Written        uint64             `json:"written,omitempty"`
	EvictedThrough uint64             `json:"evicted_through,omitempty"`
	Gap            bool               `json:"gap,omitempty"`
	Events         []outboxStateEvent `json:"events,omitempty"`
	Resync         []string           `json:"resync,omitempty"`
}

type outboxStateEvent struct {
	Seq     uint64          `json:"seq"`
	Frame   json.RawMessage `json:"frame"`
	Key     string          `json:"key,omitempty"`
	Session string          `json:"session,omitempty"`
}

func (o *eventOutbox) state() outboxState {
	o.mu.Lock()
	defer o.mu.Unlock()
	st := outboxState{Seq: o.seq, Written: o.written, EvictedThrough: o.evictedThrough, Gap: o.gap}
	for _, ev := range o.events {
		st.Events = append(st.Events, outboxStateEvent{
			Seq: ev.seq, Frame: bytes.TrimSuffix(ev.frame, []byte("\n")), Key: ev.key, Session: ev.session,
		})
	}
	for sid := range o.resync {
		st.Resync = append(st.Resync, sid)
	}
	return st
}

// outboxFromState rebuilds a handed-over outbox. What its last stream wrote
// counts as delivered.
func outboxFromState(st outboxState) *eventOutbox {
	o := newEventOutbox()
	o.seq, o.written, o.delivered = st.Seq, st.Written, st.Written
	o.evictedThrough, o.gap = st.EvictedThrough, st.Gap
	for _, ev := range st.Events {
		if ev.Seq == 0 || ev.Seq > st.Seq || len(ev.Frame) == 0 {
			continue
		}
		frame := append(append(make([]byte, 0, len(ev.Frame)+1), ev.Frame...), '\n')
		o.events = append(o.events, outboxEvent{seq: ev.Seq, frame: frame, key: ev.Key, session: ev.Session})
		o.bytes += len(frame)
	}
	for _, sid := range st.Resync {
		if o.resync == nil {
			o.resync = make(map[string]bool)
		}
		o.resync[sid] = true
	}
	o.trimLocked()
	return o
}

func droppableSessionEventID(evType string, raw json.RawMessage) (string, bool) {
	if evType != "agent_session_event" || len(raw) == 0 {
		return "", false
	}
	var meta struct {
		SessionID string `json:"session_id"`
		Type      string `json:"type"`
	}
	if json.Unmarshal(raw, &meta) != nil || meta.SessionID == "" {
		return "", false
	}
	switch meta.Type {
	case "agent_delta", "assistant_delta", "reasoning_summary_delta", "reasoning_text_delta",
		"command_output_delta", "file_change_delta", "plan_delta":
		return meta.SessionID, true
	default:
		return "", false
	}
}
