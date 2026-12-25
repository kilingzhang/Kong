package companion

import (
	"context"
	"errors"
	"strings"
	"time"

	"kong/internal/agentproto"
)

type sideChatStartInput struct {
	parentBlockID   string
	parentSessionID string
	rawCommand      string
	prompt          string
	fromComposer    bool
	hasInput        bool
	parent          agentproto.Session
	payload         ComposerSideChatPayload
	onAccepted      func()
	restoreDraft    func()
}

func (ctrl *Controller) dispatchSideChatStart(in sideChatStartInput) {
	parentBlockID, parentSessionID, rawCommand, prompt :=
		in.parentBlockID, in.parentSessionID, in.rawCommand, in.prompt
	fromComposer, hasInput, parent, payload := in.fromComposer, in.hasInput, in.parent, in.payload
	onAccepted, restoreComposerDraft := in.onAccepted, in.restoreDraft

	key, ok := ctrl.host.BeginPendingSideChatOp(parent.ID)
	if !ok {
		restoreComposerDraft()
		return
	}
	selection, sandbox := ctrl.host.PaneShownSelection(parentBlockID)
	opts := sideChatOptions(parent.ID, selection, sandbox)
	engine, model, effort, serviceTier := opts.Engine, opts.Model, opts.ReasoningEffort, opts.ServiceTier
	sid, _ := ctrl.host.SplitServerEntityID(parent.ID)
	recordOpenFailure := func(stage, sessionID string, err error) {
		if !ctrl.host.DiagEnabled() {
			return
		}
		fields := map[string]any{
			"stage":             stage,
			"server_id":         sid,
			"parent_session_id": parent.ID,
		}
		if err != nil {
			fields["error"] = err.Error()
		}
		if sessionID != "" {
			fields["session_id"] = sessionID
		}
		ctrl.host.RecordDiag("agent", "sidechat.open_failed", fields)
	}
	stillOnParent := func() bool {
		cur, exists := ctrl.host.BlockByID(parentBlockID)
		return exists && cur.SessionID == parentSessionID
	}
	startFinished := func(sess agentproto.Session, err error) {
		ctrl.host.FinishPendingOp(key)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				recordOpenFailure("first_turn", sess.ID, err)
				ctrl.DiscardUnusedSideChat(sess.ID)
				ctrl.host.QueueErrorToast(err)
			}
			restoreComposerDraft()
			ctrl.host.InvalidateAllWindows()
			return
		}
		if stillOnParent() {
			ctrl.OpenSideChatPane(sess.ID, parentBlockID)
			if onAccepted != nil {
				onAccepted()
			}
			if fromComposer {
				ctrl.host.ConsumeComposerSideChatDraft(parentBlockID, rawCommand, payload)
			}
		} else if !hasInput {
			recordOpenFailure("parent_view_changed", sess.ID, nil)
			ctrl.DiscardUnusedSideChat(sess.ID)
		}
		ctrl.host.InvalidateAllWindows()
	}
	apply := func(sess agentproto.Session, snap *agentproto.IndexSnapshot) {
		ctrl.host.RecordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			ctrl.host.TranslationInheritSessionOverride(parentSessionID, sess.ID)
		}
		if !hasInput {
			startFinished(sess, nil)
			return
		}
		startTurn := func(sendPrompt string) {
			ctrl.host.SubmitAgentTurn(SubmitTurnOpts{
				SessionID:   sess.ID,
				Prompt:      sendPrompt,
				Engine:      engine,
				Model:       model,
				Effort:      effort,
				SandboxMode: sandbox,
				ServiceTier: serviceTier,
				Attachments: payload.Attachments,
				Media:       payload.Media,
				Skills:      payload.Skills,
				Mentions:    payload.Mentions,
				OnStart:     func(err error) { startFinished(sess, err) },
			})
		}
		if sess.ID != "" && ctrl.host.TranslationEnabledFor(sess.ID, sess.EffectiveEngine()) {
			run := func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				sentPrompt, overlay, extra, err := ctrl.host.TranslationRunBeforeSend(ctx, sid, sess.ID, sess.EffectiveEngine(), prompt)
				ctrl.host.TranslationPostUIUpdate(func() {
					if err != nil {
						startFinished(sess, err)
						return
					}
					ctrl.host.TranslationRecordPendingUser(sess.ID, "", sentPrompt, overlay, extra)
					startTurn(sentPrompt)
				})
			}
			if ctrl.host.RuntimeReady() {
				go run()
			} else {
				run()
			}
			return
		}
		startTurn(prompt)
	}
	ctrl.host.EnsureServerReadyForAction(sid)
	gen := ctrl.host.ServerGenFor(sid)
	ctrl.host.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		err := ctrl.host.CallAgentRPC(ctx, sid, "agent.sidechat.create", opts, &out)
		ctrl.host.RunMain(func() {
			if ctrl.host.ServerGenFor(sid) != gen {
				recordOpenFailure("connection_changed", out.Session.ID, err)
				ctrl.host.FinishPendingOp(key)
				return
			}
			if err != nil {
				recordOpenFailure("create", "", err)
				ctrl.host.FinishPendingOp(key)
				restoreComposerDraft()
				ctrl.host.QueueErrorToast(err)
				ctrl.host.InvalidateAllWindows()
				return
			}
			apply(out.Session, out.Index)
		})
	})
}

// CreateSideChatAndStartTurn materializes a draft sidechat pane on first submit and runs its turn.
func (ctrl *Controller) CreateSideChatAndStartTurn(req SideChatTurnReq) {
	if ctrl == nil {
		return
	}
	blk, ok := ctrl.host.FindBlockIncludingHidden(req.BlockID)
	if !ok || !blk.IsDraftSideChat {
		return
	}
	tx := ctrl.host.Msg()
	restoreFailed := func(atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput) {
		ctrl.host.RestoreDraftSideChatFailed(RestoreDraftOpts{
			BlockID:     req.BlockID,
			SentPrompt:  ctrl.host.TranslationUserOriginalPromptForSent("", req.BlockID, req.Prompt),
			Attachments: atts,
			Media:       media,
			Skills:      skills,
			Mentions:    mentions,
		})
	}
	parent, hasParent := ctrl.host.FindSession(blk.OwnerSessionID)
	if !hasParent || parent.ArchivedAt != nil {
		restoreFailed(req.Attachments, req.Media, req.Skills, req.Mentions)
		ctrl.host.ActionBlockedToast(tx.AgentSideChatFleeting(), tx.AgentSideChatParentMissing())
		ctrl.host.InvalidateAllWindows()
		return
	}
	if reason := ctrl.SideChatDisabledReasonForSession(tx, parent, true); reason != "" {
		restoreFailed(req.Attachments, req.Media, req.Skills, req.Mentions)
		ctrl.host.ActionBlockedToast(tx.AgentSideChatFleeting(), reason)
		ctrl.host.InvalidateAllWindows()
		return
	}
	// Read the picks before the pane turns into a starting session.
	selection, sandbox := ctrl.host.PaneShownSelection(req.BlockID)
	opts := sideChatOptions(parent.ID, selection, sandbox)
	prep := ctrl.host.PrepareDraftSideChatStart(DraftStartOpts{
		BlockID:     req.BlockID,
		ProjectID:   parent.ProjectID,
		Prompt:      req.Prompt,
		Model:       req.Model,
		Effort:      req.Effort,
		SandboxMode: req.SandboxMode,
		Attachments: req.Attachments,
		Media:       req.Media,
		Skills:      req.Skills,
		Mentions:    req.Mentions,
	})
	if !prep.Started {
		return
	}
	ctrl.host.InvalidateAllWindows()

	sid, _ := ctrl.host.SplitServerEntityID(parent.ID)
	failCreate := func(err error) {
		restoreFailed(prep.Attachments, prep.Media, prep.Skills, prep.Mentions)
		if err != nil {
			ctrl.host.ShowDraftSendFailure(req.BlockID, sid, err)
		}
		ctrl.host.InvalidateAllWindows()
	}
	bindAndStart := func(sess agentproto.Session, snap *agentproto.IndexSnapshot) {
		ctrl.host.RecordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			ctrl.host.TranslationInheritSessionOverride(parent.ID, sess.ID)
		}
		if !ctrl.host.BindCreatedDraftSideChat(req.BlockID, sess.ID, strings.TrimSpace(sess.Title)) {
			ctrl.DiscardUnusedSideChat(sess.ID)
			ctrl.host.InvalidateAllWindows()
			return
		}
		ctrl.host.SubmitAgentTurn(SubmitTurnOpts{
			SessionID:   sess.ID,
			BlockID:     req.BlockID,
			Prompt:      req.Prompt,
			Engine:      opts.Engine,
			Model:       req.Model,
			Effort:      req.Effort,
			SandboxMode: req.SandboxMode,
			ServiceTier: req.ServiceTier,
			Attachments: req.Attachments,
			Media:       req.Media,
			Skills:      req.Skills,
			Mentions:    req.Mentions,
			PrebuiltOpt: prep.OptItemHandle,
			OnStart: func(err error) {
				if err != nil && !errors.Is(err, context.Canceled) {
					ctrl.host.UnbindDraftSideChatIfMatching(req.BlockID, sess.ID)
					ctrl.host.ShowDraftSendFailure(req.BlockID, sid, err)
					ctrl.DiscardUnusedSideChat(sess.ID)
					ctrl.host.InvalidateAllWindows()
				}
			},
		})
	}
	ctrl.host.EnsureServerReadyForAction(sid)
	gen := ctrl.host.ServerGenFor(sid)
	ctrl.host.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		err := ctrl.host.CallAgentRPC(ctx, sid, "agent.sidechat.create", opts, &out)
		ctrl.host.RunMain(func() {
			if ctrl.host.ServerGenFor(sid) != gen {
				failCreate(nil)
				return
			}
			if err != nil {
				failCreate(err)
				return
			}
			bindAndStart(out.Session, out.Index)
		})
	})
}

// sideChatOptions asks for a side chat on the selection a composer shows.
func sideChatOptions(parentSessionID string, selection agentproto.ExecutionProfile, runtimeMode string) agentproto.CreateSideChatOptions {
	return agentproto.CreateSideChatOptions{
		ParentSessionID:    parentSessionID,
		Engine:             agentproto.EngineForProfile(selection),
		ProviderInstanceID: selection.ProviderInstanceID,
		Model:              selection.Model,
		ReasoningEffort:    selection.Effort,
		ServiceTier:        selection.ServiceTier,
		ContextWindow:      selection.ContextWindow,
		AlwaysThinking:     selection.AlwaysThinking,
		Ultracode:          selection.Ultracode,
		RuntimeMode:        runtimeMode,
	}
}
