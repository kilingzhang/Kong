//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func (s *Service) registerCodexNotificationListeners(client *protocol.Client) []func() {
	out := make([]func(), 0, 22)
	out = append(out, s.registerCodexThreadLifecycleListeners(client)...)
	out = append(out, s.registerCodexReviewAndWarningListeners(client)...)
	out = append(out, s.registerCodexSubagentAndHookListeners(client)...)
	return out
}

func (s *Service) registerCodexThreadLifecycleListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddTurnDiffUpdatedListener(func(n protocol.TurnDiffUpdatedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			cappedDiff, changed := s.setSessionTurnDiff(sess.ID, n.Diff)
			if !changed {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "turn_diff_updated",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				Text:      cappedDiff,
			})
		}),
		client.AddThreadRevertedListener(func(n protocol.ThreadRevertedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.cancelPendingRequestsForSession(sess.ID, "cancelled")
			s.clearActiveTurn(sess.ID)
			s.clearSessionRuntimeMeta(sess.ID)
			s.clearSessionTurnDiff(sess.ID)
			s.emitEvent(SessionEvent{
				Type:      "thread_reverted",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
			})
		}),
		client.AddThreadDeletedListener(func(n protocol.ThreadDeletedNotification) {
			sess, _, ok := s.store.FindSessionByThreadIDAny(n.ThreadID)
			if !ok {
				return
			}
			s.cancelPendingRequestsForSession(sess.ID, "cancelled")
			s.clearActiveTurn(sess.ID)
			s.clearSessionRuntimeMeta(sess.ID)
			s.clearSessionExtraRuntime(sess.ID)
			s.clearSessionStreamState(sess.ID)
			s.cleanupSessionMediaDir(sess.ID)
			s.unmarkThreadLoaded(n.ThreadID)
			if _, snap, err := s.store.DeleteSession(sess.ID); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadArchivedListener(func(n protocol.ThreadArchivedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			nowMs := time.Now().UnixMilli()
			s.cancelPendingRequestsForSession(sess.ID, "cancelled")
			s.clearActiveTurn(sess.ID)
			if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
				st.ArchivedAt = &nowMs
				st.Status = "archived"
				st.TurnStartedAt = nil
				st.PinnedAt = nil
				st.PinOrderKey = ""
				st.SettledAt = nil
			}); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadUnarchivedListener(func(n protocol.ThreadUnarchivedNotification) {
			sess, _, ok := s.store.FindSessionByThreadIDAny(n.ThreadID)
			if !ok || sess.ArchivedAt == nil {
				return
			}
			if _, snap, err := s.store.UnarchiveSession(sess.ID); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadClosedListener(func(n protocol.ThreadClosedNotification) {
			s.unmarkThreadLoaded(n.ThreadID)
		}),
		client.AddThreadStatusChangedListener(func(n protocol.ThreadStatusChangedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			nextStatus := threadStatusToSessionStatus(n.Status.Value)
			if sess.Status == nextStatus {
				return
			}
			if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
				st.Status = nextStatus
				if nextStatus != "running" {
					st.TurnStartedAt = nil
				}
			}); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadGoalUpdatedListener(func(n protocol.ThreadGoalUpdatedNotification) {
			if s.hasRegisteredSlashHandlers() {
				return
			}
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			g := n.Goal
			s.applyGoalUpdate(sess.ID, n.ThreadID, convertProtocolGoal(&g), true)
		}),
		client.AddThreadGoalClearedListener(func(n protocol.ThreadGoalClearedNotification) {
			if s.hasRegisteredSlashHandlers() {
				return
			}
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.applyGoalUpdate(sess.ID, n.ThreadID, nil, true)
		}),
		client.AddThreadReadStateChangedListener(func(n protocol.ThreadReadStateChangedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			key := threadUnreadPositionKey(n.ReadState.FirstUnread)
			if _, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *Session) bool {
				prevUnread := st.HasUnread
				prevManual := st.ManualUnreadAt
				prevLast := st.LastUnreadKey
				prevAcked := st.AckedUnreadKey
				if key == "" {
					if st.ManualUnreadAt == 0 {
						st.HasUnread = false
					}
					st.LastUnreadKey = ""
					st.AckedUnreadKey = ""
				} else {
					st.LastUnreadKey = key
					if st.Status == "running" || st.Status == "interrupted" || s.hasBackgroundWorkForSession(sess.ID, time.Now()) {
						st.HasUnread = false
						st.ManualUnreadAt = 0
					} else if key == st.AckedUnreadKey {
						st.HasUnread = st.ManualUnreadAt > 0
					} else {
						st.HasUnread = true
						st.ManualUnreadAt = 0
					}
				}
				return st.HasUnread != prevUnread || st.ManualUnreadAt != prevManual || st.LastUnreadKey != prevLast || st.AckedUnreadKey != prevAcked
			}); err == nil && changed {
				s.notifyIndexChanged(snap)
			}
		}),
	}
}

func (s *Service) registerCodexReviewAndWarningListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddWarningListener(func(n protocol.WarningNotification) {
			if n.ThreadID == nil || strings.TrimSpace(*n.ThreadID) == "" {
				return
			}
			sess, _, ok := s.store.FindSessionByThreadID(*n.ThreadID)
			if !ok {
				return
			}
			if !s.appendSessionWarning(sess.ID, n.Message) {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "warning",
				SessionID: sess.ID,
				ThreadID:  *n.ThreadID,
				Text:      n.Message,
			})
		}),
		client.AddGuardianWarningListener(func(n protocol.GuardianWarningNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			if !s.appendSessionWarning(sess.ID, n.Message) {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "guardian_warning",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				Text:      n.Message,
			})
		}),
		client.AddStrictReviewRequiredListener(func(n protocol.StrictReviewRequiredNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "strict_review_required",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
			})
		}),
		client.AddItemGuardianApprovalReviewStartedListener(func(n protocol.ItemGuardianApprovalReviewStartedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			rawAction, _ := json.Marshal(n.Action)
			s.emitEvent(SessionEvent{
				Type:      "guardian_review",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    derefString(n.TargetItemID),
				Status:    string(n.Review.Status),
				Text:      derefString(n.Review.Rationale),
				RawEvent:  rawAction,
			})
		}),
		client.AddItemGuardianApprovalReviewCompletedListener(func(n protocol.ItemGuardianApprovalReviewCompletedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			rationale := derefString(n.Review.Rationale)
			if strings.EqualFold(string(n.Review.Status), "denied") && rationale != "" {
				if s.appendSessionWarning(sess.ID, rationale) {
					rawAction, _ := json.Marshal(n.Action)
					s.emitEvent(SessionEvent{
						Type:      "guardian_warning",
						SessionID: sess.ID,
						ThreadID:  n.ThreadID,
						TurnID:    n.TurnID,
						ItemID:    derefString(n.TargetItemID),
						Status:    string(n.Review.Status),
						Text:      rationale,
						RawEvent:  rawAction,
					})
					return
				}
			}
			s.emitEvent(SessionEvent{
				Type:      "guardian_review",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    derefString(n.TargetItemID),
				Status:    string(n.Review.Status),
				Text:      rationale,
			})
		}),
		client.AddModelReroutedListener(func(n protocol.ModelReroutedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			summary := fmt.Sprintf("%s → %s (%s)", n.FromModel, n.ToModel, string(n.Reason))
			if !s.setSessionModelReroute(sess.ID, summary) {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "model_rerouted",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				Text:      summary,
			})
		}),
		client.AddThreadPredictionUpdatedListener(func(n protocol.ThreadPredictionUpdatedNotification) {
			s.applyServerPredictionUpdated(n)
		}),
	}
}

func (s *Service) registerCodexSubagentAndHookListeners(client *protocol.Client) []func() {
	return []func(){
		client.AddThreadStartedListener(func(n protocol.ThreadStartedNotification) {
			if parent := extractParentThreadFromThread(n.Thread); parent != "" {
				s.registerChildThread(parent, n.Thread.ID)
				if parentSess, _, found := s.store.FindSessionByThreadIDAny(parent); found {
					agentPath, role, nickname := extractSubagentMetaFromThread(n.Thread)
					model := strings.TrimSpace(derefString(n.Thread.Model))
					var effort string
					if n.Thread.ReasoningEffort != nil {
						effort = string(*n.Thread.ReasoningEffort)
					}
					title := firstNonEmptyString(
						strings.TrimSpace(derefString(n.Thread.Name)),
						FormatSubagentDisplayTitle(agentPath, firstNonEmptyString(role, nickname), "", n.Thread.ID),
					)
					_, _, _, _ = s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
						ParentSessionID: parentSess.ID,
						ParentThreadID:  parent,
						ParentTurnID:    s.activeTurn(parentSess.ID),
						ThreadID:        n.Thread.ID,
						SubagentID:      "codex:" + n.Thread.ID,
						AgentPath:       agentPath,
						Role:            firstNonEmptyString(role, nickname),
						Title:           title,
						Origin:          SubagentOriginProviderNative,
						Status:          SubagentStatusSpawning,
						Model:           model,
						ReasoningEffort: effort,
						StartedAtMs:     unixSecOrMsToMs(n.Thread.CreatedAt),
					})
				}
			}
		}),
		client.AddTerminalInteractionListener(func(n protocol.TerminalInteractionNotification) {
			sess, _, ok := s.resolveSessionByThreadID(n.ThreadID)
			if !ok || strings.TrimSpace(n.Stdin) == "" {
				return
			}
			turnID := s.resolveTurnIDForThread(sess, n.ThreadID, n.TurnID)
			stdinLine := n.Stdin
			if !strings.HasSuffix(stdinLine, "\n") {
				stdinLine += "\n"
			}
			s.batcher.Add(SessionEvent{
				Type:      "command_output_delta",
				SessionID: sess.ID,
				ThreadID:  sess.ActiveNativeThreadID(),
				TurnID:    turnID,
				ItemID:    n.ItemID,
				Delta:     "stdin> " + stdinLine,
			})
		}),
		client.AddHookStartedListener(func(n protocol.HookStartedNotification) {
			sess, _, ok := s.resolveSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			turnID := s.resolveTurnIDForThread(sess, n.ThreadID, derefString(n.TurnID))
			itemID := "hook-" + strings.TrimSpace(n.Run.ID)
			if itemID == "hook-" {
				return
			}
			ti := TurnItem{
				ID:       itemID,
				Kind:     "hook_prompt",
				Source:   "hook_run",
				ToolName: string(n.Run.EventName),
				Query:    n.Run.SourcePath,
				Text:     strings.TrimSpace(derefString(n.Run.StatusMessage)),
				Status:   "running",
			}
			tiCopy := ti
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: sess.ID,
				ThreadID:  sess.ActiveNativeThreadID(),
				TurnID:    turnID,
				ItemID:    ti.ID,
				Status:    ti.Kind,
				Text:      ti.Text,
				Item:      &tiCopy,
			})
		}),
		client.AddHookCompletedListener(func(n protocol.HookCompletedNotification) {
			sess, _, ok := s.resolveSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			turnID := s.resolveTurnIDForThread(sess, n.ThreadID, derefString(n.TurnID))
			itemID := "hook-" + strings.TrimSpace(n.Run.ID)
			if itemID == "hook-" {
				return
			}
			var outLines []string
			for _, entry := range n.Run.Entries {
				if t := strings.TrimSpace(entry.Text); t != "" {
					outLines = append(outLines, t)
				}
			}
			var durMs int64
			if n.Run.DurationMs != nil && *n.Run.DurationMs > 0 {
				durMs = *n.Run.DurationMs
			}
			status := "completed"
			switch strings.ToLower(string(n.Run.Status)) {
			case "failed", "error", "blocked":
				status = "failed"
			}
			ti := TurnItem{
				ID:         itemID,
				Kind:       "hook_prompt",
				Source:     "hook_run",
				ToolName:   string(n.Run.EventName),
				Query:      n.Run.SourcePath,
				Text:       strings.TrimSpace(derefString(n.Run.StatusMessage)),
				Output:     truncateHeadTailUTF8Bytes(strings.Join(outLines, "\n"), maxItemOutputBytes),
				DurationMs: durMs,
				Status:     status,
			}
			tiCopy := ti
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  sess.ID,
				ThreadID:   sess.ActiveNativeThreadID(),
				TurnID:     turnID,
				ItemID:     ti.ID,
				Status:     ti.Kind,
				Text:       ti.Text,
				DurationMs: durMs,
				Item:       &tiCopy,
			})
		}),
		client.AddConfigWarningListener(func(n protocol.ConfigWarningNotification) {
			msg := strings.TrimSpace(n.Summary)
			if d := strings.TrimSpace(derefString(n.Details)); d != "" {
				if msg != "" {
					msg += ": " + d
				} else {
					msg = d
				}
			}
			if msg == "" {
				return
			}
			s.broadcastGlobalWarning("warning", msg)
		}),
		client.AddDeprecationNoticeListener(func(n protocol.DeprecationNoticeNotification) {
			msg := strings.TrimSpace(n.Summary)
			if d := strings.TrimSpace(derefString(n.Details)); d != "" {
				if msg != "" {
					msg += ": " + d
				} else {
					msg = d
				}
			}
			if msg == "" {
				return
			}
			s.broadcastGlobalWarning("warning", msg)
		}),
	}
}

func (s *Service) broadcastGlobalWarning(evType, msg string) {
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.Status != "running" {
			continue
		}
		if !s.appendSessionWarning(sess.ID, msg) {
			continue
		}
		s.emitEvent(SessionEvent{
			Type:      evType,
			SessionID: sess.ID,
			ThreadID:  sess.ActiveNativeThreadID(),
			Text:      msg,
		})
	}
}

func convertExtraThreadItem(raw protocol.ThreadItem) (TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.EnteredReviewModeThreadItem:
		return TurnItem{
			ID:         it.ID,
			Kind:       "review_entered",
			Text:       it.Review,
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.ExitedReviewModeThreadItem:
		return TurnItem{
			ID:         it.ID,
			Kind:       "review_exited",
			Text:       it.Review,
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.ImageGenerationThreadItem:
		savedPath := derefString(it.SavedPath)
		query := firstNonEmptyString(savedPath, derefString(it.FileID))
		out := formatImageGenOutput(it)
		var media []MediaInput
		if savedPath != "" {
			media = []MediaInput{{
				Kind: MediaKindLocalImage,
				Path: savedPath,
				Name: savedPath,
			}}
		}
		return TurnItem{
			ID:         it.ID,
			Kind:       "image_gen",
			Query:      query,
			Text:       derefString(it.RevisedPrompt),
			Output:     out,
			Media:      media,
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     mapImageGenStatus(it.Status, it.Failure),
		}, true
	case *protocol.HookPromptThreadItem:
		var texts []string
		firstRun := ""
		for _, frag := range it.Fragments {
			if firstRun == "" && strings.TrimSpace(frag.HookRunID) != "" {
				firstRun = frag.HookRunID
			}
			if strings.TrimSpace(frag.Text) != "" {
				texts = append(texts, frag.Text)
			}
		}
		return TurnItem{
			ID:         it.ID,
			Kind:       "hook_prompt",
			Query:      firstRun,
			Text:       truncateUTF8Bytes(strings.Join(texts, "\n"), maxHydrateItemTextBytes),
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.SleepThreadItem:
		dur := int64(it.DurationMs)
		if d := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs); d > 0 {
			dur = d
		}
		st := "completed"
		if it.CompletedAtMs == nil {
			st = "running"
		}
		return TurnItem{
			ID:         it.ID,
			Kind:       "sleep",
			Query:      strconv.FormatInt(dur, 10),
			DurationMs: dur,
			Status:     st,
		}, true
	case *protocol.FunctionCallOutputThreadItem:
		return TurnItem{
			ID:         it.ID,
			Kind:       "tool_output",
			ToolServer: derefString(it.Namespace),
			ToolName:   it.Name,
			Output:     truncateHeadTailUTF8Bytes(formatFunctionCallOutputBody(it.Output), maxItemOutputBytes),
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.UnknownThreadItem:
		if it.Type == "" || it.Type == protocol.UnmarshalErrorItemType {
			return TurnItem{}, false
		}
		return TurnItem{
			ID:       unknownThreadItemID(it),
			Kind:     "unknown_item",
			ToolName: it.Type,
			Output:   truncateHeadTailUTF8Bytes(string(it.Raw), maxItemOutputBytes),
			Status:   "completed",
		}, true
	default:
		return TurnItem{}, false
	}
}

func unknownThreadItemID(it *protocol.UnknownThreadItem) string {
	if it == nil || it.Type == "" || it.Type == protocol.UnmarshalErrorItemType {
		return ""
	}
	if len(it.Raw) > 0 {
		var meta struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(it.Raw, &meta) == nil && strings.TrimSpace(meta.ID) != "" {
			return strings.TrimSpace(meta.ID)
		}
	}
	return "unknown:" + it.Type
}

func extraThreadItemID(item protocol.ThreadItem) string {
	switch it := item.(type) {
	case *protocol.EnteredReviewModeThreadItem:
		return it.ID
	case *protocol.ExitedReviewModeThreadItem:
		return it.ID
	case *protocol.ImageGenerationThreadItem:
		return it.ID
	case *protocol.HookPromptThreadItem:
		return it.ID
	case *protocol.SleepThreadItem:
		return it.ID
	case *protocol.FunctionCallOutputThreadItem:
		return it.ID
	case *protocol.UnknownThreadItem:
		return unknownThreadItemID(it)
	default:
		return ""
	}
}

func mapImageGenStatus(raw string, failure *protocol.ImageGenerationFailureWrapper) string {
	if failure != nil && failure.Value != nil {
		return "failed"
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed", "error":
		return "failed"
	case "inprogress", "in_progress", "running":
		return "running"
	default:
		return "completed"
	}
}

func formatImageGenOutput(it *protocol.ImageGenerationThreadItem) string {
	if it == nil {
		return ""
	}
	if it.Failure != nil && it.Failure.Value != nil {
		if lim, ok := it.Failure.Value.(protocol.UsageLimitExceededImageGenerationFailure); ok {
			if lim.LimitID != "" {
				return "limit exceeded: " + lim.LimitID
			}
			return "usage limit exceeded"
		}
		if lim, ok := it.Failure.Value.(*protocol.UsageLimitExceededImageGenerationFailure); ok && lim != nil {
			if lim.LimitID != "" {
				return "limit exceeded: " + lim.LimitID
			}
			return "usage limit exceeded"
		}
		return "image generation failed"
	}
	if s := derefString(it.SavedPath); s != "" {
		return s
	}
	if s := derefString(it.FileID); s != "" {
		return "fileId:" + s
	}
	if it.Result != nil && *it.Result != "" {
		return fmt.Sprintf("inline image (%d bytes)", len(*it.Result))
	}
	return ""
}

func formatFunctionCallOutputBody(body protocol.FunctionCallOutputBody) string {
	if body.Text != nil {
		return *body.Text
	}
	if len(body.Content) == 0 {
		return ""
	}
	var parts []string
	for _, w := range body.Content {
		switch item := w.Value.(type) {
		case *protocol.InputTextFunctionCallOutputContentItem:
			if item != nil && item.Text != "" {
				parts = append(parts, item.Text)
			}
		case *protocol.InputImageFunctionCallOutputContentItem:
			if item != nil {
				parts = append(parts, firstNonEmptyString(derefString(item.ImageURL), derefString(item.FileID), "[image]"))
			}
		case *protocol.InputAudioFunctionCallOutputContentItem:
			if item != nil {
				parts = append(parts, firstNonEmptyString(derefString(item.AudioURL), derefString(item.FileID), "[audio]"))
			}
		case *protocol.EncryptedContentFunctionCallOutputContentItem:
			if item != nil && item.EncryptedContent != "" {
				parts = append(parts, "[encrypted content]")
			}
		}
	}
	return strings.Join(parts, "\n")
}

func threadUnreadPositionKey(pos protocol.OptionalNullable[protocol.ThreadUnreadPositionWrapper]) string {
	if !pos.Present || pos.Value == nil {
		return ""
	}
	switch v := pos.Value.Value.(type) {
	case protocol.ThreadStartThreadUnreadPosition, *protocol.ThreadStartThreadUnreadPosition:
		return "threadStart"
	case protocol.TurnThreadUnreadPosition:
		if v.TurnID != "" {
			return "turn:" + v.TurnID
		}
		return "turn"
	case *protocol.TurnThreadUnreadPosition:
		if v != nil && v.TurnID != "" {
			return "turn:" + v.TurnID
		}
		return "turn"
	default:
		return "unread"
	}
}
