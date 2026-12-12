// Citation codec target for the Tear model tests.
//
// It exposes the pure citation package: href formatting and parsing,
// serialize/collect round-trips, selector/find-range round-trips, and the
// provider block expansion/restore path.
package main

import (
	"encoding/json"
	"strings"

	"kong/internal/citation"
	"kong/internal/promptref"
)

type citationAction struct {
	Citation citation.Citation `json:"citation"`
	Source   string            `json:"source"`
	Start    int               `json:"start"`
	End      int               `json:"end"`
	Uploaded map[string]string `json:"uploaded"`
}

type citationTextAction struct {
	Prompt string `json:"prompt"`
	Source string `json:"source"`
}

type citationTextReply struct {
	Display                 string `json:"display"`
	Plain                   string `json:"plain"`
	Rendered                string `json:"rendered"`
	Readable                string `json:"readable"`
	Readable2               string `json:"readable2"`
	CollectCount            int    `json:"collectCount"`
	ReadableCollectCount    int    `json:"readableCollectCount"`
	DisplayHasHref          bool   `json:"displayHasHref"`
	DisplayHasSessionOpen   bool   `json:"displayHasSessionOpen"`
	DisplayHasSessionClose  bool   `json:"displayHasSessionClose"`
	DisplayHasCitationsOpen bool   `json:"displayHasCitationsOpen"`
	PlainHasHref            bool   `json:"plainHasHref"`
	RenderedHasHref         bool   `json:"renderedHasHref"`
	SessionOpen             string `json:"sessionOpen"`
	SessionClose            string `json:"sessionClose"`
	CitationsOpen           string `json:"citationsOpen"`
	HrefPrefix              string `json:"hrefPrefix"`
}

//archlint:allow ARCH-STATE flat JSON-RPC reply schema for the Tear bridge
type citationReply struct {
	Valid             bool                     `json:"valid"`
	Href              string                   `json:"href,omitempty"`
	Parsed            *citation.Citation       `json:"parsed,omitempty"`
	ParsedOK          bool                     `json:"parsedOK,omitempty"`
	Serialized        string                   `json:"serialized,omitempty"`
	CollectCount      int                      `json:"collectCount,omitempty"`
	Collected         []citation.Citation      `json:"collected,omitempty"`
	Label             string                   `json:"label,omitempty"`
	LinkLabel         string                   `json:"linkLabel,omitempty"`
	CandidateCount    int                      `json:"candidateCount,omitempty"`
	FirstCandidate    *citation.Citation       `json:"firstCandidate,omitempty"`
	SelectorOK        bool                     `json:"selectorOK,omitempty"`
	SelectorCitation  *citation.Citation       `json:"selectorCitation,omitempty"`
	FindOK            bool                     `json:"findOK,omitempty"`
	FindStart         int                      `json:"findStart"`
	FindEnd           int                      `json:"findEnd"`
	FindNormalized    string                   `json:"findNormalized,omitempty"`
	QuoteNormalized   string                   `json:"quoteNormalized,omitempty"`
	Occurrences       int                      `json:"occurrences,omitempty"`
	SourceNormalized  string                   `json:"sourceNormalized,omitempty"`
	Boundaries        []int                    `json:"boundaries,omitempty"`
	Expanded          string                   `json:"expanded,omitempty"`
	SplitOK           bool                     `json:"splitOK,omitempty"`
	SplitBody         string                   `json:"splitBody,omitempty"`
	SplitEntries      []citation.ProviderEntry `json:"splitEntries,omitempty"`
	Restored          string                   `json:"restored,omitempty"`
	Readable          string                   `json:"readable,omitempty"`
	Readable2         string                   `json:"readable2,omitempty"`
	ReadableCount     int                      `json:"readableCount,omitempty"`
	RewriteInline     string                   `json:"rewriteInline,omitempty"`
	RewriteInlineOK   bool                     `json:"rewriteInlineOK,omitempty"`
	RewriteInlinePath string                   `json:"rewriteInlinePath,omitempty"`
	RewriteExpanded   string                   `json:"rewriteExpanded,omitempty"`
	RewriteSplitOK    bool                     `json:"rewriteSplitOK,omitempty"`
	RewritePath       string                   `json:"rewritePath,omitempty"`
}

func citationReplyBase() citationReply { return citationReply{} }

func handleCitation(req request) response {
	var a citationAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	switch req.Op {
	case "selector":
		return citationSelectorReply(req.ID, a)
	case "citation":
		return citationCodecReply(req.ID, a)
	case "text":
		var t citationTextAction
		if len(req.Action) > 0 {
			if err := json.Unmarshal(req.Action, &t); err != nil {
				return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
			}
		}
		return citationTextReplyFor(req.ID, t)
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
}

func citationTextReplyFor(id int, a citationTextAction) response {
	reply := citationTextReply{
		Display:       citation.PromptDisplayText(a.Prompt),
		Plain:         citation.ToPlainText(a.Prompt),
		Rendered:      citation.RenderAsText(a.Prompt),
		Readable:      citation.ReadableLinks(a.Prompt),
		SessionOpen:   promptref.SessionOpen,
		SessionClose:  promptref.SessionClose,
		CitationsOpen: promptref.AssistantCitationsOpen,
		HrefPrefix:    citation.HrefPrefix,
	}
	reply.Readable2 = citation.ReadableLinks(reply.Readable)
	reply.CollectCount = len(citation.Collect(a.Prompt))
	reply.ReadableCollectCount = len(citation.Collect(reply.Readable))
	reply.DisplayHasHref = strings.Contains(reply.Display, citation.HrefPrefix)
	reply.DisplayHasSessionOpen = strings.Contains(reply.Display, promptref.SessionOpen)
	reply.DisplayHasSessionClose = strings.Contains(reply.Display, promptref.SessionClose)
	reply.DisplayHasCitationsOpen = strings.Contains(reply.Display, promptref.AssistantCitationsOpen)
	reply.PlainHasHref = strings.Contains(reply.Plain, citation.HrefPrefix)
	reply.RenderedHasHref = strings.Contains(reply.Rendered, citation.HrefPrefix)
	return response{ID: id, OK: true, Result: reply}
}

func citationSelectorReply(id int, a citationAction) response {
	reply := citationReplyBase()
	c, ok := citation.Selector(a.Source, a.Start, a.End)
	reply.SelectorOK = ok
	if !ok {
		return response{ID: id, OK: true, Result: reply}
	}
	reply.SelectorCitation = &c
	quoteNormalized, quoteBoundaries := citation.NormalizeText([]rune(c.Text))
	sourceNormalized, sourceBoundaries := citation.NormalizeText([]rune(a.Source))
	reply.QuoteNormalized = quoteNormalized
	reply.SourceNormalized = sourceNormalized
	reply.Boundaries = sourceBoundaries
	reply.Occurrences = strings.Count(sourceNormalized, quoteNormalized)
	start, end, found := citation.FindRange(a.Source, c)
	reply.FindOK = found
	if found {
		reply.FindStart = start
		reply.FindEnd = end
		foundNormalized, _ := citation.NormalizeText([]rune(a.Source)[start:end])
		reply.FindNormalized = foundNormalized
	}
	_ = quoteBoundaries
	return response{ID: id, OK: true, Result: reply}
}

func citationCodecReply(id int, a citationAction) response {
	reply := citationReplyBase()
	c := a.Citation
	reply.Valid = c.Valid()
	reply.Href = citation.FormatHref(c)
	if parsed, ok := citation.ParseHref(reply.Href); ok {
		reply.Parsed = &parsed
		reply.ParsedOK = true
	}
	reply.Serialized = citation.Serialize(c)
	matches := citation.Collect("prompt " + reply.Serialized + " end")
	reply.CollectCount = len(matches)
	for _, m := range matches {
		reply.Collected = append(reply.Collected, m.Citation)
	}
	reply.Label = citation.Label(c)
	reply.LinkLabel = citation.LinkLabel(c)
	candidates := citation.RevealCandidates(c)
	reply.CandidateCount = len(candidates)
	if len(candidates) > 0 {
		reply.FirstCandidate = &candidates[0]
	}
	body := "prompt " + reply.Serialized
	reply.Expanded = citation.ExpandForProvider(body)
	if splitBody, entries, ok := citation.SplitProviderBlock(reply.Expanded); ok {
		reply.SplitOK = true
		reply.SplitBody = splitBody
		reply.SplitEntries = entries
	}
	reply.Restored = citation.RestoreInPrompt(reply.Expanded)
	reply.Readable = citation.ReadableLinks("prompt " + reply.Serialized + " end")
	reply.Readable2 = citation.ReadableLinks(reply.Readable)
	reply.ReadableCount = len(citation.Collect(reply.Readable))
	inlinePrompt := "see " + reply.Serialized
	reply.RewriteInline = citation.RewriteFilePaths(inlinePrompt, a.Uploaded)
	if rewritten := citation.Collect(reply.RewriteInline); len(rewritten) == 1 {
		reply.RewriteInlineOK = true
		reply.RewriteInlinePath = rewritten[0].Citation.Path
	}
	reply.RewriteExpanded = citation.RewriteFilePaths(reply.Expanded, a.Uploaded)
	if reply.SplitOK {
		if _, entries, ok := citation.SplitProviderBlock(reply.RewriteExpanded); ok && len(entries) == 1 {
			reply.RewriteSplitOK = true
			reply.RewritePath = entries[0].Citation.Path
		}
	}
	return response{ID: id, OK: true, Result: reply}
}
