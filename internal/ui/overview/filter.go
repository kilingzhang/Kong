package overview

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"kong/locales"
)

// StatusKind is the presentation state shown on an overview card. A session
// has exactly one. Unread is not a state: a session of any state carries it.
type StatusKind string

const (
	StatusStalled     StatusKind = "stalled"
	StatusWaiting     StatusKind = "waiting"
	StatusRunning     StatusKind = "running"
	StatusBackground  StatusKind = "background"
	StatusFailed      StatusKind = "failed"
	StatusInterrupted StatusKind = "interrupted"
	StatusIdle        StatusKind = "idle"
)

// attention ranks the states in the order of the filter bar, the one that
// needs the user first.
func (k StatusKind) attention() int {
	switch k {
	case StatusWaiting:
		return 0
	case StatusStalled:
		return 1
	case StatusFailed:
		return 2
	case StatusInterrupted:
		return 3
	case StatusRunning:
		return 4
	case StatusBackground:
		return 5
	default:
		return 6
	}
}

// StatusFilter selects which sessions appear in the overview.
type StatusFilter uint8

const (
	FilterAll StatusFilter = iota
	FilterNeedsYou
	FilterStalled
	FilterFailed
	FilterInterrupted
	FilterUnread
	FilterWorking
	FilterBackground
	FilterIdle
)

// StatusKind returns the card state selected by the filter, for the filters
// that select one.
func (f StatusFilter) StatusKind() (StatusKind, bool) {
	switch f {
	case FilterNeedsYou:
		return StatusWaiting, true
	case FilterStalled:
		return StatusStalled, true
	case FilterFailed:
		return StatusFailed, true
	case FilterInterrupted:
		return StatusInterrupted, true
	case FilterWorking:
		return StatusRunning, true
	case FilterBackground:
		return StatusBackground, true
	case FilterIdle:
		return StatusIdle, true
	default:
		return "", false
	}
}

// Matches reports whether card belongs to the selected filter. Unread spans
// every state: a failed or working session that has not been read matches it
// as an idle one does.
func (f StatusFilter) Matches(card SessionCard) bool {
	if f == FilterAll {
		return true
	}
	if f == FilterUnread {
		return card.HasUnread
	}
	want, ok := f.StatusKind()
	return ok && card.StatusKind == want
}

// Label returns the localized filter label.
func (f StatusFilter) Label(tx locales.Messages) string {
	switch f {
	case FilterNeedsYou:
		return tx.OverviewWaiting()
	case FilterStalled:
		return tx.OverviewStalled()
	case FilterFailed:
		return tx.OverviewFailed()
	case FilterInterrupted:
		return tx.OverviewInterrupted()
	case FilterUnread:
		return tx.OverviewUnread()
	case FilterWorking:
		return tx.OverviewRunning()
	case FilterBackground:
		return tx.OverviewBackground()
	case FilterIdle:
		return tx.OverviewIdle()
	default:
		return tx.OverviewFilterAll()
	}
}

func filterByProject(cards []SessionCard, project string) []SessionCard {
	if project == "" {
		return cards
	}
	out := make([]SessionCard, 0, len(cards))
	for i := range cards {
		if cards[i].Project == project {
			out = append(out, cards[i])
		}
	}
	return out
}

// filterCounts returns how many cards each filter matches.
func filterCounts(cards []SessionCard) map[StatusFilter]int {
	counts := make(map[StatusFilter]int, int(FilterIdle)+1)
	for i := range cards {
		for filter := FilterAll; filter <= FilterIdle; filter++ {
			if filter.Matches(cards[i]) {
				counts[filter]++
			}
		}
	}
	return counts
}

type projectCount struct {
	Name  string
	Count int
}

func overviewProjectCounts(cards []SessionCard) []projectCount {
	if len(cards) == 0 {
		return nil
	}
	byName := make(map[string]int)
	for i := range cards {
		name := strings.TrimSpace(cards[i].Project)
		if name == "" {
			continue
		}
		byName[name]++
	}
	out := make([]projectCount, 0, len(byName))
	for name, cnt := range byName {
		out = append(out, projectCount{Name: name, Count: cnt})
	}
	slices.SortFunc(out, func(a, b projectCount) int {
		if c := cmp.Compare(b.Count, a.Count); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// SortSessions puts the cards that need the user first, in the order of the
// filter bar. Inside one state it keeps the active session first, then the
// unread ones, then the titles.
func SortSessions(cards []SessionCard) {
	slices.SortStableFunc(cards, func(a, b SessionCard) int {
		if rank := cmp.Compare(a.StatusKind.attention(), b.StatusKind.attention()); rank != 0 {
			return rank
		}
		if a.Active != b.Active {
			if a.Active {
				return -1
			}
			return 1
		}
		if a.HasUnread != b.HasUnread {
			if a.HasUnread {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Title, b.Title)
	})
}

// nextRefresh returns when the first card changes without a session event,
// its elapsed time or its stall state, or zero when none does.
func nextRefresh(cards []SessionCard) time.Duration {
	var next time.Duration
	for i := range cards {
		if after := cards[i].RefreshAfter; after > 0 && (next == 0 || after < next) {
			next = after
		}
	}
	return next
}
