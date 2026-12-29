//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/mountpath"
)

// The agent of a chat whose project is on another computer works in a mount of
// it, and names files by their place there. Everything stored and shown names
// the project's own files instead (docs/specs/chat-home.md 4.5). This file is
// the one boundary between the two: shown for what the agent says, given for
// what it gets. Text of a chat whose project is here passes unchanged.

// mountPaths translates the paths of one chat.
type mountPaths struct {
	root, host string
	extras     []kongproto.ExtraRoot
	toHost     *mountpath.Rewriter
	toMount    *mountpath.Rewriter

	mu sync.Mutex
	// written is the messages that went to the agent with other paths, by what
	// went: the agent repeats them, and the way there and back would change how
	// their paths are spelled.
	written map[string]string
	// held is the end of a streamed reply that may be the start of a path.
	held map[string]agentproto.SessionEvent
}

// mountPathTable keeps the translation of each chat. A chat of a project on
// this computer has a nil entry.
type mountPathTable struct {
	mu        sync.RWMutex
	bySession map[string]*mountPaths
}

func (t *mountPathTable) get(sessionID string) (*mountPaths, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	p, ok := t.bySession[sessionID]
	return p, ok
}

func (t *mountPathTable) put(sessionID string, p *mountPaths) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.bySession == nil {
		t.bySession = map[string]*mountPaths{}
	}
	if old := t.bySession[sessionID]; old != nil && old != p {
		// The children that run inside this chat's agent look again.
		maps.DeleteFunc(t.bySession, func(_ string, o *mountPaths) bool { return o == old })
	}
	t.bySession[sessionID] = p
}

func (t *mountPathTable) forget(sessionID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bySession, sessionID)
}

// setMountPaths notes where the folder of a chat is mounted, and which folder
// of the project's computer it is.
func (s *Service) setMountPaths(sessionID, mountRoot, hostRoot string, extras []kongproto.ExtraRoot) *mountPaths {
	if old, _ := s.elsewhere.mountPaths.get(sessionID); old != nil && old.root == mountRoot && old.host == hostRoot && slices.Equal(old.extras, extras) {
		return old
	}
	var p *mountPaths
	if to := mountpath.ToHost(mountRoot, hostRoot, extras); to != nil {
		p = &mountPaths{
			root: mountRoot, host: hostRoot, extras: slices.Clone(extras),
			toHost: to, toMount: mountpath.ToMount(mountRoot, hostRoot, extras),
			written: map[string]string{}, held: map[string]agentproto.SessionEvent{},
		}
	}
	s.elsewhere.mountPaths.put(sessionID, p)
	return p
}

// mountPathsOf returns the translation of a chat, or nil when its project is
// on this computer.
func (s *Service) mountPathsOf(sessionID string) *mountPaths {
	if sessionID == "" || s.store == nil {
		return nil
	}
	if p, ok := s.elsewhere.mountPaths.get(sessionID); ok {
		return p
	}
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return nil
	}
	if sess.ProjectHost == "" {
		s.elsewhere.mountPaths.put(sessionID, nil)
		return nil
	}
	if sess.ProviderSubagent != nil && sess.Lineage.ParentSessionID != "" {
		// It runs inside its parent's agent, in the same folder.
		p := s.mountPathsOf(sess.Lineage.ParentSessionID)
		s.elsewhere.mountPaths.put(sessionID, p)
		return p
	}
	hostRoot := strings.TrimSpace(sess.WorktreePath)
	if hostRoot == "" && proj.Host != nil {
		hostRoot = proj.Host.RootPath
	}
	var extras []kongproto.ExtraRoot
	if att := sess.AttachedWorkspace; att != nil && att.Attachment != nil {
		extras = att.Attachment.ExtraRoots
	}
	return s.setMountPaths(sessionID, sess.MountRoot(), hostRoot, extras)
}

// shown is v, which came from the agent of a chat, as the chat shows it.
func shown[T any](s *Service, sessionID string, v T) T {
	if p := s.mountPathsOf(sessionID); p != nil {
		return mountpath.Value(p.toHost, v)
	}
	return v
}

// given is v as the agent of a chat gets it.
func given[T any](s *Service, sessionID string, v T) T {
	if p := s.mountPathsOf(sessionID); p != nil {
		return mountpath.Value(p.toMount, v)
	}
	return v
}

// shownTurns is turns as the chat shows them.
func (s *Service) shownTurns(sessionID string, turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	p := s.mountPathsOf(sessionID)
	if p == nil || len(turns) == 0 {
		return turns
	}
	out := make([]agentproto.HydrateTurn, len(turns))
	for i, turn := range turns {
		turn.Items = p.asWritten(turn.Items)
		out[i] = mountpath.Value(p.toHost, turn)
	}
	return out
}

// shownEvent is a whole event of the agent as the chat shows it. Pieces of text
// go through shownPieces.
func (s *Service) shownEvent(ev agentproto.SessionEvent) agentproto.SessionEvent {
	p := s.mountPathsOf(ev.SessionID)
	if p == nil || ev.Delta != "" {
		return ev
	}
	if ev.Item != nil {
		ev.Item = &p.asWritten([]agentproto.TurnItem{*ev.Item})[0]
	}
	ev.TurnItems = p.asWritten(ev.TurnItems)
	return mountpath.Value(p.toHost, ev)
}

// shownPieces is an event on its way to the chat, with text that was held back
// and is due before it. It is empty while a piece of text ends where a path may
// have begun.
func (s *Service) shownPieces(ev agentproto.SessionEvent) []agentproto.SessionEvent {
	p := s.mountPathsOf(ev.SessionID)
	if p == nil {
		return []agentproto.SessionEvent{ev}
	}
	p.mu.Lock()
	var out []agentproto.SessionEvent
	switch {
	case ev.Delta != "":
		key := strings.Join([]string{ev.Type, ev.TurnID, ev.ItemID}, "\x00")
		ready, held := p.toHost.Hold(p.held[key].Delta + ev.Delta)
		delete(p.held, key)
		if held != "" {
			keep := ev
			keep.Delta = held
			p.held[key] = keep
		}
		if ready != "" {
			ev.Delta = p.toHost.Text(ready)
			out = append(out, ev)
		}
		p.mu.Unlock()
		return out
	case ev.Type == "item_completed" && ev.Item != nil:
		// The finished item brings its whole text.
		for key, held := range p.held {
			if held.ItemID == ev.Item.ID {
				delete(p.held, key)
			}
		}
	case ev.Type == "turn_completed":
		for key, held := range p.held {
			held.Delta = p.toHost.Text(held.Delta)
			out = append(out, held)
			delete(p.held, key)
		}
	}
	p.mu.Unlock()
	return append(out, s.shownEvent(ev))
}

// asWritten puts messages that the agent repeats back as they were written.
func (p *mountPaths) asWritten(items []agentproto.TurnItem) []agentproto.TurnItem {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.written) == 0 {
		return items
	}
	out := items
	for i := range items {
		if items[i].Kind != "user" {
			continue
		}
		// The longest, where one message holds another.
		best := ""
		for sent := range p.written {
			if len(sent) > len(best) && strings.Contains(items[i].Text, sent) {
				best = sent
			}
		}
		if best == "" {
			continue
		}
		if &out[0] == &items[0] {
			out = slices.Clone(items)
		}
		out[i].Text = strings.Replace(items[i].Text, best, p.written[best], 1)
	}
	return out
}

// message is what a person wrote as the agent gets it.
func (p *mountPaths) message(text string) string {
	sent := p.toMount.Text(text)
	if sent != text {
		p.mu.Lock()
		p.written[sent] = text
		p.mu.Unlock()
	}
	return sent
}

// givenTurn is a turn or a message in between as the agent of its chat gets it.
func (s *Service) givenTurn(req ProviderTurnRequest) ProviderTurnRequest {
	p := s.mountPathsOf(req.SessionID)
	if p == nil {
		return req
	}
	req.RawPrompt = p.message(req.RawPrompt)
	req.Prompt = p.message(req.Prompt)
	for _, text := range []*string{&req.DeveloperInstr, &req.AppendPrompt, &req.PromptPrefix, &req.ExtraContext} {
		*text = p.toMount.Text(*text)
	}
	req.AppendContext = mountpath.Value(p.toMount, req.AppendContext)
	req.UserTurnContext = mountpath.Value(p.toMount, req.UserTurnContext)
	req.Handoff = mountpath.Value(p.toMount, req.Handoff)
	req.Attachments = mountpath.Value(p.toMount, req.Attachments)
	req.Media = mountpath.Value(p.toMount, req.Media)
	req.Skills = mountpath.Value(p.toMount, req.Skills)
	req.Mentions = mountpath.Value(p.toMount, req.Mentions)
	return req
}

// givenAnswers makes resolve, which turns a decision into an answer for the
// agent, see the paths the agent knows.
func givenAnswers(s *Service, sessionID string, resolve func(agentproto.RequestDecision) (any, string, error)) func(agentproto.RequestDecision) (any, string, error) {
	if resolve == nil || s.mountPathsOf(sessionID) == nil {
		return resolve
	}
	return func(d agentproto.RequestDecision) (any, string, error) { return resolve(given(s, sessionID, d)) }
}

// ShownToolCall is the arguments a chat's agent calls one of Kong's tools with
// as the rest of Kong reads them, and GivenToolResult the answer as the agent
// reads it.
func (s *Service) ShownToolCall(sessionID string, args json.RawMessage) json.RawMessage {
	return shown(s, sessionID, args)
}

// GivenToolResult is described at ShownToolCall.
func (s *Service) GivenToolResult(sessionID string, result json.RawMessage) json.RawMessage {
	return given(s, sessionID, result)
}

// deliverSessionEvent sends an event on with the paths the rest of Kong uses.
func (s *Service) deliverSessionEvent(ev agentproto.SessionEvent) {
	for _, ev := range s.shownPieces(ev) {
		s.noteNodeDoing(ev)
		s.deliverShownEvent(ev)
	}
}
