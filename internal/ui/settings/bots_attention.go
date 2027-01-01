package settings

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// botsAttentionPage is what the bots of a computer know of the user: where
// the user is as a bot reads it, which senses are on, the lines every bot
// begins with, and what the bots said of their own accord with the reason. A
// page under Bots.
const botsAttentionPage = "bots_attention"

// botSayingsShown is how many of the bots' own messages the page lists.
const botSayingsShown = 30

type botAttentionState struct {
	botRead
	view     agentproto.BotAttentionView
	guidance agentproto.BotGuidance
	text     string // the guidance as typed
	write    *kit.MarkdownField
	typed    bool
	sayings  []agentproto.BotSayingView
}

func (s *Controller) openBotAttention() {
	s.Bots.Attention = botAttentionState{}
	s.goTo(pageRef{index: s.Nav.Selected, subpage: botsAttentionPage, target: s.botComputerTarget()})
}

// readBotAttention reads the three parts of the page from its computer.
func (s *Controller) readBotAttention(target string) {
	st, b := &s.Bots.Attention, s.host.Bots()
	readBots(s, &st.botRead, target, b.AttentionAsync, func(view agentproto.BotAttentionView) { st.view = view }, s.readBotAttention)
	b.GuidanceAsync(target, func(g agentproto.BotGuidance, err error) {
		if st.target != target || err != nil {
			return
		}
		st.guidance = g
		if !st.typed {
			st.text = g.Text
		}
	})
	b.SayingsAsync(target, agentproto.BotSayingsInput{Limit: botSayingsShown}, func(list []agentproto.BotSayingView, err error) {
		if st.target == target && err == nil {
			st.sayings = list
		}
	})
}

// setBotSense shows a switch at once and takes it back when the computer
// refuses.
func (s *page) setBotSense(change func(*agentproto.BotSenses)) {
	st := &s.Bots.Attention
	before := st.view.Senses
	change(&st.view.Senses)
	s.host.Bots().SetSensesAsync(s.target, st.view.Senses, botChange(s.Controller, &st.botRead, s.target, s.host.Tx().BotsKnow(),
		func() { st.view.Senses = before }, func(view agentproto.BotAttentionView) { st.view = view }))
}

func (s *page) saveBotGuidance(text string) {
	st := &s.Bots.Attention
	done := botChange(s.Controller, &st.botRead, s.target, s.host.Tx().BotsKnowGuidance(), func() {}, func(agentproto.BotGuidance) {})
	s.host.Bots().SetGuidanceAsync(s.target, text, func(g agentproto.BotGuidance, err error) {
		if done(g, err); err == nil && st.target == s.target {
			st.guidance, st.text, st.typed = g, g.Text, false
		}
	})
}

func (s *page) forgetBotAttention() {
	st := &s.Bots.Attention
	done := botChange(s.Controller, &st.botRead, s.target, s.host.Tx().BotsKnowForget(), func() {}, func(struct{}) {})
	s.host.Bots().ClearAttentionAsync(s.target, func(err error) {
		if done(struct{}{}, err); err == nil && st.target == s.target {
			s.readBotAttention(s.target)
		}
	})
}

func (s *page) botAttentionSettings(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Attention
	live.Sync(func() {
		if st.target != s.target || st.write == nil {
			*st = botAttentionState{botRead: botRead{target: s.target}, write: &kit.MarkdownField{}}
		}
		if !st.loaded && !st.loading {
			s.readBotAttention(s.target)
		}
	})
	kit.SettingsHeading(p, tx.BotsKnowNow(), true)
	s.onceRead(p, card, &st.botRead, s.readBotAttention, func() {
		kit.SettingsCard(card, func() {
			ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(12, 0)).Children(func() {
				live.From(func() string { return st.view.Situation }, func(now string) {
					kit.MarkdownText(now, kit.MarkdownThemeOf(s.host, kit.MarkdownNotes, kit.FontBody)).Style(style.Width(style.Fill))
				})
			})
		})
		kit.SettingsFootnote(p, tx.BotsKnowNowNote())
		s.renderBotSenses(p, card)
		s.renderBotGuidance(p, card)
		kit.SettingsHeading(p, tx.BotsKnowSaid(), false)
		kit.SettingsCard(card, func() {
			live.Show(func() bool { return len(st.sayings) == 0 }, func() { emptyNote(p, tx.BotsKnowSaidEmpty()) })
			ruled(p, func() []agentproto.BotSayingView { return st.sayings }, func(say agentproto.BotSayingView) string { return say.ID }, func(_ string, say func() agentproto.BotSayingView) {
				s.renderBotSaying(p, live.Read(say))
			})
		})
	})
}

// renderBotSenses are the switches for what the bots of the computer may notice.
func (s *page) renderBotSenses(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Attention
	kit.SettingsHeading(p, tx.BotsKnowSenses(), false)
	kit.SettingsCard(card, func() {
		for _, row := range []struct {
			key, title, note string
			off              func(x *agentproto.BotSenses) *bool
		}{
			{"front", tx.BotsKnowFront(), tx.BotsKnowFrontNote(), func(x *agentproto.BotSenses) *bool { return &x.FrontOff }},
			{"pace", tx.BotsKnowPace(), tx.BotsKnowPaceNote(), func(x *agentproto.BotSenses) *bool { return &x.PaceOff }},
			{"outside", tx.BotsKnowOutside(), tx.BotsKnowOutsideNote(), func(x *agentproto.BotSenses) *bool { return &x.OutsideOff }},
			{"acts", tx.BotsKnowActs(), tx.BotsKnowActsNote(), func(x *agentproto.BotSenses) *bool { return &x.ActsOff }},
			{"words", tx.BotsKnowWords(), tx.BotsKnowWordsNote(), func(x *agentproto.BotSenses) *bool { return &x.WordsOff }},
		} {
			toggleRow(p, "bots-sense-"+row.key, row.title, row.note, func() bool { return !*row.off(&st.view.Senses) }, func(on bool) {
				s.setBotSense(func(x *agentproto.BotSenses) { *row.off(x) = !on })
			})
			kit.SettingsRule(p)
		}
		kit.SettingsRow(p, tx.BotsKnowForget(), tx.BotsKnowForgetNote(), func() {
			kit.SettingsButton("bots-attention-forget", p, tx.BotsWatchForgetYes()).Disabled(live.Of(st.isBusy)).OnClick(func() {
				s.host.OpenDeviceConfirmModal(tx.BotsKnowForgetTitle(), tx.BotsKnowForgetAsk(), tx.BotsWatchForgetYes(), s.forgetBotAttention)
			})
		})
	})
}

// renderBotGuidance are the lines every bot of the computer begins with.
func (s *page) renderBotGuidance(p kit.Palette, card style.Color) {
	tx, st := s.host.Tx(), &s.Bots.Attention
	kit.SettingsHeading(p, tx.BotsKnowGuidance(), false)
	kit.SettingsCard(card, func() {
		ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(10, 0), style.Gap(8)).Children(func() {
			kit.SettingsMarkdownArea("bots-guidance-text", st.write, live.Field(func() *string { return &st.text }), kit.MarkdownFieldOpts{
				Theme: kit.MarkdownThemeOf(s.host, kit.MarkdownNotes, kit.FontBody), Label: tx.BotsKnowGuidance(), MinLines: 6,
				OnChange: func() { st.typed = true },
			})
			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Justify(style.End)).Children(func() {
				live.Show(func() bool { return st.guidance.Edited }, func() {
					kit.SettingsButton("bots-guidance-reset", p, tx.BotsKnowGuidanceReset()).Disabled(live.Of(st.isBusy)).OnClick(func() { s.saveBotGuidance("") })
				})
				kit.SettingsPrimaryButton("bots-guidance-save", p, tx.BotsKnowGuidanceSave()).Disabled(live.Of(func() bool { return !st.typed || st.isBusy() })).OnClick(func() {
					s.saveBotGuidance(strings.TrimSpace(st.text))
				})
			})
		})
	})
	kit.SettingsFootnote(p, tx.BotsKnowGuidanceNote())
}

// botSayingState is how a message of a bot stands, and its tone.
func botSayingState(tx locales.Messages, p kit.Palette, say agentproto.BotSayingView) (string, style.Color) {
	switch say.State {
	case agentproto.BotSayingHeld:
		return tx.BotsKnowStateHeld(), p.Warning
	case agentproto.BotSayingUnsaid:
		return tx.BotsKnowStateUnsaid(), p.Tertiary
	case agentproto.BotSayingBack:
		return tx.BotsKnowStateBack(), p.Tertiary
	}
	return tx.BotsKnowStateSaid(), p.Accent
}

// botSayingTaken says how the user took a message, empty when nothing is known.
func botSayingTaken(tx locales.Messages, taken string) string {
	switch taken {
	case agentproto.BotTakenOpened:
		return tx.BotsKnowTakenOpened()
	case agentproto.BotTakenActed:
		return tx.BotsKnowTakenActed()
	case agentproto.BotTakenAnswered:
		return tx.BotsKnowTakenAnswered()
	case agentproto.BotTakenLeft:
		return tx.BotsKnowTakenLeft()
	case agentproto.BotTakenPutAway:
		return tx.BotsKnowTakenPutAway()
	case agentproto.BotTakenUseful:
		return tx.BotsKnowTakenUseful()
	case agentproto.BotTakenUnneeded:
		return tx.BotsKnowTakenNotNeeded()
	}
	return ""
}

// judgeBotSaying tells the bot what the user made of something it said.
func (s *page) judgeBotSaying(say agentproto.BotSayingView, taken string) {
	st := &s.Bots.Attention
	s.host.Bots().ReactToSayingAsync(s.target, agentproto.BotSayingReactInput{BotID: say.BotID, ID: say.ID, Taken: taken}, func(err error) {
		if err != nil {
			s.host.QueueToast("error", s.host.Tx().BotsKnowSaid(), s.host.FormatBotError(err))
			return
		}
		st.sayings = slices.Clone(st.sayings)
		for i := range st.sayings {
			if st.sayings[i].ID == say.ID {
				st.sayings[i].Taken = taken
			}
		}
	})
}

// renderBotSaying is one thing a bot wanted to say of its own accord: who,
// how it stands, the words, why, and what the user made of it.
func (s *page) renderBotSaying(p kit.Palette, say agentproto.BotSayingView) {
	c, tx := ui.Current(), s.host.Tx()
	state, tone := botSayingState(tx, p, say)
	small := func(color style.Color) style.Attr {
		return style.Of(style.FontSize(kit.FontLabel), style.TextColor(color), style.NoShrink(true))
	}
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(10, 0), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8)).Children(func() {
			kit.SomeText(func() string {
				e, _ := s.host.Bots().Find(s.target, say.BotID)
				return e.Name
			}, small(p.Text), style.FontWeight(kit.WeightStrong))
			ui.Text(state).Style(small(tone))
			ui.Box().Style(style.Grow(1), style.MinWidth(0))
			ui.Text(live.Of(func() string { return kit.FormatRelativeAge(tx, c.Now(), say.AtMs) })).Style(small(p.Tertiary))
		})
		if say.Text != "" {
			ui.Text(say.Text).Style(style.FontSize(kit.FontBody), style.LineHeight(1.45), style.TextColor(p.Text), style.MaxLines(3))
		}
		if say.Reason != "" {
			ui.Text(tx.BotsKnowWhy(say.Reason)).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.4), style.TextColor(p.Muted))
		}
		if say.State != agentproto.BotSayingSaid {
			return
		}
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8)).Children(func() {
			if taken := botSayingTaken(tx, say.Taken); taken != "" {
				ui.Text(taken).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
			}
			ui.Box().Style(style.Grow(1), style.MinWidth(0))
			if say.Taken == agentproto.BotTakenUseful || say.Taken == agentproto.BotTakenUnneeded {
				return
			}
			kit.SettingsButton("bots-saying-useful-"+say.ID, p, tx.BotsKnowUseful()).OnClick(func() { s.judgeBotSaying(say, agentproto.BotTakenUseful) })
			kit.SettingsButton("bots-saying-unneeded-"+say.ID, p, tx.BotsKnowNotNeeded()).OnClick(func() { s.judgeBotSaying(say, agentproto.BotTakenUnneeded) })
		})
	})
}
