package chat

import (
	"context"
	"math"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	// FlowOffer is the one that was picked. For the zero pick or one that is
	// gone it is Auto, or the one to begin with where nothing can choose.
	FlowOffer(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (agentchat.FlowOffer, bool)
	// FlowFit is what Auto picks for what stands in the message box of a pane,
	// and FlowFitNow what it picks for a message that is sent.
	FlowFit(tx locales.Messages, pane string, at agentchat.FlowPlace, text string) agentchat.FlowFit
	FlowFitNow(tx locales.Messages, pane string, at agentchat.FlowPlace, text string) agentchat.FlowFit
	// FlowBegin names the Workflow in a start, and reports whether it can
	// start now: one that another computer keeps is read first.
	FlowBegin(tx locales.Messages, at agentchat.FlowPlace, pick agentchat.FlowPick) (agentproto.FlowBegin, bool)
	// RenderFlowCarry says what comes along with a Workflow of another computer.
	RenderFlowCarry(t *ui.Theme, p kit.Palette, tx locales.Messages, now func() (at agentchat.FlowPlace, pick agentchat.FlowPick))
	// FlowBegan takes in a run that a message started.
	FlowBegan(at agentchat.FlowPlace, pick agentchat.FlowPick, run agentproto.Flow)
	// HasFlows reports whether a chat, as its own computer calls it, has
	// started runs.
	HasFlows(chatID string) bool
	// FlowAsk says which question of a run the next message of a chat answers.
	// It takes what stands in the message box of a pane, so that the question
	// can say what sending it does. Like FlowFit it is asked as that changes.
	FlowAsk(tx locales.Messages, pane, chatID, text string) (agentchat.FlowAsk, bool)
	// FlowReply is what a message does that is sent under a question, and
	// FlowReplied hears what came of it.
	FlowReply(tx locales.Messages, pane, run, text string) agentchat.FlowReply
	FlowReplied(run string, now agentproto.Flow, err error)
}

// FlowDraft is the Workflow that the next message of a message box starts.
type FlowDraft struct {
	On   bool
	Pick agentchat.FlowPick
	// InProject has the run of a chat that goes on work in the project's
	// folder. A new chat says that with its Worktree chip.
	InProject bool
	// fit is what Auto picked for what stands in the box, as last drawn.
	fit agentchat.FlowFit
}

// composerFlow says whether the next message of a message box starts a
// Workflow, whether the box offers to, and which: offer is what the button
// says, and fit the one that Auto picks. Where the message answers a run
// instead, ask is the question.
type composerFlow struct {
	on, can bool
	at      agentchat.FlowPlace
	offer   agentchat.FlowOffer
	fit     agentchat.FlowFit
	ask     agentchat.FlowAsk
}

// starts is the Workflow that the next message starts, with no ID while Auto
// has not picked one.
func (f *composerFlow) starts() agentchat.FlowOffer {
	if f.offer.Auto() {
		return f.fit.FlowOffer
	}
	return f.offer
}

// flowPlace is where the message box of blk would start a run. A side chat, a
// chat that is part of another or does a node, a Bot's chat, a chat about a
// Workflow, and a chat with no project start none.
func (a *Controller) flowPlace(blk *kit.UIBlock, pv *PaneView) (agentchat.FlowPlace, bool) {
	if blk == nil || pv == nil || a.Host.FlowStart() == nil || !a.isRootChatPane(blk) || a.isBotChatBlock(blk) {
		return agentchat.FlowPlace{}, false
	}
	if talk, _ := a.TalkOf(blk); talk.About != "" {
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
	pv.FocusComposer()
	a.Host.InvalidateAllWindows()
}

func (a *Controller) putFlowOff(pv *PaneView) {
	pv.Flow = FlowDraft{Pick: pv.Flow.Pick}
	pv.flowMenu.open.Set(false)
	pv.FocusComposer()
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
	pv.flowMenu.open.Set(false)
}

func (a *Controller) keepFlow(key string, flow FlowDraft) {
	if a.flowsLeft == nil {
		a.flowsLeft = make(map[string]FlowDraft)
	}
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
		if offer, ok := a.Host.FlowStart().FlowOffer(a.Host.Tx(), at, flow.Pick); ok {
			flow.Pick = offer.FlowPick
		}
	}
	return flow
}

// syncFlow turns a /workflow the user typed into the button that is on, and
// says whether the next message starts a Workflow, and which.
func (b composer) syncFlow() {
	pv, flow, start := b.Pv, &b.now.Flow, b.Host.FlowStart()
	pv.WtPicker.Default = ""
	b.takeWorkflowCommand(b.Blk, pv)
	at, ok := b.flowPlace(b.Blk, pv)
	if !ok {
		return
	}
	if b.now.Hive.on {
		pv.Flow.On = false
	}
	flow.at = at
	flow.offer, flow.can = start.FlowOffer(b.Tx, at, pv.Flow.Pick)
	flow.on = pv.Flow.On
	if pv.Flow.fit = (agentchat.FlowFit{}); flow.on && flow.can && flow.offer.Auto() {
		flow.fit = start.FlowFit(b.Tx, b.Blk.ID, at, pv.Draft)
		pv.Flow.fit = flow.fit
		if flow.fit.Go {
			b.sendWhenKnown(func() bool { return pv.Flow.On })
		}
	}
	if flow.on && b.sid() == "" && !b.AgentProjectLacksGit(b.now.Proj) {
		// A run gets a worktree until the user picks something else.
		pv.WtPicker.Default = agentproto.WorkspaceStrategyWorktree
	}
}

// sendWhenKnown sends what stands in the message box as soon as this change is
// through: it was sent before Kong knew what it does.
func (b composer) sendWhenKnown(still func() bool) {
	b.AgentRunMain(func() {
		if still() && AgentHasSendableComposerContent(b.Pv.Draft, b.Pv) {
			b.send(b.Pv.Draft)
		}
	})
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
func (b composer) flowReady(text string) bool {
	flow := &b.now.Flow
	starts := flow.starts()
	if !flow.can || starts.Broken != "" || b.Pv.Creating.CreatingSession || !AgentHasSendableComposerContent(text, b.Pv) {
		return false
	}
	if starts.ID == "" {
		return true // Return has it picked, and goes when it is
	}
	_, ready := b.Host.FlowStart().FlowBegin(b.Tx, flow.at, starts.FlowPick)
	return ready
}

// flowPlaceholder says what to write where the message starts a Workflow, or
// words where there is none to start.
func (b composer) flowPlaceholder(words string) string {
	flow, touch := &b.now.Flow, kit.UsesTouchControls()
	switch {
	case !flow.can:
		return words
	case flow.offer.Auto() && touch:
		return b.Tx.FlowAutoPlaceholderTouch()
	case flow.offer.Auto():
		return b.Tx.FlowAutoPlaceholder()
	case touch:
		return b.Tx.FlowBoxPlaceholderTouch(flow.offer.Name)
	}
	return b.Tx.FlowBoxPlaceholder(flow.offer.Name)
}

// flowToggle draws the button that has the next message start a Workflow. While
// it is on, it says which one, and opens the others. A new chat says what it is.
func (b composer) flowToggle() {
	shown := func() bool { return b.now.Flow.can && !b.now.Hive.on }
	live.Show(shown, func() {
		live.From(func() bool { return b.now.Flow.on }, func(on bool) {
			if on {
				b.flowOn()
				return
			}
			tx := b.Tx
			word := live.Of(func() bool { return b.Draft && !b.row().wordless })
			btn := b.starter(starterButton{
				key: "composer-flow-", label: tx.FlowTitle, tip: tx.FlowBoxHint, on: live.Just(false), open: live.Just(false), shrink: 1,
				roomy: func() bool { return word() && b.composerRoomy() },
			}, func() {
				live.Show(word, func() {
					if b.composerRoomy() {
						b.flowWord(live.Of(tx.FlowTitle), kit.FontBody, b.Tones.Secondary)
						return
					}
					// The row of a phone is just wide enough for the word.
					ui.Row().Style(s.PaddingX(composerStarterPadX), s.Gap(composerStarterWordGap)).Children(func() {
						b.flowWord(live.Of(tx.FlowTitle), kit.FontLabel, b.Tones.Secondary)
					})
				}, func() { b.flowIcon(b.Tones.Secondary) })
			})
			kit.BindTouchClick(btn, func() {
				kit.PlayTouchHapticSelection()
				b.putFlowOn(b.Blk, b.Pv)
			})
		})
	})
}

func (b composer) flowIcon(tone s.Color) {
	kit.WorkflowIcon.DrawView(15, tone, sfsymbols.Medium, true).Style(s.NoShrink(true))
}

// flowWord is the button's icon with what it says.
func (b composer) flowWord(text func() string, size float32, ink s.Color) {
	tone := ink
	if ink == b.P.AccentOnContainer {
		tone = b.P.Accent
	}
	b.flowIcon(tone)
	word := ui.Text(text).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.MaxWidth(180))
	kit.FadeIn(word, kit.MotionContextDisabled())
}

// flowOn is the button while the next message starts a Workflow.
func (b composer) flowOn() {
	open := b.Pv.flowMenu.open.Get
	name := live.Of(func() string { return b.now.Flow.offer.Name })
	btn := b.starter(starterButton{
		key: "composer-flow-on-", label: name, tip: b.Tx.FlowBoxPick, on: live.Just(true), open: open, shrink: 1, roomy: live.Just(true),
	}, func() {
		b.flowWord(name, kit.FontBody, b.P.AccentOnContainer)
		kit.RenderDisclosureChevron(12, .8, 90, b.P.Accent)
	})
	btn.Role(ui.RolePopUpButton).Expanded(open)
	kit.BindTouchClick(btn, b.toggleFlowMenu)
	b.flowMenu(btn)
}

// flowNote says why Send waits: the Workflow does not add up, or what it brings
// along from another computer.
func (b composer) flowNote() {
	flow := func() *composerFlow { return &b.now.Flow }
	live.Show(func() bool { return flow().on && flow().can }, func() {
		if !b.Draft { // a new chat has that under its message box
			live.Show(func() bool { return flow().offer.Auto() }, func() { b.flowFit(s.Start) })
		}
		starts := live.Of(func() agentchat.FlowOffer { return flow().starts() })
		live.Show(func() bool { return starts().ID != "" }, func() {
			live.Show(func() bool { return starts().Broken != "" }, func() {
				ui.Text(live.Of(func() string { return starts().Broken })).Key("composer-flow-broken-"+b.Blk.ID).
					Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(b.P.Warning), s.MinWidth(0))
			}, func() {
				b.Host.FlowStart().RenderFlowCarry(b.T, b.P, b.Tx, func() (agentchat.FlowPlace, agentchat.FlowPick) { return flow().at, starts().FlowPick })
			})
		})
	})
}

// flowKey is what Return and Escape do while the next message starts a Workflow.
// The picker of Workflows has them first while it is open.
func (b composer) flowKey(k ui.TextKey) bool {
	switch {
	case k.Mods == 0 && b.flowMenuKey(k.Key):
		return true
	case k.Key == ui.KeyEscape:
		if k.Mods != 0 {
			return false
		}
		b.putFlowOff(b.Pv)
		return true
	case composerSends(k):
		if b.flowReady(k.Text()) {
			b.send(k.Text())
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
	start, tx := a.Host.FlowStart(), a.Host.Tx()
	offer, ok := start.FlowOffer(tx, at, pv.Flow.Pick)
	if !ok || pv.Creating.CreatingSession {
		return true
	}
	why := ""
	if offer.Auto() {
		fit := start.FlowFitNow(tx, blk.ID, at, prompt)
		if !fit.Known {
			a.Host.InvalidateAllWindows() // it goes as soon as Kong has picked one
			return true
		}
		offer, why = fit.FlowOffer, fit.Why
	}
	begin, ready := start.FlowBegin(tx, at, offer.FlowPick)
	if !ready || offer.Broken != "" {
		return true
	}
	begin.Chosen = why
	proj, _ := a.AgentPaneProject(blk)
	begin.Change = agentproto.NewClientMessageID()
	a.placeFlow(&begin, blk, pv, proj)
	req := a.flowRequest(blk, pv, proj, prompt, begin.Change)
	req.Workflow = &agentchat.FlowTurn{Begin: begin, Place: at, Pick: offer.FlowPick}
	if strings.TrimSpace(prompt) == "" && len(req.Media) == 0 && len(req.Attachments) == 0 {
		return true
	}
	if reason := a.Host.AntigravitySendBlockReason(tx, a.paneExecutionServerID(blk, pv), req.Engine, req.Model); reason != "" {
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

// flowRequest is a message that goes to a run, with what stands beside it in
// the message box. The computer of the chat keeps it under id.
func (a *Controller) flowRequest(blk *kit.UIBlock, pv *PaneView, proj agentproto.Project, prompt, id string) AgentTurnSubmitRequest {
	media, atts := AgentCombinePromptAndExplicitMedia(prompt, pv.Media, pv.Attachments)
	model, effort, sandbox, tier := a.AgentResolvePaneTurnOptions(blk, pv)
	return AgentTurnSubmitRequest{
		SessionID: blk.SessionID, ProjectID: proj.ID, BlockID: blk.ID, Prompt: prompt, ClientMessageID: id,
		Engine: a.effectivePaneEngine(blk, pv), Model: model, Effort: effort, SandboxMode: sandbox, ServiceTier: tier,
		Attachments: atts, Media: media, Skills: a.AgentResolveSubmissionSkills(blk, pv, prompt, pv.SelectedSkills),
		Mentions: agentchat.PruneMentions(prompt, AgentMergeTypedFileMentions(prompt, proj.RootPath, pv.Mentions)), SkipTranslation: true,
	}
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
	pv := a.State.EnsurePaneView(req.BlockID)
	kept := pv.Flow
	pv.Flow = FlowDraft{Pick: kept.Pick}
	pv.flowMenu.open.Set(false)
	a.sendToFlow(flowPost{
		req: req, source: agentproto.TurnItemSourceFlowStart, method: "agent.flow.begin_in_chat",
		with: func(string) (string, any) { return "workflow", req.Workflow.Begin },
		back: func() {
			if blk := a.Host.EnsureLayout().Blocks[req.BlockID]; blk != nil && blk.SessionID == req.SessionID {
				pv.Flow = kept
			} else {
				a.keepFlow(agentchat.SessionDraftKey(req.SessionID), kept)
			}
		},
		done: func(run agentproto.Flow, err error) {
			if err == nil {
				a.Host.FlowStart().FlowBegan(req.Workflow.Place, req.Workflow.Pick, run)
			}
		},
	})
}

// flowPost is a message in a chat that goes to a run and not to the agent.
type flowPost struct {
	req            AgentTurnSubmitRequest
	source, method string
	// with is what the message does, for the computer that has the chat.
	with func(chatServer string) (name string, what any)
	// back is called before a message that did not get there is back in the
	// message box, and done with what came of it.
	back func()
	done func(run agentproto.Flow, err error)
}

// sendToFlow shows a message in its chat at once, and has the computer of the
// chat keep it and pass it on.
func (a *Controller) sendToFlow(post flowPost) {
	req := post.req
	sessionID, blockID := req.SessionID, req.BlockID
	sv := a.State.EnsureSessionView(sessionID)
	sv.SendFailure = nil
	opt := a.NewOptimisticAgentUserItem(req.Prompt, strings.TrimSpace(req.Prompt), req.Attachments, req.Media, req.Skills, req.Mentions)
	opt.ClientMessageID, opt.Source = req.ClientMessageID, post.source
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
			name, what := post.with(turn.ServerID)
			err = a.gwMgr.CallServerNode(context.Background(), turn.ServerID, post.method, map[string]any{
				"session_id": rawID, "client_message_id": req.ClientMessageID, name: what,
				"message": map[string]any{
					"prompt": turn.Prompt, "engine": req.Engine, "model": req.Model, "reasoning_effort": req.Effort, "runtime_mode": req.SandboxMode, "service_tier": req.ServiceTier,
					"attachments": turn.Attachments, "media": turn.Media, "skills": req.Skills, "mentions": req.Mentions,
				},
			}, &out)
		}
		a.AgentRunMain(func() {
			if err != nil {
				if removeUnacceptedOptimisticAgentItem(sv, opt.ID) {
					post.back()
					a.RestoreAgentTurnDraftOnError(sessionID, blockID, req.Prompt, req.Attachments, req.Media, req.Skills, req.Mentions)
				}
				a.recordSendFailure(sv, sessionID, blockID, req.Prompt, false, err)
			} else {
				a.showFlowMessage(sessionID, out.Message)
			}
			post.done(out.Flow, err)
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
