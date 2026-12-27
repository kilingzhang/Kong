package bots

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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

// openRoutine is the place of the routine a profile shows, -1 once it is gone.
func (st *pageState) openRoutine(e agentchat.BotEntry) int {
	return slices.IndexFunc(e.Routines, func(r agentproto.BotRoutineView) bool { return r.ID == st.routineID })
}

// renderRoutineBar stays above the page of a routine or of the day: the way back,
// or what the user is doing. The page's buttons stand at its right, and a line
// parts it from what scrolled below it.
func (ctl *Controller) renderRoutineBar(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	side := ctl.host.TouchControlSize(c, 30)
	ui.Row(c.Key("bot-routine-bar")).FillWidth().Height(ctl.barHeight(c)).Shrink(0).Padding(0, 2*side+pageEdge+10, 0, pageEdge).AlignItems(ui.Center).Children(func() {
		if st.place().Y > 1 {
			ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(p.Border)
		}
		if st.drafts[st.routineID] != nil {
			ui.Box(c).MinWidth(0).Padding(0, 0, 0, pageInset).Children(func() {
				ui.Text(c, tx.BotsRoutineEditTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			})
			return
		}
		back := ui.ButtonBase(c.Key("bot-routine-back")).Row().Height(side).MinWidth(0).Padding(0, pageInset, 0, 8).Gap(4).Radius(9).
			AlignItems(ui.Center).Label(tx.BotsBack())
		tone, to := p.Muted, e.Name
		if st.routineID != "" && st.sub == subToday {
			to = tx.BotsToday()
		}
		if back.Pressed() || kit.TouchHover(c, back) {
			back.Background(p.Hover)
			tone = p.Text
		}
		kit.ApplyHoverColorTransition(c, back)
		back.Children(func() {
			kit.BackIcon.DrawView(c, 14, tone, 0, true).Shrink(0)
			ui.Text(c, to).FontSize(kit.FontBody).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
		})
		back.OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.stepBack(tx, st)
		})
	})
}

// renderRoutinePage shows one routine: when it runs and whether it does, what
// it does, its webhook, and its runs.
func (ctl *Controller) renderRoutinePage(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	i := st.openRoutine(e)
	if i < 0 {
		ui.Text(c, tx.BotsRoutineGone()).FontSize(kit.FontBody).TextColor(p.Muted)
		return
	}
	r := e.Routines[i]
	ctl.loadDetail(e, st, r)

	block := func(title string, body func()) {
		pagePart{key: "bot-routine-" + title, title: title}.render(c, p, body)
	}
	pageHead(c, p, "bot-routine-title", r.Name, "")
	ui.Column(c).FillWidth().Gap(headGap).Children(func() {
		ctl.renderRoutineTimes(c, p, tx, e, r)
		ui.Row(c.Key("bot-routine-actions")).FillWidth().Gap(8).Children(func() {
			kit.ChatButton(c, "bot-routine-edit", tx.BotsRoutineEdit(), false).Grow(1).Basis(0).Disabled(e.Offline).OnClick(func() { ctl.editRoutine(e, r) })
			label, busy := tx.BotsRoutineTest(), r.Running || slices.Contains(st.testing, r.ID)
			if busy {
				label = tx.BotsRunRunning()
			}
			kit.ChatButton(c, "bot-routine-test", label, false).Grow(1).Basis(0).Disabled(e.Offline || busy).OnClick(func() { ctl.testRoutine(tx, e, r) })
		})
	})
	block(tx.BotsRoutineInstruction(), func() { ctl.renderInstruction(c, p, tx, st, r.Instruction) })
	if r.Flow != nil {
		block(tx.FlowTitle(), func() {
			ui.Row(c.Key("bot-routine-flow")).FillWidth().Padding(0, pageInset).Gap(8).AlignItems(ui.Center).Children(func() {
				ctl.host.RenderFlowTag(c, p, e.ServerID, *r.Flow)
				if r.Flow.Project != "" {
					ui.Text(c, r.Flow.Project).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
		})
	}
	if hook := st.detail.Webhook; hook != nil && st.detail.ID == r.ID {
		block(tx.BotsWebhook(), func() { ctl.renderWebhook(c, p, tx, *hook) })
	}
	block(tx.BotsRuns(), func() {
		if st.detail.ID != r.ID {
			return
		}
		if len(st.detail.Runs) == 0 {
			ui.Text(c, tx.BotsRunsEmpty()).FontSize(kit.FontBody).TextColor(p.Muted).Padding(0, pageInset)
		}
		for _, run := range st.detail.Runs {
			ctl.renderRun(c, p, tx, run)
		}
	})
}

// renderRoutineTimes says what starts the routine and when it runs next, with
// the switch that pauses it.
func (ctl *Controller) renderRoutineTimes(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, r agentproto.BotRoutineView) {
	zone := ctl.zone(c.Now())
	quietCard(c, "bot-routine-times").Row().Gap(12).Padding(11, cardPad).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			tone := p.Text
			if !r.Enabled {
				tone = p.Muted
			}
			for _, trigger := range r.Triggers {
				ui.Row(c).FillWidth().MinWidth(0).Gap(markGap).AlignItems(ui.Start).Children(func() {
					icon, _ := triggerKind(tx, trigger)
					rowMark(c, icon, p.Muted)
					ui.Text(c, kit.BotTriggerWhen(tx, trigger, zone)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).LineHeight(1.4).FontFeatures("tnum").TextColor(tone).Grow(1).MinWidth(0)
				})
			}
			note, noteTone := "", p.Muted
			switch {
			case !r.Enabled:
				note = tx.BotsRoutinePaused()
			case r.WatchError != "":
				note, noteTone = r.WatchError, p.Danger
			case r.NextRunAtMs > 0:
				note = tx.BotsRoutineNext(kit.ChatTime(tx, time.UnixMilli(r.NextRunAtMs), c.Now()))
			}
			if note != "" {
				ui.Text(c, note).FontSize(kit.FontLabel).LineHeight(1.4).FontFeatures("tnum").TextColor(noteTone).Padding(0, 0, 0, markWidth+markGap).Selectable()
			}
		})
		on := r.Enabled
		kit.SettingsSwitchKeyed(c.Key("bot-routine-on"), &on).Label(tx.BotsRoutineOn()).Shrink(0).Disabled(e.Offline).OnChange(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.enableRoutine(e, r, on)
		})
	})
}

// foldedInstruction is how much of a long instruction shows at first.
const foldedInstruction = float32(248)

// renderInstruction shows what a routine does, a long one folded.
func (ctl *Controller) renderInstruction(c *ui.Context, p kit.Palette, tx locales.Messages, st *pageState, text string) {
	clip := ui.Column(c.Key("bot-routine-text")).FillWidth().MinWidth(0).Padding(0, pageInset)
	var body ui.Element
	clip.Children(func() {
		body = ui.Column(c.Key("body")).FillWidth().MinWidth(0).Shrink(0).Children(func() { ctl.host.RenderMarkdown(c, keepLines(text)) })
	})
	full := body.LayoutBounds().H
	if full > 0 && full < foldedInstruction+80 {
		return
	}
	if full == 0 { // not laid out yet
		clip.MaxHeight(foldedInstruction).ClipY()
		if asked := ui.Local(clip, "asked", func() bool { return false }); !*asked {
			*asked = true
			c.AnimationFrame()
		}
		return
	}
	target := float32(0)
	if st.wholeText {
		target = 1
	}
	open := target
	if !kit.MotionDisabled(ctl.host.Motion(), c) {
		open = clip.AnimateTo("open", target, kit.MotionControlAnim(kit.MotionContextMode(c)))
	}
	if open < .999 {
		clip.Height(foldedInstruction + (full-foldedInstruction)*max(0, open)).ClipY()
		if target == 0 {
			// The text runs out softly. A short, still text can take a mask.
			clip.MaskLinearGradient(ui.LinearGradient{From: ui.Hex("#000000"), To: ui.Transparent, Angle: 180, Start: .74, End: 1})
		}
	}
	label := tx.AgentMessageShowMore()
	if st.wholeText {
		label = tx.AgentMessageShowLess()
	}
	more := ui.ButtonBase(c.Key("bot-routine-text-more")).Height(ctl.host.TouchControlSize(c, 26)).Padding(0, pageInset).Radius(9).
		Center().AlignSelf(ui.Start).Label(label).Expanded(st.wholeText)
	tone := p.Muted
	if more.Pressed() || kit.TouchHover(c, more) {
		more.Background(p.Hover)
		tone = p.Text
	}
	kit.ApplyHoverColorTransition(c, more)
	more.Children(func() { ui.Text(c, label).FontSize(kit.FontBody).TextColor(tone).SingleLine() })
	more.OnClick(func() { st.wholeText = !st.wholeText })
}

// keepLines keeps the line breaks people type, which Markdown would join.
func keepLines(text string) string {
	lines := strings.Split(text, "\n")
	code := false
	for i, line := range lines {
		if fence := strings.TrimSpace(line); strings.HasPrefix(fence, "```") || strings.HasPrefix(fence, "~~~") {
			code = !code
			continue
		}
		if !code && strings.TrimSpace(line) != "" && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
			lines[i] = strings.TrimRight(line, " \t\r") + "  "
		}
	}
	return strings.Join(lines, "\n")
}

func (ctl *Controller) renderWebhook(c *ui.Context, p kit.Palette, tx locales.Messages, hook agentproto.BotWebhook) {
	ui.Text(c, tx.BotsWebhookDesc()).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted).Padding(0, pageInset)
	address := hook.URL
	if address == "" {
		address = hook.Path
	}
	for _, item := range []struct{ label, value string }{
		{tx.BotsWebhookAddress(), address},
		{tx.BotsWebhookKey(), hook.Key},
		{tx.BotsWebhookHeader(), "Authorization: Bearer " + hook.Key},
	} {
		ctl.copyRow(c, p, tx, "bot-webhook-"+item.label, item.label, item.value)
	}
	if !kit.PublicAddress(hook.URL) {
		ui.Text(c, tx.BotsWebhookUnreachable()).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted).Padding(0, pageInset)
	}
}

// copyRow shows a value the user takes somewhere else, with its Copy button.
func (ctl *Controller) copyRow(c *ui.Context, p kit.Palette, tx locales.Messages, key, name, value string) {
	t := c.Theme()
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(8).Padding(6, 6, 6, cardPad).Radius(9).AlignItems(ui.Center).
		Background(t.Text.Alpha(.035)).Border(1, t.Text.Alpha(.07)).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).FontSize(kit.FontCaption).TextColor(p.Muted)
			ui.Text(c, value).FontSize(kit.FontLabel).Font(ctl.host.MonoFontFamily()).TextColor(p.Text).SingleLine().Ellipsis("…").Selectable()
		})
		label, icon := tx.BotsCopyItem(name), kit.CopyIcon
		if ctl.copied == key {
			if left := copiedFor - time.Since(ctl.copiedAt); left > 0 {
				label, icon = tx.BotsCopied(), kit.CopiedIcon
				c.After(left)
			}
		}
		kit.SettingsIconButton(c, key+"-copy", p, label, icon).Tooltip(label).OnClick(func() {
			c.Services().WriteClipboard(value)
			ctl.copied, ctl.copiedAt = key, time.Now()
		})
	})
}

func (ctl *Controller) renderRun(c *ui.Context, p kit.Palette, tx locales.Messages, run agentproto.BotRoutineRun) {
	colors := kit.SidebarSessionStatusColors(c.Theme().Dark)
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
	ui.Row(c.Key("bot-run-"+run.ID)).FillWidth().MinWidth(0).Gap(markGap).Padding(0, pageInset).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Size(markWidth, rowLine).Center().Shrink(0).Children(func() { ui.Box(c).Size(6, 6).Radius(3).Background(tone) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			lineOf(c, rowLine, func() {
				ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Text(c, about).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Text(c, kit.ChatTime(tx, time.UnixMilli(run.StartedAtMs), c.Now())).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
			})
			if run.Error != "" {
				ui.Text(c, runError(tx, run.Error)).FontSize(kit.FontLabel).LineHeight(1.35).TextColor(p.Danger).Selectable()
			}
			if run.FlowID != "" {
				// The run of its Workflow has all the rest: this leads to it.
				at := ctl.host.FlowRunAt(c, p, run.FlowID)
				ui.Row(c.Key("flow")).FillWidth().Padding(2, 0).Children(func() {
					kit.LinkTag(c, "bot-run-flow-"+run.ID, p, kit.WorkflowIcon, kit.FirstNonEmptyString(at, tx.SchedTaskFlowOpenRun()), tx.SchedTaskFlowOpenRun()).
						OnClick(func() { ctl.host.OpenFlowRun(run.FlowID) })
				})
			}
		})
	})
}
