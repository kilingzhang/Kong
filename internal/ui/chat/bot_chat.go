package chat

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// botLine draws a line of a bot's chat. The list around the lines, with its
// scrolling, loading, and selection, is the one every chat has.
func (cp chatPane) botLine(key botLineKey, line func() botLine) {
	ui.Column().Style(s.MinWidth(0), s.MarginTop(live.Of(func() float32 { return line().Gap }))).Children(func() {
		part := func() {
			live.View(func() {
				live.Read(func() string { return line().Name })
				cp.botPart(live.Read(func() botPart { return line().Part }), line)
			})
		}
		if key.Kind == botLineEvent || key.Kind == botLineCard {
			part()
			return
		}
		cp.botSpeaker(key.Kind == botLineUser, live.Of(func() bool { return line().First }), part)
	})
}

// botPart draws what a line shows, which is the same thing for as long as the
// part stands.
func (cp chatPane) botPart(part botPart, line func() botLine) {
	now := ui.Untrack(line)
	item := live.Which(func() *AgentRenderItem { return line().Item })
	switch part {
	case botPartTime:
		live.From(func() int64 { return line().AtMs }, func(ms int64) { kit.RenderChatTime(cp.Tx, ms, ui.Current().Now(), cp.Tones.Tertiary) })
	case botPartEarlier:
		cp.earlierSteps(now.Name)
	case botPartNote:
		live.From(func() string { return line().Text }, func(text string) { kit.RenderChatNote(text, cp.Tones.Tertiary) })
	case botPartAct:
		cp.botAct(now.Name, live.Of(func() botAct { return line().Act }))
	case botPartSays:
		cp.botSays(item, line)
	case botPartSaid:
		cp.toldBot(item, line)
	case botPartPlain:
		cp.plainBubble(line)
	case botPartRow:
		botRow{cp, item}.render()
	case botPartRich:
		cp.botShows(item)
	case botPartPhoto:
		cp.botPhoto(item)
	case botPartVoice:
		cp.botVoice(now.Name, now.Voice, line)
	case botPartRoom:
		cp.roomCard(now.Room)
	}
}

// botSpeaker draws what the bot or the user says next to their picture, which
// only the first of several things said in one go has. The bot's picture opens
// its profile.
func (cp chatPane) botSpeaker(mine bool, first func() bool, says func()) {
	bots := cp.Host.Bots()
	kit.RenderSpeaker(mine, func() {
		if mine {
			live.Show(first, func() {
				live.From(func() kit.UserPicture {
					pic, known := bots.UserPicture()
					return kit.UserPicture{BotAvatarImage: pic, Loading: !known}
				}, func(pic kit.UserPicture) { kit.RenderUserPicture(pic, kit.SpeakerSide) })
			})
			return
		}
		live.Show(func() bool { _, ok := bots.FindByChat(cp.sid()); return ok && first() }, func() {
			open := ui.ButtonBase().Style(s.Width(kit.SpeakerSide), s.Height(kit.SpeakerSide), s.Radius(kit.BotPictureRadius(kit.SpeakerSide))).
				TabStop(false).Label(live.Of(func() string { e, _ := bots.FindByChat(cp.sid()); return cp.Tx.BotsProfileOpen(e.Name) }))
			// Only the bot at the end of the chat moves.
			open.Children(func() {
				live.From(func() kit.BotFace {
					e, _ := bots.FindByChat(cp.sid())
					return kit.BotFace{BotAvatar: e.Avatar, Picture: bots.Picture(e), ID: e.ID, Still: true}
				}, func(face kit.BotFace) { kit.RenderBotPicture(face, kit.SpeakerSide) })
			})
			kit.BindTouchClick(open, func() {
				kit.PlayTouchHapticSelection()
				cp.Host.ShowBotProfile()
			})
		})
	}, says)
}

// botShows draws an item that shows something: a picture or a view the bot made,
// or a session it proposes, which is for the user to answer.
func (cp chatPane) botShows(item *AgentRenderItem) {
	box := ui.Column().Style(s.MinWidth(0))
	kind := AgentTimelineTools
	if item.Kind == agentproto.TurnItemKindSessionProposal { // as wide as the other cards, and where they stand
		kind = AgentTimelineSchedulerEvent
		box.Style(s.Width(s.Fill), s.MaxWidth(kit.BotCardWidth), s.AlignSelf(s.Center))
	}
	key := agentchat.ItemKey(item)
	group := []AgentTimelineGroup{{Kind: kind, Key: key, Items: []*AgentRenderItem{item}}}
	box.Children(func() {
		traceSteps{chatPane: cp, Trace: "bot-rich-" + key}.groups(live.Just(group), 0)
	})
}

// botPopsWithin is how soon after the bot was busy a new message has come from
// that work, and was not only scrolled to.
const botPopsWithin = 1500 * time.Millisecond

// justCame reports that what is being made has come from the bot a moment ago.
func (cp chatPane) justCame() bool {
	return !cp.Written && (cp.Pv.botBusy || ui.Current().Now().Sub(cp.Pv.botBusyAt) < botPopsWithin)
}

// botBubble is a bubble on the side of who speaks; the caller fills it.
func (cp chatPane) botBubble(mine bool, line func() botLine) ui.Element {
	glass := !mine && cp.botChatGlass()
	bubble := kit.RenderChatBubble("bubble", kit.ChatBubble{Mine: mine, Glass: glass})
	return bubble.Style(live.Style(func() s.Attr { return kit.BubbleCorners(mine, line().After, line().Before) }))
}

func (cp chatPane) botWords(text string, tone s.Color) {
	ui.Text(text).Selectable().Style(s.FontSize(cp.Host.ContentFontSize()), s.LineHeight(cp.Host.ProseLineHeight()), s.TextColor(tone))
}

// plainBubble draws words that are no message: a question the bot asked, or what
// the user chose.
func (cp chatPane) plainBubble(line func() botLine) {
	mine := ui.Untrack(line).Key.Kind == botLineUser
	_, tone := kit.BubbleColors(cp.T.Dark, mine)
	cp.botBubble(mine, line).Children(func() {
		live.From(func() string { return line().Text }, func(text string) { cp.botWords(text, tone) })
	})
}

// botSays draws a message of the bot.
func (cp chatPane) botSays(item *AgentRenderItem, line func() botLine) {
	m := botMessage{chatPane: cp, Item: item, Line: line, why: cp.Pv.botWhy(agentchat.ItemKey(item))}
	m.reactions = live.Of(func() botReactions { return cp.reactionsOn(item, false) })
	shown := live.Of(func() kit.Reactions { return m.reactions().shown("", true) })
	m.render(shown, func(bubble ui.Element) {
		bubble.Style(s.When(live.Of(func() bool { return botWide(item.Text) }), s.MaxWidth(kit.BotChatColumn)))
		// What it has just sent pops in.
		kit.PopIn(bubble, cp.justCame(), false)
	}, func() {
		live.From(func() string { return item.Quote }, func(quote string) { kit.RenderBubbleQuote(quote, cp.Tones.Secondary) })
		never := live.Just(false)
		answerItem{chatPane: cp, Item: item, Hovered: never, Latest: never, Footer: never, Ended: never}.render()
	})
	m.reason()
}

// botChatGlass reports that the window's material shows behind the chat. The
// phone's page is solid.
func (a *Controller) botChatGlass() bool {
	return a.Host.Material() == 0 && !kit.IsPhoneWorkspace()
}

// botWide reports text with a table or a block of code, which needs the whole
// width of the chat.
func botWide(text string) bool {
	return strings.Contains(text, "```") || strings.Contains(text, "\n|") || strings.HasPrefix(text, "|")
}

// toldBot draws a message of the user.
func (cp chatPane) toldBot(item *AgentRenderItem, line func() botLine) {
	m := botMessage{chatPane: cp, Item: item, Line: line, Mine: true}
	m.reactions = live.Of(func() botReactions { return cp.reactionsOn(item, true) })
	shown := live.Of(func() kit.Reactions { return m.reactions().shown(line().Text, false) })
	m.render(shown, func(ui.Element) {}, func() {
		cp.inUserBubble(func(l look) {
			ui.Box().Style(s.MinWidth(0)).Children(func() {
				userMessage{look: l, Pv: cp.Pv, Sv: cp.Sv, At: cp.AgentMessageLocation(cp.Blk.ID, cp.Root), Item: item, HideSteerBadge: true, ToBot: true}.render()
			})
		})
		live.Show(func() bool { return item.DetailMeta.DetailTruncated }, func() { cp.itemPullStatus(item) })
	})
}

// botMessage is a message in the chat with what one can do about it.
type botMessage struct {
	chatPane
	Item      *AgentRenderItem
	Mine      bool
	Line      func() botLine
	reactions func() botReactions
	why       *botWhy // nil for what the user said
}

func (m botMessage) text() string { return strings.TrimSpace(m.Item.Text) }

func (m botMessage) clock() string {
	ms := botItemTime(m.Sv, m.Item)
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Local().Format("15:04")
}

// render puts the bubble on its side of the chat. Next to it a pointer over it
// finds the time, Copy, and the emoji; on the phone a long press does.
func (m botMessage) render(shown func() kit.Reactions, dress func(bubble ui.Element), fill func()) {
	touch := kit.UsesTouchControls() || kit.IsPhoneWorkspace()
	row := ui.Row().Style(s.MinWidth(0), s.Gap(6))
	if m.Mine {
		row.Style(s.Justify(s.End))
	}
	bubble := func() {
		el := m.botBubble(m.Mine, m.Line).Style(s.Shrink(1), s.MarginBottom(live.Of(func() float32 {
			if shown().Empty() {
				return 0
			}
			return kit.ReactionDrop
		})))
		dress(el)
		if touch {
			el.Style(s.MaxWidth(s.Percent(96)))
			if m.text() != "" {
				m.Host.AttachAdaptiveContextMenuLazy(m.P, el, "bubble-menu-"+agentchat.ItemKey(m.Item), m.clock(), m.menu)
			}
		}
		el.Children(func() {
			live.From(shown, func(r kit.Reactions) { kit.RenderReactions(m.P, r) })
			fill()
		})
	}
	row.Children(func() {
		if m.Mine && !touch {
			m.aside(row)
		}
		bubble()
		if !m.Mine && !touch {
			m.aside(row)
		}
	})
}

// menu is what a long press on the message offers.
func (m botMessage) menu() []kit.ActionSheetItem {
	c, text := ui.Current(), m.text()
	copies, asks := kit.CopyIcon, kit.InfoIcon
	var items []kit.ActionSheetItem
	if on := m.reactions(); on.key != "" {
		picker := on.picker(reactionPickerSide, func() {})
		items = append(items, kit.ActionSheetItem{Reactions: &picker})
	}
	items = append(items, kit.ActionSheetItem{Label: m.Tx.AgentCopyMessage(), Icon: &copies, Run: func() { c.WriteClipboard(text) }})
	if asksWhy(m.Item) {
		items = append(items, kit.ActionSheetItem{Label: m.Tx.BotsWhyNow(), Icon: &asks, Run: func() { m.why.Open = true }})
	}
	return items
}

// aside stands next to the bubble while the pointer is over the row.
func (m botMessage) aside(row ui.Element) {
	over, picking := kit.Over(row), kit.KeptOpen("bubble-react-"+agentchat.ItemKey(m.Item))
	copied, say := kit.SaysBriefly(turnCopyShown)
	el := ui.Row().Style(s.NoShrink(true), s.Gap(4))
	fadesTo(el, func() float32 {
		if over() && !m.Pv.Scroll.Active() || copied() || picking.Get() || asksWhy(m.Item) && m.why.Open {
			return 1
		}
		return 0
	})
	clock := func() {
		ui.Text(live.Of(m.clock)).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(m.Tones.Tertiary), s.SingleLine(true))
	}
	el.Children(func() {
		if m.Mine {
			clock()
		}
		live.Show(func() bool { return m.reactions().key != "" }, func() { m.reactButton(picking) })
		if !m.Mine {
			live.Show(func() bool { return asksWhy(m.Item) }, m.whyButton)
		}
		live.Show(func() bool { return m.text() != "" && m.Item.Completed }, func() {
			m.copyAction(m.Tx.AgentCopyMessage(), m.Tx.AgentCopiedMessage(), m.text, copied, say)
		})
		if !m.Mine {
			clock()
		}
	})
}

// botAct draws a short line in the middle of the chat. A line with steps opens
// them. A line for a started session draws a compact task entry instead.
func (cp chatPane) botAct(key string, act func() botAct) {
	work := botWork{chatPane: cp, Key: key, Target: cp.botWorkTarget(ui.Untrack(act).sessionID)}
	live.Show(func() bool { _, found := work.session(); return found }, func() { work.render(act) }, func() {
		live.Show(func() bool { return act().text != "" }, func() { cp.botActLine(key, act) })
	})
}

func (cp chatPane) botActLine(key string, act func() botAct) {
	stateKey := "bot-act:" + key
	open := live.Of(func() bool { return cp.Sv.Disclosures.WorkedFor[stateKey] && act().opens() })
	font := kit.FontLabel
	if kit.IsPhoneWorkspace() {
		font = kit.FontBody
	}
	label := live.Of(func() string { return act().text })
	words := func(tone func() s.Color) {
		live.From(func() kit.IconRef { return act().icon }, func(icon kit.IconRef) {
			icon.DrawView(font+1, tone, 0, true).Style(s.NoShrink(true))
		})
		ui.Text(label).Style(s.FontSize(font), s.LineHeight(1.4), s.TextColor(tone), s.TextAlign(s.Center), s.MaxLines(2), s.MinWidth(0))
	}
	room := s.Of(s.MinHeight(font*1.4+6), s.Padding(2, 9), s.Radius(9), s.Gap(7), s.MinWidth(0), s.MaxWidth(s.Percent(92)))
	ui.Column().Style(s.MinWidth(0), s.Align(s.Center)).Children(func() {
		live.Show(func() bool { return act().opens() }, func() {
			line := ui.ButtonBase().Style(room).Label(label).Expanded(open)
			over, down := kit.Over(line), kit.Down(line)
			kit.ApplyHoverColorTransition(line)
			kit.BindTouchClick(line, func() {
				kit.PlayTouchHapticSelection()
				cp.Pv.holdPlace()
				if cp.Sv.Disclosures.WorkedFor == nil {
					cp.Sv.Disclosures.WorkedFor = map[string]bool{}
				}
				cp.Sv.Disclosures.WorkedFor[stateKey] = !open()
			})
			line.Children(func() {
				words(live.Of(func() s.Color {
					if over() || down() || open() {
						return cp.Tones.Secondary
					}
					return cp.Tones.Tertiary
				}))
			})
		}, func() {
			ui.Row().Style(room, s.Justify(s.Center)).Children(func() { words(live.Just(cp.Tones.Tertiary)) })
		})
		kit.Reveal(stateKey, kit.MotionContextDisabled(), open, func() {
			live.From(func() []string { return botStepList(cp.Tx, act().steps) }, func(steps []string) { cp.botSteps(steps, font) })
		})
	})
}

func (cp chatPane) botSteps(steps []string, font float32) {
	ui.Column().Style(s.MinWidth(0), s.MaxWidth(420), s.Margin(5, 0, 4, 0), s.Padding(9, 13), s.Gap(4), s.Radius(12), s.AlignSelf(s.Center),
		s.Background(cp.P.Text.Alpha(.03)), s.BorderWidth(1), s.BorderColor(cp.P.Border.Alpha(.7))).Children(func() {
		for _, step := range steps {
			ui.Text(step).Style(s.FontSize(font), s.LineHeight(1.45), s.TextColor(cp.Tones.Secondary), s.MaxLines(2), s.MinWidth(0))
		}
	})
}
