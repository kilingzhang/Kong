// Package promptref defines the wire delimiters of references embedded in user prompts.
package promptref

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	SessionOpen              = "<session_reference>"
	SessionClose             = "</session_reference>"
	AssistantQuoteHrefPrefix = "kong-citation://v1/"
	AssistantQuoteOpen       = "[Assistant quote](" + AssistantQuoteHrefPrefix
	AssistantCitationsTag    = "assistant_citations"
	AssistantCitationsOpen   = "\n\n<" + AssistantCitationsTag + ">\n"
	AssistantCitationsClose  = "</" + AssistantCitationsTag + ">"
)

var referenceStart = regexp.MustCompile(regexp.QuoteMeta(SessionOpen) + "|" +
	regexp.QuoteMeta(AssistantQuoteOpen) + `|\[assistant-quote-[0-9]+\]`)

var truncatedReferenceStart = regexp.MustCompile(`(?:<session_ref[a-z_]*|\[Assistant quote\]\([^\s)]*|<assistant_cit[a-z_]*|\[assistant-quote-[0-9]*)$`)

type referenceSpan struct {
	start, end int
	providerID bool
}

// Preview bounds prompt prose and its encoded size while preserving entire
// reference blocks. It returns whether any of the original prompt was omitted.
func Preview(text string, proseLimit, jsonLimit int) (string, bool) {
	const omission = "\n…"
	if jsonLimit < encodedStringBytes(omission) {
		return "", text != ""
	}
	body, provider, omitted := splitProviderCitations(text)
	// Some older history records already carry the generic truncation marker.
	// Drop a partial opener at that boundary before reserving reference space.
	if prefix, priorClip := strings.CutSuffix(body, omission); priorClip {
		if match := truncatedReferenceStart.FindStringIndex(prefix); match != nil {
			body, omitted = prefix[:match[0]], true
		}
	}
	body, refs, incomplete := scanReferences(body)
	omitted = omitted || incomplete
	if provider == "" {
		for _, ref := range refs {
			if ref.providerID {
				omitted = true
				break
			}
		}
	}
	if !omitted && len(text) <= proseLimit && encodedStringBytes(text) <= jsonLimit {
		return text, false
	}

	remaining := jsonLimit - encodedStringBytes(omission)
	keep := make([]bool, len(refs))
	providerBytes := encodedStringBytes(provider)
	for i, ref := range refs {
		size := encodedStringBytes(body[ref.start:ref.end])
		switch {
		case ref.providerID:
			providerBytes += size
		case size <= remaining:
			keep[i] = true
			remaining -= size
		default:
			omitted = true
		}
	}
	keepProvider := provider != "" && providerBytes <= remaining
	if keepProvider {
		remaining -= providerBytes
	} else if provider != "" {
		omitted = true
		provider = ""
	}

	var out strings.Builder
	appendProse := func(prose string) {
		part := fitProse(prose, proseLimit, remaining)
		proseLimit -= len(part)
		remaining -= encodedStringBytes(part)
		if len(part) != len(prose) {
			proseLimit = 0
			omitted = true
		}
		out.WriteString(part)
	}
	cursor := 0
	for i, ref := range refs {
		appendProse(body[cursor:ref.start])
		if keep[i] || ref.providerID && keepProvider {
			out.WriteString(body[ref.start:ref.end])
		} else {
			omitted = true
		}
		cursor = ref.end
	}
	appendProse(body[cursor:])
	if omitted {
		return strings.TrimRight(out.String(), " \t\r\n") + omission + provider, true
	}
	return out.String() + provider, false
}

func splitProviderCitations(text string) (body, citations string, incomplete bool) {
	start := strings.LastIndex(text, AssistantCitationsOpen)
	if start < 0 {
		return text, "", false
	}
	block := text[start:]
	if !strings.HasSuffix(block, AssistantCitationsClose) {
		return text[:start], "", true
	}
	return text[:start], block, false
}

func scanReferences(text string) (string, []referenceSpan, bool) {
	var refs []referenceSpan
	for cursor := 0; cursor < len(text); {
		match := referenceStart.FindStringIndex(text[cursor:])
		if match == nil {
			break
		}
		start, end := cursor+match[0], cursor+match[1]
		var close string
		switch text[start:end] {
		case SessionOpen:
			close = SessionClose
		case AssistantQuoteOpen:
			close = ")"
		}
		if close == "" {
			refs = append(refs, referenceSpan{start, end, true})
		} else {
			tail := strings.Index(text[end:], close)
			if tail < 0 {
				return text[:start], refs, true
			}
			end += tail + len(close)
			refs = append(refs, referenceSpan{start, end, false})
		}
		cursor = end
	}
	return text, refs, false
}

func encodedStringBytes(text string) int {
	if text == "" {
		return 0
	}
	encoded, _ := json.Marshal(text)
	return len(encoded) - 2
}

func fitProse(text string, maxBytes, maxJSONBytes int) string {
	end := min(len(text), maxBytes, maxJSONBytes)
	// Raw UTF-8 is a lower bound on JSON size. Search the raw prefix when
	// escaping makes the encoded form larger.
	if encodedStringBytes(text[:end]) > maxJSONBytes {
		lo, hi := 0, end
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			if encodedStringBytes(text[:mid]) <= maxJSONBytes {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		end = lo
	}
	for end > 0 && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}
