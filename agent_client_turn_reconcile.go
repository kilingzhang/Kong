package main

import (
	"fmt"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/locales"
	"slices"
	"strings"
	"time"
)

type agentReconcileTurnCtx struct {
	ev           agentproto.SessionEvent
	items        []agentproto.TurnItem
	minInsertIdx int
	turnStartMs  int64
}

func findExistingReconcileTurnItem(sv *agentSessionView, turnID string, ti agentproto.TurnItem) (int, *agentRenderItem) {
	if ti.ID != "" {
		if existing := sv.LookupRenderItem(turnID, ti.ID); existing != nil {
			for idx, it := range sv.Items {
				if it == existing {
					return idx, existing
				}
			}
		}
	}
	if ti.Kind != "user" {
		return -1, nil
	}
	tiTrim := strings.TrimSpace(ti.Text)
	for idx, it := range sv.Items {
		if it == nil || it.Kind != "user" {
			continue
		}
		if it.TurnID != turnID && !(it.Optimistic && it.TurnID == "") {
			continue
		}
		if (it.Phase == "steer") != (ti.Phase == "steer") && !(it.Optimistic && ti.Phase == "") {
			continue
		}
		if it.Optimistic || (tiTrim != "" && strings.TrimSpace(it.Text) == tiTrim) {
			if it.Optimistic && ti.ID != "" && sv.LookupRenderItem(turnID, ti.ID) == nil {
				_ = agentchat.ItemKey(it)
				sv.UnindexRenderItemID(it.TurnID, it.ID)
				it.ID = ti.ID
				it.TurnID = turnID
				it.Optimistic = false
				sv.IndexRenderItem(it)
			}
			return idx, it
		}
	}
	return -1, nil
}

func (a *app) mergeCompletedTurnItem(sv *agentSessionView, ev agentproto.SessionEvent, ti agentproto.TurnItem, existing *agentRenderItem) {
	if existing.TurnID == "" {
		existing.TurnID = ev.TurnID
		sv.IndexRenderItem(existing)
	}
	if existing.Phase == "" && ti.Phase != "" {
		existing.Phase = ti.Phase
	}
	if existing.Source == "" && ti.Source != "" {
		existing.Source = ti.Source
	}
	if existing.ProcessID == "" && ti.ProcessID != "" {
		existing.ProcessID = ti.ProcessID
	}
	if ti.Kind == "commentary" && existing.Kind == "assistant" {
		existing.Kind = "commentary"
	}
	preferIncoming := agentShouldPreferIncomingText(existing.Text, ti.Text)
	if ti.Kind == "user" {
		preferIncoming = agentPreferIncomingUserText(existing.Text, ti.Text)
	}
	if preferIncoming {
		existing.Text = ti.Text
	}
	if agentShouldPreferIncomingText(existing.ThoughtSummary, ti.ThoughtSummary) {
		existing.ThoughtSummary = ti.ThoughtSummary
	}
	if agentShouldPreferIncomingText(existing.ThoughtText, ti.ThoughtText) {
		existing.ThoughtText = ti.ThoughtText
	}
	if existing.Command == "" && ti.Command != "" {
		existing.Command = agentproto.UnwrapShellCommand(ti.Command)
	}
	if existing.Cwd == "" && ti.Cwd != "" {
		existing.Cwd = ti.Cwd
	}
	if existing.Output == "" && ti.Output != "" {
		existing.Output = ti.Output
	}
	if existing.ExitCode == nil && ti.ExitCode != nil {
		v := *ti.ExitCode
		existing.ExitCode = &v
	}
	if len(existing.Actions) == 0 && len(ti.Actions) > 0 {
		acts := append([]agentproto.CommandActionMeta(nil), ti.Actions...)
		for k := range acts {
			if acts[k].Command != "" {
				acts[k].Command = agentproto.UnwrapShellCommand(acts[k].Command)
			}
		}
		existing.Actions = acts
	}
	if len(existing.Changes) == 0 && len(ti.Changes) > 0 {
		existing.Changes = append([]agentproto.FileChangeMeta(nil), ti.Changes...)
	}
	if existing.ToolServer == "" && ti.ToolServer != "" {
		existing.ToolServer = ti.ToolServer
	}
	if existing.ToolName == "" && ti.ToolName != "" {
		existing.ToolName = ti.ToolName
	}
	if existing.Query == "" && ti.Query != "" {
		existing.Query = ti.Query
	}
	if existing.StartedAtMs <= 0 && ti.StartedAtMs > 0 {
		existing.StartedAtMs = ti.StartedAtMs
	}
	if existing.CompletedAtMs <= 0 && ti.CompletedAtMs > 0 {
		existing.CompletedAtMs = ti.CompletedAtMs
	}
	if existing.DurationMs <= 0 && ti.DurationMs > 0 {
		existing.DurationMs = ti.DurationMs
	}
	if existing.DetailMeta.CompactedFromTokens <= 0 && ti.CompactedFromTokens > 0 {
		existing.DetailMeta.CompactedFromTokens = ti.CompactedFromTokens
	}
	if existing.Status != "failed" && existing.Status != "interrupted" &&
		existing.DetailMeta.CompactedToTokens <= 0 && ti.CompactedToTokens > 0 {
		existing.DetailMeta.CompactedToTokens = ti.CompactedToTokens
	}
	if ti.Status == "failed" || ti.Status == "interrupted" || ti.Status == "completed" {
		if ti.Status == "failed" || ti.Status == "interrupted" {
			if existing.Status == "" || existing.Status == "running" || existing.Status == "completed" {
				existing.Status = ti.Status
			}
		} else if existing.Status == "" || existing.Status == "running" {
			existing.Status = "completed"
		}
		existing.Completed = true
		existing.Background = false
		if len(sv.DiagStaleTools) > 0 {
			delete(sv.DiagStaleTools, existing.ID)
		}
	}
	if ti.Kind == "subagent" {
		if ti.Text != "" {
			existing.Text = ti.Text
		}
		if ti.StartedAtMs > 0 {
			existing.StartedAtMs = ti.StartedAtMs
		}
		if ti.CompletedAtMs > 0 {
			existing.CompletedAtMs = ti.CompletedAtMs
		}
		if ti.DurationMs > 0 {
			existing.DurationMs = ti.DurationMs
		}
		if ti.Status != "" {
			existing.Status = ti.Status
			existing.Completed = agentproto.IsSubagentSettledStatus(ti.Status)
		}
	}
	if len(existing.Attachments) == 0 && len(ti.Attachments) > 0 {
		existing.Attachments = agentchat.CloneStrings(ti.Attachments)
	}
	if len(existing.Media) == 0 && len(ti.Media) > 0 {
		existing.Media = agentchat.CloneMedia(ti.Media)
	}
	if len(existing.Skills) == 0 && len(ti.Skills) > 0 {
		existing.Skills = agentchat.CloneSkills(ti.Skills)
	}
	if len(existing.Mentions) == 0 && len(ti.Mentions) > 0 {
		existing.Mentions = agentchat.CloneMentions(ti.Mentions)
	}
	if existing.Citations == nil && ti.Citations != nil {
		existing.Citations = agentchat.CloneCitations(ti.Citations)
	}
	if len(ti.Subagents) > 0 {
		existing.Subagents = agentchat.CloneSubagents(ti.Subagents)
	}
	if len(ti.ExtensionOverlays) > 0 {
		if existing.ExtensionOverlays == nil {
			existing.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, len(ti.ExtensionOverlays))
		}
		for k, ov := range ti.ExtensionOverlays {
			if ov != nil {
				existing.ExtensionOverlays[k] = ov.Clone()
			}
		}
	}
	applyPendingItemApproval(sv, existing)
	if existing.Kind == "user" {
		a.bindRealUserItemOverlay(ev.SessionID, existing)
	}
	if (existing.Kind == "assistant" || existing.Kind == "commentary") && existing.Completed {
		a.observeCompletedTurnItemForTranslation(ev.SessionID, "", sv, existing)
	}
}

func (a *app) insertCompletedTurnItem(sv *agentSessionView, rc *agentReconcileTurnCtx, i int) {
	ti := rc.items[i]
	insIdx := -1
	for j := i + 1; j < len(rc.items); j++ {
		if laterIdx, later := findExistingReconcileTurnItem(sv, rc.ev.TurnID, rc.items[j]); later != nil && laterIdx >= rc.minInsertIdx {
			insIdx = laterIdx
			break
		}
	}
	if insIdx < 0 {
		afterTurnIdx := -1
		for idx, it := range sv.Items {
			if it != nil && it.TurnID == rc.ev.TurnID {
				afterTurnIdx = idx + 1
			}
		}
		if afterTurnIdx >= 0 {
			insIdx = max(rc.minInsertIdx, afterTurnIdx)
		} else {
			insIdx = max(rc.minInsertIdx, len(sv.Items))
		}
	}
	if insIdx > len(sv.Items) {
		insIdx = len(sv.Items)
	}

	var exitCode *int32
	if ti.ExitCode != nil {
		v := *ti.ExitCode
		exitCode = &v
	}
	status := ti.Status
	isBackgroundCmd := false
	if rc.ev.Status == "completed" && ti.Kind == "command" && status == "running" {
		for j := i + 1; j < len(rc.items); j++ {
			if agentModelStepKind(rc.items[j].Kind) {
				isBackgroundCmd = true
				break
			}
		}
	}
	if ti.Kind == agentproto.TurnItemKindNotification {
		if status == "" || status == "running" {
			status = agentproto.SubagentStatusCompleted
		}
	} else if ti.Kind != "subagent" && !isBackgroundCmd && (status == "" || status == "running") {
		switch {
		case rc.ev.Status == "interrupted":
			status = "interrupted"
		case rc.ev.Status == "failed" && ti.Kind == "compaction":
			status = "failed"
		default:
			status = "completed"
		}
	} else if ti.Kind == "subagent" && status == "" {
		status = "completed"
	}
	acts := append([]agentproto.CommandActionMeta(nil), ti.Actions...)
	for k := range acts {
		if acts[k].Command != "" {
			acts[k].Command = agentproto.UnwrapShellCommand(acts[k].Command)
		}
	}
	id := ti.ID
	if id == "" {
		a.agent.localOptimistic++
		id = fmt.Sprintf("evt-item-%d", a.agent.localOptimistic)
	}
	var sentAtMs int64
	if ti.Kind == "user" {
		sentAtMs = ti.StartedAtMs
		if sentAtMs <= 0 {
			sentAtMs = rc.turnStartMs
		}
	}
	ri := &agentRenderItem{
		ID:                 id,
		TurnID:             rc.ev.TurnID,
		Kind:               ti.Kind,
		Phase:              ti.Phase,
		Source:             ti.Source,
		ProcessID:          ti.ProcessID,
		Text:               ti.Text,
		ThoughtSummary:     ti.ThoughtSummary,
		ThoughtText:        ti.ThoughtText,
		Command:            agentproto.UnwrapShellCommand(ti.Command),
		Cwd:                ti.Cwd,
		Output:             ti.Output,
		ExitCode:           exitCode,
		Actions:            acts,
		Changes:            append([]agentproto.FileChangeMeta(nil), ti.Changes...),
		ToolServer:         ti.ToolServer,
		ToolName:           ti.ToolName,
		Query:              ti.Query,
		Status:             status,
		Background:         isBackgroundCmd,
		StartedAtMs:        ti.StartedAtMs,
		CompletedAtMs:      ti.CompletedAtMs,
		DurationMs:         ti.DurationMs,
		SentAtMs:           sentAtMs,
		Completed:          status != "running" && !(ti.Kind == "subagent" && agentproto.IsSubagentActiveStatus(status)),
		Attachments:        agentchat.CloneStrings(ti.Attachments),
		Media:              agentchat.CloneMedia(ti.Media),
		Skills:             agentchat.CloneSkills(ti.Skills),
		Mentions:           agentchat.CloneMentions(ti.Mentions),
		Citations:          agentchat.CloneCitations(ti.Citations),
		Subagents:          agentchat.CloneSubagents(ti.Subagents),
		ApprovalOutcome:    ti.ApprovalOutcome,
		HandlerAttribution: ti.HandlerAttribution,
		AnsweredInput:      agentchat.CloneAnsweredInputRecord(ti.AnsweredInput),
		ExtensionOverlays:  agentproto.CloneOverlayMap(ti.ExtensionOverlays),
		DetailMeta: agentRenderDetailMeta{
			CompactedFromTokens: ti.CompactedFromTokens,
			CompactedToTokens:   ti.CompactedToTokens,
			ScheduledTaskID:     ti.ScheduledTaskID,
			ScheduledTaskTitle:  ti.ScheduledTaskTitle,
			FreshContext:        ti.FreshContext,
		},
	}
	if ri.Kind == "compaction" && ri.Completed {
		noteAgentClientCompactionCompleted(sv, ri)
	}
	applyPendingItemApproval(sv, ri)
	sv.Items = slices.Insert(sv.Items, insIdx, ri)
	sv.IndexRenderItem(ri)
	if ri.Kind == "user" {
		a.bindRealUserItemOverlay(rc.ev.SessionID, ri)
	}
	if (ri.Kind == "assistant" || ri.Kind == "commentary") && ri.Completed {
		a.observeCompletedTurnItemForTranslation(rc.ev.SessionID, "", sv, ri)
	}
	rc.minInsertIdx = insIdx + 1
}

func (a *app) reconcileAgentTurnCompletedItems(sv *agentSessionView, ev agentproto.SessionEvent) {
	if sv == nil || ev.TurnID == "" || len(ev.TurnItems) == 0 {
		return
	}
	if sv.ItemByID == nil {
		sv.ItemByID = make(map[string]*agentRenderItem, len(sv.Items)+len(ev.TurnItems))
	}
	if sv.ItemByTurnAndID == nil {
		sv.ItemByTurnAndID = make(map[string]*agentRenderItem, len(sv.Items)*2+len(ev.TurnItems)*2)
	}
	for _, it := range sv.Items {
		if it != nil {
			sv.IndexRenderItem(it)
		}
	}
	sess, _ := a.agentFindSession(ev.SessionID)
	items := ev.TurnItems
	cloned := false
	for i, item := range items {
		if item.Kind != "user" {
			continue
		}
		if text := agentUserMessageText(item.Text, sess); text != item.Text {
			if !cloned {
				items = slices.Clone(items)
				cloned = true
			}
			items[i].Text = text
		}
	}

	var turnStartMs int64
	minInsertIdx := -1
	for idx, it := range sv.Items {
		if it != nil && it.TurnID == ev.TurnID {
			if minInsertIdx < 0 {
				minInsertIdx = idx
			}
			if it.Kind == "user" && it.SentAtMs > 0 && turnStartMs == 0 {
				turnStartMs = it.SentAtMs
			}
		}
	}
	if minInsertIdx < 0 {
		minInsertIdx = len(sv.Items)
	}

	rc := &agentReconcileTurnCtx{ev: ev, items: items, minInsertIdx: minInsertIdx, turnStartMs: turnStartMs}
	for i, ti := range items {
		if idx, existing := findExistingReconcileTurnItem(sv, ev.TurnID, ti); existing != nil {
			a.mergeCompletedTurnItem(sv, ev, ti, existing)
			if idx+1 > rc.minInsertIdx {
				rc.minInsertIdx = idx + 1
			}
			continue
		}
		a.insertCompletedTurnItem(sv, rc, i)
	}
}

// codexModelStepKind reports item kinds that begin a new model step. At that
// point every tool call of the previous step has returned, so a command from
// that step that is still running must be a background PTY session the engine
// yielded to the model.
func agentModelStepKind(kind string) bool {
	switch kind {
	case "thought", "assistant", "commentary", "plan":
		return true
	}
	return false
}

// codexItemBackgroundRunning reports a command that outlived its tool step and
// is still running in a background PTY session.
func agentItemBackgroundRunning(it *agentRenderItem) bool {
	if it == nil {
		return false
	}
	if it.Kind == "subagent" {
		return agentproto.IsSubagentActiveStatus(it.Status)
	}
	if it.Kind != "command" || !it.Background {
		return false
	}
	if it.Completed {
		return false
	}
	return it.Status == "" || it.Status == "running"
}

// markCodexBackgroundRunningTools flags running commands of a turn as running
// in the background. The model has already moved past their tool step.
func markAgentBackgroundRunningTools(sv *agentSessionView, turnID string) bool {
	if sv == nil {
		return false
	}
	changed := false
	for _, it := range sv.Items {
		if it == nil || it.Background || it.Kind != "command" || it.Completed {
			continue
		}
		if it.Status != "" && it.Status != "running" {
			continue
		}
		if turnID != "" && it.TurnID != "" && it.TurnID != turnID {
			continue
		}
		it.Background = true
		changed = true
	}
	return changed
}

// recomputeCodexBackgroundRunningTools rebuilds the background flag from item
// order after a hydrate: a still-running command is background when a later
// reasoning or answer item of the same turn exists.
func recomputeAgentBackgroundRunningTools(sv *agentSessionView) {
	if sv == nil {
		return
	}
	seenModel := make(map[string]bool)
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil {
			continue
		}
		if agentModelStepKind(it.Kind) {
			seenModel[it.TurnID] = true
			continue
		}
		if it.Kind == "command" && !it.Completed && (it.Status == "" || it.Status == "running") && seenModel[it.TurnID] {
			it.Background = true
		}
	}
}

// codexStaleThought describes a thought item that a later item overtook while
// the view still reported it as running.
type agentStaleThought struct {
	ItemID     string
	TurnID     string
	NextKind   string
	DurationMs int64
}

// settleCodexOvertakenThoughts completes thought items that a later item has
// already overtaken. A thought is settled only when a newer step of the same
// turn has itself completed: at that point the model had provably moved past
// the thought, so a still-running flag means its item_completed notification
// was lost rather than a reasoning block still streaming. A newer step that
// merely started is not enough, which keeps a genuinely live thought intact.
func settleAgentOvertakenThoughts(sv *agentSessionView, now time.Time) []agentStaleThought {
	if sv == nil || len(sv.Items) < 2 {
		return nil
	}
	var settled []agentStaleThought
	completedLater := false
	nextKind := ""
	var nextAt int64
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || it.Kind == "user" {
			// A mid-turn steer may land while the model is still thinking, so a
			// user item never proves the current thought is over.
			continue
		}
		stepAt := it.StartedAtMs
		if stepAt <= 0 {
			stepAt = it.SentAtMs
		}
		if it.Kind == "thought" && !it.Completed && completedLater {
			it.Completed = true
			if it.Status == "" || it.Status == "running" {
				it.Status = "completed"
			}
			// The next item starting is the closest evidence of when this thought
			// ended. Without that timestamp keep the duration unknown rather than
			// reporting the whole gap as thinking time.
			if it.DurationMs <= 0 && stepAt > 0 && nextAt > stepAt && nextAt <= now.UnixMilli() {
				it.DurationMs = nextAt - stepAt
			}
			settled = append(settled, agentStaleThought{
				ItemID:     it.ID,
				TurnID:     it.TurnID,
				NextKind:   nextKind,
				DurationMs: it.DurationMs,
			})
		} else if it.Completed && it.Status != "running" {
			completedLater = true
		}
		nextKind = it.Kind
		nextAt = stepAt
	}
	return settled
}

// settleOvertakenCodexThoughts reconciles the view after an item update and
// records how often a missing thought completion had to be repaired.
func (a *app) settleOvertakenAgentThoughts(sv *agentSessionView, ev agentproto.SessionEvent) {
	settled := settleAgentOvertakenThoughts(sv, time.Now())
	if len(settled) == 0 {
		return
	}
	a.recordAgentOvertakenThoughtsDiag(ev.SessionID, ev.ThreadID, settled, len(sv.Items))
}

func finalizeAgentStaleTurnItemsForSession(sv *agentSessionView, sess agentproto.Session) bool {
	preserveBg := true
	engine := agentproto.EngineForProfile(sess.UserSelection)
	if th, ok := sess.ActiveThread(); ok {
		if strings.TrimSpace(th.ProviderInstanceID) != "" {
			engine = agentproto.NormalizeEngine(th.ProviderInstanceID)
		} else if strings.TrimSpace(th.Driver) != "" {
			engine = agentproto.NormalizeEngine(th.Driver)
		}
	}
	if sess.Status == "idle" &&
		!agentproto.DefaultCapabilitiesForEngine(engine).PreserveBackgroundOnIdle &&
		sess.BackgroundTaskCount == 0 && !sess.BackgroundWakeupPending {
		preserveBg = false
	}
	return finalizeAgentStaleTurnItemsWithBg(sv, sess.Status, preserveBg)
}

func finalizeAgentStaleTurnItemsWithBg(sv *agentSessionView, sessionStatus string, preserveBackgroundOnIdle bool) bool {
	if sv == nil || sessionStatus == "" || sessionStatus == "running" {
		return false
	}
	changed := false
	if sv.ActiveTurnID != "" {
		sv.ActiveTurnID = ""
		changed = true
	}
	itemStatus := "completed"
	if sessionStatus == "interrupted" {
		if !sv.Interrupted {
			sv.Interrupted = true
			changed = true
		}
		itemStatus = "interrupted"
	}
	for _, it := range sv.Items {
		if it == nil || it.Completed {
			continue
		}
		// Background commands survive a normally completed turn when the
		// backend may still be running them; interrupted, errored, or
		// background-empty idle sessions settle their leftovers instead.
		if sessionStatus == "idle" && preserveBackgroundOnIdle && agentItemBackgroundRunning(it) {
			continue
		}
		it.Completed = true
		it.Background = false
		if it.Status == "" || it.Status == "running" {
			it.Status = itemStatus
		}
		if len(sv.DiagStaleTools) > 0 {
			delete(sv.DiagStaleTools, it.ID)
		}
		changed = true
	}
	return changed
}

func clearAgentSessionRetry(sv *agentSessionView) {
	if sv == nil {
		return
	}
	sv.Hydration.RetryNotice = ""
	sv.Hydration.RetryAttempt = 0
	sv.Hydration.RetryMax = 0
}

func (a *app) agentPaneFastMode(pv *agentPaneView) bool {
	if pv == nil {
		return a.prefs.Interface.FastMode
	}
	if !pv.pickerUI.fastModeInited {
		pv.pickerUI.fastMode = a.prefs.Interface.FastMode
		pv.pickerUI.fastModeInited = true
	}
	return pv.pickerUI.fastMode
}

func (a *app) agentSetPaneFastMode(pv *agentPaneView, fast bool) {
	if pv != nil {
		pv.pickerUI.fastMode = fast
		pv.pickerUI.fastModeInited = true
	}
	if a.prefs.Interface.FastMode != fast {
		a.prefs.Interface.FastMode = fast
		a.preferencesChanged()
		return
	}
	a.invalidateAllWindows()
}

func agentAttachmentFileFilters(tx locales.Messages) []mygo.FileFilter {
	imageExts := []string{"png", "jpg", "jpeg", "webp", "gif", "bmp", "tif", "tiff", "svg"}
	videoExts := []string{"mp4", "mov", "m4v", "webm", "mkv", "avi", "mpg", "mpeg", "3gp", "ogv", "m2ts"}
	audioExts := []string{"wav", "mp3", "m4a", "aac", "ogg", "oga", "flac", "webm", "opus", "mpga", "mpeg"}
	docCodeExts := []string{
		"pdf", "txt", "md", "markdown", "json", "jsonl", "yaml", "yml", "toml", "xml", "csv", "tsv", "log",
		"go", "py", "js", "jsx", "ts", "tsx", "rs", "java", "kt", "swift", "c", "h", "cpp", "hpp", "cc",
		"cs", "rb", "php", "sh", "zsh", "bash", "sql", "html", "css", "scss", "proto", "diff", "patch", "env", "ini", "conf",
	}
	allExts := make([]string, 0, len(imageExts)+len(videoExts)+len(audioExts)+len(docCodeExts))
	seen := make(map[string]struct{}, len(imageExts)+len(videoExts)+len(audioExts)+len(docCodeExts))
	for _, group := range [][]string{imageExts, videoExts, audioExts, docCodeExts} {
		for _, ext := range group {
			if _, ok := seen[ext]; ok {
				continue
			}
			seen[ext] = struct{}{}
			allExts = append(allExts, ext)
		}
	}
	return []mygo.FileFilter{
		{
			Name:       tx.AgentFilterAllSupported(),
			Extensions: allExts,
			MIMETypes:  []string{"image/*", "video/*", "audio/*", "text/*"},
		},
		{
			Name:       tx.AgentFilterImages(),
			Extensions: imageExts,
			MIMETypes:  []string{"image/*"},
		},
		{
			Name:       tx.FilePreviewVideoTitle(),
			Extensions: videoExts,
			MIMETypes:  []string{"video/*"},
		},
		{
			Name:       tx.AgentFilterAudio(),
			Extensions: audioExts,
			MIMETypes:  []string{"audio/*"},
		},
		{
			Name:       tx.AgentFilterDocsCode(),
			Extensions: docCodeExts,
			MIMETypes:  []string{"text/*"},
		},
	}
}

func (a *app) agentAttachFiles(blockID string, paths ...string) {
	if blockID == "" || len(paths) == 0 {
		return
	}
	items := make([]agentproto.MediaInput, 0, len(paths))
	for _, raw := range paths {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		items = append(items, agentClassifyLocalMedia(clean))
	}
	a.agentAttachMedia(blockID, items...)
}

func agentAttachmentOpenFilters(tx locales.Messages, desktop bool) []mygo.FileFilter {
	// Mobile document pickers (iOS UIDocumentPickerViewController, Android ACTION_OPEN_DOCUMENT)
	// cannot fall back to an "All Files" dropdown when given a strict extension allowlist,
	// so passing nil unlocks every file type (archives, Office docs, extensionless files, etc.).
	if !desktop {
		return nil
	}
	return agentAttachmentFileFilters(tx)
}

func (a *app) agentOpenAttachmentPicker(blockID string) {
	tx := a.msg()
	defaultPath := ""
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		if p, ok := a.agentPaneProject(blk); ok {
			defaultPath = p.RootPath
		}
	}
	if defaultPath == "" {
		if p, ok := a.agentFindProject(a.agent.sidebarSearch.SelectedProjectID); ok {
			defaultPath = p.RootPath
		}
	}
	filters := agentAttachmentOpenFilters(tx, a.wsCtrl().IsDesktopPlatform())
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       tx.AgentAttachFiles(),
			DefaultPath: defaultPath,
			Filters:     filters,
			Multiple:    true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.agentRunOnMain(func() {
			a.agentAttachFiles(blockID, paths...)
		})
	}()
}

func (a *app) agentOpenProjectPicker(targetBlockID string) {
	a.agentOpenProjectPickerWithDone(targetBlockID, nil)
}
