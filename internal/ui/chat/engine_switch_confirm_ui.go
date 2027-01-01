package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// AgentSwitchConfirm stores the modal confirmation state for changing the
// engine or model while a turn is running.
type AgentSwitchConfirm struct {
	Open         bool
	Reset        bool
	SessionID    string
	BlockID      string
	ServerID     string
	Engine       string
	Model        string
	ClosePopover bool
}

func (a *Controller) composerSwitchInterruptsActiveTurn(
	blk *kit.UIBlock, pv *PaneView, targetEngine, modelVal string,
) bool {
	if a == nil || blk == nil || pv == nil || blk.SessionID == "" {
		return false
	}
	if !a.agentSessionTurnActive(blk.SessionID, a.State.Sessions[blk.SessionID]) {
		return false
	}
	normEngine := agentproto.NormalizeEngine(targetEngine)
	curEngine := agentproto.NormalizeEngine(a.effectivePaneEngine(blk, pv))
	if normEngine != curEngine {
		if !a.CanSwitchPaneEngine(blk) {
			return false
		}
		return true
	}
	targetModel := strings.TrimSpace(modelVal)
	// An empty target is the explicit "Default Model" row, not a no-op. Compare
	// it with the current resolved model so clearing an override or a persisted
	// model during a running turn still asks before interrupting.
	curModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
	return targetModel != strings.TrimSpace(curModel)
}

func (a *Controller) composerResetInterruptsActiveTurn(blk *kit.UIBlock, pv *PaneView) (string, string, bool) {
	if a == nil || blk == nil || pv == nil || blk.SessionID == "" {
		return "", "", false
	}
	if !a.agentSessionTurnActive(blk.SessionID, a.State.Sessions[blk.SessionID]) {
		return "", "", false
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok {
		return "", "", false
	}
	baseSelection := sess.EffectiveUserSelection()
	curEngine := agentproto.NormalizeEngine(a.effectivePaneEngine(blk, pv))
	curModel, _, _, _ := a.AgentResolvePaneTurnOptions(blk, pv)
	targetEngine := agentproto.NormalizeEngine(agentproto.EngineForProfile(baseSelection))
	targetModel := strings.TrimSpace(baseSelection.Model)
	if targetEngine == curEngine && targetModel == strings.TrimSpace(curModel) {
		return targetEngine, targetModel, false
	}
	if targetEngine != curEngine && !a.CanSwitchPaneEngine(blk) {
		return targetEngine, targetModel, false
	}
	return targetEngine, targetModel, true
}

func (a *Controller) requestAgentResetConfirm(blk *kit.UIBlock, pv *PaneView) bool {
	targetEngine, targetModel, changes := a.composerResetInterruptsActiveTurn(blk, pv)
	if !changes {
		return false
	}
	a.State.MediaModals.SwitchConfirm = AgentSwitchConfirm{
		Open:      true,
		Reset:     true,
		SessionID: blk.SessionID,
		BlockID:   blk.ID,
		Engine:    targetEngine,
		Model:     targetModel,
	}
	a.Host.InvalidateAllWindows()
	return true
}

func (a *Controller) agentSessionTurnActive(sessionID string, sv *SessionView) bool {
	if sessionID == "" {
		return false
	}
	sess, hasSess := a.AgentFindSession(sessionID)
	if sv != nil {
		if sv.ActiveTurnID != "" {
			return true
		}
		if hasSess && sess.TurnStartPending {
			return true
		}
		if sv.Status == "running" {
			if hasSess && (sess.BackgroundTaskCount > 0 || sess.BackgroundWakeupPending) {
				return false
			}
			return true
		}
	}
	if hasSess {
		if sess.TurnStartPending {
			return true
		}
		if sess.Status == "running" && sess.BackgroundTaskCount == 0 && !sess.BackgroundWakeupPending {
			return true
		}
	}
	return false
}

func (a *Controller) requestAgentSwitchConfirm(
	blk *kit.UIBlock, pv *PaneView, serverID, targetEngine, modelVal string, closePopover bool,
) {
	if a == nil || blk == nil || pv == nil || blk.SessionID == "" {
		return
	}
	a.State.MediaModals.SwitchConfirm = AgentSwitchConfirm{
		Open:         true,
		SessionID:    blk.SessionID,
		BlockID:      blk.ID,
		ServerID:     serverID,
		Engine:       agentproto.NormalizeEngine(targetEngine),
		Model:        modelVal,
		ClosePopover: closePopover,
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) closeAgentSwitchConfirm() {
	a.State.MediaModals.SwitchConfirm = AgentSwitchConfirm{}
	a.Host.InvalidateAllWindows()
}

// confirmAgentSwitch applies the pick the dialog asks about: to the running turn
// at once, or with nextTurn only from the turn after it.
func (a *Controller) confirmAgentSwitch(tx locales.Messages, nextTurn bool) {
	st := a.State.MediaModals.SwitchConfirm
	if !st.Open || st.SessionID == "" {
		return
	}
	a.closeAgentSwitchConfirm()
	blk := a.chatBlockForSessionPrefer(st.SessionID, st.BlockID)
	if blk == nil {
		return
	}
	pv := a.State.Panes[blk.ID]
	if pv == nil {
		return
	}
	normEngine := agentproto.NormalizeEngine(st.Engine)
	if normEngine != agentproto.NormalizeEngine(a.effectivePaneEngine(blk, pv)) && !a.CanSwitchPaneEngine(blk) {
		return
	}
	active := a.agentSessionTurnActive(st.SessionID, a.State.Sessions[st.SessionID])
	if st.Reset {
		a.applyComposerSelectionReset(blk, pv, nextTurn)
	} else {
		a.applyComposerEngineAndModelSelection(tx, blk, pv, composerPick{
			ServerID: st.ServerID, Engine: st.Engine, Model: st.Model, ClosePopover: st.ClosePopover, NextTurn: nextTurn,
		})
	}
	if nextTurn || !active || !a.agentSessionTurnActive(st.SessionID, a.State.Sessions[st.SessionID]) {
		return
	}
	sel := a.AgentResolveTurnSelection(st.SessionID, blk.ID, st.Engine, st.Model, "", "", "")
	// The resolver treats an empty model as "inherit", but this confirmed
	// switch may explicitly choose the provider default. Pin it and tell the
	// server the empty value is authoritative.
	sel.Model = strings.TrimSpace(st.Model)
	a.agentSteerTurnWithOptions(AgentTurnEnqueueReq{
		BlockID:              blk.ID,
		SessionID:            st.SessionID,
		Prompt:               tx.AgentContinuePrompt(),
		Engine:               sel.Engine,
		Model:                sel.Model,
		Effort:               sel.Effort,
		sandboxMode:          sel.SandboxMode,
		ServiceTier:          sel.ServiceTier,
		skipTranslation:      true,
		preserveDraft:        true,
		silent:               true,
		forceSelectionSwitch: true,
		forceModel:           true,
	})
	a.Host.InvalidateAllWindows()
}

func (a *Controller) chatBlockForSessionPrefer(sessionID, preferredBlockID string) *kit.UIBlock {
	if a == nil || sessionID == "" {
		return nil
	}
	if preferredBlockID != "" {
		if wl := a.Host.WorkspaceLayout(); wl != nil {
			if blk := wl.Blocks[preferredBlockID]; blk != nil &&
				blk.Kind == kit.BlockKindAgentChat && blk.SessionID == sessionID && !blk.Companion {
				return blk
			}
		}
	}
	return a.findChatBlockForSession(sessionID)
}

// AgentSwitchConfirmOverlay asks what a newly selected engine or model means for
// the running turn: switch it now, leave it and switch from the next, or neither.
func (a *Controller) AgentSwitchConfirmOverlay(c *ui.Context, t *ui.Theme, p kit.Palette) {
	st := &a.State.MediaModals.SwitchConfirm
	if !st.Open {
		return
	}
	tx := a.Host.Tx(c)
	tones := a.Host.AgentChatTones(t, p)
	surf := a.Host.AgentSurfaces(t, p)
	closeDialog := a.closeAgentSwitchConfirm
	confirmDialog := func() { a.confirmAgentSwitch(tx, false) }
	nextTurnDialog := func() { a.confirmAgentSwitch(tx, true) }

	kit.DialogBase(c.Key("agent-switch-confirm"), &st.Open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, _ := a.Host.ConfigureAdaptiveDialog(c, backdrop, panel, 440)
		panel.Column().
			Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).
			Gap(12).Clip()
		a.Host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14,
			TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if !st.Open {
			return
		}
		if a.Host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: "agent-switch-confirm", Sheet: sheet, Open: &st.Open,
			OnDismiss: closeDialog, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder,
		}) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := a.Host.TouchControlSize(c, 28)
		panel.Children(func() {
			ui.Column(c).Gap(5).Shrink(0).Children(func() {
				ui.Text(c, tx.AgentSwitchConfirmTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.AgentSwitchConfirmBody()).FontSize(kit.FontBody).TextColor(tones.Secondary)
			})
			ui.Row(c).FillWidth().Gap(8).Wrap().Justify(ui.End).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "agent-switch-confirm-next-turn", p, tx.AgentSwitchConfirmNextTurn()).
					MinHeight(btnH).OnClick(nextTurnDialog)
				kit.SettingsButton(c, "agent-switch-confirm-cancel", p, tx.AgentSwitchConfirmCancel()).
					MinHeight(btnH).OnClick(closeDialog)
				kit.SettingsPrimaryButton(c, "agent-switch-confirm-action", p, tx.AgentSwitchConfirmAction()).
					MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}
