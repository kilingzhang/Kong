package main

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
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

func newAgentSessionReference(sess agentsvc.Session, project string) agentSessionReference {
	_, sessionID := splitServerEntityID(sess.ID)
	return agentSessionReference{
		SessionID: sessionID,
		ThreadID:  sess.ThreadID,
		AgentType: agentsvc.NormalizeEngine(sess.Engine),
		ServerID:  agentSessionServerID(sess),
		Title:     strings.TrimSpace(sess.Title),
		Project:   project,
	}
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
	citation   assistantCitation
	session    *agentSessionReference
}

func collectAgentPromptReferences(text string) []agentPromptReference {
	var refs []agentPromptReference
	if strings.Contains(text, assistantCitationHrefPrefix) {
		for _, match := range collectAssistantCitations(text) {
			refs = append(refs, agentPromptReference{start: match.start, end: match.end, citation: match.citation})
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
		return assistantCitationLabel(ref.citation)
	}
	return a.engineDisplayLabel(tx, ref.session.AgentType) + " · " + ref.session.displayTitle(tx)
}

func (ref agentSessionReference) displayTitle(tx locales.Messages) string {
	title := strings.Join(strings.Fields(agentSessionTitleText(ref.Title)), " ")
	if title == "" {
		return tx.AgentUntitledSession()
	}
	return title
}

func (a *app) configureAgentSessionReferenceLink(link ui.Element, ref *agentSessionReference, label string) {
	id := qualifyServerEntityID(ref.ServerID, ref.SessionID)
	details := label + "\n" + id
	if ref.ThreadID != "" && ref.ThreadID != ref.SessionID {
		details += "\n" + ref.ThreadID
	}
	link.Tooltip(details).OnClick(func() {
		if sess, ok := a.agentFindSession(id); ok && sess.ArchivedAt == nil {
			a.agentFocusSessionBlock(id)
		}
	})
}
