package settings

import (
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The delivery records are the requests that a webhook got: a list, and beside
// it the request picked there. Without the room for both, and on a phone, one
// opens over the list.

type deliverySummary = agentproto.ScheduledTaskWebhookDeliverySummary

// deliveriesPen draws the window.
type deliveriesPen struct {
	*schedulePen
	dl *SchedTaskDeliveriesModalState
	// list is what the filters leave, and counts how many there are of each
	// result.
	list   func() []deliverySummary
	counts func() map[string]int
	// beside is set when the picked request is next to the list.
	beside bool
}

const deliveriesListWidth = 344

func (s *Controller) scheduledTaskDeliveriesDialog(p kit.Palette) {
	dl := &s.SchedTasks.DelivUI
	shut := func() {
		dl.leaveDelivery()
		dl.DeliveriesOpen, dl.DeliveriesConfirmClear = false, false
	}
	pen := s.schedulePen(p)
	pen.window(scheduleWindow{key: "sched-task-deliveries", open: &dl.DeliveriesOpen, opened: &dl.opened, width: 980, height: 660, shut: shut}, func(room windowRoom) {
		v := deliveriesPen{schedulePen: pen, dl: dl}
		v.now = scheduleClock(func(time.Time) bool { return true })
		v.list, v.counts = live.Two(func() ([]deliverySummary, map[string]int) {
			return filterWebhookDeliveries(dl.Deliveries, dl.DeliveriesFilterMethod, dl.DeliveriesFilterOutcome, dl.DeliveriesQuery, v.tx)
		})
		v.head(shut)
		v.line(windowLine)
		live.From(func() bool { return !room.sheet && room.width() >= 740 && len(dl.Deliveries) > 0 }, func(beside bool) {
			v := v
			if v.beside = beside; beside {
				v.both()
				return
			}
			body := ui.Column().Key("body").Style(style.Width(style.Fill), style.Grow(1), style.Shrink(1), style.MinHeight(0))
			if room.sheet {
				body.Style(style.Height(room.height)) // the sheet keeps it, whatever is in it
			}
			body.Children(v.parts)
		})
		v.failed()
		v.confirm()
	})
}

// both are the list and the picked request beside it, which the arrows change.
func (v *deliveriesPen) both() {
	live.Sync(v.keepOpen)
	ui.Shortcut(0, ui.KeyDown, func() { v.step(1) })
	ui.Shortcut(0, ui.KeyUp, func() { v.step(-1) })
	ui.Row().Key("body").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
		ui.Column().Key("records").Style(style.Width(deliveriesListWidth), style.NoShrink(true), style.MinHeight(0)).Children(v.records)
		ui.Box().Style(style.Width(.5), style.Background(v.p.Text.Alpha(windowLine)), style.NoShrink(true))
		ui.Column().Key("one").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
			ui.DynamicOn(live.Of(func() string { return v.dl.SelectedDeliveryID }), func(id string) { v.one(id, nil) })
		})
	})
}

// parts are the list and, over it, the request that is open. A swipe leaves it.
func (v *deliveriesPen) parts() {
	kit.SwipeLevels[string]{
		At:   func() string { return v.dl.SelectedDeliveryID },
		From: func(id string) (string, bool) { return "", id != "" && !v.dl.DeliveriesDeleting },
		Back: v.dl.leaveDelivery,
		Foot: live.Just(float32(0)),
		Draw: func(id string) {
			if id == "" {
				v.records()
			} else {
				v.one(id, v.dl.leaveDelivery)
			}
		},
	}.Show()
}

// keepOpen has one of the requests in the list open: the one that is, the one
// that takes its place, or the first.
func (v *deliveriesPen) keepOpen() {
	dl, list := v.dl, v.list()
	at := func(id string) bool {
		return slices.ContainsFunc(list, func(d deliverySummary) bool { return d.ID == id })
	}
	next := dl.deliveryNext
	dl.deliveryNext = ""
	switch {
	case dl.DeliveriesDeleting, at(dl.SelectedDeliveryID):
	case at(next):
		v.s.openDelivery(next)
	case len(list) > 0:
		v.s.openDelivery(list[0].ID)
	case dl.SelectedDeliveryID != "":
		dl.leaveDelivery()
	}
}

// step opens the request that is by places further down the list.
func (v *deliveriesPen) step(by int) {
	list := v.list()
	i := slices.IndexFunc(list, func(d deliverySummary) bool { return d.ID == v.dl.SelectedDeliveryID })
	if to := i + by; i >= 0 && to >= 0 && to < len(list) {
		v.s.openDelivery(list[to].ID)
		v.dl.follow = true
	}
}

func (v *deliveriesPen) head(shut func()) {
	dl, tx := v.dl, v.tx
	ui.Row().Key("head").Style(style.Width(style.Fill), style.Height(editorHead), style.Padding(0, 12, 0, 20), style.Gap(2), style.NoShrink(true)).Children(func() {
		v.text(tx.SchedTaskDeliveriesTitleFmt(dl.DeliveriesTaskTitle), kit.FontBody, kit.WeightStrong, v.p.Text).Style(style.Grow(1), style.MinWidth(0))
		loading := live.Of(func() bool { return dl.DeliveriesLoading })
		v.iconButton("sched-deliv-refresh", kit.RefreshIcon, tx.SchedTaskRefreshAction()).Disabled(live.Of(func() bool { return dl.DeliveriesLoading || dl.DeliveriesDeleting })).
			Style(style.When(loading, style.Disabled(style.Opacity(.2)))).OnClick(v.s.refreshDeliveriesFromDialog)
		live.Show(func() bool { return len(v.list()) > 0 }, func() {
			more := v.iconButton("sched-deliv-more", kit.RDMoreIcon, tx.SchedTaskMoreActions())
			v.s.host.AttachAdaptiveMenuButtonLazy(v.p, more, "sched-deliv-more-menu", tx.SchedTaskDeliveriesAction(), func() []kit.ActionSheetItem {
				label := tx.SchedTaskDeliveriesClearAll()
				if v.s.SchedTasks.DeliveriesFilterActive() {
					label = tx.SchedTaskDeliveriesDeleteFilteredFmt(len(v.list()))
				}
				return []kit.ActionSheetItem{{Label: label, Icon: &kit.WSTrashIcon, Destructive: true, Disabled: dl.DeliveriesDeleting, Run: func() {
					dl.DeliveriesConfirmDeleteID, dl.DeliveriesConfirmClear = "", true
				}}}
			})
		})
		v.iconButton("sched-deliv-close", kit.CloseIcon, tx.IssueDialogClose()).OnClick(shut)
	})
}

// records are the filters and the list below them.
func (v *deliveriesPen) records() {
	dl, tx := v.dl, v.tx
	live.Show(func() bool { return len(dl.Deliveries) == 0 }, v.nothing, func() {
		ui.Column().Key("filters").Style(style.Width(style.Fill), style.Padding(10, 12, 4, 12), style.Gap(5), style.NoShrink(true)).Children(func() {
			v.search()
			ui.Row().Style(style.Width(style.Fill), style.Gap(2)).Children(v.narrowing)
		})
		problem := live.Of(func() string { return dl.DeliveriesErr })
		ui.Show(func() bool { return problem() != "" }, func() {
			ui.Text(problem).Key("sched-deliv-error").Style(style.FontSize(kit.FontLabel), style.TextColor(v.p.Danger), style.Padding(4, 20), style.NoShrink(true)).Selectable()
		})
		live.Show(func() bool { return len(v.list()) == 0 }, func() {
			v.middle(nil, tx.SchedTaskDeliveriesFilteredEmpty(), "", func() {
				kit.SettingsButton("sched-deliv-reset-filters", v.p, tx.SchedTaskDeliveriesResetFilters()).OnClick(v.s.SchedTasks.resetDeliveriesFilters)
			})
		}, func() {
			ui.ScrollView().Key("sched-task-deliveries-scroll").TrackScroll(dl.DeliveriesScroll).Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(0, 8, 14, 8)).Children(func() {
					live.Each(v.lines, func(line deliveryLine) string { return line.id }, func(id string, line func() deliveryLine) { v.record(id, line) })
				})
			})
		})
	})
}

// narrowing are the filters below the search field.
func (v *deliveriesPen) narrowing() {
	dl, tx := v.dl, v.tx
	v.filter("sched-deliv-outcome-filter", kit.AgentListFilterIcon, tx.SchedTaskDeliveriesResult(), func() []kit.SelectOption {
		options, counts := []kit.SelectOption{{Label: tx.SchedTaskDeliveriesAllResults()}}, v.counts()
		for _, key := range v.results() {
			options = append(options, kit.SelectOption{Value: key, Label: webhookDeliveryOutcomeLabelByKey(tx, key) + "  " + strconv.Itoa(counts[key])})
		}
		return options
	}, func() string { return dl.DeliveriesFilterOutcome }, func(key string) {
		dl.DeliveriesFilterOutcome = key
		dl.narrowed()
	})
	methods := func() []kit.SelectOption {
		return webhookDeliveryMethodOptions(tx, dl.Deliveries, dl.DeliveriesFilterMethod)
	}
	live.Show(func() bool { return len(methods()) > 2 }, func() {
		v.filter("sched-deliv-method-filter", kit.GlobeIcon, tx.SchedTaskDeliveriesMethodLabel(), methods, func() string { return dl.DeliveriesFilterMethod }, func(method string) {
			dl.DeliveriesFilterMethod = method
			dl.narrowed()
		})
	})
	ui.Spacer()
	v.text(live.Of(func() string { return tx.SchedTaskDeliveriesMatchCountFmt(len(v.list()), len(dl.Deliveries)) }), kit.FontCaption, kit.WeightRegular, v.tertiary).
		Style(style.FontFeatures("tnum"), style.NoShrink(true), style.MarginRight(4))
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

func (v *deliveriesPen) search() {
	dl, tx, font := v.dl, v.tx, kit.FontLabel
	if kit.UsesTouchControls() {
		font = kit.FontReading
	}
	box := ui.Row().Key("sched-deliv-search-box").Style(style.Width(style.Fill), style.Height(kit.TouchReach(28)), style.Radius(8), style.Padding(0, 4, 0, 9), style.Gap(6), style.Background(v.p.Text.Alpha(.05)),
		style.FocusWithin(style.BorderWidth(1.25), style.BorderColor(style.Palette.Accent.Alpha(.65))))
	box.Children(func() {
		kit.SearchIcon.StandardView(v.tertiary).Style(style.NoShrink(true))
		in := ui.TextInputBase(live.Field(func() *string { return &dl.DeliveriesQuery })).Placeholder(tx.SchedTaskDeliveriesSearchPlaceholder()).OnChange(dl.narrowed)
		in.OnTextKey(func(k ui.TextKey) bool {
			if !v.beside || k.Mods != 0 || k.Key != ui.KeyDown && k.Key != ui.KeyUp {
				return false
			}
			if k.Key == ui.KeyDown {
				v.step(1)
			} else {
				v.step(-1)
			}
			return true
		})
		in.Key("sched-deliv-search").Label(tx.SchedTaskDeliveriesSearchLabel()).Style(style.FontSize(font), style.TextColor(v.p.Text), style.Grow(1), style.MinWidth(0), style.Padding(0, 2))
		live.Show(func() bool { return dl.DeliveriesQuery != "" }, func() {
			kit.PageIconButton("sched-deliv-search-clear", v.p, kit.PageIcon{Icon: kit.CloseIcon, Size: 20, Tone: v.secondary}, tx.SchedTaskDeliveriesClearSearch()).OnClick(func() {
				dl.DeliveriesQuery = ""
				dl.narrowed()
			})
		})
	})
}

// resultMark is the mark of what came of a request.
func (v *deliveriesPen) resultMark(kind webhookDeliveryKind, size float32) {
	ui.Box().Style(style.Width(16), style.Height(18), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
		switch kind {
		case deliveryRan:
			kit.CheckIcon.DrawView(size-1, v.p.Success, sfsymbols.Bold, true)
		case deliveryWaits:
			kit.ClockIcon.DrawView(size, v.p.Accent, sfsymbols.Medium, true)
		case deliveryFailed:
			kit.StatusErrorIcon.DrawView(size, v.p.Danger, sfsymbols.Medium, true)
		default:
			kit.RenderStatusDot(8, v.tertiary)
		}
	})
}

// deliveryLine is a request as the list has it, under day when it is the first
// of one.
type deliveryLine struct {
	id, day              string
	label, clock, method string
	about                string
	kind                 webhookDeliveryKind
}

func (v *deliveriesPen) lines() []deliveryLine {
	list, now, day := v.list(), v.now().Local(), ""
	lines := make([]deliveryLine, len(list))
	for i, d := range list {
		line := deliveryLine{id: d.ID, label: webhookDeliveryOutcomeLabel(v.tx, d), method: d.Method, about: d.Error, kind: webhookDeliveryKindOf(d)}
		if line.about == "" {
			line.about = kit.FormatByteSize(int64(d.BodyBytes))
		}
		if at, ok := agentproto.ParseScheduledISO(d.ReceivedAt); ok {
			line.clock = at.Local().Format("15:04")
			if name := kit.ChatDay(v.tx, at.Local(), now); name != day {
				line.day, day = name, name
			}
		}
		lines[i] = line
	}
	return lines
}

// record is a request in the list.
func (v *deliveriesPen) record(id string, line func() deliveryLine) {
	day := live.Of(func() string { return line().day })
	ui.Show(func() bool { return day() != "" }, func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(28), style.Padding(4, 8, 0, 8), style.NoShrink(true)).Children(func() {
			v.text(day, kit.FontCaption, kit.WeightMedium, v.tertiary)
		})
	})
	dl := v.dl
	picked := live.Of(func() bool { return v.beside && dl.SelectedDeliveryID == id })
	live.From(func() deliveryLine {
		d := line()
		d.day = ""
		return d
	}, func(d deliveryLine) {
		row := ui.ButtonBase().Key("sched-deliv-row-"+id).KeepFocus().FocusRing(false).Role(ui.RoleListItem).Label(v.join(d.label, d.method, d.clock)).AccessSelected(picked).
			Style(style.Width(style.Fill), style.MinHeight(kit.TouchReach(44)), style.Padding(6, 10, 7, 8), style.Radius(8), style.Gap(8), style.Align(style.Start), style.Justify(style.Start), style.NoShrink(true),
				kit.Hovered(style.Background(v.p.Text.Alpha(.035))), style.Pressed(style.Background(v.p.Text.Alpha(.06))), kit.Holds(picked, style.Background(v.p.Accent.Alpha(.12))))
		live.Sync(func() {
			if dl.follow && picked() {
				dl.follow = false
				row.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
		row.OnClick(func() { v.s.openDelivery(id) })
		v.s.host.AttachAdaptiveContextMenuLazy(v.p, row, "sched-deliv-context-"+id, d.label, func() []kit.ActionSheetItem {
			return []kit.ActionSheetItem{{Label: v.tx.SchedTaskDeliveryDeleteAction(), Icon: &kit.WSTrashIcon, Destructive: true, Disabled: dl.DeliveriesDeleting, Run: func() { v.remove(id) }}}
		})
		row.Children(func() {
			v.resultMark(d.kind, 13)
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
					v.text(d.label, kit.FontBody, kit.WeightMedium, v.p.Text).Style(style.Grow(1), style.MinWidth(0))
					v.text(d.clock, kit.FontLabel, kit.WeightRegular, v.tertiary).Style(style.FontFeatures("tnum"), style.NoShrink(true))
				})
				v.text(v.join(d.method, d.about), kit.FontLabel, kit.WeightRegular, v.secondary)
			})
		})
	})
}

// remove deletes a request. One that still waits to run is asked about first.
func (v *deliveriesPen) remove(id string) {
	v.dl.DeliveriesConfirmClear = false
	if slices.ContainsFunc(v.dl.Deliveries, func(d deliverySummary) bool { return d.ID == id && d.PendingWindow }) {
		v.dl.DeliveriesConfirmDeleteID = id
		return
	}
	v.s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{ID: v.dl.DeliveriesTaskID, DeliveryIDs: []string{id}})
}

// errorMark is the mark over what went wrong.
func (v *deliveriesPen) errorMark() {
	kit.StatusErrorIcon.DrawView(20, v.tertiary, sfsymbols.Regular, true)
}

// middle says something where there is no list, under mark if there is one.
func (v *deliveriesPen) middle(mark func(), title, text string, act func()) {
	ui.Column().Key("middle").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(160), style.Padding(24), style.Gap(8), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		if mark != nil {
			mark()
		}
		ui.Text(title).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(v.secondary), style.TextAlign(style.Center))
		if text != "" {
			ui.Text(text).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.5), style.TextColor(v.tertiary), style.TextAlign(style.Center), style.MaxWidth(300))
		}
		if act != nil {
			ui.Box().Style(style.MarginTop(6)).Children(act)
		}
	})
}

// nothing is the list without a request.
func (v *deliveriesPen) nothing() {
	dl, tx := v.dl, v.tx
	err, loading := live.Two(func() (string, bool) { return dl.DeliveriesErr, dl.DeliveriesLoading })
	ui.DynamicOn(err, func(err string) {
		if err != "" {
			v.middle(v.errorMark, err, "", func() {
				kit.SettingsButton("sched-deliv-again", v.p, tx.SchedTaskRefreshAction()).OnClick(v.s.refreshDeliveriesFromDialog)
			})
			return
		}
		ui.Show(loading, func() { v.loading(tx.SchedTaskDeliveriesLoading()) }, func() {
			v.middle(func() { kit.RenderEmptyMark(v.p) }, tx.SchedTaskDeliveriesEmpty(), tx.SchedTaskDeliveriesDesc(), nil)
		})
	})
}

func (v *deliveriesPen) loading(text string) {
	wait := ui.Row().Key("loading").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(120), style.Gap(8), style.Justify(style.Center))
	kit.ShowLoadingLate(wait)
	wait.Children(func() {
		v.spinner(12)
		v.text(text, kit.FontLabel, kit.WeightRegular, v.secondary)
	})
}

// failed says why the last request was not deleted, until dismissed.
func (v *deliveriesPen) failed() {
	why := live.Of(func() string { return v.dl.DeliveriesActionErr })
	ui.Show(func() bool { return why() != "" }, func() {
		ui.Row().Key("sched-deliv-action-err").Style(style.Width(style.Fill), style.Padding(8, 12, 8, 20), style.Gap(8), style.NoShrink(true), style.Background(v.p.DangerContainer)).Children(func() {
			ui.Text(why).Style(style.FontSize(kit.FontLabel), style.TextColor(v.p.DangerOnContainer), style.Grow(1), style.MinWidth(0)).Selectable()
			kit.PageIconButton("sched-deliv-err-dismiss", v.p, kit.PageIcon{Icon: kit.CloseIcon, Size: 22, Tone: v.p.DangerOnContainer}, v.tx.IssueDialogClose()).
				OnClick(func() { v.dl.DeliveriesActionErr = "" })
		})
	})
}

// confirm asks before requests are deleted that cannot come back, or that still
// wait to run.
func (v *deliveriesPen) confirm() {
	type question struct{ ask, note, yes string }
	dl, tx := v.dl, v.tx
	dismiss := func() { dl.DeliveriesConfirmClear, dl.DeliveriesConfirmDeleteID = false, "" }
	deleting := live.Of(func() bool { return dl.DeliveriesDeleting })
	live.From(func() question {
		list := v.list()
		switch {
		case dl.DeliveriesConfirmDeleteID != "":
			return question{ask: tx.SchedTaskDeliveryPendingDeleteConfirm(), yes: tx.SchedTaskDeliveryPendingDeleteBtn()}
		case !dl.DeliveriesConfirmClear || len(list) == 0:
			return question{}
		}
		q := question{ask: tx.SchedTaskDeliveriesClearAllConfirmFmt(len(dl.Deliveries)), yes: tx.SchedTaskDeliveriesConfirmDeleteBtn()}
		if v.s.SchedTasks.DeliveriesFilterActive() {
			q.ask = tx.SchedTaskDeliveriesClearFilteredConfirmFmt(len(list))
		}
		if slices.ContainsFunc(list, func(d deliverySummary) bool { return d.PendingWindow }) {
			q.note = tx.SchedTaskDeliveriesClearPendingNote()
		}
		return q
	}, func(q question) {
		if q.ask == "" {
			return
		}
		bar := ui.Row().Key("sched-deliv-confirm-bar").Style(style.Width(style.Fill), style.Padding(10, 14, 10, 20), style.Gap(10), style.Wrap(true), style.NoShrink(true), style.Background(v.p.DangerContainer))
		bar.OverlayShortcut(0, ui.KeyEscape, dismiss)
		bar.Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(180), style.Gap(2)).Children(func() {
				ui.Text(q.ask).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(v.p.DangerOnContainer))
				if q.note != "" {
					ui.Text(q.note).Style(style.FontSize(kit.FontCaption), style.TextColor(v.p.DangerOnContainer))
				}
			})
			ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
				kit.SettingsButton("sched-deliv-clear-cancel", v.p, tx.SchedTaskCancelAction()).Disabled(deleting).OnClick(dismiss)
				kit.SettingsDangerButton("sched-deliv-clear-confirm", v.p, q.yes).Disabled(deleting).OnClick(v.clear)
			})
		})
	})
}

// clear deletes what confirm asks about.
func (v *deliveriesPen) clear() {
	in := agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{ID: v.dl.DeliveriesTaskID}
	switch {
	case v.dl.DeliveriesConfirmDeleteID != "":
		in.DeliveryIDs = []string{v.dl.DeliveriesConfirmDeleteID}
	case v.s.SchedTasks.DeliveriesFilterActive():
		for _, d := range v.list() {
			in.DeliveryIDs = append(in.DeliveryIDs, d.ID)
		}
	default:
		in.All = true
	}
	v.s.deleteDeliveriesFromDialog(in)
}
