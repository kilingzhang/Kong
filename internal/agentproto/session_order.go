package agentproto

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
	out := CloneSessions(sessions)
	sort.SliceStable(out, func(i, j int) bool {
		return ComparePinnedSessions(out[i], out[j]) < 0
	})
	return out
}

func CloneGoal(g *GoalState) *GoalState {
	return g.Clone()
}

func CloneSession(s Session) Session {
	s.UserSelection = s.UserSelection.Clone()
	if s.PendingSelection != nil {
		cp := s.PendingSelection.Clone()
		s.PendingSelection = &cp
	}
	s.SideChat = s.SideChat.Clone()
	s.ProviderSubagent = s.ProviderSubagent.Clone()
	s.ProviderThreads = slices.Clone(s.ProviderThreads)
	s.EarlierThreads = slices.Clone(s.EarlierThreads)
	s.RetiredThreads = slices.Clone(s.RetiredThreads)
	if s.Rollback != nil {
		cp := *s.Rollback
		s.Rollback = &cp
	}
	s.Issue = s.Issue.Clone()
	s.Helper = s.Helper.Clone()
	s.Schedulers = s.Schedulers.Clone()
	s.ResourceProtection = s.ResourceProtection.Clone()
	s.FolderWait = s.FolderWait.Clone()
	s.UsageLimitRecovery = CloneUsageLimitRecoveryState(s.UsageLimitRecovery)
	s.RestartRecovery = CloneRestartRecoveryState(s.RestartRecovery)
	s.TurnStall = CloneSessionStallState(s.TurnStall)
	s.Triage = CloneSessionTriageState(s.Triage)
	s.TopPending = ClonePendingRequestSummary(s.TopPending)
	if s.PendingHandoff != nil {
		cp := *s.PendingHandoff
		s.PendingHandoff = &cp
	}
	if s.OpeningThreadReadTool != nil {
		v := *s.OpeningThreadReadTool
		s.OpeningThreadReadTool = &v
	}
	if s.TurnStartedAt != nil {
		v := *s.TurnStartedAt
		s.TurnStartedAt = &v
	}
	if s.PinnedAt != nil {
		v := *s.PinnedAt
		s.PinnedAt = &v
	}
	if s.SettledAt != nil {
		v := *s.SettledAt
		s.SettledAt = &v
	}
	if s.LastSettledAt != nil {
		v := *s.LastSettledAt
		s.LastSettledAt = &v
	}
	if s.LastReadAt != nil {
		v := *s.LastReadAt
		s.LastReadAt = &v
	}
	if s.ArchivedAt != nil {
		v := *s.ArchivedAt
		s.ArchivedAt = &v
	}
	return s
}

func CloneSessions(src []Session) []Session {
	out := make([]Session, len(src))
	for i := range src {
		out[i] = CloneSession(src[i])
	}
	return out
}
