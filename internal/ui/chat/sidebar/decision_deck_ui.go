package sidebar

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// deck is what the Decision Deck shows while it is open: the chats that wait for
// the user, and the place of the one it is at.
type deck struct {
	queue []agentproto.Session
	at    int
}

// deckPen draws the Decision Deck.
type deckPen struct {
	*pen
	tones kit.AgentTones
}

// RenderDecisionDeckOverlay draws the Decision Deck over the window while it is
// open.
func (ctl *Controller) RenderDecisionDeckOverlay(p kit.Palette) {
	d := ctl.pen(p)
	shadow := s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(0, 0, 0, .34)}
	if kit.IsPhoneWorkspace() {
		shadow = s.BoxShadow{Y: -4, Blur: 20, Color: s.RGBA(0, 0, 0, .24)}
	}
	kit.Dialog(live.Field(func() *bool { return &ctl.palette.DecisionDeck.Open }), kit.DialogOpts{
		Key: "decision-deck", Title: d.tx.DecisionDeckTitle(), Width: 520, Radius: 14, Ground: d.surf.PopoverBg, Edge: d.surf.PopoverBorder,
		Shade: .38, Shadow: shadow, High: true, Head: 52, Shut: ctl.CloseDecisionDeck,
	}, func(panel ui.Element, room kit.DialogRoom) {
		v := &deckPen{pen: d, tones: kit.AgentChatTones(ctl.h.Material(), d.t, p)}
		live.Sync(func() {
			ctl.deck.queue = ctl.decisionDeckQueue()
			ctl.deck.at = ctl.syncDecisionDeckSelection(ctl.deck.queue)
		})
		v.head()
		v.edge()
		live.Show(func() bool { return len(ctl.deck.queue) == 0 }, v.allClear)
		live.Each(func() []*agentproto.Session {
			if at := ctl.deck.at; at >= 0 && at < len(ctl.deck.queue) {
				return []*agentproto.Session{&ctl.deck.queue[at]}
			}
			return nil
		}, func(sess *agentproto.Session) string { return sess.ID }, func(id string, sess func() *agentproto.Session) {
			card := &deckCard{deckPen: v, id: id, sess: sess, now: live.Memo(func() asked {
				return asked{id: id, unread: sess().HasUnread, SessionPreview: ctl.h.SessionPreviewInfo(id)}
			})}
			most := func() float32 { return 520 }
			if room.Sheet {
				most = room.Height
			}
			ui.ScrollView().Style(wide, s.Shrink(1), s.MinHeight(0), s.MaxHeight(most)).Children(card.draw)
			if !d.touch {
				card.hints()
			}
			card.keys(panel)
		})
	})
}

func (v *deckPen) edge() {
	ui.Box().Style(wide, stays, s.Height(.5), s.Background(v.surf.PopoverBorder))
}

// box is the ground of a part of a card.
func (v *deckPen) box(pad ...float32) ui.Element {
	return ui.Column().Style(wide, s.Padding(pad[0], pad[1:]...), s.Radius(8), s.Background(v.surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(v.surf.PopoverBorder))
}

func (v *deckPen) head() {
	ctl, tx := v.ctl, v.tx
	n := live.Of(func() int { return len(ctl.deck.queue) })
	icon := func(label string, press func(), draw func(tone s.Color)) {
		btn := ui.ButtonBase().Label(label).Tooltip(label).Style(
			s.Width(26), s.Height(26), s.Radius(6), centre, stays, kit.Hovered(s.Background(v.p.Hover)), s.Pressed(s.Background(v.p.Pressed)),
		).OnClick(press)
		btn.Children(func() { draw(v.tones.Secondary) })
	}
	ui.Row().Style(wide, s.Height(46), stays, s.Padding(0, 14), s.Gap(8)).Children(func() {
		v.line(tx.DecisionDeckTitle(), kit.FontReading, kit.WeightStrong, v.p.Text).Style(stays)
		live.Show(func() bool { return n() > 0 }, func() {
			ui.Box().Style(s.Padding(2, 7), s.Radius(99), s.Background(v.surf.SegmentTrackBg), s.BorderWidth(.5), s.BorderColor(v.surf.PopoverBorder), stays).Children(func() {
				v.line(live.Of(func() string { return tx.DecisionDeckCounter(ctl.deck.at+1, len(ctl.deck.queue)) }), kit.FontCaption, kit.WeightMedium, v.tones.Secondary).Style(digits)
			})
		})
		ui.Spacer()
		live.Show(func() bool { return n() > 1 }, func() {
			icon(tx.DecisionDeckPrev(), func() { ctl.stepDecisionDeck(ctl.deck.queue, -1) }, func(tone s.Color) { kit.BackIcon.DrawView(12, tone, 0, true) })
			icon(tx.DecisionDeckNext(), func() { ctl.stepDecisionDeck(ctl.deck.queue, 1) }, func(tone s.Color) { kit.ForwardIcon.DrawView(12, tone, 0, true) })
		})
		live.Show(func() bool { return n() > 0 }, func() {
			v.actButton(actSize{high: 26, pad: 9, radius: 6, font: kit.FontLabel}, act{label: tx.DecisionDeckOpenSession(), run: ctl.openFromDeck})
		})
		icon(tx.UsageClose(), ctl.CloseDecisionDeck, func(tone s.Color) { kit.CloseIcon.StandardView(tone) })
	})
}

// openFromDeck leaves the deck for the chat it is at.
func (ctl *Controller) openFromDeck() {
	if id := ctl.palette.DecisionDeck.SelectedID; id != "" {
		ctl.openChat(id)
	}
	ctl.CloseDecisionDeck()
}

// allClear says that nothing waits for the user.
func (v *deckPen) allClear() {
	ui.Column().Style(wide, s.Padding(28, 20), s.Gap(10), middle).Children(func() {
		kit.RenderRingMark(pixelart.RingDone, 35, v.states.Completed)
		v.line(v.tx.DecisionDeckAllClear(), kit.FontHeading, kit.WeightStrong, v.p.Text)
		ui.Text(v.tx.DecisionDeckAllClearHint()).Style(s.FontSize(kit.FontBody), s.TextColor(v.tones.Secondary))
		v.actButton(deckAct, act{label: v.tx.DecisionDeckDone(), main: true, run: v.ctl.CloseDecisionDeck})
	})
}

// deckCard is one of the chats of the deck.
type deckCard struct {
	*deckPen
	id   string
	sess func() *agentproto.Session
	now  func() asked
}

func (v *deckCard) draw() {
	ui.Column().Style(wide, s.Padding(16, 16, 18), s.Gap(12), s.MinWidth(0)).Children(func() {
		v.title()
		v.edge()
		type part struct {
			kind  string
			quick bool
		}
		live.From(func() part { a := v.now(); return part{a.StatusKind, a.CanQuickApprove} }, func(is part) {
			switch is.kind {
			case "pending":
				v.waits(is.quick)
			case "error", "stalled":
				v.failed()
			default:
				v.done()
			}
		})
	})
}

// title tells which chat it is, and where it works with what.
func (v *deckCard) title() {
	ctl, tx := v.ctl, v.tx
	ui.Column().Style(s.Gap(5), s.MinWidth(0)).Children(func() {
		live.From(func() string { return ctl.sessionTitle(tx, v.sess()) }, func(title string) {
			ctl.h.RenderSessionTitleMarkdown(SessionTitleMarkdownOpts{
				Session: *ui.Untrack(v.sess), Source: title, FontSize: kit.FontHeading, FontWeight: kit.WeightStrong, MaxLines: 2, TextColor: v.p.Text,
			}).Style(s.MinWidth(0))
		})
		type facts struct {
			project, engine, engineLabel string
			checkout                     kit.SessionCheckoutDisplay
		}
		live.From(func() facts {
			sess := v.sess()
			proj, known := ctl.h.FindProject(sess.ProjectID)
			f := facts{checkout: kit.ResolveSessionCheckoutDisplay(*sess, ctl.projectBranch(sess, proj, false)), engine: ctl.effectiveSessionEngine(*sess)}
			f.engineLabel = ctl.h.EngineDisplayLabel(tx, f.engine)
			if known {
				f.project = kit.ProjectDisplayName(tx, proj)
			}
			return f
		}, func(f facts) {
			ui.Row().Style(s.Gap(6), s.Wrap(true), s.MinWidth(0)).Children(func() {
				if f.project != "" {
					v.line(f.project, kit.FontLabel, kit.WeightMedium, v.tones.Secondary)
				}
				if f.checkout.Label != "" || f.checkout.IsWorktree {
					kit.RenderSessionCheckoutTag(kit.SessionCheckoutTagOpts{
						Dark: v.t.Dark, Palette: v.p, Display: f.checkout, FontSize: kit.FontLabel, IconSize: 11, PillHeight: 16,
						LabelColor: v.tones.Tertiary, Shrink: 2, Tooltip: kit.SessionCheckoutTooltip(tx, f.checkout),
					})
				}
				kit.EngineBrandIcon(f.engine).DrawView(13, kit.EngineBrandColor(f.engine, v.t.Dark, v.tones.Secondary, false, false), 0, false).
					Style(stays).Label(f.engineLabel).Tooltip(f.engineLabel)
			})
		})
	})
}

// said shows what the chat asks for or said last.
func (v *deckCard) said(lines int, high float32) {
	live.Show(func() bool { return v.now().Snippet != "" }, func() {
		v.box(10, 12).Children(func() {
			v.snippet(v.now, snippetSize{lines: lines, font: kit.FontBody, high: high}, func(asked) s.Color { return v.p.Text })
		})
	})
}

// offer is something to do with the chat of a card, and its key. The end of the
// deck names it with hint.
type offer struct {
	key           ui.Key
	label, hint   string
	main, refuses bool
}

func (v *deckCard) offers() (all []offer) {
	tx, a := v.tx, v.now()
	waits, broken := a.StatusKind == "pending", a.StatusKind == "error" || a.StatusKind == "stalled"
	if waits && a.CanQuickApprove {
		all = append(all, offer{key: ui.KeyY, label: tx.DecisionDeckAllow(), hint: "Y " + tx.DecisionDeckAllow(), main: true})
		if a.CanRememberRule && a.PendingRulePattern != "" {
			all = append(all, offer{key: ui.KeyA, label: tx.DecisionDeckAllowRememberPattern(a.PendingRulePattern), hint: "A " + tx.SidebarHoverAllowRemember()})
		}
		deny := tx.DecisionDeckDeny()
		if strings.TrimSpace(v.ctl.palette.DecisionDeck.SteerDraft) != "" {
			deny = tx.DecisionDeckDenySteer()
		}
		all = append(all, offer{key: ui.KeyN, label: deny, hint: "N " + tx.DecisionDeckDeny(), refuses: true})
	}
	if broken && a.CanRetry {
		all = append(all, offer{key: ui.KeyR, label: tx.DecisionDeckRetry(), hint: "R " + tx.DecisionDeckRetry(), main: true})
	}
	if a.CanSettle {
		all = append(all, offer{key: ui.KeyE, label: tx.DecisionDeckSettle(), hint: "E " + tx.DecisionDeckSettle(), main: !broken})
	}
	if a.unread && !waits {
		all = append(all, offer{key: ui.KeyS, label: tx.DecisionDeckMarkRead(), hint: "S " + tx.DecisionDeckMarkRead()})
	}
	return all
}

// take does what the card offers at a key.
func (v *deckCard) take(key ui.Key) {
	ctl, dd, a := v.ctl, &v.ctl.palette.DecisionDeck, v.now()
	if !slices.ContainsFunc(v.offers(), func(o offer) bool { return o.key == key }) {
		return
	}
	switch key {
	case ui.KeyY:
		ctl.respond(a, "accept", "", "")
	case ui.KeyA:
		ctl.respond(a, "accept", a.PendingRulePattern, "")
	case ui.KeyN:
		note := strings.TrimSpace(dd.SteerDraft)
		dd.SteerDraft = ""
		ctl.respond(a, "decline", "", note)
	case ui.KeyR:
		dd.ModelPickerOpen = false
		ctl.h.RetrySessionQuick(v.id, "", "", "")
	case ui.KeyE:
		ctl.h.SetSessionSettled(v.id, true)
	case ui.KeyS:
		ctl.h.SetSessionUnread(v.id, false)
	}
}

// buttons are those offers that have one of the keys, with more after the first.
func (v *deckCard) buttons(more func(), keys ...ui.Key) {
	live.From(func() []offer {
		return slices.DeleteFunc(v.offers(), func(o offer) bool { return !slices.Contains(keys, o.key) })
	}, func(all []offer) {
		if len(all) == 0 {
			return
		}
		ui.Row().Style(wide, s.Gap(8), s.Wrap(true)).Children(func() {
			for i, o := range all {
				v.actButton(deckAct, act{label: o.label, main: o.main, refuses: o.refuses, run: func() { v.take(o.key) }})
				if i == 0 && more != nil {
					more()
				}
			}
		})
	})
}

// keys has the keys of the keyboard do what the card offers, and go through the
// others.
func (v *deckCard) keys(panel ui.Element) {
	for _, key := range []ui.Key{ui.KeyY, ui.KeyA, ui.KeyN, ui.KeyR, ui.KeyE, ui.KeyS} {
		panel.OverlayShortcut(0, key, func() { v.take(key) })
	}
	step := func(by int, keys ...ui.Key) {
		for _, key := range keys {
			panel.OverlayShortcut(0, key, func() { v.ctl.stepDecisionDeck(v.ctl.deck.queue, by) })
		}
	}
	step(-1, ui.KeyLeft, ui.KeyK)
	step(1, ui.KeyRight, ui.KeyJ)
	panel.OverlayShortcut(0, ui.KeyO, v.ctl.openFromDeck)
}

// hints name the keys at the end of the deck.
func (v *deckCard) hints() {
	v.edge()
	live.From(func() (hints []string) {
		if len(v.ctl.deck.queue) > 1 {
			hints = append(hints, "←/→ "+v.tx.DecisionDeckNext())
		}
		for _, o := range v.offers() {
			hints = append(hints, o.hint)
		}
		return append(hints, "O "+v.tx.DecisionDeckOpenSession(), "Esc "+v.tx.UsageClose())
	}, func(hints []string) {
		ui.Row().Style(wide, stays, s.Padding(8, 14), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, hint := range hints {
				v.hint(hint)
			}
		})
	})
}

// field is a line for the user to write in. send takes what is written.
func (v *deckCard) field(text func() *string, hint string, send func()) {
	v.box(0, 10).Style(s.Direction(s.Horizontal), s.Width(s.Auto), takes, s.Height(34), middle).Children(func() {
		ui.TextInputBase(live.Field(text)).Placeholder(hint).OnSubmit(func() {
			if strings.TrimSpace(*text()) != "" {
				send()
			}
		}).Label(hint).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(v.p.Text), s.PlaceholderColor(v.tones.Tertiary))
	})
}

// waits asks for what the chat waits for: whether it may do something, or an
// answer that is given in the chat.
func (v *deckCard) waits(quick bool) {
	type state struct {
		title, reason string
		risk          agentproto.ApprovalRiskLevel
	}
	live.From(func() state {
		a := v.now()
		return state{cmp.Or(a.StatusTitle, v.tx.SidebarPreviewPending()), a.RiskReason, a.RiskLevel}
	}, func(at state) {
		ui.Row().Style(wide, s.Gap(8), s.Wrap(true)).Children(func() {
			v.line(at.title, kit.FontBody, kit.WeightStrong, v.states.Pending)
			if at.risk != "" {
				v.riskPill(at.risk, at.reason)
			}
		})
	})
	v.said(5, 1.45)
	if quick {
		ui.Row().Style(wide).Children(func() {
			v.field(func() *string { return &v.ctl.palette.DecisionDeck.SteerDraft }, v.tx.DecisionDeckSteerPlaceholder(), func() { v.take(ui.KeyN) })
		})
		v.buttons(nil, ui.KeyY, ui.KeyA, ui.KeyN)
	} else {
		ui.Column().Style(s.Gap(8), s.MinWidth(0), s.Align(s.Start)).Children(func() {
			ui.Text(v.tx.DecisionDeckWaitingInputHint()).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(v.tones.Secondary), s.MinWidth(0))
			v.actButton(deckAct, act{label: v.tx.DecisionDeckOpenSession(), main: true, run: v.ctl.openFromDeck})
		})
	}
	v.rules()
}

// rules are what the project allows without asking.
func (v *deckCard) rules() {
	ctl, dd := v.ctl, &v.ctl.palette.DecisionDeck
	rules := live.Memo(func() []agentproto.ProjectApprovalRule {
		proj, _ := ctl.h.FindProject(v.sess().ProjectID)
		return proj.ApprovalRules
	})
	live.Show(func() bool { return len(rules()) > 0 }, func() {
		open, count := live.Of(func() bool { return dd.RulesExpanded }), live.Of(func() string { return v.tx.DecisionDeckRulesCount(len(rules())) })
		v.box(8, 10).Style(s.Background(v.surf.SegmentTrackBg.Alpha(.7)), s.Gap(6)).Children(func() {
			ui.ButtonBase().Label(count).Style(wide, s.Height(22), s.Gap(6), s.Justify(s.Start)).OnClick(func() { dd.RulesExpanded = !dd.RulesExpanded }).Children(func() {
				kit.RenderAgentTraceChevron(open, v.tones.Secondary)
				v.line(count, kit.FontLabel, kit.WeightMedium, v.tones.Secondary).Style(takes)
			})
			live.Show(open, func() {
				live.Each(rules, func(r agentproto.ProjectApprovalRule) string { return r.ID }, func(id string, rule func() agentproto.ProjectApprovalRule) {
					ui.Row().Style(wide, s.Padding(4, 6), s.Radius(6), s.Gap(8), s.Background(v.surf.PopoverBg), s.BorderWidth(.5), s.BorderColor(v.surf.PopoverBorder)).Children(func() {
						v.line(live.Of(func() string { return rule().Pattern }), kit.FontLabel, kit.WeightRegular, v.p.Text).Style(takes)
						revoke := v.tx.DecisionDeckRuleRevoke()
						ui.ButtonBase().Label(revoke).Tooltip(revoke).Style(
							s.Height(20), s.Padding(0, 7), s.Radius(5), centre, stays, kit.Hovered(s.Background(v.p.Hover)), s.Pressed(s.Background(v.p.Pressed)),
						).OnClick(func() { ctl.h.RemoveProjectApprovalRule(v.sess().ProjectID, id) }).Children(func() {
							v.line(revoke, kit.FontCaption, kit.WeightMedium, v.states.Failed)
						})
					})
				})
			})
		})
	})
}

// failed says what went wrong, and offers to try again, also with another model.
func (v *deckCard) failed() {
	ctl, dd := v.ctl, &v.ctl.palette.DecisionDeck
	live.From(func() [2]string { a := v.now(); return [2]string{a.StatusKind, a.StatusTitle} }, func(at [2]string) {
		tone := v.states.Pending
		if at[0] == "error" {
			tone = v.states.Failed
		}
		v.box(10, 12).Style(s.Background(tone.Alpha(.10)), s.BorderColor(tone.Alpha(.30)), s.Gap(5)).Children(func() {
			v.line(cmp.Or(at[1], v.tx.SidebarPreviewFailed()), kit.FontBody, kit.WeightStrong, tone)
			v.snippet(v.now, snippetSize{lines: 4, font: kit.FontBody, high: 1.45}, func(asked) s.Color { return v.p.Text })
		})
	})
	v.changes(live.Memo(func() SessionPreview { return v.now().SessionPreview }))
	models := live.Memo(func() []RetryModelOption {
		if !v.now().CanRetry {
			return nil
		}
		return ctl.h.AlternateModelsForSession(*v.sess())
	})
	v.buttons(func() {
		live.Show(func() bool { return len(models()) > 0 }, func() {
			v.actButton(deckAct, act{label: v.tx.DecisionDeckSwitchModelRetry(), run: func() { dd.ModelPickerOpen = !dd.ModelPickerOpen }})
		})
	}, ui.KeyR, ui.KeyE)
	live.Show(func() bool { return dd.ModelPickerOpen && len(models()) > 0 }, func() {
		v.box(8).Style(s.Gap(4)).Children(func() {
			live.From(models, func(all []RetryModelOption) {
				for _, to := range all {
					ui.ButtonBase().Label(to.Label).Style(
						wide, s.Height(28), stays, s.Padding(0, 10), s.Radius(6), s.Gap(6), s.Justify(s.Start), kit.Hovered(s.Background(v.p.Hover)), s.Pressed(s.Background(v.p.Pressed)),
					).OnClick(func() {
						dd.ModelPickerOpen = false
						ctl.h.RetrySessionQuick(v.id, to.Engine, to.Model, "")
					}).Children(func() {
						kit.EngineBrandIcon(to.Engine).StandardView(v.tones.Secondary).Style(stays)
						v.line(to.Label, kit.FontLabel, kit.WeightMedium, v.p.Text).Style(takes)
					})
				}
			})
		})
	})
}

func decisionDeckReviewStatus(tx locales.Messages, sess *agentproto.Session, prev SessionPreview, states kit.SidebarSessionColors) (string, s.Color) {
	planReady := prev.StatusKind == "plan_ready" || (prev.StatusKind == "" && kit.SessionHasPlanReady(*sess))
	title, tone := prev.StatusTitle, states.Completed
	if planReady {
		tone = states.PlanReady
	}
	switch {
	case title != "":
	case planReady:
		title = tx.SidebarStatusPlanReady()
	case sess.HasUnread:
		title = tx.SidebarUnreadResult()
	default:
		title = tx.SidebarPreviewLatestReply()
	}
	return title, tone
}

// done shows what the chat did, and takes what it should do next.
func (v *deckCard) done() {
	type state struct {
		title string
		tone  s.Color
	}
	live.From(func() state {
		title, tone := decisionDeckReviewStatus(v.tx, v.sess(), v.now().SessionPreview, v.states)
		return state{title, tone}
	}, func(at state) {
		ui.Row().Style(wide, s.Gap(8), s.Wrap(true)).Children(func() {
			kit.RenderStatusDot(6, at.tone)
			v.line(at.title, kit.FontBody, kit.WeightStrong, at.tone)
		})
	})
	v.changes(live.Memo(func() SessionPreview { return v.now().SessionPreview }))
	v.said(4, 1.48)
	draft := func() *string { return &v.ctl.palette.DecisionDeck.ReplyDraft }
	send := func() {
		if text := strings.TrimSpace(*draft()); text != "" {
			*draft() = ""
			v.ctl.h.SendQuickReply(v.id, text)
		}
	}
	ui.Row().Style(wide, s.Gap(6)).Children(func() {
		v.field(draft, v.tx.DecisionDeckReplyPlaceholder(), send)
		v.actButton(deckAct, act{label: v.tx.DecisionDeckSendReply(), main: true, run: send})
	})
	v.buttons(nil, ui.KeyE, ui.KeyS)
}
