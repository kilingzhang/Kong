package bots

import (
	"fmt"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// copiedFor is how long a Copy button says Copied.
const copiedFor = 2 * time.Second

// loadDetail keeps the open routine's run history and webhook up to date with
// the bot list.
func (ctl *Controller) loadDetail(e agentchat.BotEntry, st *pageState, r agentproto.BotRoutineView) {
	want := fmt.Sprintf("%s %d %v %v", r.ID, r.UpdatedAtMs, r.Running, r.LastRun)
	if r.LastRun != nil {
		want = fmt.Sprintf("%s %d %v %s %s", r.ID, r.UpdatedAtMs, r.Running, r.LastRun.ID, r.LastRun.Status)
	}
	if st.detailFor == want || st.detailLoading == want || e.Offline {
		return
	}
	st.detailLoading = want
	ctl.host.Bots().RoutineDetailAsync(e.ServerID, r.ID, func(d agentproto.BotRoutineDetail, err error) {
		st.detailLoading = ""
		if st.routineID != r.ID {
			return
		}
		// A failed load is not tried again until the routine changes.
		st.detailFor = want
		if err == nil {
			st.detail = d
		}
	})
}

// findRoutine is the place of a routine among those of e, -1 once it is gone.
func findRoutine(e agentchat.BotEntry, id string) int {
	return slices.IndexFunc(e.Routines, func(r agentproto.BotRoutineView) bool { return r.ID == id })
}

// renderRoutineBar stays above the page of a routine or of the day: the way back,
// or what the user is doing. The page's buttons stand at its right, and a line
// parts it from what scrolled below it.
func (v *profile) renderRoutineBar(at spot) {
	ctl, p, tx, st := v.ctl, v.p, v.tx, v.st
	side := kit.WorkspaceControlSize(30)
	place := &st.scrolls[at.level()]
	ui.Row().Key("bot-routine-bar").Style(s.Width(s.Fill), s.Height(barHeight()), s.NoShrink(true), s.Padding(0, 2*side+pageEdge+10, 0, pageEdge), s.Align(s.Center)).Children(func() {
		ui.Show(func() bool { return place.Y() > 1 }, func() { barLine(p) })
		if at.draft {
			ui.Box().Style(s.MinWidth(0), s.Padding(0, 0, 0, pageInset)).Children(func() {
				ui.Text(tx.BotsRoutineEditTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
			})
			return
		}
		back := ui.ButtonBase().Key("bot-routine-back").Label(tx.BotsBack()).
			Style(s.Height(side), s.MinWidth(0), s.Padding(0, pageInset, 0, 8), s.Gap(4), s.Radius(9), s.Align(s.Center))
		lights(fills(back, p.Hover, p.Hover), p.Muted, p.Text)
		kit.ApplyHoverColorTransition(back)
		back.Children(func() {
			kit.BackIcon.DrawView(14, s.Color{}, 0, true).Style(s.NoShrink(true))
			ui.Text(live.Of(func() string {
				if at.routine != "" && at.sub == subToday {
					return tx.BotsToday()
				}
				return v.bot().Name
			})).Style(s.FontSize(kit.FontBody), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
		})
		press(back, func() { ctl.stepBack(tx, st) })
	})
}

// renderRoutinePage shows one routine: when it runs and whether it does, what
// it does, its webhook, and its runs.
func (v *profile) renderRoutinePage(id string) {
	ctl, p, tx, st := v.ctl, v.p, v.tx, v.st
	last := agentproto.BotRoutineView{}
	routine := func() agentproto.BotRoutineView {
		e := v.bot()
		if i := findRoutine(e, id); i >= 0 {
			last = e.Routines[i]
		}
		return last
	}
	live.Show(func() bool { return findRoutine(v.bot(), id) >= 0 }, func() {
		live.Sync(func() {
			if e := v.bot(); findRoutine(e, id) >= 0 {
				ctl.loadDetail(e, st, routine())
			}
		})
		block := func(title string, body func()) {
			pagePart{key: "bot-routine-" + title, title: title}.render(p, body)
		}
		live.From(func() string { return routine().Name }, func(name string) { pageHead(p, "bot-routine-title", name, "") })
		ui.Column().Style(s.Width(s.Fill), s.Gap(headGap)).Children(func() {
			live.From(routine, v.renderRoutineTimes)
			ui.Row().Key("bot-routine-actions").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				half := s.Of(s.Grow(1), s.Basis(0))
				kit.ChatButton("bot-routine-edit", tx.BotsRoutineEdit(), false).Style(half).Disabled(live.Of(v.away)).OnClick(func() { ctl.editRoutine(v.bot(), routine()) })
				live.From(func() bool { return routine().Running || slices.Contains(st.testing, id) }, func(busy bool) {
					label := tx.BotsRoutineTest()
					if busy {
						label = tx.BotsRunRunning()
					}
					kit.ChatButton("bot-routine-test", label, false).Style(half).Disabled(live.Of(func() bool { return busy || v.away() })).OnClick(func() { ctl.testRoutine(tx, v.bot(), routine()) })
				})
			})
		})
		block(tx.BotsRoutineInstruction(), func() { v.renderInstruction(func() string { return routine().Instruction }) })
		live.From(func() *agentproto.BotRoutineFlow { return routine().Flow }, func(flow *agentproto.BotRoutineFlow) {
			if flow == nil {
				return
			}
			block(tx.FlowTitle(), func() {
				ui.Row().Key("bot-routine-flow").Style(s.Width(s.Fill), s.Padding(0, pageInset), s.Gap(8), s.Align(s.Center)).Children(func() {
					ctl.host.RenderFlowTag(p, v.last.ServerID, *flow)
					if flow.Project != "" {
						ui.Text(flow.Project).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
					}
				})
			})
		})
		loaded := func() bool { return st.detail.ID == id }
		live.From(func() *agentproto.BotWebhook {
			if !loaded() {
				return nil
			}
			return st.detail.Webhook
		}, func(hook *agentproto.BotWebhook) {
			if hook != nil {
				block(tx.BotsWebhook(), func() { ctl.renderWebhook(p, tx, *hook) })
			}
		})
		block(tx.BotsRuns(), func() {
			live.Show(func() bool { return loaded() && len(st.detail.Runs) == 0 }, func() {
				ui.Text(tx.BotsRunsEmpty()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.Padding(0, pageInset))
			})
			live.Each(func() []agentproto.BotRoutineRun {
				if !loaded() {
					return nil
				}
				return st.detail.Runs
			}, func(run agentproto.BotRoutineRun) string { return run.ID }, func(_ string, run func() agentproto.BotRoutineRun) { ctl.renderRun(p, tx, live.Read(run)) })
		})
	}, func() {
		ui.Text(tx.BotsRoutineGone()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
	})
}

// renderRoutineTimes says what starts the routine and when it runs next, with
// the switch that pauses it.
func (v *profile) renderRoutineTimes(r agentproto.BotRoutineView) {
	c, ctl, p, tx := ui.Current(), v.ctl, v.p, v.tx
	quietCard("bot-routine-times").Style(s.Direction(s.Horizontal), s.Gap(12), s.Padding(11, cardPad), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			tone := p.Text
			if !r.Enabled {
				tone = p.Muted
			}
			for _, trigger := range r.Triggers {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(markGap), s.Align(s.Start)).Children(func() {
					icon, _ := triggerKind(tx, trigger)
					rowMark(icon, p.Muted)
					ui.Text(live.Of(func() string { return kit.BotTriggerWhen(tx, trigger, ctl.zone(c.Now())) })).
						Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.LineHeight(1.4), s.FontFeatures("tnum"), s.TextColor(tone), s.Grow(1), s.MinWidth(0))
				})
			}
			note, noteTone := live.Just(""), p.Muted
			switch {
			case !r.Enabled:
				note = live.Just(tx.BotsRoutinePaused())
			case r.WatchError != "":
				note, noteTone = live.Just(r.WatchError), p.Danger
			case r.NextRunAtMs > 0:
				note = live.Of(func() string { return tx.BotsRoutineNext(kit.ChatTime(tx, time.UnixMilli(r.NextRunAtMs), c.Now())) })
			default:
				return
			}
			ui.Text(note).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.FontFeatures("tnum"), s.TextColor(noteTone), s.Padding(0, 0, 0, markWidth+markGap)).Selectable()
		})
		on := live.Copy(func() bool { return r.Enabled })
		kit.SettingsSwitch(on).Key("bot-routine-on").Label(tx.BotsRoutineOn()).Style(s.NoShrink(true)).Disabled(live.Of(v.away)).OnChange(func() { ctl.enableRoutine(v.bot(), r, on.Peek()) })
	})
}

// foldedInstruction is how much of a long instruction shows at first.
const foldedInstruction = float32(248)

// renderInstruction shows what a routine does, a long one folded.
func (v *profile) renderInstruction(text func() string) {
	p, tx, st := v.p, v.tx, v.st
	clip := ui.Column().Key("bot-routine-text").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, pageInset))
	var body ui.Element
	clip.Children(func() {
		body = ui.Column().Key("body").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
			v.ctl.host.RenderMarkdown(func() string { return kit.KeepLines(text(), nil) })
		})
	})
	size := body.Size()
	full := func() float32 { return size.Get().Height }
	long := func() bool { return full() >= foldedInstruction+80 }
	whole := live.Of(func() bool { return st.wholeText })
	open := kit.Moving(func() float32 { return kit.BoolToFloat(whole()) }, kit.MotionControlAnim(kit.MotionContextMode()), kit.MotionContextDisabled())
	clip.Style(s.Dynamic(func() s.Attr {
		switch {
		case full() == 0: // not laid out yet
			return s.Of(s.MaxHeight(foldedInstruction), s.Overflow(s.ClipY))
		case !long() || open.Get() >= .999:
			return s.Of()
		}
		return s.Of(s.Height(foldedInstruction+(full()-foldedInstruction)*max(0, open.Get())), s.Overflow(s.ClipY))
	}))
	// The text runs out softly. A short, still text can take a mask.
	ui.Watch(func() bool { return long() && !whole() }, func(folded, _ bool) {
		if folded {
			clip.Mask(ui.Mask{Image: ui.LinearGradient{From: s.RGB(0, 0, 0), To: s.Transparent, Angle: 180, Start: .74, End: 1}})
		} else {
			clip.Mask()
		}
	})
	ui.Show(long, func() {
		label := func() string {
			if whole() {
				return tx.AgentMessageShowLess()
			}
			return tx.AgentMessageShowMore()
		}
		more := ui.ButtonBase().Key("bot-routine-text-more").Label(label).Expanded(whole).
			Style(s.Height(kit.WorkspaceControlSize(26)), s.Padding(0, pageInset), s.Radius(9), s.Align(s.Center), s.Justify(s.Center), s.AlignSelf(s.Start))
		lights(fills(more, p.Hover, p.Hover), p.Muted, p.Text)
		kit.ApplyHoverColorTransition(more)
		more.Children(func() { ui.Text(label).Style(s.FontSize(kit.FontBody), s.SingleLine(true)) })
		more.OnClick(func() { st.wholeText = !st.wholeText })
	})
}

func (ctl *Controller) renderWebhook(p kit.Palette, tx locales.Messages, hook agentproto.BotWebhook) {
	note := func(text string) {
		ui.Text(text).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Muted), s.Padding(0, pageInset))
	}
	note(tx.BotsWebhookDesc())
	address := hook.URL
	if address == "" {
		address = hook.Path
	}
	for _, item := range []struct{ label, value string }{
		{tx.BotsWebhookAddress(), address},
		{tx.BotsWebhookKey(), hook.Key},
		{tx.BotsWebhookHeader(), "Authorization: Bearer " + hook.Key},
	} {
		ctl.copyRow(p, tx, "bot-webhook-"+item.label, item.label, item.value)
	}
	if !kit.PublicAddress(hook.URL) {
		note(tx.BotsWebhookUnreachable())
	}
}

// copyRow shows a value the user takes somewhere else, with its Copy button.
func (ctl *Controller) copyRow(p kit.Palette, tx locales.Messages, key, name, value string) {
	c, t := ui.Current(), kit.Theme()
	left := func() time.Duration {
		if ctl.copied != key {
			return 0
		}
		return copiedFor - c.Now().Sub(ctl.copiedAt)
	}
	live.Sync(func() {
		if left := left(); left > 0 {
			live.Again(left)
		}
	})
	ui.Row().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Padding(6, 6, 6, cardPad), s.Radius(9), s.Align(s.Center),
		s.Background(t.Text.Alpha(.035)), s.BorderWidth(1), s.BorderColor(t.Text.Alpha(.07))).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(name).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
			ui.Text(value).Style(s.FontSize(kit.FontLabel), s.Font(ctl.host.MonoFontFamily()), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…")).Selectable()
		})
		live.From(func() bool { return left() > 0 }, func(copied bool) {
			label, icon := tx.BotsCopyItem(name), kit.CopyIcon
			if copied {
				label, icon = tx.BotsCopied(), kit.CopiedIcon
			}
			kit.SettingsIconButton(key+"-copy", p, label, icon).Tooltip(label).OnClick(func() {
				c.WriteClipboard(value)
				ctl.copied, ctl.copiedAt = key, c.Now()
			})
		})
	})
}

func (ctl *Controller) renderRun(p kit.Palette, tx locales.Messages, run agentproto.BotRoutineRun) {
	c := ui.Current()
	colors := kit.SidebarSessionStatusColors(kit.IsDark())
	label, tone := tx.BotsRunSucceeded(), colors.Completed
	switch run.Status {
	case agentproto.BotRunRunning:
		label, tone = tx.BotsRunRunning(), colors.Running
	case agentproto.BotRunFailed:
		label, tone = tx.BotsRunFailed(), colors.Failed
	}
	about := tx.BotsRunCause(run.Cause)
	if run.FinishedAtMs > run.StartedAtMs {
		about += " · " + kit.FormatSidebarDuration(tx, time.Duration(run.FinishedAtMs-run.StartedAtMs)*time.Millisecond)
	}
	ui.Row().Key("bot-run-"+run.ID).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(markGap), s.Padding(0, pageInset), s.Align(s.Start)).Children(func() {
		ui.Box().Style(s.Width(markWidth), s.Height(rowLine), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { kit.RenderStatusDot(6, tone) })
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			lineOf(rowLine, func() {
				quiet := s.Of(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true))
				ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
				ui.Text(about).Style(quiet, s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				ui.Text(live.Of(func() string { return kit.ChatTime(tx, time.UnixMilli(run.StartedAtMs), c.Now()) })).Style(quiet, s.NoShrink(true))
			})
			if run.Error != "" {
				ui.Text(runError(tx, run.Error)).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.35), s.TextColor(p.Danger)).Selectable()
			}
			if run.FlowID != "" {
				// The run of its Workflow has all the rest: this leads to it.
				ui.Row().Key("flow").Style(s.Width(s.Fill), s.Padding(2, 0)).Children(func() {
					live.From(func() string { return ctl.host.FlowRunAt(p, run.FlowID) }, func(at string) {
						kit.LinkTag("bot-run-flow-"+run.ID, p, kit.WorkflowIcon, kit.FirstNonEmptyString(at, tx.SchedTaskFlowOpenRun()), tx.SchedTaskFlowOpenRun()).
							OnClick(func() { ctl.host.OpenFlowRun(run.FlowID) })
					})
				})
			}
		})
	})
}
