package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// goalNow is the goal of a chat as its card has it.
type goalNow struct {
	agentGoalPresentation
	Working bool
	// Folds says that the goal's words are long, and show on one line at first.
	Folds bool
	// Summary and Evidence are how it came out.
	Summary, Evidence string
}

func (n goalNow) done() bool { return n.Status == "complete" || n.Status == "completed" }

// resumes reports whether the user can have the agent go on.
func (n goalNow) resumes() bool {
	return n.canResume && (!n.Working || n.Status == "paused" || n.pausedForBudget)
}

// goalNow is the goal as it is now, if there is one to show.
func (cp chatPane) goalNow() (n goalNow, ok bool) {
	sess := cp.Sess()
	goal := cp.EffectiveSessionGoal(cp.Sv, sess)
	if goal == nil {
		return n, false
	}
	n.Working = cp.agentGoalWorking(cp.Sv, sess)
	n.agentGoalPresentation = agentGoalPresentationOf(cp.Tx, goal, n.Working)
	if n.objective == "" {
		return n, false
	}
	cp.leaveGoalToHive(cp.Tx, &n.agentGoalPresentation, sess.ID)
	n.Folds = cp.goalObjectiveFolds(n.objective, sess.ID)
	if n.done() {
		if _, meta := AgentMergedGoalCompletedEvent(cp.Sv, goal); meta != nil {
			_, detail := toolcards.ResolveSchedulerEventCopy(cp.Tx, meta, meta.Title, meta.Detail)
			if summary, evidence, ok := toolcards.ParseGoalCompletedDetail(detail); ok {
				n.Summary, n.Evidence = summary, evidence
			} else {
				n.Summary = detail
			}
		}
	}
	return n, true
}

// RenderRoomGoal draws the goal card of the chat a hive lives in, above the
// hive's composer (docs/specs/hive.md 7.2).
func (a *Controller) RenderRoomGoal(blockID, sessionID string) {
	type chat struct {
		Blk *kit.UIBlock
		Sv  *SessionView
	}
	live.From(func() (at chat) {
		blk := a.Host.EnsureLayout().Blocks[blockID]
		if blk == nil || sessionID == "" || blk.SessionID != sessionID {
			return at
		}
		sess, ok := a.AgentFindSession(sessionID)
		if sv := a.State.Sessions[sessionID]; ok && !a.hiveSaidGoal(a.EffectiveSessionGoal(sv, sess), sessionID) {
			return chat{blk, sv}
		}
		return at
	}, func(at chat) {
		if at.Blk == nil {
			return
		}
		chatPane{look: a.lookHere(), Blk: at.Blk, Pv: a.State.EnsurePaneView(blockID), Sv: at.Sv, Sess: func() agentproto.Session {
			sess, _ := a.AgentFindSession(sessionID)
			return sess
		}}.goalLine()
	})
}

// goalCard is what the chat works towards, with how far it is.
type goalCard struct {
	chatPane
	now func() goalNow
	goalColors
	// low says that the keyboard leaves little room.
	low  func() bool
	padX func() float32
}

type goalColors struct {
	tone, ground, rim s.Color
	icon              kit.IconRef
}

// goalColors are those of the card of n, as opaque as the message box: the
// messages scroll under it.
func (l look) goalColors(n goalNow) goalColors {
	ground := l.surf().PopoverBg.Alpha(1)
	warns := func(tone s.Color, edge, edgeLight float32, icon kit.IconRef) goalColors {
		return goalColors{tone, ground.Mix(tone, kit.MapBoolFloat(l.T.Dark, .10, .055)).Alpha(1), tone.Alpha(kit.MapBoolFloat(l.T.Dark, edge, edgeLight)), icon}
	}
	switch {
	case n.done():
		return goalColors{tone: l.P.Success, ground: ground, icon: kit.StatusDoneIcon}
	case n.pausedForBudget:
		return warns(l.P.Warning, .36, .30, agentGoalIcon)
	case n.Status == "blocked":
		return warns(l.P.Danger, .34, .28, kit.StatusErrorIcon)
	case n.Status == "paused":
		return goalColors{tone: l.Tones.Secondary, ground: ground, icon: agentGoalIcon}
	}
	return goalColors{tone: l.P.Accent, ground: ground, icon: agentGoalIcon}
}

// goalLine is the card of the chat's goal, if it has one.
func (cp chatPane) goalLine() {
	now, has := live.Two(cp.goalNow)
	live.Show(has, func() {
		live.From(func() string { return now().Status }, func(string) {
			d := goalCard{chatPane: cp, now: now, goalColors: cp.goalColors(ui.Untrack(now))}
			keyboard := live.Of(func() bool { vp := cp.Host.Viewport(); return vp.DockedComposer && vp.KeyboardOpen })
			d.low = live.Of(func() bool { return keyboard() && cp.Host.Viewport().IsShort() })
			d.padX = func() float32 { return kit.MapBoolFloat(keyboard(), 12, 14) }
			card := ui.Column().Key("session-goal-now-"+cp.sid()).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Radius(13), s.Overflow(s.Clip), s.Background(d.ground))
			shade := s.BoxShadow{Y: 3, Blur: 14, Spread: -2, Color: s.RGBA(15, 18, 30, .065)}
			if cp.T.Dark {
				shade = s.BoxShadow{Y: 4, Blur: 16, Spread: -2, Color: s.RGBA(0, 0, 0, .28)}
			}
			if d.rim.A > 0 {
				card.Style(s.BorderWidth(.75), s.BorderColor(d.rim), s.Shadow(shade))
			} else {
				card.Style(kit.CrystalRim(cp.T.Dark, kit.HighContrast(), cp.P, 0, shade))
			}
			card.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), live.Style(func() s.Attr {
					if keyboard() {
						return s.Of(s.Padding(8, 12), s.Gap(3))
					}
					return s.Of(s.Padding(10, 14, 11, 14), s.Gap(5))
				})).Children(func() {
					d.head()
					d.objective()
					live.Show(func() bool { return now().pausedForBudget }, func() {
						ui.Text(cp.Tx.AgentGoalPausedForBudget()).Style(s.FontSize(kit.FontLabel), s.TextColor(cp.P.Warning), s.Width(s.Fill), s.MinWidth(0))
					})
				})
				live.Show(func() bool { return now().Summary+now().Evidence != "" && !d.low() }, d.outcome)
			})
		})
	})
}

// head says how the goal stands, and has what can be done about it.
func (d goalCard) head() {
	words := func(text func() string, color s.Color) ui.Element {
		return ui.Text(live.Of(text)).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(color), s.SingleLine(true))
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
			// The mark has one place for every state, so the words after it stay
			// put. A glyph is smaller than its box, which starts a little early to
			// put the glyph in line with the goal below.
			ui.Box().Style(s.Width(kit.UIIconSize), s.Height(kit.UIIconSize), s.MarginLeft(-2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				live.Show(func() bool { now := d.now(); return now.Status == "active" && now.Working }, func() {
					kit.RenderPixelOrbitSpinner(11, d.T.Dark, kit.SidebarStatusSpritePalette(d.tone), kit.MotionContextDisabled())
				}, func() { d.icon.StandardView(d.tone).Style(s.NoShrink(true)) })
			})
			words(func() string { return d.now().Title }, d.tone).Style(s.FontWeight(kit.WeightStrong), s.NoShrink(true))
			live.Show(func() bool { return d.now().usage != "" }, func() {
				words(live.Just("·"), d.Tones.Tertiary.Alpha(.65)).Style(s.NoShrink(true))
				words(func() string { return d.now().usage }, d.Tones.Tertiary).Style(s.Ellipsis("…"), s.MinWidth(0))
			})
		})
		ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
			sid := d.sid()
			live.Show(func() bool { return d.now().canPause }, func() {
				d.button(d.Tx.AgentGoalPauseAction(), d.Tones.Secondary, func() { d.TriggerAgentGoalPause(sid, d.Sv) })
			})
			live.Show(func() bool { return d.now().resumes() }, func() {
				d.button(d.Tx.AgentGoalResumeAction(), d.P.Accent, func() { d.TriggerAgentGoalResume(d.Blk.ID, sid, d.Sv) })
			})
			d.button(d.Tx.AgentGoalClearAction(), d.Tones.Tertiary, func() { d.TriggerAgentGoalClear(d.Blk.ID, sid, d.Sv) })
		})
	})
}

// button is one of the card, quiet unless it is in the color of the accent.
func (d goalCard) button(label string, color s.Color, run func()) {
	btn := ui.ButtonBase().Label(label).Style(s.Height(kit.MapBoolFloat(kit.UsesTouchControls(), 28, 22)), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true))
	words := s.Of(s.FontWeight(kit.WeightMedium), s.TextColor(func() s.Color {
		if btn.Hovering().Get() || btn.Pressing().Get() {
			return d.P.Text
		}
		return color
	}))
	if color == d.P.Accent {
		words = s.Of(s.FontWeight(kit.WeightStrong), s.TextColor(color))
		fill := func(dark, light float32) s.Attr {
			return s.Background(color.Alpha(kit.MapBoolFloat(d.T.Dark, dark, light)))
		}
		btn.Style(s.Padding(0, 9), fill(.16, .11), s.Hover(fill(.22, .16)), s.Pressed(fill(.28, .22)), s.BorderWidth(.5), s.BorderColor(color.Alpha(kit.MapBoolFloat(d.T.Dark, .34, .26))))
	} else {
		btn.Style(s.Padding(0, 8), s.Hover(s.Background(d.P.Hover)), s.Pressed(s.Background(d.P.Pressed)))
	}
	btn.Children(func() { ui.Text(label).Style(s.FontSize(kit.FontLabel), s.SingleLine(true), words) }).OnClick(run)
}

// words draws words of the goal as the agent's answers are drawn.
func (d goalCard) words(of func() string, tone s.Color, lines int, look ...s.Attr) {
	opts := d.answerMarkdown(d.place())
	opts.Theme.LineHeight = max(1.35, d.Host.ProseLineHeight()-.10)
	d.RenderAgentMarkdown(AgentMarkdownRenderOpts{
		Pv: d.Pv, BlockID: d.Blk.ID, ProjectRoot: d.Root, Source: of, Style: AgentMarkdownChatStyle, MarkdownOpts: opts,
		Tone: tone, ToneOverride: true, MaxLines: lines, Look: s.Of(look...),
	})
}

// folds is whether the part of the card under name is open, and what opens and
// closes it.
func (d goalCard) folds(name string) (open func() bool, turn func()) {
	key := "session-goal-" + name + "-" + d.sid()
	return live.Of(func() bool { return !d.low() && d.Sv != nil && d.Sv.Disclosures.ExpandedTools[key] }), func() {
		if d.Sv == nil {
			return
		}
		if d.Sv.Disclosures.ExpandedTools == nil {
			d.Sv.Disclosures.ExpandedTools = make(map[string]bool)
		}
		d.Sv.Disclosures.ExpandedTools[key] = !d.Sv.Disclosures.ExpandedTools[key]
	}
}

// arrow tells whether a part is open.
func (d goalCard) arrow(open func() bool) {
	live.From(open, func(open bool) {
		icon := kit.ProfileDisclosureClosedIcon
		if open {
			icon = kit.ProfileDisclosureOpenIcon
		}
		icon.StandardView(d.Tones.Tertiary).Style(s.NoShrink(true))
	})
}

// objective is what the chat works towards. A long one, such as a pasted spec,
// shows its first line until it is opened.
func (d goalCard) objective() {
	words := func() string { return d.now().objective }
	live.Show(func() bool { return !d.now().Folds }, func() {
		d.words(words, d.P.Text, 0, s.Width(s.Fill), s.MinWidth(0))
	}, func() {
		open, turn := d.folds("objective")
		lit := s.Background(d.P.Text.Alpha(kit.MapBoolFloat(d.T.Dark, .04, .028)))
		ui.ButtonBase().Label(live.Of(func() string { return cleanAgentLabel(FirstSingleLine(words())) })).Expanded(open).
			Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(6), s.Padding(2, 0), s.Gap(6), s.Align(s.Center), s.Hover(lit), s.Pressed(lit)).Children(func() {
			d.words(func() string { return joinWideLines(words()) }, d.P.Text, 1, s.Grow(1), s.MinWidth(0))
			d.arrow(open)
		}).OnClick(turn)
		live.Show(open, func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(120)).ScrollbarAxes(false, true).Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(2, 0)).Children(func() {
					d.words(words, d.Tones.Secondary, 0, s.Width(s.Fill), s.MinWidth(0))
				})
			})
		})
	})
}

// outcome is the tray under the card that says how the goal came out.
func (d goalCard) outcome() {
	dark, label := d.T.Dark, d.Tx.SchedGoalEventSummaryLabel()
	open, turn := d.folds("completion")
	title := func(text string) ui.Element {
		return ui.Text(text).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.NoShrink(true))
	}
	says := func(of func() string) {
		d.RenderAgentMarkdown(AgentMarkdownRenderOpts{Pv: d.Pv, BlockID: d.Blk.ID, ProjectRoot: d.Root, Source: of, Style: AgentMarkdownChatStyle})
	}
	padX := s.PaddingX(d.padX)
	ui.Box().Style(s.Height(.5), s.Width(s.Fill), s.Background(d.Tones.CardBorder.Alpha(kit.MapBoolFloat(dark, .75, .65))))
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Background(d.P.Text.Alpha(kit.MapBoolFloat(dark, .032, .022)))).Children(func() {
		ui.ButtonBase().Label(label).Expanded(open).Style(s.Width(s.Fill), s.MinWidth(0), s.PaddingY(8), padX, s.Gap(8), s.Align(s.Center),
			s.Hover(s.Background(d.P.Text.Alpha(kit.MapBoolFloat(dark, .035, .022)))), s.Pressed(s.Background(d.P.Text.Alpha(kit.MapBoolFloat(dark, .06, .04))))).Children(func() {
			title(label)
			live.Show(func() bool { return !open() && d.now().Summary != "" }, func() {
				d.RenderAgentMarkdown(AgentMarkdownRenderOpts{
					BlockID: d.Blk.ID, ProjectRoot: d.Root, Source: func() string { return d.now().Summary }, Style: agentMarkdownExcerptStyle, Tone: d.Tones.Secondary, MaxLines: 1,
					Look: s.Of(s.Grow(1), s.MinWidth(0)),
				})
			}, func() { ui.Box().Style(s.Grow(1), s.MinWidth(0)) })
			d.arrow(open)
		}).OnClick(turn)
		live.Show(open, func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(168)).ScrollbarAxes(false, true).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), padX, s.PaddingBottom(11), s.Gap(9)).Children(func() {
					live.Show(func() bool { return d.now().Summary != "" }, func() { says(func() string { return d.now().Summary }) })
					live.Show(func() bool { return d.now().Evidence != "" }, func() {
						ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
							title(d.Tx.SchedGoalEventEvidenceLabel())
							says(func() string { return d.now().Evidence })
						})
					})
				})
			})
		})
	})
}
