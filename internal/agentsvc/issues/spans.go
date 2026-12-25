//go:build !ios && !android

package issues

import (
	"cmp"
	"math"
	"slices"

	"kong/internal/agentproto"
)

// Stretches of a chat are times: from the beginning of a turn to that of
// another, or 0 while the chat goes on.

// end is where a stretch ends, for comparing.
func end(s agentproto.IssueSpan) int64 {
	if s.ToMs == 0 {
		return math.MaxInt64
	}
	return s.ToMs
}

// span is the stretch between two times that end gave.
func span(from, to int64) agentproto.IssueSpan {
	if to == math.MaxInt64 {
		to = 0
	}
	return agentproto.IssueSpan{FromMs: from, ToMs: to}
}

// MinusSpans is what is left of some stretches without others.
func MinusSpans(have, gone []agentproto.IssueSpan) []agentproto.IssueSpan {
	out := slices.Clone(have)
	for _, g := range gone {
		var left []agentproto.IssueSpan
		for _, h := range out {
			if g.FromMs >= end(h) || end(g) <= h.FromMs {
				left = append(left, h)
				continue
			}
			if h.FromMs < g.FromMs {
				left = append(left, span(h.FromMs, g.FromMs))
			}
			if end(g) < end(h) {
				left = append(left, span(end(g), end(h)))
			}
		}
		out = left
	}
	return out
}

// joinSpans puts stretches in order and makes one of those that touch.
func joinSpans(spans []agentproto.IssueSpan) []agentproto.IssueSpan {
	spans = slices.Clone(spans)
	slices.SortStableFunc(spans, func(a, b agentproto.IssueSpan) int { return cmp.Compare(a.FromMs, b.FromMs) })
	var out []agentproto.IssueSpan
	for _, s := range spans {
		if last := len(out) - 1; last >= 0 && s.FromMs <= end(out[last]) {
			out[last] = span(out[last].FromMs, max(end(out[last]), end(s)))
			continue
		}
		out = append(out, s)
	}
	return out
}

// Owned says which task a stretch of a chat is for.
type Owned = agentproto.IssueStretchOwner

// Give has a stretch belong to a task and to no other.
func Give(have []Owned, to Owned) []Owned {
	out := Take(have, to.Span)
	out = append(out, to)
	slices.SortStableFunc(out, func(a, b Owned) int { return cmp.Compare(a.Span.FromMs, b.Span.FromMs) })
	return out
}

// Take has a stretch belong to no task.
func Take(have []Owned, gone agentproto.IssueSpan) []Owned {
	var out []Owned
	for _, h := range have {
		for _, left := range MinusSpans([]agentproto.IssueSpan{h.Span}, []agentproto.IssueSpan{gone}) {
			out = append(out, Owned{Issue: h.Issue, Span: left})
		}
	}
	return out
}

// SpansOf are the stretches that belong to a task, those that touch as one.
func SpansOf(have []Owned, ref agentproto.IssueRef) []agentproto.IssueSpan {
	var out []agentproto.IssueSpan
	for _, h := range have {
		if h.Issue.Is(ref) {
			out = append(out, h.Span)
		}
	}
	return joinSpans(out)
}
