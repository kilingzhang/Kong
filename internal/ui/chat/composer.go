package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// composer is the message box of a pane. In the chat with a Bot it is the pill
// of a messenger.
type composer struct {
	chatPane
	// Draft is for a chat that does not exist yet, or that nothing was said in.
	Draft bool
	// Width is how wide the box stands.
	Width func() float32
	// Beside is for a side chat, whose line under the box is short of room.
	Beside bool
	// Submit sends what is written.
	Submit func(text string)

	// now is what the box goes by as state changes, see follow.
	now *composerNow
	// at are the parts of the box that others stand by.
	at *composerParts
	// docks says that the box stands at the lower edge of a phone, and folds
	// to one line there while nobody writes.
	docks bool
	// open goes from 0, one line, to 1. It is nil where the box does not fold.
	open *ui.Animated
	// row is what the buttons under the text give up for one another.
	row func() composerRow
}

// composerParts are elements of the box, set as they are made.
type composerParts struct {
	card, body ui.Element
	slot       ui.Element
	text       *ui.TextAreaElement
	// ink formats the text.
	ink kit.MarkdownInk
	// opens is whether the box of a phone opens, see folds.
	opens *ui.Signal[bool]
	// files and chats say what is dragged over the box.
	files, chats bool
}

// composerNow is what the box goes by, as state is now.
type composerNow struct {
	Proj    agentproto.Project
	HasProj bool
	// Agent takes the message on Server.
	Agent, Server, Model, Effort, Sandbox string
	// Ultra says that the agent is to think as hard as it can.
	Ultra bool
	agentNow
	View kit.ViewportProfile
	// Short and Compact say that the keyboard is up in a low window, and on a
	// phone.
	Short, Compact bool
	// Bar is the height of what sends, Icon the size of the buttons beside it,
	// and Small that of both while the box is folded.
	Bar, Icon, Small float32
	// Above is the room over the keyboard.
	Above float32
	Hive  composerHive
	Flow  composerFlow
	// Suggestion is a message offered instead of an empty box, Usual what the
	// empty box says otherwise, and Hint what it says now.
	Suggestion, Usual, Hint string
}

// agentNow is how the agent of the chat is.
type agentNow struct {
	// Running says that it works, and Asked that it waits for the user.
	Running, Asked bool
	// Blocked is why it takes no message, and Paused says that the computer's
	// load has the chat wait.
	Blocked string
	Paused  bool
}

// newComposer is the message box of cp, which writes to what follow finds.
func newComposer(cp chatPane, draft bool) composer {
	return composer{chatPane: cp, Draft: draft, now: &composerNow{}, at: &composerParts{}, row: live.Just(composerRow{})}
}

// takesOver reports whether the next message goes to something else than the
// chat's own agent.
func (b composer) takesOver() bool { return b.now.Hive.on || b.now.Flow.on }

// answers reports whether the next message answers a run.
func (b composer) answers() bool { return b.now.Flow.ask.Run != "" }

func (b composer) locked() bool { return b.Host.Voice().BlocksSubmission(b.Blk.ID) }

// unfolded is how far the box of a phone is open, 1 everywhere else.
func (b composer) unfolded() float32 {
	if b.open == nil {
		return 1
	}
	return b.open.Get()
}

// folded reports whether the box is one line with its buttons beside the text.
func (b composer) folded() bool { return b.open != nil && !b.opens() && b.open.Get() < .35 }

// waiting reports whether something waits in the box for its turn.
func (b composer) waiting() bool {
	return b.Sv != nil && (len(b.Sv.Sched.QueuedTurns) > 0 || len(b.Sv.Sched.PendingSystemEvents) > 0)
}

// follow has the box go by the state as it is now.
func (b composer) follow() {
	pv, n := b.Pv, b.now
	inlineLegacyAgentComposerSkills(pv)
	if !pv.CompFocus.ComposerFocused && strings.TrimSpace(pv.Draft) == "" {
		pv.CompFocus.ComposerExpanded = false
	}
	sess := b.Sess()
	n.Running = !b.Draft && sess.HasActiveWork()
	n.Asked = b.Sv != nil && agentchat.HoldsUpTurn(b.Sv.PendingRequests)
	n.Paused = sess.ResourcePaused()
	n.Proj, n.HasProj = agentproto.Project{}, false
	if sess.ProjectID != "" && !b.Draft {
		n.Proj, n.HasProj = b.AgentFindProject(sess.ProjectID)
	}
	if !n.HasProj {
		n.Proj, n.HasProj = b.AgentPaneProject(b.Blk)
	}
	b.followAgent(sess)
	b.followRoom()
	n.Hive, n.Flow = composerHive{}, composerFlow{}
	b.syncHive()
	b.syncFlow()
	b.syncAnswer()
	n.Suggestion = b.agentOfferedPromptSuggestion(b.Blk, pv, b.Sv, n.Running || b.takesOver() || b.answers(), b.Draft)
	n.Usual = b.usualWords(sess)
	n.Hint = n.Usual
	if n.Suggestion != "" {
		n.Hint = n.Suggestion
	}
}

// followAgent finds who takes the message: what the user picked in the pane, or
// else what the chat goes on with.
func (b composer) followAgent(sess agentproto.Session) {
	pv, n := b.Pv, b.now
	n.Agent, n.Server = b.effectivePaneEngine(b.Blk, pv), b.paneExecutionServerID(b.Blk, pv)
	n.Model, n.Effort, n.Sandbox = pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride, pv.PickerUI.SandboxOverride
	if kept := sess.EffectiveUserSelection(); n.Agent == sess.EffectiveUserSelectionEngine() {
		if n.Model == "" {
			n.Model = kept.Model
		}
		if n.Effort == "" {
			n.Effort = kept.Effort
		}
	}
	if n.Effort == "" {
		n.Effort = b.Host.DefaultEffortForEngineModel(n.Server, n.Agent, n.Model)
	}
	switch {
	case n.Sandbox != "":
	case sess.RuntimeMode != "":
		n.Sandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
	default:
		n.Sandbox = agentproto.RuntimeModeFullAccess
	}
	n.Ultra = b.Host.ProviderCapabilitiesForServer(n.Server, n.Agent).SupportsPromptUltrathink &&
		(strings.EqualFold(strings.TrimSpace(n.Effort), "ultrathink") || pv.cachedPromptUltrathink() != "none")
	n.Blocked = b.Host.AntigravitySendBlockReason(b.Tx, n.Server, n.Agent, n.Model)
}

// followRoom finds how large things are in the window as it is now.
func (b composer) followRoom() {
	n, vp := b.now, b.Host.Viewport()
	n.View = vp
	n.Short = vp.DockedComposer && vp.IsShort() && vp.KeyboardOpen
	n.Compact = vp.DockedComposer && vp.IsCompact() && vp.KeyboardOpen
	n.Bar, n.Icon = composerButtonSizes(n.Short, n.Compact)
	n.Small = kit.WorkspaceControlSize(36)
	if n.Short {
		n.Small = 36
	}
	n.Above = max(0, vp.WindowH-vp.SafeTop-vp.SafeBottom-44)
}

// usualWords are what the empty box says: what a message does there.
func (b composer) usualWords(sess agentproto.Session) string {
	n, words := b.now, b.Tx.AgentComposerPlaceholder()
	switch {
	case sess.IsSideChat(), b.sid() == "" && kit.IsDraftSideChatBlock(b.Blk):
		words = b.Tx.AgentSideChatComposerPlaceholder()
	case b.Bot:
		words = botChatPlaceholder(b.Tx, sess)
	}
	if n.Hive.on {
		return b.Host.HiveStart().HivePlaceholder(b.Tx, n.Hive.at)
	}
	if n.Flow.on {
		return b.flowPlaceholder(words)
	}
	if b.answers() {
		return n.Flow.ask.Placeholder
	}
	return kit.FirstNonEmptyString(b.talkPlaceholder(b.Tx, b.Blk), words)
}

// noteSend has the box show that a message goes.
func (b composer) noteSend() {
	b.Pv.LastSendAt = ui.Current().Now()
}

func (b composer) send(text string) {
	b.noteSend()
	b.Submit(text)
}

// sendAs sends a message to an agent at work: into its turn, or for after it.
func (b composer) sendAs(text string, steer bool) {
	b.noteSend()
	b.AgentSubmitOrSteerMode(b.Blk.ID, AgentPrepareSubmitText(b.Pv, text), steer)
}

// composerPads is the room around the message box of a chat.
type composerPads struct{ top, side, bottom float32 }

func (cp chatPane) composerPads() composerPads {
	vp := cp.Host.Viewport()
	if !vp.DockedComposer {
		return composerPads{8, 16, 12}
	}
	pads := composerPads{6, 16, 12}
	if vp.IsCompact() {
		pads.side = 12
	}
	if vp.KeyboardOpen {
		pads.top, pads.bottom = 4, 4
		if vp.IsShort() {
			pads.top, pads.bottom = 2, 2
		}
		if vp.IsCompact() {
			pads.side = 10
		}
	}
	return pads
}

// writtenTo is what the lower part of a chat goes by.
type writtenTo struct {
	// begun tells that its computer has the chat, and itself that it is a helper
	// that an agent runs by itself: nobody writes to one.
	begun, itself bool
	// beside is a side chat beside its chat.
	beside bool
}

func (cp chatPane) written() writtenTo {
	sess := cp.Sess()
	return writtenTo{sess.ID != "", sess.IsProviderNativeSubagent(),
		sess.IsSideChat() && cp.Host.IsDesktopPlatform() && !cp.Host.Viewport().DockedComposer}
}

// writes is the lower part of a chat: what there is to tell before the next
// message, and the box for it. It has a place of its own under the messages,
// which would show through it otherwise.
func (cp chatPane) writes(to writtenTo) {
	if to.itself {
		cp.Host.Companion().RenderProviderSubagentBar(cp.P, cp.Tones, cp.Tx, cp.Blk.ID, cp.Sess, cp.PaneW)
		return
	}
	most := func() float32 { return cp.chatColumnMaxWidth(cp.Bot, cp.PaneW()) }
	pads := live.Of(cp.composerPads)
	lane := live.Of(func() kit.ChatCanvasLane { return cp.Host.ResolveTDChatLane(cp.Blk, cp.PaneW(), pads().side, most()) })
	width := func() float32 { return lane().Width }
	docked := func() bool { return cp.Host.Viewport().DockedComposer }

	wrap := ui.Row().Key("composer-wrap-"+cp.Blk.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Justify(s.Center),
		s.PaddingTop(func() float32 { return pads().top }), s.PaddingBottom(func() float32 { return pads().bottom }),
		s.PaddingLeft(func() float32 { return pads().side + lane().InsetStart }), s.PaddingRight(func() float32 { return pads().side + lane().InsetEnd }),
		s.When(live.Of(func() bool { return !docked() }), s.ZIndex(20))).PassThrough(true)
	ui.Watch(wrap.Size().Get, func(size, _ ui.Size) {
		if cp.Pv.ComposerH != size.Height {
			cp.Pv.ComposerH = size.Height
			live.Changed()
		}
	})
	wrap.Children(func() {
		if !cp.Bot {
			live.Show(func() bool { return docked() && !cp.Host.Viewport().IsCompactOrShort() }, func() {
				ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(.5), s.Background(cp.Tones.CardBorder.Alpha(.55))).IgnoreInput(true)
			})
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(live.Of(most)), s.Gap(8)).Children(func() {
			if !cp.Bot { // a Bot asks in the chat
				cp.Host.Approvals().RenderDockedUserInput(cp.asks())
			}
			// What stops the next message stands where the user writes it, and
			// not at the top of a long chat.
			cp.setupNotices()
			cp.translationFailed()
			cp.sendNotices()
			// Only the messages of a chat that was begun wait for its computer.
			offline := func() bool { return false }
			if to.begun {
				offline = cp.Host.RenderChatHostOfflineStrip(ChatHostOfflineStripOpts{
					Palette: cp.P, Tx: cp.Tx, CardBorder: cp.Tones.CardBorder, TextSecondary: cp.Tones.Secondary, BlockID: cp.Blk.ID,
					ServerID:      func() string { return chatOwnerServerID(cp.Blk, cp.Sess()) },
					FilesServerID: func() string { return kit.SessionFilesServerID(cp.Sess()) },
					FilesWait:     func() bool { return cp.Sess().FolderWait != nil },
					Width:         width,
				})
			}
			cp.connectionNotice(offline)
			if to.begun {
				cp.statusNotice(width)
			}
			cp.Host.Companion().RenderMergeBackNotice(cp.P, cp.Tones, cp.Tx, cp.Blk.ID, cp.Sess)
			if to.begun {
				cp.goalLine()
				cp.Host.RenderFlowLine(cp.T, cp.P, cp.Blk, cp.Sess, width)
			}
			b := newComposer(cp, false)
			b.Width, b.Beside = width, to.beside
			b.Submit = func(text string) { cp.AgentSubmitOrSteer(cp.Blk.ID, AgentPrepareSubmitText(cp.Pv, text)) }
			b.render()
		})
	})
}

// translationFailed says that a message was not sent, as it could not be
// translated.
func (cp chatPane) translationFailed() {
	cp.Host.Translation().RenderComposerErrorBar(translationui.ComposerErrorBarOpts{
		Palette: cp.P, Secondary: cp.Tones.Secondary, CardBorder: cp.Tones.CardBorder, Tx: cp.Tx,
		BlockID: cp.Blk.ID, SessionID: cp.sid, Draft: func() string { return cp.Pv.Draft }, Pane: &cp.Pv.TransUI,
	})
}

// render draws the box with what belongs to it: what can be picked for the
// message stands under it, and its lists and cards float over it.
func (b composer) render() {
	docks := func() bool {
		vp := b.Host.Viewport()
		return !b.Draft && !b.Bot && vp.DockedComposer && vp.IsCompactOrShort()
	}
	live.From(docks, func(docks bool) {
		b := b
		b.docks = docks
		live.Sync(b.follow)
		b.steerKeys()
		group := ui.Column().Key("composer-group-"+b.Blk.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(live.Of(func() float32 {
			if vp := b.now.View; vp.DockedComposer && (vp.KeyboardOpen || vp.IsCompactOrShort()) {
				return 6
			}
			return 7
		})))
		b.Host.Approvals().DrawSparkBurst(b.P, b.Blk.ID, group)
		if docks {
			b.open = b.folds(group)
		}
		group.Children(func() {
			card := b.card()
			b.popup(card)
			live.Show(func() bool {
				return b.sid() != "" && b.paneSupports(b.Blk, b.Pv, b.now.Agent, b.Host.SupportsNativeReviewForServer)
			}, func() { b.reviewPopover(card) })
			b.hooksPopover(card)
			b.underBox()
		})
		quoteNote{b.look, b.Pv, b.Blk.ID, b.send}.render(group)
		live.Sync(func() { b.SyncComposerDraftForPane(b.Blk, b.Pv) })
	})
}

// underBox is the line under the box. A chat with a Bot is only a conversation:
// its model, its folder and what it may do are settings of the Bot.
func (b composer) underBox() {
	if b.Bot {
		live.Show(func() bool { return !b.now.Short && b.composerShowsHideKeyboard(b.Pv) }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(b.hideKeyboard)
		})
		return
	}
	live.Show(func() bool { return !b.now.Short && !b.folded() }, func() {
		line := ui.Column().Style(s.Width(s.Fill))
		if b.docks {
			line.Style(live.Style(func() s.Attr {
				m := b.unfolded()
				if m >= .999 {
					return s.Of()
				}
				return s.Of(s.Height(max(1, (b.metaHeight()+6)*m)), s.Opacity(opensUp(m)), s.Overflow(s.Clip))
			}))
		}
		line.Children(b.meta)
	})
}

// opensUp is how much of what belongs to the open box shows while it opens, m
// being how far it is.
func opensUp(m float32) float32 { return max(0, min(1, (m-.35)/.65)) }

// steerKeys have Command+Return put the first message that waits into the turn
// while the user is not writing.
func (b composer) steerKeys() {
	live.Show(func() bool {
		if b.Draft || b.now.Asked || b.Sv == nil || len(b.Sv.Sched.QueuedTurns) == 0 || b.State.PaletteNav.PaletteOpen {
			return false
		}
		win := b.Host.EnsureLayout().ActiveWindow()
		return win != nil && win.FocusedBlockID == b.Blk.ID
	}, func() {
		steer := func() {
			if !ui.Current().FocusTakesText() {
				b.agentSteerFirstQueuedTurn(b.Blk.ID)
			}
		}
		ui.Shortcut(ui.Cmd, ui.KeyEnter, steer)
		if ui.Cmd != ui.Super {
			ui.Shortcut(ui.Super, ui.KeyEnter, steer)
		}
	})
}
