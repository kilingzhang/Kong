package settings

import (
	"slices"
	"strings"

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

// webhookDeliveryExplained says what a result means for the task.
func webhookDeliveryExplained(tx locales.Messages, sum agentproto.ScheduledTaskWebhookDeliverySummary) string {
	if sum.PendingWindow {
		return tx.SchedTaskOutcomePendingWindowMeans()
	}
	switch sum.Outcome {
	case agentproto.WebhookOutcomeAccepted:
		return tx.SchedTaskOutcomeAcceptedMeans()
	case agentproto.WebhookOutcomeDispatchFailed:
		return tx.SchedTaskOutcomeDispatchFailedMeans()
	case agentproto.WebhookOutcomeDuplicate:
		return tx.SchedTaskOutcomeDuplicateMeans()
	case agentproto.WebhookOutcomeCoalesced:
		return tx.SchedTaskOutcomeCoalescedMeans()
	case agentproto.WebhookOutcomeRejectedSignature:
		return tx.SchedTaskOutcomeRejectedSigMeans()
	case agentproto.WebhookOutcomeDisabled:
		return tx.SchedTaskOutcomeDisabledMeans()
	case agentproto.WebhookOutcomeRateLimited:
		return tx.SchedTaskOutcomeRateLimitedMeans()
	case agentproto.WebhookOutcomeExpired:
		return tx.SchedTaskOutcomeExpiredMeans()
	case agentproto.WebhookOutcomeFiltered:
		return tx.SchedTaskOutcomeFilteredMeans()
	}
	return ""
}

// webhookDeliveryKind is what a result comes to.
type webhookDeliveryKind int

const (
	deliverySkipped webhookDeliveryKind = iota // the task's own settings kept it from running
	deliveryRan
	deliveryWaits
	deliveryFailed
)

func webhookDeliveryKindOf(sum agentproto.ScheduledTaskWebhookDeliverySummary) webhookDeliveryKind {
	switch {
	case sum.PendingWindow:
		return deliveryWaits
	case sum.Outcome == agentproto.WebhookOutcomeAccepted:
		return deliveryRan
	case sum.Outcome == agentproto.WebhookOutcomeDispatchFailed, sum.Outcome == agentproto.WebhookOutcomeRejectedSignature, sum.Outcome == agentproto.WebhookOutcomeRateLimited:
		return deliveryFailed
	}
	return deliverySkipped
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

func (st *ScheduledTasksState) DeliveriesFilterActive() bool {
	return st.DelivUI.DeliveriesFilterOutcome != "" ||
		st.DelivUI.DeliveriesFilterMethod != "" ||
		strings.TrimSpace(st.DelivUI.DeliveriesQuery) != ""
}

func (st *ScheduledTasksState) resetDeliveriesFilters() {
	d := &st.DelivUI
	d.DeliveriesFilterOutcome, d.DeliveriesFilterMethod, d.DeliveriesQuery = "", "", ""
	d.narrowed()
}

// narrowed starts at the top of the list again, whose filters changed.
func (d *SchedTaskDeliveriesModalState) narrowed() {
	d.DeliveriesConfirmClear, d.DeliveriesConfirmDeleteID = false, ""
	d.DeliveriesScroll.ScrollTo(0, 0)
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

// filterWebhookDeliveries are the deliveries that the filters leave, and how many
// there are of each result whatever the filter of the results is.
func filterWebhookDeliveries(
	deliveries []agentproto.ScheduledTaskWebhookDeliverySummary,
	methodFilter, outcomeFilter, query string,
	tx locales.Messages,
) (filtered []agentproto.ScheduledTaskWebhookDeliverySummary, counts map[string]int) {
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
		fk := webhookDeliveryFilterKey(d)
		counts[fk]++
		if outcomeFilter == "" || fk == outcomeFilter {
			filtered = append(filtered, d)
		}
	}
	return filtered, counts
}

func (s *Controller) deleteDeliveriesFromDialog(in agentproto.ScheduledTaskDeleteWebhookDeliveriesInput) {
	st := &s.SchedTasks
	if st.DelivUI.DeliveriesDeleting || !st.DelivUI.DeliveriesOpen {
		return
	}
	// A list on its way still has what is deleted.
	st.DelivUI.DeliveriesDeleting, st.DelivUI.DeliveriesLoading = true, false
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
		gone := func(d agentproto.ScheduledTaskWebhookDeliverySummary) bool {
			return in.All || d.ID == in.DeliveryID || slices.Contains(in.DeliveryIDs, d.ID)
		}
		if i := slices.IndexFunc(st.DelivUI.Deliveries, func(d agentproto.ScheduledTaskWebhookDeliverySummary) bool {
			return d.ID == st.DelivUI.SelectedDeliveryID
		}); i >= 0 && gone(st.DelivUI.Deliveries[i]) {
			// The one below takes its place, or else the one above.
			after := slices.Concat(st.DelivUI.Deliveries[i:], reversed(st.DelivUI.Deliveries[:i]))
			st.DelivUI.leaveDelivery()
			if n := slices.IndexFunc(after, func(d agentproto.ScheduledTaskWebhookDeliverySummary) bool { return !gone(d) }); n >= 0 {
				st.DelivUI.deliveryNext = after[n].ID
			}
		}
		st.DelivUI.Deliveries = slices.DeleteFunc(slices.Clone(st.DelivUI.Deliveries), gone)
		if res.Remaining != len(st.DelivUI.Deliveries) {
			syncSeq := st.DelivUI.DeliveriesReqSeq
			s.host.ListScheduledTaskWebhookDeliveriesAsync(reqSID, reqTID, func(listRes agentproto.ScheduledTaskListWebhookDeliveriesResult, listErr error) {
				if !st.DelivUI.DeliveriesOpen || st.DelivUI.DeliveriesReqSeq != syncSeq || st.DelivUI.DeliveriesServerID != reqSID || st.DelivUI.DeliveriesTaskID != reqTID {
					return
				}
				if listErr == nil {
					st.DelivUI.took(listRes.Deliveries)
				}
			})
		}
	})
}

func reversed[T any](list []T) []T {
	list = slices.Clone(list)
	slices.Reverse(list)
	return list
}

// leaveDelivery goes back to the list from the delivery that is open.
func (d *SchedTaskDeliveriesModalState) leaveDelivery() {
	d.SelectedDeliveryID, d.SelectedDelivery, d.SelectedDeliveryErr, d.SelectedDeliveryLoad = "", nil, "", false
	d.DeliveriesConfirmDeleteID, d.DeliveriesActionErr = "", ""
}

// openDelivery shows one delivery in full.
func (s *Controller) openDelivery(id string) {
	d := &s.SchedTasks.DelivUI
	d.leaveDelivery()
	d.DeliveriesConfirmClear, d.SelectedDeliveryID = false, id
	d.DeliveriesDetailScroll.ScrollTo(0, 0)
	s.readDelivery()
}

// readDelivery reads the open delivery. What is known of it stays until then.
func (s *Controller) readDelivery() {
	d := &s.SchedTasks.DelivUI
	id := d.SelectedDeliveryID
	d.SelectedDeliveryLoad, d.SelectedDeliveryErr = true, ""
	s.host.GetScheduledTaskWebhookDeliveryAsync(d.DeliveriesServerID, d.DeliveriesTaskID, id, func(res agentproto.ScheduledTaskGetWebhookDeliveryResult, err error) {
		if d.SelectedDeliveryID != id {
			return
		}
		d.SelectedDeliveryLoad = false
		if err != nil {
			d.SelectedDeliveryErr = err.Error()
			return
		}
		d.SelectedDelivery = &res.Delivery
	})
}

// OpenScheduledTaskDeliveries shows the requests that the webhook of a task got.
func (s *Controller) OpenScheduledTaskDeliveries(serverID string, task agentproto.ScheduledTask) {
	d := &s.SchedTasks.DelivUI
	*d = SchedTaskDeliveriesModalState{
		DeliveriesOpen: true, DeliveriesServerID: kit.NormalizeServerID(serverID), DeliveriesTaskID: task.ID,
		DeliveriesTaskTitle: cleanAgentLabel(task.Title), DeliveriesReqSeq: d.DeliveriesReqSeq, opened: d.opened + 1,
		DeliveriesScroll: ui.NewScrollState(), DeliveriesDetailScroll: ui.NewScrollState(),
	}
	s.refreshDeliveriesFromDialog()
}

// refreshDeliveriesFromDialog reads the list again. What it shows stays until
// then.
func (s *Controller) refreshDeliveriesFromDialog() {
	d := &s.SchedTasks.DelivUI
	if !d.DeliveriesOpen {
		return
	}
	d.DeliveriesLoading, d.DeliveriesErr, d.DeliveriesActionErr = true, "", ""
	d.DeliveriesConfirmClear, d.DeliveriesConfirmDeleteID = false, ""
	d.DeliveriesReqSeq++
	seq, sid, tid := d.DeliveriesReqSeq, d.DeliveriesServerID, d.DeliveriesTaskID
	s.host.ListScheduledTaskWebhookDeliveriesAsync(sid, tid, func(res agentproto.ScheduledTaskListWebhookDeliveriesResult, err error) {
		if !d.DeliveriesOpen || d.DeliveriesReqSeq != seq || d.DeliveriesServerID != sid || d.DeliveriesTaskID != tid {
			return
		}
		d.DeliveriesLoading = false
		if err != nil {
			d.DeliveriesErr = err.Error()
			return
		}
		if d.took(res.Deliveries); d.SelectedDeliveryID != "" {
			s.readDelivery() // its run may have started since
		}
	})
}

// took puts a list that was read in the window, and leaves the open delivery if
// it is not there anymore.
func (d *SchedTaskDeliveriesModalState) took(list []agentproto.ScheduledTaskWebhookDeliverySummary) {
	d.Deliveries = list
	if d.SelectedDeliveryID != "" && !slices.ContainsFunc(list, func(sum agentproto.ScheduledTaskWebhookDeliverySummary) bool { return sum.ID == d.SelectedDeliveryID }) {
		d.leaveDelivery()
	}
}
