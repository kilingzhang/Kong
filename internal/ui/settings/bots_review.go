package settings

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// botReviewState is what the user types under Custom rules.
type botReviewState struct {
	Add  botRuleDraft
	Edit botRuleDraft // the rule with its ID is open for a change
}

type botRuleDraft struct {
	ID   string
	Text string
	// Kind is the place of its action in botRuleActions.
	Kind int
}

// botRuleActions are the two kinds of custom rules, in display order.
var botRuleActions = []string{agentproto.BotReviewAskFirst, agentproto.BotReviewAllow}

func botRuleActionLabel(tx locales.Messages, action string) string {
	if action == agentproto.BotReviewAllow {
		return tx.BotsReviewAllowRule()
	}
	return tx.BotsReviewAskRule()
}

func draftOfRule(r agentproto.BotReviewRule) botRuleDraft {
	return botRuleDraft{ID: r.ID, Text: r.Text, Kind: max(0, slices.Index(botRuleActions, r.Action))}
}

// OpenBotReview opens Auto-review in Settings, with a rule ready to change
// when ruleID names one.
func (s *Controller) OpenBotReview(ruleID string) {
	s.Bots.Review.Edit = botRuleDraft{}
	if r, ok := s.host.Bots().Review().Rule(ruleID); ok {
		s.Bots.Review.Edit = draftOfRule(r)
	}
	s.OpenSettingsCategory("bots")
}

func (s *Controller) saveBotReview(tx locales.Messages, next agentproto.BotReviewSettings) {
	s.host.Bots().SetReviewAsync(next, func(err error) {
		if err != nil {
			s.host.QueueToast("error", tx.BotsReview(), s.host.FormatBotError(err))
		}
	})
}

// botReviewRow is the switch for Auto Review.
func (s *Controller) botReviewRow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	b := s.host.Bots()
	set := b.Review()
	desc := tx.BotsReviewDesc()
	if !set.On {
		desc = tx.BotsReviewOffDesc()
	}
	kit.SettingsRow(c, p, tx.BotsReview(), desc, func() {
		on := set.On
		kit.SettingsSwitchKeyed(c.Key("bots-review"), &on).Label(tx.BotsReview()).Disabled(!b.AnyLoaded()).OnChange(func() {
			set.On = on
			s.saveBotReview(tx, set)
		})
	})
}

// renderBotReviewRules lists the custom rules, each with its buttons, and the
// form for a new one. While Auto Review is off they are kept and not shown.
func (s *Controller) renderBotReviewRules(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	b := s.host.Bots()
	set := b.Review()
	if !set.On || !b.AnyLoaded() {
		return
	}
	st := &s.Bots.Review
	kit.SettingsHeading(c, p, tx.BotsReviewRules(), false)
	kit.SettingsCard(c, card, func() {
		for _, r := range set.Rules {
			if st.Edit.ID == r.ID {
				s.botRuleForm(c, p, tx, set, &st.Edit)
			} else {
				s.botRuleRow(c, p, tx, set, r)
			}
			kit.SettingsRule(c, p)
		}
		if len(set.Rules) == 0 {
			ui.Text(c, tx.BotsReviewRulesEmpty()).FontSize(12.5).TextColor(p.Muted).Padding(11, 0)
			kit.SettingsRule(c, p)
		}
		s.botRuleForm(c, p, tx, set, &st.Add)
	})
	kit.SettingsFootnote(c, p, tx.BotsReviewRulesNote())
}

func (s *Controller) botRuleRow(c *ui.Context, p kit.Palette, tx locales.Messages, set agentproto.BotReviewSettings, r agentproto.BotReviewRule) {
	ui.Row(c.Key("bots-rule-"+r.ID)).FillWidth().Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(5).AlignItems(ui.Start).Children(func() {
			ui.Text(c, r.Text).FontSize(13).LineHeight(1.4).TextColor(p.Text).FillWidth().Selectable()
			kit.SettingsTagBadge(c, p, botRuleActionLabel(tx, r.Action))
		})
		kit.SettingsIconButton(c, "bots-rule-edit-"+r.ID, p, tx.BotsReviewRuleEdit(), kit.WSEditIcon).Tooltip(tx.BotsReviewRuleEdit()).OnClick(func() {
			s.Bots.Review.Edit = draftOfRule(r)
		})
		kit.SettingsIconButton(c, "bots-rule-delete-"+r.ID, p, tx.BotsReviewRuleDelete(), kit.WSTrashIcon).Tooltip(tx.BotsReviewRuleDelete()).OnClick(func() {
			s.saveBotReview(tx, set.WithoutRule(r.ID))
		})
	})
}

// botRuleForm describes one rule: a new one, or the one with the draft's ID.
func (s *Controller) botRuleForm(c *ui.Context, p kit.Palette, tx locales.Messages, set agentproto.BotReviewSettings, d *botRuleDraft) {
	changing := d.ID != ""
	key := "bots-rule-new"
	if changing {
		key = "bots-rule-form-" + d.ID
	}
	r := agentchat.NewBotReviewRule(d.Text, botRuleActions[d.Kind])
	if changing {
		r.ID = d.ID
	}
	next, err := set.WithRule(r)
	save := func() {
		if err == nil {
			*d = botRuleDraft{}
			s.saveBotReview(tx, next)
		}
	}
	_, _, _, motion, _ := s.host.AppearanceMirrors()
	ui.Column(c.Key(key)).FillWidth().Padding(12, 0).Gap(10).Children(func() {
		ui.Text(c, tx.BotsReviewRuleWhen()).FontSize(12.5).TextColor(p.Text)
		field := kit.SettingsTextArea(c, key+"-text", &d.Text, tx.BotsReviewRuleWhen(), 58, 160).Placeholder(tx.BotsReviewRuleHint()).MaxLength(agentproto.MaxBotReviewRuleRunes)
		field.OnTextKey(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyEnter && k.Mods&ui.Cmd != 0:
				save()
			case k.Key == ui.KeyEscape && changing:
				*d = botRuleDraft{}
			default:
				return false
			}
			return true
		})
		if changing {
			field.AutoFocus()
		}
		ui.Row(c).FillWidth().Gap(10).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.BotsReviewRuleThen()).FontSize(12.5).TextColor(p.Text).SingleLine().Shrink(0)
			labels := make([]string, len(botRuleActions))
			for i, action := range botRuleActions {
				labels[i] = botRuleActionLabel(tx, action)
			}
			seg := kit.SegmentedControlBase(c, key+"-kind", kit.MotionControlAnim(kit.MotionMode(*motion)), 10, false, &d.Kind, labels...).Label(tx.BotsReviewRuleThen())
			if kit.IsPhoneWorkspace(c) {
				seg.FillWidth()
			}
			ui.Box(c).Grow(1)
			if changing {
				kit.SettingsButton(c, key+"-cancel", p, tx.BotsReviewRuleCancel()).OnClick(func() { *d = botRuleDraft{} })
				kit.SettingsPrimaryButton(c, key+"-save", p, tx.BotsReviewRuleSave()).Disabled(err != nil).OnClick(save)
				return
			}
			kit.SettingsButton(c, key+"-add", p, tx.BotsReviewRuleAdd()).Disabled(err != nil).OnClick(save)
		})
		if r.Text != "" && err != nil {
			ui.Text(c, tx.BotsReviewRulesFull(agentproto.MaxBotReviewRules)).FontSize(11.5).TextColor(p.Danger)
		}
	})
}
