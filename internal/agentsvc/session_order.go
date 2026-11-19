package agentsvc

import (
	"slices"
	"sort"
	"strings"
)

// ComparePinnedSessions orders pinned sessions by PinOrderKey, then PinnedAt, then CreatedAt desc.
func ComparePinnedSessions(a, b Session) int {
	ak, bk := a.PinOrderKey, b.PinOrderKey
	if ak != "" && bk == "" {
		return -1
	}
	if ak == "" && bk != "" {
		return 1
	}
	if ak != "" && bk != "" && ak != bk {
		if ak < bk {
			return -1
		}
		return 1
	}
	if a.PinnedAt != nil && b.PinnedAt != nil && *a.PinnedAt != *b.PinnedAt {
		if *a.PinnedAt < *b.PinnedAt {
			return -1
		}
		return 1
	}
	if a.CreatedAt != b.CreatedAt {
		if a.CreatedAt > b.CreatedAt {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

// SortPinnedSessions returns a sorted slice of pinned sessions matching ComparePinnedSessions.
func SortPinnedSessions(sessions []Session) []Session {
	out := cloneSessions(sessions)
	sort.SliceStable(out, func(i, j int) bool {
		return ComparePinnedSessions(out[i], out[j]) < 0
	})
	return out
}

func cloneGoal(g *ThreadGoalSnapshot) *ThreadGoalSnapshot {
	if g == nil {
		return nil
	}
	cp := *g
	if g.TokenBudget != nil {
		v := *g.TokenBudget
		cp.TokenBudget = &v
	}
	return &cp
}

func cloneSession(s Session) Session {
	s.SideChatOwnTurnIDs = slices.Clone(s.SideChatOwnTurnIDs)
	s.MergeBackPrefixes = slices.Clone(s.MergeBackPrefixes)
	if s.Goal != nil {
		s.Goal = cloneGoal(s.Goal)
	}
	if s.TurnStartedAt != nil {
		v := *s.TurnStartedAt
		s.TurnStartedAt = &v
	}
	if s.SubagentStartedAt != nil {
		v := *s.SubagentStartedAt
		s.SubagentStartedAt = &v
	}
	if s.SubagentCompletedAt != nil {
		v := *s.SubagentCompletedAt
		s.SubagentCompletedAt = &v
	}
	if s.PinnedAt != nil {
		v := *s.PinnedAt
		s.PinnedAt = &v
	}
	if s.SettledAt != nil {
		v := *s.SettledAt
		s.SettledAt = &v
	}
	if s.ArchivedAt != nil {
		v := *s.ArchivedAt
		s.ArchivedAt = &v
	}
	if s.MergedBackAt != nil {
		v := *s.MergedBackAt
		s.MergedBackAt = &v
	}
	return s
}

func cloneSessions(src []Session) []Session {
	out := make([]Session, len(src))
	for i := range src {
		out[i] = cloneSession(src[i])
	}
	return out
}
