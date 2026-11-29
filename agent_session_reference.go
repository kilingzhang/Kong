package main

import (
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"kong/internal/promptref"
	"kong/locales"
)

// The prompt stores this metadata inline so drafts and queued turns carry the
// same reference that the provider receives. The composer hides the wire text.
type agentSessionReference struct {
	SessionID string `json:"session_id"`
	ThreadID  string `json:"thread_id,omitempty"`
	AgentType string `json:"agent_type"`
	ServerID  string `json:"server_id"`
	Title     string `json:"title,omitempty"`
	Project   string `json:"project,omitempty"`
}

const sessionReferenceOpen = promptref.SessionOpen
const sessionReferenceClose = promptref.SessionClose

var sessionReferencePattern = regexp.MustCompile(sessionReferenceOpen + `(\{[^\r\n<\[]*\})` + sessionReferenceClose)

func newAgentSessionReference(sess agentproto.Session, project string) agentSessionReference {
	_, sessionID := splitServerEntityID(sess.ID)
	return agentSessionReference{
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
		AgentType: sess.EffectiveEngine(),
		ServerID:  kit.AgentSessionServerID(sess),
		Title:     strings.TrimSpace(sess.Title),
		Project:   project,
	}
}

func matchesHostID(target string, candidates ...string) bool {
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	for _, c := range candidates {
		if trimmed := strings.TrimSpace(c); trimmed != "" && strings.EqualFold(trimmed, t) {
			return true
		}
	}
	return false
}

func (a *app) sessionReferenceHostID(serverID string) string {
	if a == nil {
		return ""
	}
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		if hid := strings.TrimSpace(a.server.Status.HostID); hid != "" {
			return hid
		}
		if gw := a.gateway(); gw != nil {
			if hid := strings.TrimSpace(gw.HostID()); hid != "" {
				return hid
			}
		}
		a.gw.Mu.RLock()
		defer a.gw.Mu.RUnlock()
		for _, st := range a.gw.Nodes {
			if st != nil && st.Summary.IsIngress {
				if hid := firstNonEmptyString(st.Summary.HostID, st.Status.HostID, st.Record.HostID); hid != "" {
					return hid
				}
			}
		}
		return ""
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if st := a.gw.Nodes[sid]; st != nil {
		if hid := firstNonEmptyString(st.Summary.HostID, st.Status.HostID, st.Record.HostID); hid != "" {
			return hid
		}
	}
	for _, h := range a.gw.Hosts {
		if h.ID == sid || matchesHostID(sid, h.HostID) {
			if hid := strings.TrimSpace(h.HostID); hid != "" {
				return hid
			}
		}
	}
	for _, st := range a.gw.Nodes {
		if st != nil && matchesHostID(sid, st.Summary.HostID, st.Status.HostID, st.Record.HostID) {
			return firstNonEmptyString(st.Summary.HostID, st.Status.HostID, st.Record.HostID)
		}
	}
	return ""
}

func (a *app) buildAgentSessionReference(sess agentproto.Session, project string) agentSessionReference {
	ref := newAgentSessionReference(sess, project)
	if hostID := a.sessionReferenceHostID(ref.ServerID); hostID != "" {
		ref.ServerID = hostID
	}
	return ref
}

func (a *app) canonicalizeSessionReferences(text string) string {
	if a == nil || !strings.Contains(text, sessionReferenceOpen) {
		return text
	}
	matches := sessionReferencePattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var out strings.Builder
	cursor := 0
	changed := false
	for _, match := range matches {
		var ref agentSessionReference
		if err := json.Unmarshal([]byte(text[match[2]:match[3]]), &ref); err != nil ||
			ref.SessionID == "" || ref.AgentType == "" || ref.ServerID == "" {
			continue
		}
		hostID := a.sessionReferenceHostID(ref.ServerID)
		if hostID == "" || strings.EqualFold(hostID, ref.ServerID) {
			continue
		}
		if !changed {
			out.Grow(len(text))
			changed = true
		}
		ref.ServerID = hostID
		out.WriteString(text[cursor:match[0]])
		out.WriteString(ref.promptText())
		cursor = match[1]
	}
	if !changed {
		return text
	}
	out.WriteString(text[cursor:])
	return out.String()
}

func (a *app) resolveSessionReferenceServerID(serverID string) string {
	raw := strings.TrimSpace(serverID)
	if raw == "" || strings.EqualFold(raw, localServerID) {
		return localServerID
	}
	if a == nil {
		return normalizeServerID(raw)
	}
	if localHID := a.sessionReferenceHostID(localServerID); localHID != "" && strings.EqualFold(localHID, raw) {
		return localServerID
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if st := a.gw.Nodes[raw]; st != nil {
		if st.Summary.IsIngress {
			return localServerID
		}
		return raw
	}
	bestID := ""
	bestOnline := false
	for sid, st := range a.gw.Nodes {
		if st == nil || !matchesHostID(raw, st.Summary.HostID, st.Status.HostID, st.Record.HostID) {
			continue
		}
		if st.Summary.IsIngress {
			return localServerID
		}
		online := st.Connected || st.InMesh
		if bestID == "" || (online && !bestOnline) || (online == bestOnline && sid < bestID) {
			bestID = sid
			bestOnline = online
		}
	}
	if bestID != "" {
		return normalizeServerID(bestID)
	}
	for _, h := range a.gw.Hosts {
		if h.ID == raw || matchesHostID(raw, h.HostID) {
			return normalizeServerID(h.ID)
		}
	}
	return normalizeServerID(raw)
}

func (a *app) resolveAgentSessionReferenceTarget(ref *agentSessionReference) string {
	if ref == nil {
		return ""
	}
	resolvedSID := a.resolveSessionReferenceServerID(ref.ServerID)
	id := qualifyServerEntityID(resolvedSID, ref.SessionID)
	if a != nil {
		if _, ok := a.agentFindSession(id); ok {
			return id
		}
		// Legacy prompts created before canonical HostIDs carried relative "local".
		if strings.EqualFold(strings.TrimSpace(ref.ServerID), localServerID) {
			for _, s := range a.agent.index.Sessions {
				if _, rawID := splitServerEntityID(s.ID); rawID == ref.SessionID {
					return s.ID
				}
			}
		}
	}
	return id
}

func (ref agentSessionReference) promptText() string {
	data, _ := json.Marshal(ref) // All fields are strings.
	// Prevent the assistant-quote parser from interpreting a link in a title.
	return sessionReferenceOpen + strings.ReplaceAll(string(data), "[", `\u005b`) + sessionReferenceClose
}

func insertAgentSessionReference(in ui.Element, draft string, caret int, ref agentSessionReference) {
	runes := []rune(draft)
	caret = min(max(0, caret), len(runes))
	for _, match := range collectAgentPromptReferences(draft) {
		start, end := assistantCitationByteRangeToRune(draft, match.start, match.end)
		if start < caret && caret < end {
			caret = end
			break
		}
	}
	text := ref.promptText()
	if caret > 0 && !unicode.IsSpace(runes[caret-1]) {
		text = " " + text
	}
	if caret == len(runes) || !unicode.IsSpace(runes[caret]) {
		text += " "
	}
	in.ReplaceText(caret, caret, text)
}

type agentPromptReference struct {
	start, end int // byte offsets in the prompt
	citation   citation.Citation
	session    *agentSessionReference
}

func collectAgentPromptReferences(text string) []agentPromptReference {
	var refs []agentPromptReference
	if strings.Contains(text, citation.HrefPrefix) {
		for _, match := range citation.Collect(text) {
			refs = append(refs, agentPromptReference{start: match.Start, end: match.End, citation: match.Citation})
		}
	}
	if strings.Contains(text, sessionReferenceOpen) {
		for _, match := range sessionReferencePattern.FindAllStringSubmatchIndex(text, -1) {
			var ref agentSessionReference
			if err := json.Unmarshal([]byte(text[match[2]:match[3]]), &ref); err != nil ||
				ref.SessionID == "" || ref.AgentType == "" || ref.ServerID == "" {
				continue
			}
			refs = append(refs, agentPromptReference{start: match[0], end: match[1], session: &ref})
		}
		slices.SortFunc(refs, func(a, b agentPromptReference) int { return a.start - b.start })
	}
	return refs
}

func (a *app) agentPromptReferenceLabel(tx locales.Messages, ref agentPromptReference) string {
	if ref.session == nil {
		return citation.Label(ref.citation)
	}
	return a.settingsCtrl().EngineDisplayLabel(tx, ref.session.AgentType) + " · " + ref.session.displayTitle(tx)
}

func (ref agentSessionReference) displayTitle(tx locales.Messages) string {
	title := strings.Join(strings.Fields(agentSessionTitleText(ref.Title)), " ")
	if title == "" {
		return tx.AgentUntitledSession()
	}
	return title
}

func (a *app) configureAgentSessionReferenceLink(link ui.Element, ref *agentSessionReference, label string) {
	id := a.resolveAgentSessionReferenceTarget(ref)
	details := label + "\n" + id
	if ref.ThreadID != "" && ref.ThreadID != ref.SessionID {
		details += "\n" + ref.ThreadID
	}
	link.Tooltip(details).OnClick(func() {
		if sess, ok := a.agentFindSession(id); ok && sess.ArchivedAt == nil {
			a.companion().FocusSessionBlock(id)
		}
	})
}

// Titles can outlive the prompt excerpt that created them, including older
// placeholders cut off in the middle of a serialized reference.
func agentSessionTitleText(title string) string {
	refs := collectAgentPromptReferences(title)
	if len(refs) > 0 {
		var text strings.Builder
		cursor := 0
		for _, ref := range refs {
			text.WriteString(title[cursor:ref.start])
			if ref.session != nil {
				text.WriteString(ref.session.Title)
			} else {
				text.WriteString(assistantCitationFlatText(ref.citation.Text))
			}
			cursor = ref.end
		}
		text.WriteString(title[cursor:])
		title = text.String()
	}
	if i := strings.Index(title, sessionReferenceOpen+"{"); i >= 0 {
		title = title[:i]
	}
	return strings.TrimSpace(title)
}
