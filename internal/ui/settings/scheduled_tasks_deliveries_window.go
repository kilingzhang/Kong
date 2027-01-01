package settings

import (
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// The delivery records are the requests that a webhook got: a list, and beside
// it the request picked there. Without the room for both, and on a phone, one
// opens over the list.

type deliverySummary = agentproto.ScheduledTaskWebhookDeliverySummary

// deliveriesPen draws the window for one frame.
type deliveriesPen struct {
	*schedulePen
	dl *SchedTaskDeliveriesModalState
	// list is what the filters leave, and counts how many there are of each
	// result.
	list   []deliverySummary
	counts map[string]int
	// beside is set when the picked request is next to the list.
	beside bool
}

const deliveriesListWidth = 344

func (s *Controller) scheduledTaskDeliveriesDialog(c *ui.Context, p kit.Palette) {
	dl := &s.SchedTasks.DelivUI
	v := &deliveriesPen{schedulePen: s.windowPen(c, p), dl: dl}
	shut := func() {
		dl.leaveDelivery()
		dl.DeliveriesOpen, dl.DeliveriesConfirmClear = false, false
	}
	escape := func() {
		if dl.DeliveriesConfirmClear || dl.DeliveriesConfirmDeleteID != "" {
			dl.DeliveriesConfirmClear, dl.DeliveriesConfirmDeleteID = false, ""
			return
		}
		shut()
	}
	v.window(c, scheduleWindow{key: "sched-task-deliveries", open: &dl.DeliveriesOpen, width: 980, height: 660, shut: shut, escape: escape}, func(room windowRoom) {
		v.list, v.counts = filterWebhookDeliveries(dl.Deliveries, dl.DeliveriesFilterMethod, dl.DeliveriesFilterOutcome, dl.DeliveriesQuery, v.tx)
		v.beside = !room.sheet && room.width >= 740 && len(dl.Deliveries) > 0
		v.head(c, shut)
		v.line(c, "head-line")
		if v.beside {
			v.keepOpen()
			v.arrows(c)
			ui.Row(c.Key("body")).FillWidth().Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c.Key("records")).Width(deliveriesListWidth).Shrink(0).MinHeight(0).Children(func() { v.records(c) })
				ui.Box(c.Key("between")).Width(.5).Background(v.p.Text.Alpha(.10)).Shrink(0)
				ui.Column(c.Key("one")).Grow(1).MinWidth(0).MinHeight(0).Children(func() { v.one(c, nil) })
			})
		} else {
			ui.Column(c.Key("body")).FillWidth().Shrink(1).MinHeight(0).Children(func() { v.parts(c) }).Grow(1).Height(sheetHeight(room))
		}
		v.failed(c)
		v.confirm(c)
		// The times read differently by the minute.
		c.After(v.now.Truncate(time.Minute).Add(time.Minute).Sub(v.now))
	})
}

// sheetHeight is the height of the middle of a sheet that keeps it, 0 elsewhere.
func sheetHeight(room windowRoom) float32 {
	if room.sheet {
		return room.height + 60
	}
	return 0
}

// parts are the list and, over it, the request that is open. A swipe leaves it.
func (v *deliveriesPen) parts(c *ui.Context) {
	dl := v.dl
	part := func(open bool) func() {
		return func() {
			if open {
				v.one(c, dl.leaveDelivery)
			} else {
				v.records(c)
			}
		}
	}
	open := dl.SelectedDeliveryID != ""
	level := kit.SwipeLevel{Key: "sched-deliv-part", Name: dl.SelectedDeliveryID}
	if open && !dl.DeliveriesDeleting {
		level.Back, level.Under = dl.leaveDelivery, part(false)
	}
	kit.BackSwipe{Offset: &dl.DeliverySwipe}.Level(c, level, part(open))
}

// keepOpen has one of the requests in the list open: the one that is, the one
// that takes its place, or the first.
func (v *deliveriesPen) keepOpen() {
	dl := v.dl
	at := func(id string) bool {
		return slices.ContainsFunc(v.list, func(d deliverySummary) bool { return d.ID == id })
	}
	next := dl.deliveryNext
	dl.deliveryNext = ""
	switch {
	case dl.DeliveriesDeleting, at(dl.SelectedDeliveryID):
	case at(next):
		v.s.openDelivery(next)
	case len(v.list) > 0:
		v.s.openDelivery(v.list[0].ID)
	case dl.SelectedDeliveryID != "":
		dl.leaveDelivery()
	}
}

// step opens the request that is by places further down the list.
func (v *deliveriesPen) step(by int) {
	i := slices.IndexFunc(v.list, func(d deliverySummary) bool { return d.ID == v.dl.SelectedDeliveryID })
	if to := i + by; i >= 0 && to >= 0 && to < len(v.list) {
		v.s.openDelivery(v.list[to].ID)
		v.dl.follow = true
	}
}

func (v *deliveriesPen) arrows(c *ui.Context) {
	c.OnShortcut(0, ui.KeyDown, func() { v.step(1) })
	c.OnShortcut(0, ui.KeyUp, func() { v.step(-1) })
}

func (v *deliveriesPen) head(c *ui.Context, shut func()) {
	dl, tx := v.dl, v.tx
	ui.Row(c.Key("head")).FillWidth().Height(editorHead).Padding(0, 12, 0, 20).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		v.text(c, tx.SchedTaskDeliveriesTitleFmt(dl.DeliveriesTaskTitle), kit.FontBody, kit.WeightStrong, v.p.Text).Grow(1).MinWidth(0)
		again := v.iconButton(c, "sched-deliv-refresh", kit.RefreshIcon, tx.SchedTaskRefreshAction()).Disabled(dl.DeliveriesLoading || dl.DeliveriesDeleting).
			OnClick(v.s.refreshDeliveriesFromDialog)
		if dl.DeliveriesLoading {
			again.Opacity(.4)
		}
		if len(v.list) > 0 {
			more := v.iconButton(c, "sched-deliv-more", kit.RDMoreIcon, tx.SchedTaskMoreActions())
			v.s.host.AttachMenuButtonLazy(c, v.p, more, "sched-deliv-more-menu", tx.SchedTaskDeliveriesAction(), func() []ContextActionItem {
				label := tx.SchedTaskDeliveriesClearAll()
				if v.s.SchedTasks.DeliveriesFilterActive() {
					label = tx.SchedTaskDeliveriesDeleteFilteredFmt(len(v.list))
				}
				return []ContextActionItem{{Label: label, Icon: &kit.WSTrashIcon, Destructive: true, Disabled: dl.DeliveriesDeleting, Run: func() {
					dl.DeliveriesConfirmDeleteID, dl.DeliveriesConfirmClear = "", true
				}}}
			})
		}
		v.iconButton(c, "sched-deliv-close", kit.CloseIcon, tx.IssueDialogClose()).OnClick(shut)
	})
}

// narrowed starts at the top of the list again, whose filters changed.
func (v *deliveriesPen) narrowed() {
	v.dl.DeliveriesConfirmClear, v.dl.DeliveriesConfirmDeleteID, v.dl.DeliveriesScroll.Y = false, "", 0
}

// records are the filters and the list below them.
func (v *deliveriesPen) records(c *ui.Context) {
	dl, tx := v.dl, v.tx
	if len(dl.Deliveries) == 0 {
		v.nothing(c)
		return
	}
	ui.Column(c.Key("filters")).FillWidth().Padding(10, 12, 4, 12).Gap(5).Shrink(0).Children(func() {
		v.search(c)
		ui.Row(c.Key("narrow")).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
			results := []kit.SelectOption{{Label: tx.SchedTaskDeliveriesAllResults()}}
			for _, key := range v.results() {
				results = append(results, kit.SelectOption{Value: key, Label: webhookDeliveryOutcomeLabelByKey(tx, key) + "  " + strconv.Itoa(v.counts[key])})
			}
			v.filter(c, "sched-deliv-outcome-filter", kit.AgentListFilterIcon, tx.SchedTaskDeliveriesResult(), results, dl.DeliveriesFilterOutcome, func(key string) {
				dl.DeliveriesFilterOutcome = key
				v.narrowed()
			})
			if methods := webhookDeliveryMethodOptions(tx, dl.Deliveries, dl.DeliveriesFilterMethod); len(methods) > 2 {
				v.filter(c, "sched-deliv-method-filter", kit.GlobeIcon, tx.SchedTaskDeliveriesMethodLabel(), methods, dl.DeliveriesFilterMethod, func(method string) {
					dl.DeliveriesFilterMethod = method
					v.narrowed()
				})
			}
			ui.Spacer(c)
			v.text(c, tx.SchedTaskDeliveriesMatchCountFmt(len(v.list), len(dl.Deliveries)), kit.FontCaption, kit.WeightRegular, v.tertiary).FontFeatures("tnum").Shrink(0).Margin(0, 4, 0, 0)
		})
	})
	if dl.DeliveriesErr != "" {
		ui.Text(c.Key("sched-deliv-error"), dl.DeliveriesErr).FontSize(kit.FontLabel).TextColor(v.p.Danger).Padding(4, 20).Selectable().Shrink(0)
	}
	if len(v.list) == 0 {
		v.middle(c, nil, tx.SchedTaskDeliveriesFilteredEmpty(), "", func() {
			kit.SettingsButton(c, "sched-deliv-reset-filters", v.p, tx.SchedTaskDeliveriesResetFilters()).OnClick(v.s.SchedTasks.resetDeliveriesFilters)
		})
		return
	}
	ui.Scroll(c.Key("sched-task-deliveries-scroll")).TrackScroll(&dl.DeliveriesScroll).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(0, 8, 14, 8).Children(func() {
			day := ""
			for _, d := range v.list {
				at, ok := agentproto.ParseScheduledISO(d.ReceivedAt)
				if ok {
					if name := kit.ChatDay(v.tx, at.Local(), v.now.Local()); name != day {
						day = name
						ui.Row(c.Key("day-"+day)).FillWidth().Height(28).Padding(4, 8, 0, 8).AlignItems(ui.Center).Shrink(0).Children(func() {
							v.text(c, day, kit.FontCaption, kit.WeightMedium, v.tertiary)
						})
					}
				}
				v.record(c, d, at)
			}
		})
	})
}

// results are the results to filter by: those that are there, and the one that is
// picked.
func (v *deliveriesPen) results() []string {
	there := map[string]bool{}
	for _, d := range v.dl.Deliveries {
		there[webhookDeliveryFilterKey(d)] = true
	}
	if picked := v.dl.DeliveriesFilterOutcome; picked != "" {
		there[picked] = true
	}
	var out []string
	for _, key := range webhookDeliveryOutcomeOrder {
		if there[key] {
			out = append(out, key)
			delete(there, key)
		}
	}
	return append(out, sortedKeys(there)...)
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func (v *deliveriesPen) search(c *ui.Context) {
	dl, tx, t := v.dl, v.tx, c.Theme()
	font := kit.FontLabel
	if kit.UsesTouchControls(c) {
		font = kit.FontReading
	}
	box := ui.Row(c.Key("sched-deliv-search-box")).FillWidth().Height(kit.TouchReach(c, 28)).Radius(8).Padding(0, 4, 0, 9).Gap(6).AlignItems(ui.Center).Background(v.p.Text.Alpha(.05))
	box.Children(func() {
		kit.SearchIcon.StandardView(c, v.tertiary).Shrink(0)
		in := ui.TextInput(c.Key("sched-deliv-search"), &dl.DeliveriesQuery).Label(tx.SchedTaskDeliveriesSearchLabel()).Placeholder(tx.SchedTaskDeliveriesSearchPlaceholder()).
			FontSize(font).Grow(1).MinWidth(0).Background(ui.Color{}).Border(0, ui.Color{}).Padding(0, 2).OnChange(v.narrowed)
		if v.beside {
			in.OnShortcut(0, ui.KeyDown, func() { v.step(1) })
			in.OnShortcut(0, ui.KeyUp, func() { v.step(-1) })
		}
		if in.Focused() {
			box.Border(1.25, t.Accent.Alpha(.65))
		}
		if dl.DeliveriesQuery != "" {
			kit.PageIconButton(c, "sched-deliv-search-clear", v.p, kit.PageIcon{Icon: kit.CloseIcon, Size: 20, Tone: v.secondary}, tx.SchedTaskDeliveriesClearSearch()).OnClick(func() {
				dl.DeliveriesQuery = ""
				v.narrowed()
			})
		}
	})
}

// resultMark is the mark of what came of a request.
func (v *deliveriesPen) resultMark(c *ui.Context, d deliverySummary, size float32) {
	ui.Box(c.Key("mark")).Size(16, 18).Center().Shrink(0).Children(func() {
		switch webhookDeliveryKindOf(d) {
		case deliveryRan:
			kit.CheckIcon.DrawView(c, size-1, v.p.Success, sfsymbols.Bold, true)
		case deliveryWaits:
			kit.ClockIcon.DrawView(c, size, v.p.Accent, sfsymbols.Medium, true)
		case deliveryFailed:
			kit.StatusErrorIcon.DrawView(c, size, v.p.Danger, sfsymbols.Medium, true)
		default:
			kit.RenderStatusDot(c, 8, v.tertiary)
		}
	})
}

// record is a request in the list.
func (v *deliveriesPen) record(c *ui.Context, d deliverySummary, at time.Time) {
	dl, picked := v.dl, v.beside && v.dl.SelectedDeliveryID == d.ID
	label, clock := webhookDeliveryOutcomeLabel(v.tx, d), ""
	if !at.IsZero() {
		clock = at.Local().Format("15:04")
	}
	row := ui.ButtonBase(c.Key("sched-deliv-row-"+d.ID)).FillWidth().MinHeight(kit.TouchReach(c, 44)).Padding(6, 10, 7, 8).Radius(8).Gap(8).AlignItems(ui.Start).Justify(ui.Start).
		KeepFocus().FocusRing(false).Role(ui.RoleListItem).Label(v.join(label, d.Method, clock)).AccessSelected(picked).Shrink(0)
	switch {
	case picked:
		row.Background(v.p.Accent.Alpha(.12))
	case row.Pressed():
		row.Background(v.p.Text.Alpha(.06))
	case kit.TouchHover(c, row):
		row.Background(v.p.Text.Alpha(.035))
	}
	if picked && dl.follow {
		dl.follow = false
		row.ScrollIntoView()
	}
	row.OnClick(func() { v.s.openDelivery(d.ID) })
	v.s.host.AttachContextMenuLazy(c, v.p, row, "sched-deliv-context-"+d.ID, label, func() []ContextActionItem {
		return []ContextActionItem{{Label: v.tx.SchedTaskDeliveryDeleteAction(), Icon: &kit.WSTrashIcon, Destructive: true, Disabled: dl.DeliveriesDeleting, Run: func() { v.remove(d) }}}
	})
	row.Children(func() {
		v.resultMark(c, d, 13)
		ui.Column(c.Key("about")).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c.Key("top")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				v.text(c, label, kit.FontBody, kit.WeightMedium, v.p.Text).Grow(1).MinWidth(0)
				v.text(c, clock, kit.FontLabel, kit.WeightRegular, v.tertiary).FontFeatures("tnum").Shrink(0)
			})
			about := d.Error
			if about == "" {
				about = kit.FormatByteSize(int64(d.BodyBytes))
			}
			v.text(c, v.join(d.Method, about), kit.FontLabel, kit.WeightRegular, v.secondary)
		})
	})
}

// remove deletes a request. One that still waits to run is asked about first.
func (v *deliveriesPen) remove(d deliverySummary) {
	v.dl.DeliveriesConfirmClear = false
	if d.PendingWindow {
		v.dl.DeliveriesConfirmDeleteID = d.ID
		return
	}
	v.s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{ID: v.dl.DeliveriesTaskID, DeliveryIDs: []string{d.ID}})
}

// errorMark is the mark over what went wrong.
func (v *deliveriesPen) errorMark(c *ui.Context) func() {
	return func() { kit.StatusErrorIcon.DrawView(c, 20, v.tertiary, sfsymbols.Regular, true) }
}

// middle says something where there is no list, under mark if there is one.
func (v *deliveriesPen) middle(c *ui.Context, mark func(), title, text string, act func()) {
	ui.Column(c.Key("middle")).FillWidth().Grow(1).MinHeight(160).Padding(24).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if mark != nil {
			mark()
		}
		ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(v.secondary).TextAlign(ui.Center)
		if text != "" {
			ui.Text(c, text).FontSize(kit.FontLabel).LineHeight(1.5).TextColor(v.tertiary).TextAlign(ui.Center).MaxWidth(300)
		}
		if act != nil {
			ui.Box(c).Margin(6, 0, 0, 0).Children(act)
		}
	})
}

// nothing is the list without a request.
func (v *deliveriesPen) nothing(c *ui.Context) {
	dl, tx := v.dl, v.tx
	switch {
	case dl.DeliveriesErr != "":
		v.middle(c, v.errorMark(c), dl.DeliveriesErr, "", func() {
			kit.SettingsButton(c, "sched-deliv-again", v.p, tx.SchedTaskRefreshAction()).OnClick(v.s.refreshDeliveriesFromDialog)
		})
	case dl.DeliveriesLoading:
		v.loading(c, tx.SchedTaskDeliveriesLoading())
	default:
		v.middle(c, func() { kit.RenderEmptyMark(c, v.p) }, tx.SchedTaskDeliveriesEmpty(), tx.SchedTaskDeliveriesDesc(), nil)
	}
}

func (v *deliveriesPen) loading(c *ui.Context, text string) {
	wait := ui.Row(c.Key("loading")).FillWidth().Grow(1).MinHeight(120).Gap(8).AlignItems(ui.Center).Justify(ui.Center)
	kit.ShowLoadingLate(c, wait)
	wait.Children(func() {
		kit.RenderPixelOrbitSpinner(c, 12, c.Theme().Dark, v.p, v.s.host.MotionDisabled(c))
		v.text(c, text, kit.FontLabel, kit.WeightRegular, v.secondary)
	})
}

// failed says why the last request was not deleted, until dismissed.
func (v *deliveriesPen) failed(c *ui.Context) {
	if v.dl.DeliveriesActionErr == "" {
		return
	}
	ui.Row(c.Key("sched-deliv-action-err")).FillWidth().Padding(8, 12, 8, 20).Gap(8).AlignItems(ui.Center).Shrink(0).Background(v.p.DangerContainer).Children(func() {
		ui.Text(c, v.dl.DeliveriesActionErr).FontSize(kit.FontLabel).TextColor(v.p.DangerOnContainer).Selectable().Grow(1).MinWidth(0)
		kit.PageIconButton(c, "sched-deliv-err-dismiss", v.p, kit.PageIcon{Icon: kit.CloseIcon, Size: 22, Tone: v.p.DangerOnContainer}, v.tx.IssueDialogClose()).
			OnClick(func() { v.dl.DeliveriesActionErr = "" })
	})
}

// confirm asks before requests are deleted that cannot come back, or that still
// wait to run.
func (v *deliveriesPen) confirm(c *ui.Context) {
	dl, tx := v.dl, v.tx
	one := dl.DeliveriesConfirmDeleteID != ""
	if !one && (!dl.DeliveriesConfirmClear || len(v.list) == 0) {
		return
	}
	narrowed := v.s.SchedTasks.DeliveriesFilterActive()
	in := agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{ID: dl.DeliveriesTaskID}
	ask, note, yes := tx.SchedTaskDeliveriesClearAllConfirmFmt(len(dl.Deliveries)), "", tx.SchedTaskDeliveriesConfirmDeleteBtn()
	switch {
	case one:
		ask, yes, in.DeliveryIDs = tx.SchedTaskDeliveryPendingDeleteConfirm(), tx.SchedTaskDeliveryPendingDeleteBtn(), []string{dl.DeliveriesConfirmDeleteID}
	case narrowed:
		ask = tx.SchedTaskDeliveriesClearFilteredConfirmFmt(len(v.list))
		for _, d := range v.list {
			in.DeliveryIDs = append(in.DeliveryIDs, d.ID)
		}
	default:
		in.All = true
	}
	if !one && slices.ContainsFunc(v.list, func(d deliverySummary) bool { return d.PendingWindow }) {
		note = tx.SchedTaskDeliveriesClearPendingNote()
	}
	ui.Row(c.Key("sched-deliv-confirm-bar")).FillWidth().Padding(10, 14, 10, 20).Gap(10).Wrap().AlignItems(ui.Center).Shrink(0).Background(v.p.DangerContainer).Children(func() {
		ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
			ui.Text(c, ask).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(v.p.DangerOnContainer)
			if note != "" {
				ui.Text(c, note).FontSize(kit.FontCaption).TextColor(v.p.DangerOnContainer)
			}
		})
		ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
			kit.SettingsButton(c, "sched-deliv-clear-cancel", v.p, tx.SchedTaskCancelAction()).Disabled(dl.DeliveriesDeleting).OnClick(func() {
				dl.DeliveriesConfirmClear, dl.DeliveriesConfirmDeleteID = false, ""
			})
			kit.SettingsDangerButton(c, "sched-deliv-clear-confirm", v.p, yes).Disabled(dl.DeliveriesDeleting).OnClick(func() { v.s.deleteDeliveriesFromDialog(in) })
		})
	})
}
