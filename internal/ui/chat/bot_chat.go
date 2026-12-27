package chat

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// The chat with a bot reads like a messenger. This file draws its turns: what
// the two said as bubbles, cards for what needs the user, and short lines for
// what the bot did in between. The list around the turns, with its scrolling,
// loading, and selection, is the one every chat has.

type botLineKind uint8

const (
	botLineBot   botLineKind = iota // a bubble of the bot
	botLineUser                     // a bubble of the user
	botLineEvent                    // a short line in the middle
	botLineCard                     // something for the user to answer
	botLineMade                     // something the bot made to look at
)

// botLine is one thing in the chat. after and before tell draw that the same
// speaker has a bubble right above and right under it.
type botLine struct {
	kind botLineKind
	draw func(c *ui.Context, after, before bool)
}

// botTurn lays out one turn of the chat.
type botTurn struct {
	a     *Controller
	rc    *chatPaneRenderCtx
	st    *chatTurnSegState
	lines []botLine
	// worked is true from the first step of the turn on. What the bot says
	// before it, such as "On it", is said to the user; later notes are work.
	worked bool
	// asked is true for a turn the user started.
	asked bool
	// routine is the line with the name of the routine that began the turn.
	// What it looked at is behind that line.
	routine *botAct
	// folder holds the bot's own files.
	folder string
	// pats are the double taps on the bot's face that have no line yet, and
	// name is whose face it is.
	pats []int64
	name string
	// said is what the bot said last, nil once the user wrote after it.
	said *AgentRenderItem
}

// renderBotTurn draws one turn of a bot's chat.
func (a *Controller) renderBotTurn(c *ui.Context, rc *chatPaneRenderCtx, turn []AgentTurnSegment, st *chatTurnSegState) {
	b := &botTurn{a: a, rc: rc, st: st}
	if e, ok := a.Host.Bots().FindByChat(rc.Sess.ID); ok {
		b.folder = e.Folder
		b.pats, b.name = patsAfter(e.Pats, botTurnEnd(rc.Sv, st.prev)), e.Name
		if len(st.prev) == 0 {
			// Older ones belong to what is not loaded.
			b.pats = patsAfter(e.Pats, botTurnTime(rc.Sv, turn))
		}
	}
	if at := botTurnTime(rc.Sv, turn); at > 0 && kit.ChatTimeShows(botTurnTime(rc.Sv, st.prev), at) {
		b.lines = append(b.lines, botLine{kind: botLineEvent, draw: func(c *ui.Context, _, _ bool) { kit.RenderChatTime(c, rc.Tx, at, c.Now(), rc.Tones.Tertiary) }})
	}
	if len(turn) > 0 && rc.Sv.OlderPull.EarlierSteps[turn[0].TurnID] != nil {
		turnID := turn[0].TurnID
		b.lines = append(b.lines, botLine{kind: botLineEvent, draw: func(c *ui.Context, _, _ bool) {
			a.renderAgentEarlierSteps(c, AgentTimelineTraceCtx{P: rc.P, Tones: rc.Tones, Tx: rc.Tx, Pv: rc.Pv, Sv: rc.Sv}, rc.Sess.ID, turnID)
		}})
	}
	for i, seg := range turn {
		b.patted(botTurnTime(rc.Sv, turn[i:i+1]))
		b.segment(seg, turn[i+1:])
		*st.segIdx++
	}
	if st.isLatestTurn && rc.Sv.Interrupted {
		b.event("stopped-"+rc.Sess.ID, &botAct{icon: kit.AgentStopIcon, text: rc.Tx.BotsStopped()})
	}
	if st.isLatestTurn {
		b.patted(math.MaxInt64)
	}
	if len(b.lines) == 0 {
		return
	}
	// Counted by kind, a bubble stays the same one when a line for what the bot
	// did comes in before it.
	seen, nth := map[botLineKind]int{}, make([]int, len(b.lines))
	for i, l := range b.lines {
		seen[l.kind]++
		nth[i] = seen[l.kind]
	}
	rc.Pv.renderRows(c, timelineRows{
		key: rc.Blk.ID + ":bot:" + st.turnGroupKey, first: st.turnGroupKey, n: len(b.lines),
		est:  func(int) float32 { return 64 },
		draw: func(i int) { b.drawLine(c, i, nth[i]) },
	})
}

func (l botLine) speaker() botLineKind {
	if l.kind == botLineMade {
		return botLineBot
	}
	return l.kind
}

func (b *botTurn) drawLine(c *ui.Context, i, nth int) {
	l := b.lines[i]
	spoke := botSpokeLast(b.st.prev) // who said the line above
	if i > 0 {
		spoke = b.lines[i-1].speaker()
	}
	after := i > 0 && b.lines[i-1].kind == l.kind
	before := i+1 < len(b.lines) && b.lines[i+1].kind == l.kind
	top := kit.BotTurnGap
	switch {
	case i == 0:
		top = 0
	case after && (l.kind == botLineBot || l.kind == botLineUser):
		top = kit.BotBubbleGap
	}
	speaker := l.speaker()
	first := speaker != spoke
	ui.Column(c.Key([2]int{int(l.kind), nth})).FillWidth().MinWidth(0).Margin(top, 0, 0, 0).Children(func() {
		says := func() { l.draw(c, after, before) }
		switch speaker {
		case botLineEvent, botLineCard:
			says()
		default:
			b.a.renderBotSpeaker(c, b.rc, speaker == botLineUser, first, says)
		}
	})
}

// botSpokeLast is who said the last thing in a turn: the bot, the user, or
// neither, with a card or a line for what happened.
func botSpokeLast(turn []AgentTurnSegment) botLineKind {
	if len(turn) == 0 {
		return botLineEvent
	}
	switch seg := turn[len(turn)-1]; {
	case seg.UserItem != nil && !IsInternalSchedulerHandoffPrompt(seg.UserItem.Text):
		return botLineUser
	case seg.AnswerItem != nil && agentSegmentAnswerReady(seg.AnswerItem):
		return botLineBot
	case isBotTimelineRow(seg.NotificationItem) && seg.NotificationItem.Source != botAutoStartSource && seg.NotificationItem.Source != botLiveRunSource:
		return botLineCard
	}
	return botLineEvent
}

// renderBotSpeaker draws what the bot or the user says next to their picture,
// which only the first of several things said in one go has. The bot's picture
// opens its profile.
func (a *Controller) renderBotSpeaker(c *ui.Context, rc *chatPaneRenderCtx, mine, first bool, says func()) {
	if !first {
		kit.RenderSpeaker(c, mine, nil, says)
		return
	}
	e, ok := a.Host.Bots().FindByChat(rc.Sess.ID)
	kit.RenderSpeaker(c, mine, func() {
		switch {
		case mine:
			pic, known := a.Host.Bots().UserPicture()
			kit.RenderUserPicture(c, kit.UserPicture{BotAvatarImage: pic, Loading: !known}, kit.SpeakerSide)
		case ok:
			open := ui.ButtonBase(c.Key("bot-picture")).Size(kit.SpeakerSide, kit.SpeakerSide).Radius(kit.BotPictureRadius(kit.SpeakerSide)).
				TabStop(false).Label(rc.Tx.BotsProfileOpen(e.Name))
			// Only the bot at the end of the chat moves.
			face := kit.BotFace{BotAvatar: e.Avatar, Picture: a.Host.Bots().Picture(e), ID: e.ID, Still: true}
			open.Children(func() { kit.RenderBotPicture(c, face, kit.SpeakerSide) })
			kit.BindTouchClick(c, open, func() {
				a.Host.TouchHapticSelection(c)
				a.Host.ShowBotProfile()
			})
		}
	}, says)
}

// segment lays out one part of the turn. then is what follows it.
func (b *botTurn) segment(seg AgentTurnSegment, then []AgentTurnSegment) {
	switch {
	case seg.UserItem != nil:
		if it := seg.UserItem; !IsInternalSchedulerHandoffPrompt(it.Text) {
			b.asked, b.said = true, nil
			emoji := ""
			if !isBotAside(it) { // what the turn goes on to do is not about it
				emoji = botReaction(then, b.folder)
			}
			b.lines = append(b.lines, botLine{kind: botLineUser, draw: func(c *ui.Context, after, before bool) { b.a.renderBotUserBubble(c, b.rc, it, emoji, after, before) }})
		}
		return
	case seg.CompactionItem != nil:
		return
	case seg.NotificationItem != nil:
		b.notice(seg.NotificationItem)
		return
	}
	ended := seg.AnswerItem != nil && agentSegmentAnswerReady(seg.AnswerItem) || !seg.IsActive
	b.work(seg.TraceItems, ended)
	if seg.AnswerItem != nil {
		// Like somebody texting, it sends each message whole.
		if agentSegmentAnswerReady(seg.AnswerItem) && !(seg.IsActive && agentTurnItemRunning(seg.AnswerItem)) {
			b.says(seg.AnswerItem)
		} else {
			b.rc.Pv.Creating.streamingActive = true
		}
	}
}

// notice draws a row the projection of the chat made.
func (b *botTurn) notice(it *AgentRenderItem) {
	rc := b.rc
	args := botTimelineRowArgs{T: rc.T, P: rc.P, Tones: rc.Tones, Tx: rc.Tx, Session: rc.Sess, Item: it}
	switch it.Source {
	case botAutoStartSource, botLiveRunSource:
		if name := FirstSingleLine(it.Text); name != "" {
			b.routine = &botAct{icon: kit.ClockIcon, text: name}
			b.event("routine-"+it.ID, b.routine)
		}
	case agentproto.TurnItemSourceBotHello:
	case botVoiceSource:
		b.voice(it.ID, *it.SchedulerEvent.Bot.Voice)
	case botCardSource:
		if icon, outcome := b.a.botCardOutcome(args); outcome != "" {
			b.event("card-"+it.ID, botCardAct(args, icon, outcome))
		}
	default:
		b.card(func(c *ui.Context) { b.a.renderBotTimelineRow(c, args) })
	}
}

// work draws one stretch of work: what the bot said before it began, what it
// changed, what is worth a look, and one line for the rest.
func (b *botTurn) work(items []*AgentRenderItem, ended bool) {
	var steps []*AgentRenderItem
	flush := func(ended bool) {
		for _, act := range botActs(b.rc.Tx, b.rc.Proj.RootPath, b.folder, steps, ended) {
			if act.quiet && b.routine != nil {
				b.routine.steps = append(b.routine.steps, act.steps...)
				continue
			}
			b.event(act.key, &act)
		}
		steps = nil
	}
	for _, it := range items {
		switch {
		case it == nil, isBotHook(it):
		case botEvent(it) != "":
			flush(true)
			switch botEvent(it) {
			case agentproto.BotEventNewChat:
				b.event(agentchat.ItemKey(it), &botAct{icon: kit.RefreshIcon, text: b.rc.Tx.BotsStartedOver()})
			case agentproto.BotEventChatRecreated:
				b.event(agentchat.ItemKey(it), &botAct{icon: kit.RefreshIcon, text: b.rc.Tx.BotsChatRecreated()})
			}
		case it.Kind == agentproto.TurnItemKindAnsweredInput:
			flush(true)
			markAnsweredInputItemSeen(b.st.seenAnswered, it)
			b.answered(it)
		case botRichItem(it):
			flush(true)
			b.worked = true
			b.rich(it)
		case botPhotoPath(it) != "":
			flush(true)
			b.worked = true
			b.photo(it)
		case botSpoken(it) != nil:
			flush(true)
			b.worked = true
			b.voice(agentchat.ItemKey(it), *botSpoken(it))
		case botOpenedRoom(it):
			flush(true)
			b.worked = true
			opened, _ := botRoomOpened(it)
			b.room(opened)
		case agentIsToolTraceItem(it):
			b.worked = true
			steps = append(steps, it)
		case b.asked && !b.worked && (it.Kind == "commentary" || it.Kind == "assistant") && it.Completed && strings.TrimSpace(it.Text) != "":
			b.says(it)
		}
	}
	flush(ended)
}

func (b *botTurn) card(draw func(c *ui.Context)) {
	b.lines = append(b.lines, botLine{kind: botLineCard, draw: func(c *ui.Context, _, _ bool) { draw(c) }})
}

func (b *botTurn) says(it *AgentRenderItem) {
	if b.said != nil && b.said.TurnID == it.TurnID && agentproto.RepeatsReply(b.said.Text, it.Text) {
		return // a quick answer beside the turn said so already
	}
	b.said = it
	b.lines = append(b.lines, botLine{kind: botLineBot, draw: func(c *ui.Context, after, before bool) { b.a.renderBotBubble(c, b.rc, it, after, before) }})
}

func (b *botTurn) event(key string, act *botAct) {
	b.lines = append(b.lines, botLine{kind: botLineEvent, draw: func(c *ui.Context, _, _ bool) { b.a.renderBotAct(c, b.rc, key, *act) }})
}

// rich draws an item that shows something: a picture or a view the bot made,
// or a session it proposes, which is for the user to answer.
func (b *botTurn) rich(it *AgentRenderItem) {
	rc := b.rc
	line, kind := botLineMade, AgentTimelineTools
	if it.Kind == agentproto.TurnItemKindSessionProposal {
		line, kind = botLineCard, AgentTimelineSchedulerEvent
	}
	b.lines = append(b.lines, botLine{kind: line, draw: func(c *ui.Context, _, _ bool) {
		box := ui.Column(c).FillWidth().MinWidth(0)
		if line == botLineCard { // as wide as the other cards, and where they stand
			box.MaxWidth(kit.BotCardWidth).AlignSelf(ui.Center)
		}
		box.Children(func() {
			b.a.RenderAgentTimelineGroup(c, AgentTimelineTraceCtx{
				T: rc.T, P: rc.P, Tones: rc.Tones, Tx: rc.Tx, Pv: rc.Pv, BlockID: rc.Blk.ID, Sv: rc.Sv,
				ProjectRoot: rc.Proj.RootPath, TraceKey: "bot-rich-" + agentchat.ItemKey(it),
			}, AgentTimelineGroup{Kind: kind, Key: agentchat.ItemKey(it), Items: []*AgentRenderItem{it}}, false, false, 0)
		})
	}})
}

// answered draws a question the bot asked and what the user chose.
func (b *botTurn) answered(it *AgentRenderItem) {
	if it.AnsweredInput == nil {
		return
	}
	for _, q := range it.AnsweredInput.Questions {
		key := agentchat.ItemKey(it) + ":" + q.ID
		question, answer := strings.TrimSpace(q.Question), strings.Join(it.AnsweredInput.Answers[q.ID], b.rc.Tx.ListSeparator())
		if q.IsSecret && answer != "" {
			answer = "••••••"
		}
		plain := func(kind botLineKind, part, text string) {
			if text == "" {
				return
			}
			b.lines = append(b.lines, botLine{kind: kind, draw: func(c *ui.Context, after, before bool) {
				mine := kind == botLineUser
				_, tone := kit.BubbleColors(c.Theme().Dark, mine)
				kit.RenderChatBubble(c, "bot-"+part+"-"+key, kit.ChatBubble{Mine: mine, After: after, Before: before, Glass: b.a.botChatGlass(c)}).Children(func() {
					ui.Text(c, text).FontSize(b.a.Host.ContentFontSize()).LineHeight(b.a.Host.ProseLineHeight()).TextColor(tone).Selectable()
				})
			}})
		}
		plain(botLineBot, "asked", question)
		plain(botLineUser, "answer", answer)
	}
}

// botPopsWithin is how soon after the bot was busy a new message has come from
// that work, and was not only scrolled to.
const botPopsWithin = 1500 * time.Millisecond

// renderBotBubble draws something the bot said.
func (a *Controller) renderBotBubble(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem, after, before bool) {
	key := agentchat.ItemKey(it)
	reactions := a.reactionsOn(rc, it, false)
	a.renderBubbleRow(c, rc, it, reactions, false, func() ui.Element {
		bubble := kit.RenderChatBubble(c, "bot-says-"+key, kit.ChatBubble{After: after, Before: before, Glass: a.botChatGlass(c)}).Shrink(1)
		if botWide(it.Text) {
			bubble.MaxWidth(kit.BotChatColumn)
		}
		shown := reactions.shown("", true)
		if !shown.Empty() {
			bubble.Margin(0, 0, kit.ReactionDrop, 0)
		}
		// What it has just sent pops in.
		kit.PopIn(c, bubble, c.Now().Sub(rc.Pv.botBusyAt) < botPopsWithin, a.Host.AgentMotionDisabled(c))
		return bubble.Children(func() {
			kit.RenderReactions(c, rc.P, shown)
			kit.RenderBubbleQuote(c, it.Quote, rc.Tones.Secondary)
			a.renderAgentAssistantItem(c, agentAssistantItemArgs{
				T: rc.T, P: rc.P, Tones: rc.Tones, Tx: rc.Tx, Pv: rc.Pv, BlockID: rc.Blk.ID, Sv: rc.Sv, ProjectRoot: rc.Proj.RootPath, Item: it,
			})
		})
	})
	a.renderBotWhy(c, rc, it)
}

// botChatGlass reports that the window's material shows behind the chat. The
// phone's page is solid.
func (a *Controller) botChatGlass(c *ui.Context) bool {
	return a.Host.Material() == 0 && !kit.IsPhoneWorkspace(c)
}

// botWide reports text with a table or a block of code, which needs the whole
// width of the chat.
func botWide(text string) bool {
	return strings.Contains(text, "```") || strings.Contains(text, "\n|") || strings.HasPrefix(text, "|")
}

// renderBotUserBubble draws something the user said.
func (a *Controller) renderBotUserBubble(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem, emoji string, after, before bool) {
	key := agentchat.ItemKey(it)
	reactions := a.reactionsOn(rc, it, true)
	a.renderBubbleRow(c, rc, it, reactions, true, func() ui.Element {
		bubble := kit.RenderChatBubble(c, "user-says-"+key, kit.ChatBubble{Mine: true, After: after, Before: before}).Shrink(1)
		shown := reactions.shown(emoji, false)
		if !shown.Empty() {
			bubble.Margin(0, 0, kit.ReactionDrop, 0)
		}
		return bubble.Children(func() {
			kit.RenderReactions(c, rc.P, shown)
			a.darkScope(c, func(t *ui.Theme, p kit.Palette, tones kit.AgentTones) {
				body := ui.Box(c).MinWidth(0)
				a.renderAgentUserMessageBody(c, body, agentUserMsgBodyArgs{
					Tones: tones, P: p, Tx: rc.Tx, Sv: rc.Sv, Pv: rc.Pv, Item: it, hideSteerBadge: true, toBot: true,
					location: a.AgentMessageLocation(rc.Blk.ID, rc.Proj.RootPath),
				})
			})
			if it.DetailMeta.DetailTruncated {
				a.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{T: rc.T, P: rc.P, Tones: rc.Tones, Tx: rc.Tx, SessionID: rc.Sess.ID, Sv: rc.Sv, Item: it, Key: "user-pull-" + key})
			}
		})
	})
}

// darkScope draws in the dark theme, which the user's bubbles have in both.
func (a *Controller) darkScope(c *ui.Context, draw func(t *ui.Theme, p kit.Palette, tones kit.AgentTones)) {
	kit.InUserBubble(c, a.Host.ThemePalette(true, kit.Colors(true)), func(t *ui.Theme, p kit.Palette) {
		draw(t, p, a.Host.AgentChatTones(t, p))
	})
}

// renderBubbleRow puts a bubble on its side of the chat. Next to it a pointer
// over it finds the time, Copy, and the emoji; on the phone a long press does.
func (a *Controller) renderBubbleRow(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem, reactions botReactions, mine bool, bubble func() ui.Element) {
	key := agentchat.ItemKey(it)
	row := ui.Row(c.Key("bubble-row-" + key)).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center)
	if mine {
		row.Justify(ui.End)
	}
	text := strings.TrimSpace(it.Text)
	if kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c) {
		row.Children(func() {
			el := bubble().MaxWidthPercent(96)
			if text == "" {
				return
			}
			a.Host.AttachAdaptiveContextMenuLazy(c, rc.P, el, "bubble-menu-"+key, a.bubbleTime(c, rc, it), func() []kit.ActionSheetItem {
				icon := kit.CopyIcon
				items := []kit.ActionSheetItem{{Label: rc.Tx.AgentCopyMessage(), Icon: &icon, Run: func() { c.Services().WriteClipboard(text) }}}
				if it.Unasked != nil {
					icon := kit.InfoIcon
					items = append(items, kit.ActionSheetItem{Label: rc.Tx.BotsWhyNow(), Icon: &icon, Run: func() { *botWhyOpen(c, key) = true }})
				}
				if reactions.key != "" {
					picker := reactions.picker(reactionPickerSide, func() {})
					items = slices.Insert(items, 0, kit.ActionSheetItem{Reactions: &picker})
				}
				return items
			})
		})
		return
	}
	meta := func() {
		copied := agentItemCopyState(c, rc.Sv, key)
		el := ui.Row(c.Key("bubble-meta-" + key)).Shrink(0).Gap(4).AlignItems(ui.Center)
		target := float32(0)
		if !rc.Pv.ScrollAnchor.ScrollMoving && row.Hovered() || copied || reactions.key != "" && *reactionPickerOpen(c, key) ||
			it.Unasked != nil && *botWhyOpen(c, key) {
			target = 1
		}
		if vis := turnActionVisibility(el, "bubble-vis", target, a.Host.AgentMotionDisabled(c)); vis < .999 {
			el.Opacity(vis)
		}
		el.Children(func() {
			clock := func() {
				ui.Text(c, a.bubbleTime(c, rc, it)).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(rc.Tones.Tertiary).SingleLine()
			}
			if mine {
				clock()
			}
			if reactions.key != "" {
				reactions.button(c, key)
			}
			if it.Unasked != nil {
				a.botWhyButton(c, rc, key)
			}
			if text != "" && it.Completed {
				renderTurnCopyButton(c, agentTurnCopyOpts{
					Tones: rc.Tones, P: rc.P, btnKey: "bubble-copy-" + key, swapKey: "bubble-copy-swap-" + key,
					copyLabel: rc.Tx.AgentCopyMessage(), copiedLabel: rc.Tx.AgentCopiedMessage(), textToCopy: text,
					copied: copied, DisableMotion: a.Host.AgentMotionDisabled(c), Sv: rc.Sv, ItemID: key,
				})
			}
			if !mine {
				clock()
			}
		})
	}
	row.Children(func() {
		if mine {
			meta()
		}
		bubble()
		if !mine {
			meta()
		}
	})
}

func (a *Controller) bubbleTime(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem) string {
	ms := botItemTime(rc.Sv, it)
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Local().Format("15:04")
}

// renderBotAct draws a short line in the middle of the chat. A line with steps
// opens them. A line for a started session draws a compact task entry instead.
func (a *Controller) renderBotAct(c *ui.Context, rc *chatPaneRenderCtx, key string, act botAct) {
	if act.sessionID != "" && a.renderBotWorkAct(c, rc, key, act) {
		return
	}
	if act.text == "" {
		return
	}
	stateKey := "bot-act:" + key
	open := rc.Sv.Disclosures.WorkedFor[stateKey]
	font := kit.FontLabel
	if kit.IsPhoneWorkspace(c) {
		font = kit.FontBody
	}
	ui.Column(c.Key("bot-act-" + key)).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
		line := ui.ButtonBase(c.Key("bot-act-line")).MinHeight(font*1.4+6).Padding(2, 9).Radius(9).Gap(7).AlignItems(ui.Center).MinWidth(0).MaxWidthPercent(92).Label(act.text)
		tone := rc.Tones.Tertiary
		if !act.opens() {
			line.TabStop(false).FocusRing(false).Role(ui.RoleText)
		} else {
			line.Expanded(open)
			if line.Pressed() || kit.TouchHover(c, line) || open {
				tone = rc.Tones.Secondary
			}
			kit.ApplyHoverColorTransition(c, line)
			kit.BindTouchClick(c, line, func() {
				a.Host.TouchHapticSelection(c)
				if rc.Sv.Disclosures.WorkedFor == nil {
					rc.Sv.Disclosures.WorkedFor = map[string]bool{}
				}
				rc.Sv.Disclosures.WorkedFor[stateKey] = !open
				rc.Sv.Disclosures.DisclosureExpandSeq++
			})
		}
		line.Children(func() {
			act.icon.DrawView(c, font+1, tone, 0, true).Shrink(0)
			ui.Text(c, act.text).FontSize(font).LineHeight(1.4).TextColor(tone).TextAlign(ui.Center).MaxLines(2).Ellipsis("…").MinWidth(0)
		})
		if act.opens() {
			a.renderBotSteps(c, rc, act.steps, open, font)
		}
	})
}

func (a *Controller) renderBotSteps(c *ui.Context, rc *chatPaneRenderCtx, steps []string, open bool, font float32) {
	clip := ui.Box(c.Key("bot-act-steps")).MinWidth(0).MaxWidthPercent(92)
	target := kit.BoolToFloat(open)
	at := target
	if !a.Host.AgentMotionDisabled(c) {
		at = clip.AnimateTo("open", target, kit.MotionDisclosureAnimForMode(kit.MotionContextMode(c)))
	}
	if at < .002 {
		return
	}
	clip.Children(func() {
		box := ui.Column(c.Key("bot-act-steps-in")).MinWidth(0).MaxWidth(420).Margin(5, 0, 4, 0).Padding(9, 13).Gap(4).Radius(12).
			Background(rc.P.Text.Alpha(.03)).Border(1, rc.P.Border.Alpha(.7))
		box.Children(func() {
			for i, s := range botStepList(rc.Tx, steps) {
				ui.Text(c.Key(i), s).FontSize(font).LineHeight(1.45).TextColor(rc.Tones.Secondary).MaxLines(2).Ellipsis("…").MinWidth(0)
			}
		})
		if at < .999 {
			clip.Height((box.LayoutBounds().H + 9) * at).ClipY().Opacity(at)
		}
	})
}

// patted puts a line where the user patted the bot, up to a moment.
func (b *botTurn) patted(until int64) {
	for len(b.pats) > 0 && b.pats[0] <= until {
		text := b.rc.Tx.BotsPatted(b.name)
		b.lines = append(b.lines, botLine{kind: botLineEvent, draw: func(c *ui.Context, _, _ bool) { kit.RenderChatNote(c, text, b.rc.Tones.Tertiary) }})
		b.pats = b.pats[1:]
	}
}

// patsAfter are the pats later than a moment.
func patsAfter(pats []int64, ms int64) []int64 {
	i := slices.IndexFunc(pats, func(p int64) bool { return p > ms })
	if ms <= 0 || i < 0 {
		return nil
	}
	return pats[i:]
}

// botTurnEnd is when the last thing in a turn was said or done.
func botTurnEnd(sv *SessionView, turn []AgentTurnSegment) int64 {
	for i := range turn {
		if ms := botTurnTime(sv, turn[len(turn)-1-i:len(turn)-i]); ms > 0 {
			return ms
		}
	}
	return 0
}

// botTurnTime is when a turn began, 0 when nothing in it tells.
func botTurnTime(sv *SessionView, turn []AgentTurnSegment) int64 {
	for _, seg := range turn {
		for _, it := range append([]*AgentRenderItem{seg.UserItem, seg.NotificationItem, seg.AnswerItem}, seg.TraceItems...) {
			if ms := botItemTime(sv, it); ms > 0 {
				return ms
			}
		}
	}
	return 0
}

// botItemTime is when something was said or done.
func botItemTime(sv *SessionView, it *AgentRenderItem) int64 {
	if it == nil {
		return 0
	}
	for _, ms := range []int64{it.SentAtMs, it.CompletedAtMs, it.StartedAtMs} {
		if ms > 0 {
			return ms
		}
	}
	if it.SchedulerEvent != nil && it.SchedulerEvent.CreatedAtMs > 0 {
		return it.SchedulerEvent.CreatedAtMs
	}
	if sv == nil || it.TurnID == "" {
		return 0
	}
	if ms := sv.Disclosures.TurnStartedAtMs[it.TurnID]; ms > 0 && it.Kind != "assistant" {
		return ms
	}
	return max(sv.Disclosures.TurnCompletedAtMs[it.TurnID], sv.Disclosures.TurnStartedAtMs[it.TurnID])
}
