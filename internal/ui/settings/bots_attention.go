package settings

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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
	target   string
	loaded   bool
	loading  bool
	stale    bool // it changed while it was being read
	busy     int  // changes under way, which a read must not undo
	err      string
	view     agentproto.BotAttentionView
	guidance agentproto.BotGuidance
	text     string // the guidance as typed
	write    kit.MarkdownField
	typed    bool
	sayings  []agentproto.BotSayingView
}

func (s *Controller) openBotAttention() {
	s.Bots.Attention = botAttentionState{}
	s.navigateTo(s.Nav.Selected, botsAttentionPage, s.botComputerTarget())
}

func (s *Controller) botAttentionChanged(serverID string) {
	st := &s.Bots.Attention
	if st.target != serverID || s.Nav.Subpage != botsAttentionPage {
		return
	}
	if st.stale = st.loading; !st.loading {
		s.readBotAttention(serverID)
	}
}

// readBotAttention reads the three parts of the page from its computer.
func (s *Controller) readBotAttention(target string) {
	st := &s.Bots.Attention
	st.loading = true
	b := s.host.Bots()
	b.AttentionAsync(target, func(view agentproto.BotAttentionView, err error) {
		if st.target != target {
			return
		}
		st.loading, st.loaded, st.err = false, true, ""
		if err != nil {
			st.err = s.host.FormatBotError(err)
		} else if st.busy == 0 {
			st.view = view
		}
		if st.stale {
			st.stale = false
			s.readBotAttention(target)
		}
	})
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
func (s *Controller) setBotSense(tx locales.Messages, target string, change func(*agentproto.BotSenses)) {
	st := &s.Bots.Attention
	before := st.view.Senses
	change(&st.view.Senses)
	st.busy++
	s.host.Bots().SetSensesAsync(target, st.view.Senses, func(view agentproto.BotAttentionView, err error) {
		if st.target == target {
			st.busy--
			if err != nil {
				st.view.Senses = before
			} else if st.busy == 0 {
				st.view = view
			}
		}
		if err != nil {
			s.host.QueueToast("error", tx.BotsKnow(), s.host.FormatBotError(err))
		}
	})
}

func (s *Controller) saveBotGuidance(tx locales.Messages, target, text string) {
	st := &s.Bots.Attention
	st.busy++
	s.host.Bots().SetGuidanceAsync(target, text, func(g agentproto.BotGuidance, err error) {
		if st.target == target {
			st.busy--
			if err == nil {
				st.guidance, st.text, st.typed = g, g.Text, false
			}
		}
		if err != nil {
			s.host.QueueToast("error", tx.BotsKnowGuidance(), s.host.FormatBotError(err))
		}
	})
}

func (s *Controller) botAttentionSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	st := &s.Bots.Attention
	if st.target != target {
		*st = botAttentionState{target: target}
	}
	if !st.loaded && !st.loading {
		s.readBotAttention(target)
	}
	kit.SettingsHeading(c, p, tx.BotsKnowNow(), true)
	if !st.loaded || st.err != "" {
		s.botPageWaits(c, p, card, st.err, st.loading, func() { s.readBotAttention(target) })
		return
	}
	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("bots-situation")).FillWidth().MinWidth(0).Padding(12, 0).Children(func() {
			kit.MarkdownText(c, st.view.Situation, kit.MarkdownThemeOf(s.host, c, kit.MarkdownNotes, kit.FontBody)).FillWidth()
		})
	})
	kit.SettingsFootnote(c, p, tx.BotsKnowNowNote())

	kit.SettingsHeading(c, p, tx.BotsKnowSenses(), false)
	kit.SettingsCard(c, card, func() {
		senses := st.view.Senses
		for i, row := range []struct {
			key, title, note string
			off              bool
			set              func(x *agentproto.BotSenses, off bool)
		}{
			{"front", tx.BotsKnowFront(), tx.BotsKnowFrontNote(), senses.FrontOff, func(x *agentproto.BotSenses, off bool) { x.FrontOff = off }},
			{"pace", tx.BotsKnowPace(), tx.BotsKnowPaceNote(), senses.PaceOff, func(x *agentproto.BotSenses, off bool) { x.PaceOff = off }},
			{"outside", tx.BotsKnowOutside(), tx.BotsKnowOutsideNote(), senses.OutsideOff, func(x *agentproto.BotSenses, off bool) { x.OutsideOff = off }},
			{"acts", tx.BotsKnowActs(), tx.BotsKnowActsNote(), senses.ActsOff, func(x *agentproto.BotSenses, off bool) { x.ActsOff = off }},
			{"words", tx.BotsKnowWords(), tx.BotsKnowWordsNote(), senses.WordsOff, func(x *agentproto.BotSenses, off bool) { x.WordsOff = off }},
		} {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			kit.SettingsRow(c, p, row.title, row.note, func() {
				on := !row.off
				kit.SettingsSwitchKeyed(c.Key("bots-sense-"+row.key), &on).Label(row.title).OnChange(func() {
					off := !on
					s.setBotSense(tx, target, func(x *agentproto.BotSenses) { row.set(x, off) })
				})
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.BotsKnowForget(), tx.BotsKnowForgetNote(), func() {
			kit.SettingsButton(c, "bots-attention-forget", p, tx.BotsWatchForgetYes()).Disabled(st.busy > 0).OnClick(func() {
				s.host.OpenDeviceConfirmModal(tx.BotsKnowForgetTitle(), tx.BotsKnowForgetAsk(), tx.BotsWatchForgetYes(), func() {
					st.busy++
					s.host.Bots().ClearAttentionAsync(target, func(err error) {
						if st.target == target {
							st.busy--
						}
						if err != nil {
							s.host.QueueToast("error", tx.BotsKnowForget(), s.host.FormatBotError(err))
							return
						}
						s.readBotAttention(target)
					})
				})
			})
		})
	})

	kit.SettingsHeading(c, p, tx.BotsKnowGuidance(), false)
	kit.SettingsCard(c, card, func() {
		ui.Column(c.Key("bots-guidance")).FillWidth().MinWidth(0).Padding(10, 0).Gap(8).Children(func() {
			if kit.SettingsMarkdownArea(c, "bots-guidance-text", &st.write, &st.text, kit.MarkdownFieldOpts{
				Theme: kit.MarkdownThemeOf(s.host, c, kit.MarkdownNotes, kit.FontBody), Label: tx.BotsKnowGuidance(), MinLines: 6,
			}) {
				st.typed = true
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0)
				if st.guidance.Edited {
					kit.SettingsButton(c, "bots-guidance-reset", p, tx.BotsKnowGuidanceReset()).Disabled(st.busy > 0).OnClick(func() {
						s.saveBotGuidance(tx, target, "")
					})
				}
				kit.SettingsPrimaryButton(c, "bots-guidance-save", p, tx.BotsKnowGuidanceSave()).Disabled(!st.typed || st.busy > 0).OnClick(func() {
					s.saveBotGuidance(tx, target, strings.TrimSpace(st.text))
				})
			})
		})
	})
	kit.SettingsFootnote(c, p, tx.BotsKnowGuidanceNote())

	kit.SettingsHeading(c, p, tx.BotsKnowSaid(), false)
	kit.SettingsCard(c, card, func() {
		if len(st.sayings) == 0 {
			ui.Text(c, tx.BotsKnowSaidEmpty()).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted).Padding(12, 0)
			return
		}
		for i, say := range st.sayings {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			s.renderBotSaying(c, p, tx, target, say)
		}
	})
}

// botSayingState is how a message of a bot stands, and its tone.
func botSayingState(tx locales.Messages, p kit.Palette, say agentproto.BotSayingView) (string, ui.Color) {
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

// renderBotSaying is one thing a bot wanted to say of its own accord: who,
// how it stands, the words, why, and what the user made of it.
func (s *Controller) renderBotSaying(c *ui.Context, p kit.Palette, tx locales.Messages, target string, say agentproto.BotSayingView) {
	st := &s.Bots.Attention
	name := ""
	if at := slices.IndexFunc(s.host.Bots().All(), func(e agentchat.BotEntry) bool { return e.ID == say.BotID }); at >= 0 {
		name = s.host.Bots().All()[at].Name
	}
	state, tone := botSayingState(tx, p, say)
	ui.Column(c.Key("bots-saying-"+say.ID)).FillWidth().MinWidth(0).Padding(10, 0).Gap(4).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			if name != "" {
				ui.Text(c, name).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).Shrink(0)
			}
			ui.Text(c, state).FontSize(kit.FontLabel).TextColor(tone).Shrink(0)
			ui.Box(c).Grow(1).MinWidth(0)
			ui.Text(c, kit.FormatRelativeAge(tx, c.Now(), say.AtMs)).FontSize(kit.FontLabel).TextColor(p.Tertiary).Shrink(0)
		})
		if say.Text != "" {
			ui.Text(c, say.Text).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Text).MaxLines(3)
		}
		if say.Reason != "" {
			ui.Text(c, tx.BotsKnowWhy(say.Reason)).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted)
		}
		if say.State != agentproto.BotSayingSaid {
			return
		}
		judged := say.Taken == agentproto.BotTakenUseful || say.Taken == agentproto.BotTakenUnneeded
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			if taken := botSayingTaken(tx, say.Taken); taken != "" {
				ui.Text(c, taken).FontSize(kit.FontLabel).TextColor(p.Muted)
			}
			ui.Box(c).Grow(1).MinWidth(0)
			if judged {
				return
			}
			react := func(taken string) func() {
				return func() {
					s.host.Bots().ReactToSayingAsync(target, agentproto.BotSayingReactInput{BotID: say.BotID, ID: say.ID, Taken: taken}, func(err error) {
						if err != nil {
							s.host.QueueToast("error", tx.BotsKnowSaid(), s.host.FormatBotError(err))
							return
						}
						for i := range st.sayings {
							if st.sayings[i].ID == say.ID {
								st.sayings[i].Taken = taken
							}
						}
					})
				}
			}
			kit.SettingsButton(c, "bots-saying-useful-"+say.ID, p, tx.BotsKnowUseful()).OnClick(react(agentproto.BotTakenUseful))
			kit.SettingsButton(c, "bots-saying-unneeded-"+say.ID, p, tx.BotsKnowNotNeeded()).OnClick(react(agentproto.BotTakenUnneeded))
		})
	})
}
