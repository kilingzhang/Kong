package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"math"
	"strings"
)

func (a *Controller) AgentOpenRollbackConfirm(blockID string, sv *SessionView, item *AgentRenderItem) {
	if sv == nil || item == nil || sv.Status == "running" || sv.RewindInFlight > 0 || strings.TrimSpace(item.TurnID) == "" {
		return
	}
	sessID := ""
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	if sessID == "" {
		return
	}
	if sess, ok := a.AgentFindSession(sessID); ok && sess.HasActiveWork() {
		return
	}
	start := -1
	for i, it := range sv.Items {
		if it == nil {
			continue
		}
		if it == item || (item.ID != "" && it.ID == item.ID && (item.TurnID == "" || it.TurnID == item.TurnID)) {
			start = i
			break
		}
	}
	if start < 0 {
		return
	}

	st := &a.State.MediaModals.RollbackConfirm
	*st = AgentRollbackConfirm{
		Open:      true,
		BlockID:   blockID,
		SessionID: sessID,
		turnID:    item.TurnID,
		Restore: agentRestoreDraft{
			BlockID:     blockID,
			Text:        translationui.UserOriginalPromptForItem(a.TranslationSnapshotForBlock(blockID, item)),
			Attachments: agentchat.CloneStrings(item.Attachments),
			Media:       agentchat.CloneMedia(item.Media),
			Skills:      agentchat.CloneSkills(item.Skills),
			Mentions:    agentchat.CloneMentions(item.Mentions),
		},
		ExpandedFiles: make(map[int]bool),
	}

	userTurnCount := 0
	for _, it := range sv.Items[start:] {
		if it != nil && it.Kind == "user" && it.Phase != "steer" && !IsInternalSchedulerHandoffPrompt(it.Text) {
			userTurnCount++
		}
	}
	st.TurnCount = userTurnCount
	if st.TurnCount < 1 {
		st.TurnCount = 1
	}
	a.agentPreviewRollback(sessID, item.TurnID)
	a.Host.InvalidateAllWindows()
}

// showFiles takes over what the server says about the files.
func (st *AgentRollbackConfirm) showFiles(files agentproto.RollbackFiles) {
	rel := func(path string) string { return kit.FirstNonEmptyString(kit.RelPath(files.Root, path), path) }
	st.filesToken, st.filesReason, st.filesPath = files.Token, files.Reason, rel(files.Path)
	st.withFiles = files.Token != "" && files.Count > 0
	st.Files, st.FileCount, st.TotalAdditions, st.TotalDeletions = nil, files.Count, 0, 0
	st.ExpandedFiles = map[int]bool{}
	for _, ch := range files.Changes {
		st.TotalAdditions += ch.Additions
		st.TotalDeletions += ch.Deletions
		st.Files = append(st.Files, agentRollbackFile{Path: ch.Path, Rel: rel(ch.Path), change: ch})
	}
}

func (a *Controller) AgentRestoreDraft(sessionID string, restore *agentRestoreDraft) {
	if restore == nil || sessionID == "" {
		return
	}
	apply := func(blk *kit.UIBlock) {
		pv := a.State.EnsurePaneView(blk.ID)
		pv.Draft = restore.Text
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: restore.Text}
		pv.Media, pv.Attachments = AgentFilterMediaNotInPrompt(restore.Text, restore.Media, restore.Attachments)
		pv.SelectedSkills = agentchat.CloneSkills(restore.Skills)
		pv.Mentions = agentchat.CloneMentions(restore.Mentions)
		pv.FocusComposer()
		a.SavePersistedPaneDraft(blk, pv, "")
	}
	if blk := a.Host.EnsureLayout().Blocks[restore.BlockID]; blk != nil && blk.SessionID == sessionID {
		apply(blk)
		a.Host.InvalidateAllWindows()
		return
	}
	applied := false
	for _, blk := range a.Host.EnsureLayout().Blocks {
		if blk != nil && blk.SessionID == sessionID {
			apply(blk)
			applied = true
		}
	}
	if !applied {
		a.restoreAgentFailedDraftToSessionView(sessionID, restore.Text, restore.Attachments, restore.Media, restore.Skills, restore.Mentions)
	}
	a.Host.InvalidateAllWindows()
}

// closeRollback puts the question away.
func (a *Controller) closeRollback() {
	a.State.MediaModals.RollbackConfirm.Open = false
	a.Host.InvalidateAllWindows()
}

func (a *Controller) rollingBack() bool {
	return a.AgentPendingOpActive(AgentPendingOpKey(AgentPendingRewind, a.State.MediaModals.RollbackConfirm.SessionID))
}

// confirmRollback goes back. Where that fails, the dialog stays with the reason:
// it is where the user just confirmed, and the notice in the chat may be far away.
func (a *Controller) confirmRollback() {
	st := &a.State.MediaModals.RollbackConfirm
	if !st.Open || st.checking || a.rollingBack() {
		return
	}
	chat, turn, restore, files := st.SessionID, st.turnID, st.Restore, ""
	if st.withFiles {
		files = st.filesToken
	}
	st.Err = ""
	a.agentRollbackSession(chat, turn, files, &restore, func(err error) {
		if st.SessionID != chat {
			return
		}
		if err == nil {
			a.closeRollback()
			return
		}
		st.Err = err.Error()
		if files != "" {
			a.agentPreviewRollback(chat, turn) // the files may have changed
		}
		a.Host.InvalidateAllWindows()
	})
}
