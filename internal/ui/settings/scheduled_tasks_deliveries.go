package settings

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func webhookDeliveryOutcomeLabel(tx locales.Messages, sum agentproto.ScheduledTaskWebhookDeliverySummary) string {
	if sum.PendingWindow {
		return tx.SchedTaskOutcomePendingWindow()
	}
	switch sum.Outcome {
	case agentproto.WebhookOutcomeAccepted:
		return tx.SchedTaskOutcomeAccepted()
	case agentproto.WebhookOutcomeDispatchFailed:
		return tx.SchedTaskOutcomeDispatchFailed()
	case agentproto.WebhookOutcomeDuplicate:
		return tx.SchedTaskOutcomeDuplicate()
	case agentproto.WebhookOutcomeCoalesced:
		return tx.SchedTaskOutcomeCoalesced()
	case agentproto.WebhookOutcomeRejectedSignature:
		return tx.SchedTaskOutcomeRejectedSig()
	case agentproto.WebhookOutcomeDisabled:
		return tx.SchedTaskOutcomeDisabled()
	case agentproto.WebhookOutcomeRateLimited:
		return tx.SchedTaskOutcomeRateLimited()
	case agentproto.WebhookOutcomeExpired:
		return tx.SchedTaskOutcomeExpired()
	case agentproto.WebhookOutcomeFiltered:
		return tx.SchedTaskOutcomeFiltered()
	default:
		return sum.Outcome
	}
}

func webhookDeliveryOutcomeColors(p kit.Palette, sum agentproto.ScheduledTaskWebhookDeliverySummary) (fg, bg ui.Color) {
	if sum.PendingWindow {
		return p.Accent, p.Accent.Alpha(.12)
	}
	switch sum.Outcome {
	case agentproto.WebhookOutcomeAccepted:
		return p.Success, p.Success.Alpha(.13)
	case agentproto.WebhookOutcomeDispatchFailed, agentproto.WebhookOutcomeRejectedSignature, agentproto.WebhookOutcomeRateLimited, agentproto.WebhookOutcomeExpired:
		return p.Danger, p.Danger.Alpha(.13)
	default:
		return p.Muted, p.Text.Alpha(.07)
	}
}

var webhookDeliveryOutcomeOrder = []string{
	"pending_window",
	agentproto.WebhookOutcomeAccepted,
	agentproto.WebhookOutcomeDispatchFailed,
	agentproto.WebhookOutcomeRejectedSignature,
	agentproto.WebhookOutcomeFiltered,
	agentproto.WebhookOutcomeCoalesced,
	agentproto.WebhookOutcomeDuplicate,
	agentproto.WebhookOutcomeDisabled,
	agentproto.WebhookOutcomeRateLimited,
	agentproto.WebhookOutcomeExpired,
}

func webhookDeliveryFilterKey(sum agentproto.ScheduledTaskWebhookDeliverySummary) string {
	if sum.PendingWindow {
		return "pending_window"
	}
	return sum.Outcome
}

func webhookDeliveryOutcomeLabelByKey(tx locales.Messages, key string) string {
	if key == "pending_window" {
		return tx.SchedTaskOutcomePendingWindow()
	}
	return webhookDeliveryOutcomeLabel(tx, agentproto.ScheduledTaskWebhookDeliverySummary{Outcome: key})
}

func webhookDeliveryOutcomeColorsByKey(p kit.Palette, key string) (fg, bg ui.Color) {
	if key == "pending_window" {
		return p.Accent, p.Accent.Alpha(.12)
	}
	return webhookDeliveryOutcomeColors(p, agentproto.ScheduledTaskWebhookDeliverySummary{Outcome: key})
}

func (st *ScheduledTasksState) DeliveriesFilterActive() bool {
	return st.DelivUI.DeliveriesFilterOutcome != "" ||
		st.DelivUI.DeliveriesFilterMethod != "" ||
		strings.TrimSpace(st.DelivUI.DeliveriesQuery) != ""
}

func (st *ScheduledTasksState) resetDeliveriesFilters() {
	st.DelivUI.DeliveriesFilterOutcome = ""
	st.DelivUI.DeliveriesFilterMethod = ""
	st.DelivUI.DeliveriesQuery = ""
	st.DelivUI.DeliveriesConfirmClear = false
	st.DelivUI.DeliveriesConfirmDeleteID = ""
	st.DelivUI.DeliveriesScroll.Y = 0
}

func webhookDeliveryMethodOptions(tx locales.Messages, deliveries []agentproto.ScheduledTaskWebhookDeliverySummary, selected string) []kit.SelectOption {
	seen := make(map[string]bool, 4)
	for _, d := range deliveries {
		if m := strings.ToUpper(strings.TrimSpace(d.Method)); m != "" {
			seen[m] = true
		}
	}
	if m := strings.ToUpper(strings.TrimSpace(selected)); m != "" {
		seen[m] = true
	}
	preferred := []string{"POST", "GET", "PUT", "PATCH"}
	opts := []kit.SelectOption{{Value: "", Label: tx.SchedTaskDeliveriesAllMethods()}}
	for _, m := range preferred {
		if seen[m] {
			opts = append(opts, kit.SelectOption{Value: m, Label: m})
			delete(seen, m)
		}
	}
	if len(seen) > 0 {
		extra := make([]string, 0, len(seen))
		for m := range seen {
			extra = append(extra, m)
		}
		slices.Sort(extra)
		for _, m := range extra {
			opts = append(opts, kit.SelectOption{Value: m, Label: m})
		}
	}
	return opts
}

func webhookDeliveryMatchesQuery(
	d agentproto.ScheduledTaskWebhookDeliverySummary,
	tokens []string,
	tx, enTx, zhTx locales.Messages,
) bool {
	if len(tokens) == 0 {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{
		d.ID,
		d.Method,
		d.Outcome,
		webhookDeliveryOutcomeLabel(tx, d),
		webhookDeliveryOutcomeLabel(enTx, d),
		webhookDeliveryOutcomeLabel(zhTx, d),
		d.Error,
		d.ContentType,
		strings.Join(d.MissingFields, " "),
		d.ReceivedAt,
	}, " "))
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func filterWebhookDeliveries(
	deliveries []agentproto.ScheduledTaskWebhookDeliverySummary,
	methodFilter, outcomeFilter, query string,
	tx locales.Messages,
) (filtered []agentproto.ScheduledTaskWebhookDeliverySummary, counts map[string]int, queryMatchCount int) {
	counts = make(map[string]int, len(webhookDeliveryOutcomeOrder))
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	var enTx, zhTx locales.Messages
	if len(tokens) > 0 {
		enTx = locales.In("en")
		zhTx = locales.In("zh-Hans")
	}
	normMethod := strings.ToUpper(strings.TrimSpace(methodFilter))
	for _, d := range deliveries {
		if normMethod != "" && !strings.EqualFold(strings.TrimSpace(d.Method), normMethod) {
			continue
		}
		if !webhookDeliveryMatchesQuery(d, tokens, tx, enTx, zhTx) {
			continue
		}
		queryMatchCount++
		fk := webhookDeliveryFilterKey(d)
		counts[fk]++
		if outcomeFilter == "" || fk == outcomeFilter {
			filtered = append(filtered, d)
		}
	}
	return filtered, counts, queryMatchCount
}

func (s *Controller) deleteDeliveriesFromDialog(in agentproto.ScheduledTaskDeleteWebhookDeliveriesInput) {
	st := &s.SchedTasks
	if st.DelivUI.DeliveriesDeleting || !st.DelivUI.DeliveriesOpen {
		return
	}
	st.DelivUI.DeliveriesDeleting = true
	st.DelivUI.DeliveriesActionErr = ""
	st.DelivUI.DeliveriesConfirmClear = false
	st.DelivUI.DeliveriesConfirmDeleteID = ""
	st.DelivUI.DeliveriesReqSeq++
	reqSID := st.DelivUI.DeliveriesServerID
	reqTID := st.DelivUI.DeliveriesTaskID
	s.host.DeleteScheduledTaskWebhookDeliveriesAsync(reqSID, in, func(res agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, err error) {
		if !st.DelivUI.DeliveriesOpen || st.DelivUI.DeliveriesServerID != reqSID || st.DelivUI.DeliveriesTaskID != reqTID {
			return
		}
		st.DelivUI.DeliveriesDeleting = false
		if err != nil {
			st.DelivUI.DeliveriesActionErr = err.Error()
			return
		}
		if in.All {
			st.DelivUI.Deliveries = nil
			st.DelivUI.SelectedDeliveryID = ""
			st.DelivUI.SelectedDelivery = nil
			st.DelivUI.SelectedDeliveryErr = ""
			st.DelivUI.SelectedDeliveryLoad = false
		} else {
			delSet := make(map[string]bool, len(in.DeliveryIDs)+1)
			if in.DeliveryID != "" {
				delSet[in.DeliveryID] = true
			}
			for _, id := range in.DeliveryIDs {
				if id != "" {
					delSet[id] = true
				}
			}
			kept := make([]agentproto.ScheduledTaskWebhookDeliverySummary, 0, len(st.DelivUI.Deliveries))
			for _, d := range st.DelivUI.Deliveries {
				if !delSet[d.ID] {
					kept = append(kept, d)
				}
			}
			st.DelivUI.Deliveries = kept
			if delSet[st.DelivUI.SelectedDeliveryID] {
				st.DelivUI.SelectedDeliveryID = ""
				st.DelivUI.SelectedDelivery = nil
				st.DelivUI.SelectedDeliveryErr = ""
				st.DelivUI.SelectedDeliveryLoad = false
			}
		}
		if res.Remaining != len(st.DelivUI.Deliveries) {
			syncSeq := st.DelivUI.DeliveriesReqSeq
			s.host.ListScheduledTaskWebhookDeliveriesAsync(reqSID, reqTID, func(listRes agentproto.ScheduledTaskListWebhookDeliveriesResult, listErr error) {
				if !st.DelivUI.DeliveriesOpen || st.DelivUI.DeliveriesReqSeq != syncSeq || st.DelivUI.DeliveriesServerID != reqSID || st.DelivUI.DeliveriesTaskID != reqTID {
					return
				}
				if listErr == nil {
					st.DelivUI.Deliveries = listRes.Deliveries
				}
			})
		}
	})
}

func (s *Controller) scheduledTaskDeliveriesDialog(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, cardColor, searchBg, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	st := &s.SchedTasks

	closeDialog := func() {
		st.DelivUI.DeliveriesOpen = false
		st.DelivUI.SelectedDeliveryID = ""
		st.DelivUI.SelectedDelivery = nil
		st.DelivUI.SelectedDeliveryErr = ""
		st.DelivUI.DeliveriesConfirmClear = false
		st.DelivUI.DeliveriesConfirmDeleteID = ""
		st.DelivUI.DeliveriesActionErr = ""
	}

	ui.DialogBase(c.Key("sched-task-deliveries-dialog"), &st.DelivUI.DeliveriesOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, maxBodyH := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 600)
		panel.Column().Background(popupColor).
			Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(0).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10})

		filtered, counts, queryMatchCount := filterWebhookDeliveries(
			st.DelivUI.Deliveries,
			st.DelivUI.DeliveriesFilterMethod,
			st.DelivUI.DeliveriesFilterOutcome,
			st.DelivUI.DeliveriesQuery,
			tx,
		)
		showFilterBar := st.DelivUI.SelectedDeliveryID == "" && !st.DelivUI.DeliveriesLoading && st.DelivUI.DeliveriesErr == "" &&
			(len(st.DelivUI.Deliveries) > 0 || st.DeliveriesFilterActive())
		showClearConfirm := st.DelivUI.SelectedDeliveryID == "" && st.DelivUI.DeliveriesConfirmClear && len(filtered) > 0
		showDetailConfirm := st.DelivUI.SelectedDeliveryID != "" && st.DelivUI.DeliveriesConfirmDeleteID == st.DelivUI.SelectedDeliveryID

		extraChrome := float32(0)
		if showFilterBar {
			extraChrome += 72
		}
		if showClearConfirm || showDetailConfirm {
			extraChrome += 64
		}
		if !sheet {
			_, winH := c.Size()
			maxBodyH = max(float32(140), min(float32(380), winH-180-extraChrome))
		} else {
			maxBodyH = max(float32(120), maxBodyH-extraChrome)
		}

		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, func() {
				if st.DelivUI.DeliveriesConfirmClear || st.DelivUI.DeliveriesConfirmDeleteID != "" {
					st.DelivUI.DeliveriesConfirmClear = false
					st.DelivUI.DeliveriesConfirmDeleteID = ""
					return
				}
				closeDialog()
			})

			ui.Column(c).FillWidth().Padding(14, 20, 10, 20).Gap(3).Shrink(0).Children(func() {
				ui.Text(c, tx.SchedTaskDeliveriesTitleFmt(st.DelivUI.DeliveriesTaskTitle)).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, tx.SchedTaskDeliveriesDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			kit.SettingsRule(c, p)

			if showFilterBar {
				s.renderDeliveriesFilterBar(c, deliveriesFilterBarArgs{
					t: t, p: p, tx: tx, cardColor: cardColor, searchBg: searchBg,
					counts: counts, queryMatchCount: queryMatchCount, filteredCount: len(filtered),
				})
				kit.SettingsRule(c, p)
			}

			if st.DelivUI.DeliveriesActionErr != "" {
				ui.Box(c.Key("sched-deliv-action-err")).FillWidth().Padding(8, 20).Shrink(0).
					Background(p.DangerContainer).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, st.DelivUI.DeliveriesActionErr).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer).Selectable().Grow(1).MinWidth(0)
						dismiss := ui.ButtonBase(c.Key("sched-deliv-err-dismiss")).Size(20, 20).Radius(10).Center().
							Label(tx.SchedTaskCancelAction()).OnClick(func() {
							st.DelivUI.DeliveriesActionErr = ""
						})
						if kit.TouchHover(c, dismiss) {
							dismiss.Background(p.Danger.Alpha(.16))
						}
						dismiss.Children(func() {
							kit.CloseIcon.StandardView(c, p.DangerOnContainer)
						})
					})
				})
				kit.SettingsRule(c, p)
			}

			now := time.Now()
			if st.DelivUI.SelectedDeliveryID != "" {
				ui.Scroll(c.Key("sched-task-delivery-detail-scroll")).TrackScroll(&st.DelivUI.DeliveriesDetailScroll).
					MaxHeight(maxBodyH).Shrink(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(14, 20, 16, 20).Gap(10).Children(func() {
						s.renderDeliveryDetailView(c, p, tx, cardColor, now)
					})
				})
			} else {
				ui.Scroll(c.Key("sched-task-deliveries-scroll")).TrackScroll(&st.DelivUI.DeliveriesScroll).
					MaxHeight(maxBodyH).Shrink(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(14, 20, 16, 20).Gap(10).Children(func() {
						s.renderDeliveriesListView(c, p, tx, filtered, now)
					})
				})
			}

			if showClearConfirm || showDetailConfirm {
				kit.SettingsRule(c, p)
				s.renderDeliveriesActionConfirmBar(c, p, tx, filtered, showDetailConfirm)
			}

			kit.SettingsRule(c, p)

			s.renderDeliveriesDialogFooter(c, p, tx, filtered, closeDialog)
		})
	})
}

type deliveriesFilterBarArgs struct {
	t               *ui.Theme
	p               kit.Palette
	tx              locales.Messages
	cardColor       ui.Color
	searchBg        ui.Color
	counts          map[string]int
	queryMatchCount int
	filteredCount   int
}

func (s *Controller) renderDeliveriesFilterBar(c *ui.Context, args deliveriesFilterBarArgs) {
	t, p, tx, cardColor, searchBg, counts, queryMatchCount, filteredCount :=
		args.t, args.p, args.tx, args.cardColor, args.searchBg, args.counts, args.queryMatchCount, args.filteredCount
	st := &s.SchedTasks
	fieldBg := searchBg
	borderCol := t.Text.Alpha(.16)
	if !t.Dark {
		fieldBg = cardColor.Mix(t.Text, .028)
		borderCol = t.Text.Alpha(.18)
	}
	ctrlH := kit.WorkspaceControlSize(c, 28)
	fontSize := float32(12)
	if kit.UsesTouchControls(c) {
		ctrlH = max(ctrlH, 38)
		fontSize = kit.FontBody
	}

	ui.Column(c.Key("sched-deliv-filter-bar")).FillWidth().Padding(10, 20, 10, 20).Gap(8).Shrink(0).Children(func() {
		methodOpts := webhookDeliveryMethodOptions(tx, st.DelivUI.Deliveries, st.DelivUI.DeliveriesFilterMethod)
		ui.Row(c.Key("sched-deliv-search-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			searchBox := ui.Row(c.Key("sched-deliv-search-box")).Grow(1).MinWidth(0).Height(ctrlH).
				Radius(7).Padding(0, 9).Gap(6).AlignItems(ui.Center).Background(fieldBg)
			searchBox.Children(func() {
				kit.SearchIcon.StandardView(c, p.Muted).Shrink(0)
				in := ui.TextInput(c.Key("sched-deliv-search"), &st.DelivUI.DeliveriesQuery).
					Label(tx.SchedTaskDeliveriesSearchLabel()).
					Placeholder(tx.SchedTaskDeliveriesSearchPlaceholder()).
					FontSize(fontSize).Grow(1).MinWidth(0).
					Background(ui.Color{}).Border(0, ui.Color{}).Padding(0, 2).
					OnChange(func() {
						st.DelivUI.DeliveriesConfirmClear = false
						st.DelivUI.DeliveriesConfirmDeleteID = ""
						st.DelivUI.DeliveriesScroll.Y = 0
					})
				if in.Focused() {
					searchBox.Border(1.25, t.Accent.Alpha(.65))
				} else {
					searchBox.Border(1, borderCol)
				}
				if st.DeliveriesFilterActive() && len(st.DelivUI.Deliveries) > 0 {
					ui.Text(c, tx.SchedTaskDeliveriesMatchCountFmt(filteredCount, len(st.DelivUI.Deliveries))).
						FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
				}
				if st.DelivUI.DeliveriesQuery != "" {
					clr := ui.ButtonBase(c.Key("sched-deliv-search-clear")).Size(18, 18).Radius(9).Center().
						Label(tx.SchedTaskDeliveriesClearSearch()).Tooltip(tx.SchedTaskDeliveriesClearSearch()).
						OnClick(func() {
							st.DelivUI.DeliveriesQuery = ""
							st.DelivUI.DeliveriesConfirmClear = false
							st.DelivUI.DeliveriesConfirmDeleteID = ""
							st.DelivUI.DeliveriesScroll.Y = 0
						})
					if kit.TouchHover(c, clr) {
						clr.Background(t.Text.Alpha(.10))
					}
					clr.Children(func() {
						kit.CloseIcon.StandardView(c, p.Muted)
					})
				}
			})

			if len(methodOpts) > 2 {
				kit.SettingsSelect(c.Key("sched-deliv-method-filter"), &st.DelivUI.DeliveriesFilterMethod, methodOpts).
					Label(tx.SchedTaskDeliveriesMethodLabel()).MinWidth(106).OnChange(func() {
					st.DelivUI.DeliveriesConfirmClear = false
					st.DelivUI.DeliveriesConfirmDeleteID = ""
					st.DelivUI.DeliveriesScroll.Y = 0
				})
			}
		})

		presentKeys := make(map[string]bool, len(webhookDeliveryOutcomeOrder))
		for _, d := range st.DelivUI.Deliveries {
			presentKeys[webhookDeliveryFilterKey(d)] = true
		}
		if st.DelivUI.DeliveriesFilterOutcome != "" {
			presentKeys[st.DelivUI.DeliveriesFilterOutcome] = true
		}
		chipKeys := make([]string, 0, len(presentKeys)+1)
		chipKeys = append(chipKeys, "")
		for _, k := range webhookDeliveryOutcomeOrder {
			if presentKeys[k] {
				chipKeys = append(chipKeys, k)
				delete(presentKeys, k)
			}
		}
		if len(presentKeys) > 0 {
			extra := make([]string, 0, len(presentKeys))
			for k := range presentKeys {
				extra = append(extra, k)
			}
			slices.Sort(extra)
			chipKeys = append(chipKeys, extra...)
		}

		chipH := float32(24)
		chipFont := float32(11)
		if kit.UsesTouchControls(c) {
			chipH = 32
			chipFont = kit.FontLabel
		}
		ui.Row(c.Key("sched-deliv-outcome-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			for _, k := range chipKeys {
				key := k
				active := st.DelivUI.DeliveriesFilterOutcome == key
				label := tx.SchedTaskDeliveriesFilterAll()
				cnt := queryMatchCount
				chipKeyID := "all"
				if key != "" {
					label = webhookDeliveryOutcomeLabelByKey(tx, key)
					cnt = counts[key]
					chipKeyID = key
				}
				btn := ui.ButtonBase(c.Key("sched-deliv-chip-"+chipKeyID)).
					Height(chipH).Padding(0, 8).Radius(6).Gap(5).Center().Shrink(0).
					Label(label).AccessSelected(active)
				fg := p.Muted
				cntFg := p.Muted.Alpha(.75)
				weight := kit.WeightMedium
				if active {
					fg = p.Text
					cntFg = p.Accent
					weight = kit.WeightStrong
					btn.Background(p.Accent.Alpha(.14)).Border(1, p.Accent.Alpha(.45))
				} else if btn.Pressed() {
					btn.Background(p.Pressed).Border(1, t.Text.Alpha(.14))
					fg = p.Text
				} else if kit.TouchHover(c, btn) {
					btn.Background(p.Hover).Border(1, t.Text.Alpha(.14))
					fg = p.Text
				} else {
					btn.Background(t.Text.Alpha(.045)).Border(1, t.Text.Alpha(.10))
				}
				btn.Children(func() {
					if key != "" {
						dotFg, _ := webhookDeliveryOutcomeColorsByKey(p, key)
						ui.Box(c).Size(6, 6).Radius(3).Background(dotFg).Shrink(0)
					}
					ui.Text(c, label).FontSize(chipFont).FontWeight(weight).TextColor(fg).SingleLine()
					ui.Text(c, strconv.Itoa(cnt)).Font(s.host.MonoFontFamily()).FontSize(chipFont - 0.5).
						FontFeatures("tnum").FontWeight(weight).TextColor(cntFg).SingleLine()
				})
				btn.OnClick(func() {
					if key == "" || st.DelivUI.DeliveriesFilterOutcome == key {
						st.DelivUI.DeliveriesFilterOutcome = ""
					} else {
						st.DelivUI.DeliveriesFilterOutcome = key
					}
					st.DelivUI.DeliveriesConfirmClear = false
					st.DelivUI.DeliveriesConfirmDeleteID = ""
					st.DelivUI.DeliveriesScroll.Y = 0
				})
			}
		})
	})
}

func (s *Controller) renderDeliveryDetailView(c *ui.Context, p kit.Palette, tx locales.Messages, cardColor ui.Color, now time.Time) {
	st := &s.SchedTasks
	if st.DelivUI.SelectedDeliveryErr != "" {
		ui.Text(c, st.DelivUI.SelectedDeliveryErr).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		return
	}
	if st.DelivUI.SelectedDeliveryLoad || st.DelivUI.SelectedDelivery == nil {
		ui.Text(c, tx.SchedTaskDeliveryLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
		return
	}
	deliv := st.DelivUI.SelectedDelivery
	fg, bg := webhookDeliveryOutcomeColors(p, deliv.ScheduledTaskWebhookDeliverySummary)
	ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Children(func() {
			ui.Text(c, webhookDeliveryOutcomeLabel(tx, deliv.ScheduledTaskWebhookDeliverySummary)).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg)
		})
		ui.Text(c, deliv.Method+" · "+kit.FormatScheduledRelativeTime(tx, deliv.ReceivedAt, now)).FontSize(kit.FontLabel).TextColor(p.Text)
		if deliv.SignatureVerified {
			ui.Text(c, tx.SchedTaskDeliverySigVerified()).FontSize(kit.FontLabel).TextColor(p.Success)
		}
	})
	if deliv.Error != "" {
		col := p.Danger
		if deliv.Outcome == agentproto.WebhookOutcomeFiltered {
			col = p.Muted
		}
		ui.Text(c, deliv.Error).FontSize(kit.FontLabel).TextColor(col).Selectable()
	}
	promptTitle := tx.SchedTaskDeliveryPromptTitle()
	promptBody := deliv.RenderedPrompt
	if deliv.PendingWindow {
		promptTitle = tx.SchedTaskDeliveryPendingWindowTitle()
		if promptBody == "" {
			promptBody = tx.SchedTaskDeliveryPendingWindowNote()
		}
	} else if promptBody == "" {
		promptBody = tx.SchedTaskDeliveryNoRunNote()
	}
	s.renderDeliveryMonoBlock(c, p, cardColor, promptTitle, promptBody)
	if len(deliv.MissingFields) > 0 {
		ui.Text(c, tx.SchedTaskDeliveryMissingFieldsFmt(strings.Join(deliv.MissingFields, ", "))).FontSize(kit.FontLabel).TextColor(p.Muted)
	}
	if len(deliv.Headers) > 0 {
		keys := make([]string, 0, len(deliv.Headers))
		for k := range deliv.Headers {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		lines := make([]string, 0, len(keys))
		for _, k := range keys {
			lines = append(lines, k+": "+deliv.Headers[k])
		}
		s.renderDeliveryMonoBlock(c, p, cardColor, tx.SchedTaskDeliveryHeadersTitle(), strings.Join(lines, "\n"))
	}
	if deliv.Query != "" {
		s.renderDeliveryMonoBlock(c, p, cardColor, tx.SchedTaskDeliveryQueryTitle(), deliv.Query)
	}
	bodyTitle := tx.SchedTaskDeliveryBodyTitle()
	if deliv.BodyTruncated {
		bodyTitle = tx.SchedTaskDeliveryBodyTruncatedTitle()
	}
	bodyText := deliv.Body
	if bodyText == "" {
		bodyText = tx.SchedTaskDeliveryEmptyBody()
	}
	s.renderDeliveryMonoBlock(c, p, cardColor, bodyTitle, bodyText)
}

func (s *Controller) renderDeliveriesListView(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	filtered []agentproto.ScheduledTaskWebhookDeliverySummary,
	now time.Time,
) {
	st := &s.SchedTasks
	if st.DelivUI.DeliveriesErr != "" {
		ui.Text(c, st.DelivUI.DeliveriesErr).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		return
	}
	if st.DelivUI.DeliveriesLoading {
		ui.Text(c, tx.SchedTaskDeliveriesLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
		return
	}
	if len(st.DelivUI.Deliveries) == 0 {
		ui.Text(c, tx.SchedTaskDeliveriesEmpty()).FontSize(kit.FontLabel).TextColor(p.Muted)
		return
	}
	if len(filtered) == 0 {
		ui.Column(c.Key("sched-deliv-filtered-empty")).FillWidth().Padding(16, 8).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedTaskDeliveriesFilteredEmpty()).FontSize(kit.FontBody).TextColor(p.Muted)
			kit.SettingsButton(c, "sched-deliv-reset-filters", p, tx.SchedTaskDeliveriesResetFilters()).OnClick(func() {
				st.resetDeliveriesFilters()
			})
		})
		return
	}

	delSz := kit.WorkspaceControlSize(c, 26)
	delRadius := float32(7)
	if kit.UsesTouchControls(c) {
		delSz = max(delSz, 36)
		delRadius = 9
	}

	for i, d := range filtered {
		if i > 0 {
			kit.SettingsRule(c, p)
		}
		d := d
		fg, bg := webhookDeliveryOutcomeColors(p, d)
		ui.Column(c.Key("sched-deliv-item-" + d.ID)).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				row := ui.ButtonBase(c.Key("sched-deliv-row-"+d.ID)).Label(d.ID).
					Grow(1).MinWidth(0).Padding(8, 6).Radius(7).Gap(8).AlignItems(ui.Center).Justify(ui.Start)
				if kit.TouchHover(c, row) {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ui.Box(c).Padding(2, 7).Radius(5).Background(bg).Shrink(0).Children(func() {
						ui.Text(c, webhookDeliveryOutcomeLabel(tx, d)).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg)
					})
					ui.Text(c, d.Method).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).Shrink(0)
					ui.Text(c, kit.FormatScheduledRelativeTime(tx, d.ReceivedAt, now)).FontSize(kit.FontLabel).TextColor(p.Muted).Shrink(0)
					if d.Error != "" {
						ui.Text(c, d.Error).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					}
				})
				row.OnClick(func() {
					st.DelivUI.DeliveriesConfirmClear = false
					st.DelivUI.DeliveriesConfirmDeleteID = ""
					st.DelivUI.DeliveriesActionErr = ""
					st.DelivUI.DeliveriesDetailScroll = ui.ScrollState{}
					st.DelivUI.SelectedDeliveryID = d.ID
					st.DelivUI.SelectedDeliveryLoad = true
					st.DelivUI.SelectedDeliveryErr = ""
					st.DelivUI.SelectedDelivery = nil
					s.host.GetScheduledTaskWebhookDeliveryAsync(st.DelivUI.DeliveriesServerID, st.DelivUI.DeliveriesTaskID, d.ID, func(res agentproto.ScheduledTaskGetWebhookDeliveryResult, err error) {
						if st.DelivUI.SelectedDeliveryID != d.ID {
							return
						}
						st.DelivUI.SelectedDeliveryLoad = false
						if err != nil {
							st.DelivUI.SelectedDeliveryErr = err.Error()
						} else {
							cp := res.Delivery
							st.DelivUI.SelectedDelivery = &cp
						}
					})
				})

				delBtn := ui.ButtonBase(c.Key("sched-deliv-del-"+d.ID)).
					Label(tx.SchedTaskDeliveryDeleteRowLabelFmt(webhookDeliveryOutcomeLabel(tx, d), d.Method)).
					Tooltip(tx.SchedTaskDeliveryDeleteAction()).
					Size(delSz, delSz).Radius(delRadius).Center().Shrink(0).
					Disabled(st.DelivUI.DeliveriesDeleting)
				iconColor := p.Muted
				if delBtn.Pressed() {
					delBtn.Background(p.Danger.Alpha(.20)).Border(1, p.Danger.Alpha(.36))
					iconColor = p.Danger
				} else if kit.TouchHover(c, delBtn) {
					delBtn.Background(p.Danger.Alpha(.12)).Border(1, p.Danger.Alpha(.28))
					iconColor = p.Danger
				} else if kit.UsesTouchControls(c) {
					delBtn.Background(p.Text.Alpha(.04))
				}
				kit.ApplyTouchPressScale(c, delBtn, 0.93, kit.MotionContextDisabled(c))
				delBtn.Children(func() {
					kit.WSTrashIcon.StandardView(c, iconColor)
				})
				delBtn.OnClick(func() {
					if d.PendingWindow {
						st.DelivUI.DeliveriesConfirmClear = false
						if st.DelivUI.DeliveriesConfirmDeleteID == d.ID {
							st.DelivUI.DeliveriesConfirmDeleteID = ""
						} else {
							st.DelivUI.DeliveriesConfirmDeleteID = d.ID
						}
						return
					}
					s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
						ID:          st.DelivUI.DeliveriesTaskID,
						DeliveryIDs: []string{d.ID},
					})
				})
			})

			if st.DelivUI.DeliveriesConfirmDeleteID == d.ID {
				ui.Column(c.Key("sched-deliv-pending-confirm-"+d.ID)).FillWidth().Padding(10, 12).Radius(8).
					Background(p.DangerContainer).Border(1, p.Danger.Alpha(.35)).Gap(8).Children(func() {
					ui.Text(c, tx.SchedTaskDeliveryPendingDeleteConfirm()).FontSize(kit.FontLabel).TextColor(p.DangerOnContainer)
					ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
						kit.SettingsButton(c, "sched-deliv-pend-cancel-"+d.ID, p, tx.SchedTaskCancelAction()).
							Disabled(st.DelivUI.DeliveriesDeleting).OnClick(func() {
							st.DelivUI.DeliveriesConfirmDeleteID = ""
						})
						kit.SettingsDangerButton(c, "sched-deliv-pend-confirm-"+d.ID, p, tx.SchedTaskDeliveryPendingDeleteBtn()).
							Disabled(st.DelivUI.DeliveriesDeleting).OnClick(func() {
							s.deleteDeliveriesFromDialog(agentproto.ScheduledTaskDeleteWebhookDeliveriesInput{
								ID:          st.DelivUI.DeliveriesTaskID,
								DeliveryIDs: []string{d.ID},
							})
						})
					})
				})
			}
		})
	}
}
