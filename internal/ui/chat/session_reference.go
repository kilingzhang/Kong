package chat

import (
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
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
type AgentSessionReference struct {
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

func NewAgentSessionReference(sess agentproto.Session, project string) AgentSessionReference {
	_, sessionID := kit.SplitServerEntityID(sess.ID)
	return AgentSessionReference{
		SessionID: sessionID,
		ThreadID:  sess.ActiveNativeThreadID(),
		AgentType: sess.EffectiveEngine(),
		ServerID:  kit.AgentSessionServerID(sess),
		Title:     AgentSessionTitleText(sess.Title),
		Project:   project,
	}
}

// SidebarDragIdentity returns the raw session ID and server/host ID for sidebar drag-and-drop.
func (ref AgentSessionReference) SidebarDragIdentity() (rawID, serverOrHostID string) {
	return ref.SessionID, ref.ServerID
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

func (a *Controller) sessionReferenceHostID(serverID string) string {
	if a == nil {
		return ""
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID {
		if hid := strings.TrimSpace(a.Host.ServerHostID()); hid != "" {
			return hid
		}
		if gw := a.Host.Gateway(); gw != nil {
			if hid := strings.TrimSpace(gw.HostID()); hid != "" {
				return hid
			}
		}
		a.gw.Mu.RLock()
		defer a.gw.Mu.RUnlock()
		for _, st := range a.gw.Nodes {
			if st != nil && st.Summary.IsIngress {
				if hid := kit.FirstNonEmptyString(st.Summary.HostID, st.Status.HostID, st.Record.HostID); hid != "" {
					return hid
				}
			}
		}
		return ""
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if st := a.gw.Nodes[sid]; st != nil {
		if hid := kit.FirstNonEmptyString(st.Summary.HostID, st.Status.HostID, st.Record.HostID); hid != "" {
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
			return kit.FirstNonEmptyString(st.Summary.HostID, st.Status.HostID, st.Record.HostID)
		}
	}
	return ""
}

func (a *Controller) BuildAgentSessionReference(sess agentproto.Session, project string) AgentSessionReference {
	ref := NewAgentSessionReference(sess, project)
	if hostID := a.sessionReferenceHostID(ref.ServerID); hostID != "" {
		ref.ServerID = hostID
	}
	return ref
}

func (a *Controller) CanonicalizeSessionReferences(text string) string {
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
		var ref AgentSessionReference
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
		out.WriteString(ref.PromptText())
		cursor = match[1]
	}
	if !changed {
		return text
	}
	out.WriteString(text[cursor:])
	return out.String()
}

func (a *Controller) resolveSessionReferenceServerID(serverID string) string {
	raw := strings.TrimSpace(serverID)
	if raw == "" || strings.EqualFold(raw, gateway.LocalServerID) {
		return gateway.LocalServerID
	}
	if a == nil {
		return pathfmt.NormalizeServerID(raw)
	}
	if localHID := a.sessionReferenceHostID(gateway.LocalServerID); localHID != "" && strings.EqualFold(localHID, raw) {
		return gateway.LocalServerID
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if st := a.gw.Nodes[raw]; st != nil {
		if st.Summary.IsIngress {
			return gateway.LocalServerID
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
			return gateway.LocalServerID
		}
		online := st.Connected || st.InMesh
		if bestID == "" || (online && !bestOnline) || (online == bestOnline && sid < bestID) {
			bestID = sid
			bestOnline = online
		}
	}
	if bestID != "" {
		return pathfmt.NormalizeServerID(bestID)
	}
	for _, h := range a.gw.Hosts {
		if h.ID == raw || matchesHostID(raw, h.HostID) {
			return pathfmt.NormalizeServerID(h.ID)
		}
	}
	return pathfmt.NormalizeServerID(raw)
}

func (a *Controller) ResolveAgentSessionReferenceTarget(ref *AgentSessionReference) string {
	if ref == nil {
		return ""
	}
	resolvedSID := a.resolveSessionReferenceServerID(ref.ServerID)
	id := kit.QualifyServerEntityID(resolvedSID, ref.SessionID)
	if a != nil {
		if _, ok := a.AgentFindSession(id); ok {
			return id
		}
		// Legacy prompts created before canonical HostIDs carried relative "local".
		if strings.EqualFold(strings.TrimSpace(ref.ServerID), gateway.LocalServerID) {
			for _, s := range a.State.Index.Sessions {
				if _, rawID := kit.SplitServerEntityID(s.ID); rawID == ref.SessionID {
					return s.ID
				}
			}
		}
	}
	return id
}

func (ref AgentSessionReference) PromptText() string {
	data, _ := json.Marshal(ref) // All fields are strings.
	// Prevent the assistant-quote parser from interpreting a link in a title.
	return sessionReferenceOpen + strings.ReplaceAll(string(data), "[", `\u005b`) + sessionReferenceClose
}

func insertAgentSessionReference(in ui.Element, draft string, caret int, ref AgentSessionReference) {
	runes := []rune(draft)
	caret = min(max(0, caret), len(runes))
	for _, match := range CollectAgentPromptReferences(draft) {
		start, end := AssistantCitationByteRangeToRune(draft, match.Start, match.End)
		if start < caret && caret < end {
			caret = end
			break
		}
	}
	text := ref.PromptText()
	if caret > 0 && !unicode.IsSpace(runes[caret-1]) {
		text = " " + text
	}
	if caret == len(runes) || !unicode.IsSpace(runes[caret]) {
		text += " "
	}
	in.ReplaceText(caret, caret, text)
}

type AgentPromptReference struct {
	Start, End int // byte offsets in the prompt
	Citation   citation.Citation
	Session    *AgentSessionReference
}

func CollectAgentPromptReferences(text string) []AgentPromptReference {
	var refs []AgentPromptReference
	if strings.Contains(text, citation.HrefPrefix) {
		for _, match := range citation.Collect(text) {
			refs = append(refs, AgentPromptReference{Start: match.Start, End: match.End, Citation: match.Citation})
		}
	}
	if strings.Contains(text, sessionReferenceOpen) {
		for _, match := range sessionReferencePattern.FindAllStringSubmatchIndex(text, -1) {
			var ref AgentSessionReference
			if err := json.Unmarshal([]byte(text[match[2]:match[3]]), &ref); err != nil ||
				ref.SessionID == "" || ref.AgentType == "" || ref.ServerID == "" {
				continue
			}
			refs = append(refs, AgentPromptReference{Start: match[0], End: match[1], Session: &ref})
		}
		slices.SortFunc(refs, func(a, b AgentPromptReference) int { return a.Start - b.Start })
	}
	return refs
}

func (a *Controller) agentPromptReferenceLabel(tx locales.Messages, ref AgentPromptReference) string {
	if ref.Session == nil {
		return agentCitationDisplayLabel(tx, ref.Citation)
	}
	return a.Host.EngineDisplayLabel(tx, ref.Session.AgentType) + " · " + ref.Session.displayTitle(tx)
}

func (ref AgentSessionReference) displayTitle(tx locales.Messages) string {
	title := strings.Join(strings.Fields(AgentSessionTitleText(ref.Title)), " ")
	if title == "" {
		return tx.AgentUntitledSession()
	}
	return cleanAgentLabel(title)
}

func (a *Controller) configureAgentSessionReferenceLink(link ui.Element, ref *AgentSessionReference, label string) {
	id := a.ResolveAgentSessionReferenceTarget(ref)
	details := label + "\n" + id
	if ref.ThreadID != "" && ref.ThreadID != ref.SessionID {
		details += "\n" + ref.ThreadID
	}
	link.Tooltip(details).OnClick(func() {
		if sess, ok := a.AgentFindSession(id); ok && sess.ArchivedAt == nil {
			a.Host.Companion().FocusSessionBlock(id)
		}
	})
}

// maxSessionTitlePasses bounds the rewrite. A reference created before titles
// were cleaned carries the referenced session's stored title verbatim, and that
// title can itself hold an older serialized reference. Each pass peels one
// layer.
const maxSessionTitlePasses = 4

// AgentSessionTitleText converts a stored session title into display-safe
// plain text.
//
// Titles can outlive the prompt excerpt that created them, including older
// placeholders cut off in the middle of a serialized reference.
func AgentSessionTitleText(title string) string {
	for range maxSessionTitlePasses {
		next := agentSessionTitlePass(title)
		if next == title {
			return next
		}
		title = next
	}
	// Nesting deeper than the pass budget still must not show wire markers.
	if i := strings.Index(title, sessionReferenceOpen+"{"); i >= 0 {
		title = title[:i]
	}
	return title
}

func agentSessionTitlePass(title string) string {
	refs := CollectAgentPromptReferences(title)
	// Only a pass that rewrote nothing complete may treat a remaining open
	// tag as a truncated legacy title, matching citation.PromptDisplayText.
	rewroteReference := slices.ContainsFunc(refs, func(ref AgentPromptReference) bool { return ref.Session != nil })
	if len(refs) > 0 {
		var text strings.Builder
		cursor := 0
		for _, ref := range refs {
			text.WriteString(title[cursor:ref.Start])
			switch {
			case ref.Session != nil:
				text.WriteString(citation.PromptDisplayText(ref.Session.Title))
			case ref.Citation.IsFile():
				text.WriteString(citation.Label(ref.Citation))
			default:
				text.WriteString(assistantCitationFlatText(ref.Citation.Text))
			}
			cursor = ref.End
		}
		text.WriteString(title[cursor:])
		title = text.String()
	}
	if !rewroteReference {
		if i := strings.Index(title, sessionReferenceOpen+"{"); i >= 0 {
			title = title[:i]
		}
	}
	return strings.TrimSpace(title)
}
