// Package genui renders generative UI cards: HTML fragments an agent wrote
// for its answer, shown inline in the conversation inside a sandboxed web
// view. It owns the marker syntax that references a fragment, the document
// the card loads, and the kong-card scheme that sizes and drives it.
package genui

import (
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"
)

// The entity encoding an agent uses to reference a fragment in its answer:
// U+E200 "visualize" U+E202 {"path": ...} U+E201, on a line of its own.
const (
	EntityStart = "\ue200"
	EntitySep   = "\ue202"
	EntityEnd   = "\ue201"

	// EntityKindVisualize is the entity a fragment reference is written as.
	EntityKindVisualize = "visualize"

	maxEntityBytes = 8 << 10
	maxPathBytes   = 4 << 10
	maxTitleRunes  = 120
)

// Ref is a reference to an HTML fragment an agent wrote, as it appears in
// the answer text.
type Ref struct {
	// Path is the absolute path of the fragment on the executor that wrote it.
	Path string
	// Mode is "wide" when the fragment asks for the expandable surface.
	Mode string
	// Title names the card; empty when the reference has none.
	Title string
	// Kind is "ui" for native UI block specs or "html" (default) for HTML fragments.
	Kind string
}

// Segment is a run of answer text, or a reference to a fragment to show
// where the reference stood.
type Segment struct {
	Text string
	Ref  *Ref
}

type markerPayload struct {
	Path  string `json:"path"`
	Mode  string `json:"mode"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
}

// InferFragmentKind resolves the canonical fragment kind ("ui" or "html")
// from an explicit kind field and fragment file path.
func InferFragmentKind(kind, path string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case FragmentKindUI:
		return FragmentKindUI
	case FragmentKindHTML:
		return FragmentKindHTML
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(path)), ".json") {
		return FragmentKindUI
	}
	return FragmentKindHTML
}

// HasReferences reports whether segments hold a fragment reference.
func HasReferences(segments []Segment) bool {
	for _, seg := range segments {
		if seg.Ref != nil {
			return true
		}
	}
	return false
}

// SplitAnswer cuts answer text into text runs and fragment references. An
// entity that is not a complete visualize reference is treated as text; an
// unterminated one at the end (as while the answer streams in) is dropped
// from the last text run, and trimmed reports that it was there.
func SplitAnswer(text string) (segments []Segment, trimmed bool) {
	if !strings.Contains(text, EntityStart) {
		return []Segment{{Text: text}}, false
	}
	var out []Segment
	appendText := func(s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Ref == nil {
			out[n-1].Text += s
			return
		}
		out = append(out, Segment{Text: s})
	}
	cursor := 0
	for cursor < len(text) {
		start := strings.Index(text[cursor:], EntityStart)
		if start < 0 {
			appendText(text[cursor:])
			break
		}
		start += cursor
		appendText(text[cursor:start])
		ref, end, complete := parseEntity(text[start:])
		if !complete {
			if startsVisualizeMarker(text[start:]) {
				// A fragment reference still streaming in: hide it until
				// it is complete.
				trimmed = true
				break
			}
			// Any other unterminated entity is text the answer carries.
			appendText(text[start:])
			break
		}
		if ref == nil {
			// A complete entity that is not a fragment reference stays text.
			appendText(text[start : start+end])
		} else {
			out = append(out, Segment{Ref: ref})
		}
		cursor = start + end
	}
	return out, trimmed
}

// StripReferences removes complete fragment references from text, for
// places that show the answer without cards (notifications, previews).
func StripReferences(text string) string {
	if !strings.Contains(text, EntityStart) {
		return text
	}
	segments, _ := SplitAnswer(text)
	if len(segments) == 0 {
		return ""
	}
	var b strings.Builder
	for _, seg := range segments {
		if seg.Ref == nil {
			b.WriteString(seg.Text)
		}
	}
	return b.String()
}

// parseEntity reads one entity at the start of s. complete is false when
// the entity is not terminated within the marker size limit. ref is nil
// for complete entities that are not fragment references.
func parseEntity(s string) (ref *Ref, end int, complete bool) {
	rest := s[len(EntityStart):]
	sep := strings.Index(rest, EntitySep)
	if sep < 0 || sep > 32 {
		return nil, 0, false
	}
	kind := rest[:sep]
	body := rest[sep+len(EntitySep):]
	closeAt := strings.Index(body, EntityEnd)
	if closeAt < 0 {
		// A body longer than the limit cannot be a reference we accept;
		// treat it as an unterminated one rather than scanning forever.
		if len(body) > maxEntityBytes {
			return nil, 0, false
		}
		return nil, 0, false
	}
	end = len(EntityStart) + sep + len(EntitySep) + closeAt + len(EntityEnd)
	if kind != EntityKindVisualize {
		return nil, end, true
	}
	ref = parsePayload(body[:closeAt])
	if ref == nil {
		// A malformed reference renders as nothing rather than as garbage.
		return nil, end, true
	}
	return ref, end, true
}

// parsePayload reads the JSON object of a fragment reference; nil when it
// names no usable path.
func parsePayload(raw string) *Ref {
	if len(raw) > maxEntityBytes {
		return nil
	}
	var p markerPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil
	}
	path := strings.TrimSpace(p.Path)
	if path == "" || len(path) > maxPathBytes || strings.ContainsRune(path, 0) || hasControl(path) {
		return nil
	}
	ref := &Ref{
		Path: path,
		Kind: InferFragmentKind(p.Kind, path),
	}
	if p.Mode == "wide" {
		ref.Mode = "wide"
	}
	title := strings.TrimSpace(p.Title)
	if utf8.RuneCountInString(title) > maxTitleRunes {
		title = string([]rune(title)[:maxTitleRunes])
	}
	ref.Title = title
	return ref
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// startsVisualizeMarker reports whether s, an entity that is not
// terminated yet, is the beginning of a fragment reference as it streams
// in.
func startsVisualizeMarker(s string) bool {
	rest := s[len(EntityStart):]
	sep := strings.Index(rest, EntitySep)
	if sep < 0 {
		kind := rest
		if len(kind) > len(EntityKindVisualize) {
			return false
		}
		return strings.HasPrefix(EntityKindVisualize, kind)
	}
	return sep <= 32 && rest[:sep] == EntityKindVisualize
}

// DefaultTitle names a card whose reference carries no title: the file
// name, with dashes and underscores read as spaces, capitalized.
func DefaultTitle(ref Ref) string {
	base := ref.Path
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSuffix(base, path.Ext(base))
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(base))
	for i, w := range words {
		r := []rune(w)
		if len(r) > 0 {
			words[i] = strings.ToUpper(string(r[0])) + string(r[1:])
		}
	}
	title := strings.Join(words, " ")
	if title == "" {
		return "Visualization"
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		title = string([]rune(title)[:maxTitleRunes])
	}
	return title
}
