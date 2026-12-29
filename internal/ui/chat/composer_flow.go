package chat

import (
	"context"
	"math"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A Workflow is started with a message (docs/specs/workflows.md 4.7). The
// message box of a chat has a button that puts one on: what is sent then
// starts a run in the chat's project, and the chat keeps the message.

// FlowStart is what a message box knows of the Workflows it can start.
type FlowStart interface {
	// FlowOffers are the Workflows a run in a project can begin as, and the one
	// that was picked where that is another project's.
	FlowOffers(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) []agentchat.FlowOffer
	// FlowOffer is the one that was picked, or the one to begin with for the
	// zero pick or one that is gone.
	FlowOffer(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (agentchat.FlowOffer, bool)
	// FlowBegin names the Workflow in a start, and reports whether it can
	// start now: one that another computer keeps is read first.
	FlowBegin(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (agentproto.FlowBegin, bool)
	// RenderFlowCarry says what comes along with a Workflow of another computer.
	RenderFlowCarry(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick)
	// FlowBegan takes in a run that a message started.
	FlowBegan(at agentchat.FlowPlace, pick agentchat.FlowPick, run agentproto.Flow)
	// HasFlows reports whether a chat, as its own computer calls it, has
	// started runs.
	HasFlows(chatID string) bool
}

// FlowDraft is the Workflow that the next message of a message box starts.
type FlowDraft struct {
	On   bool
	Pick agentchat.FlowPick
	// InProject has the run of a chat that goes on work in the project's
	// folder. A new chat says that with its Worktree chip.
	InProject bool
	menu      flowMenuState
}

// composerFlow says whether the next message of a message box starts a
// Workflow, whether the box offers to, and which.
type composerFlow struct {
	on, can bool
	at      agentchat.FlowPlace
	offer   agentchat.FlowOffer
}

// takesOver reports whether the next message goes to something else than the
// chat's own agent.
func (fc *composerRenderCtx) takesOver() bool { return fc.hive.on || fc.flow.on }

// flowPlace is where the message box of blk would start a run. A side chat, a
// chat that is part of another or does a node, a Bot's chat, and a chat with no
// project start none.
func (a *Controller) flowPlace(blk *kit.UIBlock, pv *PaneView) (agentchat.FlowPlace, bool) {
	if blk == nil || pv == nil || a.Host.FlowStart() == nil || !a.isRootChatPane(blk) || a.isBotChatBlock(blk) {
		return agentchat.FlowPlace{}, false
	}
	proj, ok := a.AgentPaneProject(blk)
	if !ok || proj.IsCreation() || proj.IsSystem() {
		return agentchat.FlowPlace{}, false
	}
	at := agentchat.FlowPlace{}
	at.ServerID, at.ProjectID = kit.SplitServerEntityID(proj.ID)
	if blk.SessionID == "" {
		return at, true
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok {
		return at, false
	}
	owner, ok := sess.FlowOwner()
	if sess.ProjectHost != "" {
		at.ServerID = a.gwMgr.ServerIDForDevice(sess.ProjectHost)
		_, at.ProjectID = kit.SplitServerEntityID(sess.ProjectID)
	}
	return at, ok && owner.Kind == agentproto.FlowOwnerChat
}

// putFlowOn has the next message of blk start a Workflow. A hive that was being
// put together there is left.
func (a *Controller) putFlowOn(blk *kit.UIBlock, pv *PaneView) {
	if at, ok := a.hivePlace(blk, pv); ok && a.Host.HiveStart().HiveStarts(at) {
		a.Host.HiveStart().LeaveHiveStart(at)
	}
	pv.Flow.On = true
	pv.PendingOrchestrationID = ""
	pv.CompFocus.ComposerHandle.Focus()
	a.Host.InvalidateAllWindows()
}

func (a *Controller) putFlowOff(pv *PaneView) {
	pv.Flow = FlowDraft{Pick: pv.Flow.Pick}
	pv.CompFocus.ComposerHandle.Focus()
	a.Host.InvalidateAllWindows()
}

// The Workflow that is on belongs to a chat and what is being written there. A
// message box that turns to another chat leaves it, and has it again when it
// comes back.

// leaveFlow takes the Workflow out of the message box of blk, which is about to
// show another chat.
func (a *Controller) leaveFlow(blk *kit.UIBlock, pv *PaneView) {
	if key, _, _ := a.composerDraftKeyForPane(blk, pv, ""); key != "" && pv.Flow.On {
		a.keepFlow(key, pv.Flow)
	}
	pv.Flow = FlowDraft{}
}

func (a *Controller) keepFlow(key string, flow FlowDraft) {
	if a.flowsLeft == nil {
		a.flowsLeft = make(map[string]FlowDraft)
	}
	flow.menu = flowMenuState{}
	a.flowsLeft[key] = flow
}

// bringFlow gives the message box of blk the Workflow that was left in the chat
// it shows now.
func (a *Controller) bringFlow(blk *kit.UIBlock, pv *PaneView) {
	key, _, _ := a.composerDraftKeyForPane(blk, pv, "")
	pv.Flow = a.flowsLeft[key]
	delete(a.flowsLeft, key)
}

// flowToTake is the Workflow of a message box that is turned to another
// project. The one that shows goes along, also when nobody picked it.
func (a *Controller) flowToTake(blk *kit.UIBlock, pv *PaneView) FlowDraft {
	flow := pv.Flow
	if at, ok := a.flowPlace(blk, pv); ok && flow.On {
		if offer, ok := a.Host.FlowStart().FlowOffer(a.Host.Msg(), at, flow.Pick); ok {
			flow.Pick = offer.FlowPick
		}
	}
	return flow
}

// syncFlow turns a /workflow the user typed into the button that is on, and
// says whether the next message starts a Workflow, and which.
func (a *Controller) syncFlow(fc *composerRenderCtx) {
	pv := fc.Pv
	pv.WtPicker.Default = ""
	a.takeWorkflowCommand(fc.Blk, pv)
	at, ok := a.flowPlace(fc.Blk, pv)
	if !ok {
		return
	}
	if fc.hive.on {
		pv.Flow.On = false
	}
	fc.flow.at = at
	fc.flow.offer, fc.flow.can = a.Host.FlowStart().FlowOffer(fc.Tx, at, pv.Flow.Pick)
	fc.flow.on = pv.Flow.On
	if fc.flow.on && fc.Blk.SessionID == "" && !a.AgentProjectLacksGit(fc.Proj) {
		// A run gets a worktree until the user picks something else.
		pv.WtPicker.Default = agentproto.WorkspaceStrategyWorktree
	}
}

// takeWorkflowCommand takes a /workflow out of the message box once it is
// typed, and puts the Workflow on.
func (a *Controller) takeWorkflowCommand(blk *kit.UIBlock, pv *PaneView) {
	if pv.TriggerUI.PendingTextReplace != nil || !strings.HasPrefix(strings.TrimSpace(pv.Draft), "/") {
		return
	}
	name, rest := cutSlashCommand(pv.Draft)
	typed := strings.TrimRight(pv.Draft, " \t\r\n")
	if name != string(AgentSlashWorkflow) || rest == "" && typed == pv.Draft {
		return // still being typed
	}
	if a.useWorkflowCommand(blk, pv) {
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: rest}
	}
}

// useWorkflowCommand does what /workflow does in blk, and reports whether it
// does anything there. A Bot is told in words to start one.
func (a *Controller) useWorkflowCommand(blk *kit.UIBlock, pv *PaneView) bool {
	_, ok := a.flowPlace(blk, pv)
	if ok {
		a.putFlowOn(blk, pv)
	}
	return ok
}

// flowReady reports whether what the message box holds can start the Workflow.
func (a *Controller) flowReady(fc *composerRenderCtx, text string) bool {
	if !fc.flow.can || fc.flow.offer.Broken != "" || fc.Pv.Creating.CreatingSession || !AgentHasSendableComposerContent(text, fc.Pv) {
		return false
	}
	_, ready := a.Host.FlowStart().FlowBegin(fc.Tx, fc.flow.at, fc.flow.offer.FlowPick)
	return ready
}

// flowPlaceholder says what to write where the message starts a Workflow.
func (a *Controller) flowPlaceholder(fc *composerRenderCtx) string {
	name := fc.flow.offer.Name
	switch {
	case !fc.flow.can:
		return fc.basePlaceholder
	case fc.vpFlags.touchTargets:
		return fc.Tx.FlowBoxPlaceholderTouch(name)
	}
	return fc.Tx.FlowBoxPlaceholder(name)
}

// renderComposerFlowToggle draws the button that has the next message start a
// Workflow. While it is on, it says which one, and opens the others. A new
// chat says what it is; in a chat that goes on it is as quiet as the buttons
// beside it until it is on.
func (a *Controller) renderComposerFlowToggle(c *ui.Context, fc *composerRenderCtx) {
	if !fc.flow.can || fc.hive.on {
		return
	}
	p, tx, blk, pv := fc.P, fc.Tx, fc.Blk, fc.Pv
	on := fc.flow.on
	word := on || fc.isDraft
	text, tip := tx.FlowTitle(), tx.FlowBoxHint()
	key := "composer-flow-"
	if on {
		text, tip, key = fc.flow.offer.Name, tx.FlowBoxPick(), "composer-flow-on-"
	}
	btn := ui.ButtonBase(c.Key(key + blk.ID)).Height(fc.iconTarget).MinWidth(fc.iconTarget).Center().Shrink(1).Label(text).Tooltip(tip)
	btn.KeepFocus()
	kit.ApplyTouchPressScale(c, btn, .96, fc.DisableMotion)
	btn.Children(func() {
		side := min(fc.iconTarget, 34)
		tile := ui.Row(c.Key("tile")).Height(side).MinWidth(side).Radius(side / 4).Gap(6).AlignItems(ui.Center).Justify(ui.Center)
		size := kit.FontBody
		switch {
		case word && !on && !a.Host.IsDesktopPlatform():
			// The row of a phone is just wide enough for the word.
			tile.Padding(0, 2).Gap(4)
			size = kit.FontLabel
		case word:
			tile.Padding(0, 10, 0, 8)
		}
		tone, ink := fc.Tones.Secondary, fc.Tones.Secondary
		switch {
		case btn.Pressed():
			tile.Background(p.Pressed)
		case on && pv.Flow.menu.open:
			tile.Background(p.Accent.Alpha(.22))
		case on:
			tile.Background(p.Accent.Alpha(.14))
		case kit.TouchHover(c, btn):
			tile.Background(fc.Surf.RowHover)
		}
		if on {
			tone, ink = p.Accent, p.AccentOnContainer
		}
		kit.ApplyHoverColorTransition(c, tile)
		tile.Children(func() {
			kit.WorkflowIcon.DrawView(c, 15, tone, sfsymbols.Medium, true).Shrink(0)
			if word {
				kit.FadeIn(c, ui.Text(c.Key("word"), text).FontSize(size).FontWeight(kit.WeightMedium).TextColor(ink).SingleLine().Ellipsis("…").MinWidth(0).MaxWidth(180), fc.DisableMotion)
			}
			if on {
				kit.RenderDisclosureChevron(c, 12, .8, 90, tone)
			}
		})
	})
	if on {
		btn.Role(ui.RolePopUpButton).Expanded(pv.Flow.menu.open)
		kit.BindTouchClick(c, btn, func() { a.toggleFlowMenu(c, fc) })
		a.renderFlowMenu(c, fc, btn)
		return
	}
	kit.BindTouchClick(c, btn, func() {
		a.Host.TouchHapticSelection(c)
		a.putFlowOn(blk, pv)
	})
}

// renderComposerFlowNote says why Send waits: the Workflow does not add up, or
// what it brings along from another computer.
func (a *Controller) renderComposerFlowNote(c *ui.Context, fc *composerRenderCtx) {
	if !fc.flow.on || !fc.flow.can {
		return
	}
	if fc.flow.offer.Broken != "" {
		ui.Text(c.Key("composer-flow-broken-"+fc.Blk.ID), fc.flow.offer.Broken).FontSize(kit.FontBody).LineHeight(1.4).TextColor(fc.P.Warning).MinWidth(0)
		return
	}
	a.Host.FlowStart().RenderFlowCarry(c, fc.T, fc.P, fc.Tx, fc.flow.at, fc.flow.offer.FlowPick)
}

// renderFlowSteps draws the way through the Workflow under the message box of a
// new chat. The steps in which the user decides stand out.
func (a *Controller) renderFlowSteps(c *ui.Context, p kit.Palette, tx locales.Messages, blk *kit.UIBlock, pv *PaneView) {
	var line func()
	if at, ok := a.flowPlace(blk, pv); ok && pv.Flow.On {
		if offer, ok := a.Host.FlowStart().FlowOffer(tx, at, pv.Flow.Pick); ok && len(offer.Steps) > 0 {
			line = func() {
				ui.Row(c.Key("steps")).FillWidth().Wrap().Padding(2, 14).Gap(7).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					for i, s := range offer.Steps {
						if i > 0 {
							ui.Box(c.Key(i)).Size(14, 1).Background(p.Text.Alpha(.18)).Shrink(0)
						}
						tone := p.Text.Alpha(.55)
						if s.Yours {
							tone = p.Accent
						}
						ui.Text(c, s.Name).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine()
					}
				})
			}
		}
	}
	kit.Reveal(c, "composer-flow-steps-"+blk.ID, a.Host.AgentMotionDisabled(c), line)
}

// handleComposerFlowKey is what Return and Escape do while the next message
// starts a Workflow. The picker of Workflows has them first while it is open.
func (a *Controller) handleComposerFlowKey(fc *composerRenderCtx, k ui.TextKey) bool {
	switch {
	case k.Mods == 0 && a.handleFlowMenuKey(fc, k.Key):
		return true
	case k.Key == ui.KeyEscape:
		if k.Mods != 0 {
			return false
		}
		a.putFlowOff(fc.Pv)
		return true
	case agentComposerSubmitKey(k, fc.vpFlags.touchTargets), AgentComposerAlternateSubmitKey(k, fc.vpFlags.touchTargets):
		if a.flowReady(fc, k.Text()) {
			fc.fireSend(k.Text())
		}
		return true
	}
	return false
}

// submitFlow takes a message that starts a Workflow, and reports whether prompt
// is one: the message box is set up for it, or prompt is a /workflow.
func (a *Controller) submitFlow(blk *kit.UIBlock, prompt string) bool {
	pv := a.State.EnsurePaneView(blk.ID)
	if name, rest := cutSlashCommand(prompt); name == string(AgentSlashWorkflow) && a.useWorkflowCommand(blk, pv) {
		// The user sees which one it is before it goes.
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: rest}
		return true
	}
	at, ok := a.flowPlace(blk, pv)
	if !ok || !pv.Flow.On {
		return false
	}
	start, tx := a.Host.FlowStart(), a.Host.Msg()
	offer, ok := start.FlowOffer(tx, at, pv.Flow.Pick)
	if !ok || offer.Broken != "" || pv.Creating.CreatingSession {
		return true
	}
	begin, ready := start.FlowBegin(tx, at, offer.FlowPick)
	if !ready {
		return true
	}
	proj, _ := a.AgentPaneProject(blk)
	begin.Change = agentproto.NewClientMessageID()
	a.placeFlow(&begin, blk, pv, proj)
	media, atts := AgentCombinePromptAndExplicitMedia(prompt, pv.Media, pv.Attachments)
	model, effort, sandbox, tier := a.AgentResolvePaneTurnOptions(blk, pv)
	req := AgentTurnSubmitRequest{
		SessionID: blk.SessionID, ProjectID: proj.ID, BlockID: blk.ID, Prompt: prompt, ClientMessageID: begin.Change,
		Engine: a.effectivePaneEngine(blk, pv), Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: tier,
		Attachments: atts, Media: media, Skills: a.AgentResolveSubmissionSkills(blk, pv, prompt, pv.SelectedSkills),
		Mentions: agentchat.PruneMentions(prompt, AgentMergeTypedFileMentions(prompt, proj.RootPath, pv.Mentions)), SkipTranslation: true,
		Workflow: &agentchat.FlowTurn{Begin: begin, Place: at, Pick: offer.FlowPick},
	}
	if strings.TrimSpace(prompt) == "" && len(media) == 0 && len(atts) == 0 {
		return true
	}
	if reason := a.Host.AntigravitySendBlockReason(tx, a.paneExecutionServerID(blk, pv), req.Engine, model); reason != "" {
		a.Host.QueueToast("warning", reason, "")
		return true
	}
	a.noteProjectUsed(proj.ID)
	pv.Creating.Failure = nil
	pv.Attachments, pv.Media = nil, nil
	a.clearSentDraft(blk, pv)
	if blk.SessionID == "" {
		a.CreateAndSubmitAgentTurn(req)
	} else {
		a.startFlowInChat(req)
	}
	return true
}

// placeFlow says where a run works: as the Worktree chip of a new chat has it,
// and as the picker of the button has it in a chat that goes on.
func (a *Controller) placeFlow(begin *agentproto.FlowBegin, blk *kit.UIBlock, pv *PaneView, proj agentproto.Project) {
	if blk.SessionID != "" {
		if pv.Flow.InProject {
			begin.Folder = agentproto.FlowFolderProject
		}
		return
	}
	pv.WtPicker.UseProject(proj.ID)
	switch st := pv.WtPicker.EffectiveStrategy(a.Host.WorktreeUI().ResolvedSettingsForProject(proj.ID)); st.Type {
	case agentproto.WorkspaceStrategyWorktree:
		begin.Folder = agentproto.FlowFolderOwn
		begin.Base = &agentproto.FlowBase{Ref: st.BaseRef, FromOrigin: st.StartFromOrigin}
	case agentproto.WorkspaceStrategyExistingWorktree:
		begin.Folder, begin.Checkout = agentproto.FlowFolderProject, st.WorktreePath
	default:
		begin.Folder = agentproto.FlowFolderProject
	}
}

// startedFlow reports whether a chat began with a run: its message is no turn,
// so the chat counts none.
func (a *Controller) startedFlow(sess agentproto.Session) bool {
	_, raw := kit.SplitServerEntityID(sess.ID)
	return raw != "" && a.Host.FlowStart() != nil && a.Host.FlowStart().HasFlows(raw)
}

// startFlowInChat starts a run with a message in a chat that goes on. Its agent
// gets no turn for it, and may be in the middle of one.
func (a *Controller) startFlowInChat(req AgentTurnSubmitRequest) {
	sessionID, blockID := req.SessionID, req.BlockID
	sv := a.State.EnsureSessionView(sessionID)
	pv := a.State.EnsurePaneView(blockID)
	kept := pv.Flow
	pv.Flow = FlowDraft{Pick: kept.Pick}
	sv.SendFailure = nil
	opt := a.NewOptimisticAgentUserItem(req.Prompt, strings.TrimSpace(req.Prompt), req.Attachments, req.Media, req.Skills, req.Mentions)
	opt.ClientMessageID, opt.Source = req.ClientMessageID, agentproto.TurnItemSourceFlowStart
	sv.Items = append(sv.Items, opt)
	sv.IndexRenderItem(opt)
	sv.ContentSeq++
	a.armChatPanePinTop(blockID, sessionID, agentchat.ItemKey(opt))
	a.Host.InvalidateAllWindows()
	a.SyncAgentAttachments()
	a.gwMgr.RunAgentRPC(func() {
		turn, err := a.stageTurn(sessionID, citation.ExpandForProvider(a.CanonicalizeSessionReferences(req.Prompt)), req.Attachments, req.Media)
		var out agentproto.FlowChatOutput
		if err == nil {
			_, rawID := kit.SplitServerEntityID(sessionID)
			err = a.gwMgr.CallServerNode(context.Background(), turn.ServerID, "agent.flow.begin_in_chat", map[string]any{
				"session_id": rawID, "client_message_id": req.ClientMessageID, "workflow": req.Workflow.Begin,
				"message": map[string]any{
					"prompt": turn.Prompt, "engine": req.Engine, "model": req.Model, "reasoning_effort": req.Effort, "runtime_mode": req.SandboxMode, "service_tier": req.ServiceTier,
					"attachments": turn.Attachments, "media": turn.Media, "skills": req.Skills, "mentions": req.Mentions,
				},
			}, &out)
		}
		a.AgentRunMain(func() {
			if err != nil {
				if removeUnacceptedOptimisticAgentItem(sv, opt.ID) {
					if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.SessionID == sessionID {
						pv.Flow = kept
					} else {
						a.keepFlow(agentchat.SessionDraftKey(sessionID), kept)
					}
					a.RestoreAgentTurnDraftOnError(sessionID, blockID, req.Prompt, req.Attachments, req.Media, req.Skills, req.Mentions)
				}
				a.recordSendFailure(sv, sessionID, blockID, req.Prompt, false, err)
				a.Host.InvalidateAllWindows()
				return
			}
			a.showFlowMessage(sessionID, out.Message)
			a.Host.FlowStart().FlowBegan(req.Workflow.Place, req.Workflow.Pick, out.Flow)
			a.Host.InvalidateAllWindows()
		})
	})
}

// showFlowMessage puts a message that started a run into its chat as the
// computer of the chat keeps it. The same comes as an event too.
func (a *Controller) showFlowMessage(sessionID string, msg agentproto.FlowMessage) {
	item := msg.Item
	a.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: sessionID, TurnID: msg.TurnID, ItemID: item.ID, Phase: item.Phase, Text: item.Text, Status: "user", Item: &item,
	})
}

// showFlowStart puts the message that started a run into a chat that was just
// made for it.
func (a *Controller) showFlowStart(blockID, sessionID string, opt *AgentRenderItem, msg agentproto.FlowMessage) {
	sv, key := a.State.EnsureSessionView(sessionID), msg.Item.ID
	if opt != nil && findAgentItemByOptKey(sv, key) == nil {
		sv.Items = append(sv.Items, opt)
		sv.IndexRenderItem(opt)
		sv.ContentSeq++
		key = agentchat.ItemKey(opt)
	}
	a.armChatPanePinTop(blockID, sessionID, key)
	a.showFlowMessage(sessionID, msg)
}

// finishFlowStart shows a new chat that was made for a run, with its message.
func (a *Controller) finishFlowStart(plan createSessionTurnPlan, bindReq AgentTurnSubmitRequest, bind AgentCreatedSessionBind, run agentproto.Flow) {
	flow := bindReq.Workflow
	if blk := a.Host.EnsureLayout().Blocks[bindReq.BlockID]; blk == nil || blk.SessionID == "" {
		a.State.EnsurePaneView(bindReq.BlockID).Flow = FlowDraft{}
	}
	delete(a.flowsLeft, agentchat.UnboundDraftKey(bindReq.ProjectID))
	a.BindCreatedAgentSession(bindReq, bind)
	a.Host.FlowStart().FlowBegan(flow.Place, flow.Pick, run)
	a.Host.InvalidateAllWindows()
}
