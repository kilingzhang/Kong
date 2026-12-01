package agentchat

import (
	"unsafe"

	"kong/internal/agentproto"
)

const historyMapSlotBytes = 48 // string key, typical value or pointer, and map overhead

// EstimateDetachedHistoryBytes weighs disposable timeline data by allocated item
// and slice sizes, text bytes, and approximate map costs. Shared strings can be
// counted twice; this is a cache weight, not a heap measurement. Zero means the
// timeline is empty or still contains live/optimistic items that must stay resident.
func (sv *SessionCore) EstimateDetachedHistoryBytes() int64 {
	if len(sv.Items) == 0 {
		return 0
	}
	n := cap(sv.Items)*int(unsafe.Sizeof((*RenderItem)(nil))) + len(sv.TurnDiff)
	for _, item := range sv.Items {
		if item == nil {
			continue
		}
		if item.Optimistic || !item.Completed || item.Status == "running" || ItemBackgroundRunning(item) {
			return 0
		}
		n += renderHistoryItemBytes(item)
	}
	n += historyMapSlotBytes * (len(sv.ItemByID) + len(sv.ItemByTurnAndID) + len(sv.TurnStatus) +
		len(sv.TurnServerItemCount) + len(sv.OlderPull.TurnOmitted) + len(sv.ArtideckReviewItems) +
		len(sv.Disclosures.ToolCompactHeights) + len(sv.Disclosures.UserMsgMeasured) + len(sv.Disclosures.UserMsgOverflow) +
		len(sv.Disclosures.TurnStartedAtMs) + len(sv.Disclosures.TurnCompletedAtMs) + len(sv.Disclosures.TurnDurationMs))
	for _, offsets := range sv.Disclosures.ToolSectionOffsets {
		n += historyMapSlotBytes + cap(offsets)*4
	}
	return int64(n + turnCacheBytes(&sv.TurnCache))
}

func historyStringBytes(values ...string) int {
	n := 0
	for _, v := range values {
		n += len(v)
	}
	return n
}

func renderHistoryItemBytes(it *RenderItem) int {
	n := int(unsafe.Sizeof(*it)) + historyStringBytes(it.ID, it.TurnID, it.Text, it.ThoughtSummary, it.ThoughtText,
		it.Command, it.Cwd, it.Output, it.Query, it.ToolName, it.ToolServer, it.ProcessID, it.UIKey)
	n += cap(it.Actions)*int(unsafe.Sizeof(agentproto.CommandActionMeta{})) + cap(it.Changes)*int(unsafe.Sizeof(agentproto.FileChangeMeta{}))
	for _, action := range it.Actions {
		n += historyStringBytes(action.Path, action.Name, action.Query, action.Command)
	}
	for _, change := range it.Changes {
		n += historyStringBytes(change.Path, change.MovePath, change.Diff)
	}
	n += cap(it.Attachments)*int(unsafe.Sizeof("")) + historyStringBytes(it.Attachments...)
	n += cap(it.Media)*int(unsafe.Sizeof(agentproto.MediaInput{})) + cap(it.Skills)*int(unsafe.Sizeof(agentproto.SkillInput{})) +
		cap(it.Mentions)*int(unsafe.Sizeof(agentproto.MentionInput{}))
	for _, m := range it.Media {
		n += historyStringBytes(m.Path, m.URL, m.FileID, m.Name, m.Detail, m.MimeType)
	}
	for _, skill := range it.Skills {
		n += historyStringBytes(skill.Name, skill.Path)
	}
	for _, mention := range it.Mentions {
		n += historyStringBytes(mention.Name, mention.Path)
	}
	n += nestedHistoryItemBytes(it)
	return n
}

func nestedHistoryItemBytes(it *RenderItem) int {
	const stringHeader = int(unsafe.Sizeof(""))
	n := cap(it.Subagents) * int(unsafe.Sizeof(agentproto.SubagentStateMeta{}))
	for _, sub := range it.Subagents {
		n += historyStringBytes(sub.Title, sub.Message, sub.Result, sub.Progress, sub.AgentPath, sub.WorktreePath)
	}
	for _, ov := range it.ExtensionOverlays {
		n += historyMapSlotBytes
		if ov == nil {
			continue
		}
		n += int(unsafe.Sizeof(*ov)) + historyStringBytes(ov.OriginalText, ov.Translated, ov.ReadingText, ov.Error)
		n += cap(ov.Phrases) * int(unsafe.Sizeof(agentproto.TranslationPhrase{}))
		for _, phrase := range ov.Phrases {
			n += historyStringBytes(phrase.Expression, phrase.Meaning, phrase.Example)
		}
	}
	if cit := it.Citations; cit != nil {
		n += int(unsafe.Sizeof(*cit)) + cap(cit.ThreadIDs)*stringHeader + historyStringBytes(cit.ThreadIDs...)
		n += cap(cit.Entries) * int(unsafe.Sizeof(agentproto.MemoryCitationEntryMeta{}))
		for _, entry := range cit.Entries {
			n += historyStringBytes(entry.Path, entry.Note)
		}
	}
	if card := it.ArtifactCard; card != nil {
		n += int(unsafe.Sizeof(*card)) + historyStringBytes(card.Title, card.Summary, card.PreviewRoute, card.ArtifactPath)
	}
	if event := it.ExtensionEvent; event != nil {
		n += int(unsafe.Sizeof(*event)) + historyStringBytes(event.Title, event.Body, event.DisplaySummary)
	}
	if it.SchedulerEvent != nil {
		n += int(unsafe.Sizeof(*it.SchedulerEvent)) // Title and Detail are also in Text and Output.
	}
	if rec := it.AnsweredInput; rec != nil {
		n += int(unsafe.Sizeof(*rec)) + cap(rec.Questions)*int(unsafe.Sizeof(agentproto.PendingQuestion{}))
		for _, q := range rec.Questions {
			n += historyStringBytes(q.Question, q.Header) + cap(q.Options)*int(unsafe.Sizeof(agentproto.PendingQuestionOption{}))
			for _, opt := range q.Options {
				n += historyStringBytes(opt.Label, opt.Description)
			}
		}
		for _, answers := range rec.Answers {
			n += historyMapSlotBytes + cap(answers)*stringHeader + historyStringBytes(answers...)
		}
	}
	if links := it.ReviewLinks; links != nil {
		n += int(unsafe.Sizeof(*links)) + cap(links.Cards)*int(unsafe.Sizeof((*RenderItem)(nil)))
		for _, card := range links.Cards {
			if card != nil {
				n += renderHistoryItemBytes(card)
			}
		}
	}
	return n
}

func turnCacheBytes(c *SessionTurnCache) int {
	const ptrBytes = int(unsafe.Sizeof((*RenderItem)(nil)))
	n := historyMapSlotBytes * (len(c.TurnFirstUserPtr) + len(c.TurnFirstUserID) + len(c.TurnStartMsCache) +
		len(c.TurnStepSumMsCache) + len(c.TurnHasSteerCache) + len(c.TurnRealUserCache) + len(c.CachedTraceSummary))
	for _, chain := range c.TurnRelayChainCache {
		n += historyMapSlotBytes + cap(chain)*int(unsafe.Sizeof(""))
	}
	n += cap(c.CachedTurnLabels)*int(unsafe.Sizeof("")) + historyStringBytes(c.CachedTurnLabels...)
	n += cap(c.CachedDisplayTurns) * int(unsafe.Sizeof([]TurnSegment(nil)))
	for _, turn := range c.CachedDisplayTurns {
		n += cap(turn) * int(unsafe.Sizeof(TurnSegment{}))
		for _, segment := range turn {
			n += cap(segment.TraceItems) * ptrBytes
		}
	}
	for _, groups := range c.CachedTraceGroups {
		n += historyMapSlotBytes + cap(groups)*int(unsafe.Sizeof(TimelineGroup{}))
		for _, group := range groups {
			n += len(group.Key) + cap(group.Items)*ptrBytes
		}
	}
	return n
}
