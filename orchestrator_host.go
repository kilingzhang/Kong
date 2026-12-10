package main

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	"kong/locales"
)

func (a *app) orchestrator() *orchestratorui.Controller {
	if a != nil && a.subsystems.orchestrator == nil {
		a.subsystems.orchestrator = orchestratorui.New(&orchestratorHost{a: a})
	}
	if a == nil {
		return orchestratorui.New(nil)
	}
	return a.subsystems.orchestrator
}

type orchestratorHost struct {
	a *app
}

func (h *orchestratorHost) Messages() locales.Messages { return h.a.msg() }
func (h *orchestratorHost) PlanRunIcon() kit.IconRef   { return kit.AgentPlanRunIcon }
func (h *orchestratorHost) SlotProfileDetail(tx locales.Messages, slotID string) (string, string) {
	want := strings.ToLower(strings.TrimSpace(slotID))
	if want == "" {
		want = agentproto.ProfileSlotPlanner
	}
	for _, prof := range h.a.settings.ExecutionProfilesList() {
		if strings.ToLower(strings.TrimSpace(prof.ID)) == want {
			modelLabel := h.a.settings.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
			effortLabel := ""
			if eff := strings.TrimSpace(prof.Effort); eff != "" {
				effortLabel = kit.AgentEffortLabel(tx, eff)
			}
			return modelLabel, effortLabel
		}
	}
	if want == agentproto.ProfileSlotExecutor {
		return tx.SchedProfilesSlotExecutor(), ""
	}
	return tx.SchedProfilesSlotPlanner(), ""
}
func (h *orchestratorHost) ExecutionProfiles() []agentproto.ExecutionProfile {
	return h.a.settings.ExecutionProfilesList()
}
func (h *orchestratorHost) LoadScreenshotImage(path string) ui.ImageSource {
	if thumb := h.a.toolCards().LoadImageThumb(path); thumb != nil && thumb.OK {
		return thumb.Src
	}
	return nil
}
func (h *orchestratorHost) RenderAgentMarkdown(c *ui.Context, opts orchestratorui.AgentMarkdownOpts) ui.Element {
	style := chat.AgentMarkdownChatStyle
	if opts.Preview {
		style = chat.AgentMarkdownPreviewStyle
	}
	return h.a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{
		BlockID: opts.BlockID, Source: opts.Source, Style: style,
		Tone: opts.Tone, ToneOverride: opts.ToneOverride, MaxLines: opts.MaxLines,
		Title: opts.Title, FontSize: opts.FontSize, FontWeight: opts.FontWeight,
	})
}
func (h *orchestratorHost) EnsureOrchestratorSplitOpen(chatBlockID, sessionID string) string {
	return h.a.ensureOrchestratorSplitOpen(chatBlockID, sessionID)
}
func (h *orchestratorHost) TriggerOrchestratorEnable(sessionID, plannerSlot, executorSlot string) {
	h.a.chatCtrl().TriggerOrchestratorEnable(sessionID, h.a.chatCtrl().State.EnsureSessionView(sessionID), plannerSlot, executorSlot)
}
func (h *orchestratorHost) TriggerOrchestratorDisable(sessionID string) {
	h.a.chatCtrl().TriggerOrchestratorDisable(sessionID, h.a.chatCtrl().State.EnsureSessionView(sessionID))
}
func (h *orchestratorHost) TriggerOrchestratorForceReview(sessionID string) {
	h.a.chatCtrl().TriggerOrchestratorForceReview(sessionID, h.a.chatCtrl().State.EnsureSessionView(sessionID))
}
func (h *orchestratorHost) SessionOrchestratorEnabled(sessionID string) bool {
	sv := h.a.chatCtrl().State.EnsureSessionView(sessionID)
	sess, _ := h.a.chatCtrl().AgentFindSession(sessionID)
	orc := h.a.chatCtrl().EffectiveSessionOrchestrator(sv, sess)
	return orc != nil && orc.Enabled
}
func (h *orchestratorHost) SetDraftPendingOrchestration(blockID, orchID string) {
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	if after, ok := strings.CutPrefix(orchID, "toggle:"); ok {
		if pv.PendingOrchestrationID != "" {
			pv.PendingOrchestrationID = ""
		} else {
			pv.PendingOrchestrationID = after
		}
	} else {
		pv.PendingOrchestrationID = orchID
	}
	h.a.invalidateAllWindows()
}
func (h *orchestratorHost) OpenOrchestrationPicker(blockID string) {
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelListOpen = true
	pv.PickerUI.ModelPickerScope = chat.ComposerScopeOrchestration
	h.a.invalidateAllWindows()
}
func (h *orchestratorHost) EnsureSwarmBoardSplitOpen(chatBlockID, sessionID string) string {
	return h.a.ensureSwarmBoardSplitOpen(chatBlockID, sessionID)
}
func (h *orchestratorHost) TriggerSwarmSetMode(sessionID, mode string) {
	h.a.chatCtrl().TriggerSwarmSetMode(sessionID, mode)
}
func (h *orchestratorHost) TriggerSwarmStop(sessionID string) {
	h.a.chatCtrl().TriggerSwarmStop(sessionID)
}
func (h *orchestratorHost) TriggerSwarmPost(sessionID, text string, onDone func(error)) {
	h.a.chatCtrl().TriggerSwarmPost(sessionID, text, onDone)
}
func (h *orchestratorHost) TriggerSwarmMemberKill(sessionID, name string) {
	h.a.chatCtrl().TriggerSwarmMemberKill(sessionID, name)
}
func (h *orchestratorHost) TriggerSwarmMemberModel(sessionID, name, profileID string) {
	h.a.chatCtrl().TriggerSwarmMemberModel(sessionID, name, profileID)
}
func (h *orchestratorHost) SwarmBoardJumpToSeq(sessionID string, seq int64) {
	h.a.chatCtrl().SwarmBoardJumpToSeq(sessionID, seq)
}
func (h *orchestratorHost) RequestSwarmBoardDeltaOnce(sessionID, swarmID string, afterSeq int64) {
	h.a.chatCtrl().RequestSwarmBoardDeltaOnce(sessionID, swarmID, afterSeq)
}
func (h *orchestratorHost) StartSwarm(blockID, sessionID, goal, mode string) {
	if h.a.chatCtrl().HasAttachedServerForSession(sessionID) {
		h.a.chatCtrl().AgentSwarmStart(sessionID, goal, mode, func(_ chat.AgentSwarmStartResult, err error) {
			if err != nil {
				h.a.shell().QueueErrorToast(err)
				return
			}
			h.a.ensureSwarmBoardSplitOpen(blockID, sessionID)
		})
		return
	}
	h.a.chatCtrl().ApplyAgentSwarmBoardDelta(sessionID, agentproto.SwarmBoardDelta{
		SwarmID: "swarm-" + sessionID,
		Plan:    &agentproto.SwarmPlan{Goal: goal, Mode: mode},
	})
	h.a.ensureSwarmBoardSplitOpen(blockID, sessionID)
}
