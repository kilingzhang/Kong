package bots

import (
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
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

// renderRoutineHead has the way back to the bot and the routine's name.
func (ctl *Controller) renderRoutineHead(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	name := tx.BotsRoutines()
	if i := st.openRoutine(e); i >= 0 {
		name = e.Routines[i].Name
	}
	ui.Row(c.Key("bot-routine-header")).FillWidth().Margin(0, 0, 0, -8).Gap(4).AlignItems(ui.Center).Children(func() {
		ctl.quietButton(c, p, "bot-routine-back", tx.BotsBack(), kit.BackIcon).OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			st.showRoutine("")
		})
		ui.Text(c, name).FontSize(15).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).MaxLines(2).Ellipsis("…")
	})
}

// renderRoutinePage shows one routine: what it does, when it runs, its
// webhook, what the user can do with it, and its runs.
func (ctl *Controller) renderRoutinePage(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState) {
	i := st.openRoutine(e)
	if i < 0 {
		ui.Text(c, tx.BotsRoutineGone()).FontSize(12.5).TextColor(p.Muted)
		return
	}
	r := e.Routines[i]
	ctl.loadDetail(e, st, r)
	_, zone := ctl.host.Bots().TimeZone()

	block := func(title string, body func()) {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			sectionTitle(c, p, title, "")
			body()
		})
	}
	block(tx.BotsRoutineInstruction(), func() {
		ui.Text(c, r.Instruction).FontSize(13).LineHeight(1.5).TextColor(p.Text).Selectable()
	})
	block(tx.BotsRoutineWhen(), func() {
		for _, trigger := range r.Triggers {
			ui.Text(c, kit.BotTriggerWhen(tx, trigger, zone)).FontSize(13).LineHeight(1.4).TextColor(p.Text)
		}
		switch {
		case !r.Enabled:
			ui.Text(c, tx.BotsRoutinePaused()).FontSize(12).TextColor(p.Muted)
		case r.NextRunAtMs > 0:
			next := kit.FormatScheduledRelativeTime(tx, time.UnixMilli(r.NextRunAtMs).UTC().Format(time.RFC3339), c.Now())
			ui.Text(c, tx.BotsRoutineNext(next)).FontSize(12).FontFeatures("tnum").TextColor(p.Muted)
		}
		if r.WatchError != "" {
			ui.Text(c, r.WatchError).FontSize(12).TextColor(p.Danger).Selectable()
		}
	})
	if hook := st.detail.Webhook; hook != nil && st.detail.ID == r.ID {
		block(tx.BotsWebhook(), func() { ctl.renderWebhook(c, p, tx, *hook) })
	}
	ctl.renderRoutineActions(c, p, tx, e, st, r)
	block(tx.BotsRuns(), func() {
		if st.detail.ID != r.ID {
			return
		}
		if len(st.detail.Runs) == 0 {
			ui.Text(c, tx.BotsRunsEmpty()).FontSize(12.5).TextColor(p.Muted)
		}
		for _, run := range st.detail.Runs {
			renderRun(c, p, tx, run)
		}
	})
}

func (ctl *Controller) renderWebhook(c *ui.Context, p kit.Palette, tx locales.Messages, hook agentproto.BotWebhook) {
	ui.Text(c, tx.BotsWebhookDesc()).FontSize(12).LineHeight(1.4).TextColor(p.Muted)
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
	if !publicAddress(hook.URL) {
		ui.Text(c, tx.BotsWebhookUnreachable()).FontSize(12).LineHeight(1.4).TextColor(p.Muted)
	}
}

// copyRow shows a value the user takes somewhere else, with its Copy button.
func (ctl *Controller) copyRow(c *ui.Context, p kit.Palette, tx locales.Messages, key, name, value string) {
	t := c.Theme()
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(8).Padding(6, 6, 6, 10).Radius(8).AlignItems(ui.Center).
		Background(t.Text.Alpha(.035)).Border(1, t.Text.Alpha(.07)).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).FontSize(11).TextColor(p.Muted)
			ui.Text(c, value).FontSize(12).Font(ctl.host.MonoFontFamily()).TextColor(p.Text).SingleLine().Ellipsis("…").Selectable()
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

// publicAddress reports whether a service outside the user's network may
// reach address. A name counts as public, since only its owner knows better.
func publicAddress(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || strings.EqualFold(u.Hostname(), "localhost") {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err != nil || ip.IsGlobalUnicast() && !ip.IsPrivate() && !kongproto.IsTailnetAddr(ip)
}

func (ctl *Controller) renderRoutineActions(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, r agentproto.BotRoutineView) {
	ui.Row(c.Key("bot-routine-actions")).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		toggle := tx.BotsRoutineResume()
		if r.Enabled {
			toggle = tx.BotsRoutinePause()
		}
		kit.SettingsButton(c, "bot-routine-toggle", p, toggle).Disabled(e.Offline).OnClick(func() { ctl.enableRoutine(e, r, !r.Enabled) })
		// The run history below says that it runs.
		busy := r.Running || slices.Contains(st.testing, r.ID)
		kit.SettingsButton(c, "bot-routine-test", p, tx.BotsRoutineTest()).Disabled(e.Offline || busy).OnClick(func() { ctl.testRoutine(tx, e, r) })
		kit.SettingsButton(c, "bot-routine-edit", p, tx.BotsRoutineEdit()).Disabled(e.Offline).OnClick(func() {
			ctl.host.DraftInChat(e.ChatSessionID, tx.BotsRoutineEditDraft(r.Name))
		})
		kit.SettingsIconButton(c, "bot-routine-delete", p, tx.BotsRoutineDelete(), kit.WSTrashIcon).Tooltip(tx.BotsRoutineDelete()).
			Disabled(e.Offline).OnClick(func() { ctl.askDeleteRoutine(tx, e, r) })
	})
}

func renderRun(c *ui.Context, p kit.Palette, tx locales.Messages, run agentproto.BotRoutineRun) {
	colors := kit.SidebarSessionStatusColors(c.Theme().Dark)
	label, tone := tx.BotsRunSucceeded(), colors.Completed
	switch run.Status {
	case agentproto.BotRunRunning:
		label, tone = tx.BotsRunRunning(), colors.Running
	case agentproto.BotRunFailed:
		label, tone = tx.BotsRunFailed(), colors.Failed
	}
	ui.Row(c.Key("bot-run-"+run.ID)).FillWidth().MinWidth(0).Gap(9).Padding(4, 0).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Size(7, 16).Center().Shrink(0).Children(func() { ui.Box(c).Size(6, 6).Radius(3).Background(tone) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Text(c, tx.BotsRunCause(run.Cause)).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				ui.Text(c, kit.FormatShortTimestamp(run.StartedAtMs, c.Now())).FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
			})
			if run.Error != "" {
				ui.Text(c, runError(tx, run.Error)).FontSize(12).LineHeight(1.35).TextColor(p.Danger).Selectable()
			}
		})
	})
}
