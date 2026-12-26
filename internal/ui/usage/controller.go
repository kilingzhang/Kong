package usage

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// usageMetrics are the page's tabs, in the order they stand in. Magpie is the
// last one, and only there when a shown device has one.
var usageMetrics = []string{"cost", "tokens", "limits", "magpie"}

func (u *Controller) usageMetricLabels(tx locales.Messages) []string {
	labels := []string{tx.UsageMetricCost(), tx.UsageMetricTokens(), tx.UsageMetricLimits()}
	if u.magpieShown() {
		labels = append(labels, "Magpie")
	}
	return labels
}

// metric is the shown tab: the chosen one, or the limits in place of a Magpie
// that is not there.
func (u *Controller) metric() string {
	if metric := u.host.UsagePrefs().Metric; metric != "magpie" || u.magpieShown() {
		return metric
	}
	return "limits"
}

const usageAutoLimitsCooldown = 30 * time.Second
const usageAutoLimitsAuthSkipTTL = 10 * time.Minute

// usageLimitsNeedAuth reports whether every account in snap is waiting for a
// provider sign-in. Automatic refreshes are pointless in that state; an
// explicit refresh or a re-login push re-enables them.
func usageLimitsNeedAuth(snap kongproto.LimitsSnapshot, now time.Time) bool {
	if len(snap.Accounts) == 0 {
		return false
	}
	for _, acct := range snap.Accounts {
		if acct.UnavailableReason != kongproto.UnavailableReasonAuthRequired {
			return false
		}
	}
	readAt, err := time.Parse(time.RFC3339Nano, snap.ReadAt)
	if err != nil || readAt.IsZero() {
		return true
	}
	return now.Sub(readAt) < usageAutoLimitsAuthSkipTTL
}

type PriceDraftRow struct {
	Key        string
	Model      string
	Alias      string
	Input      string
	Output     string
	CacheRead  string
	CacheWrite string
	Mixed      map[string]bool
	FromDisk   bool
}

// UsageFilterSheetKind identifies the currently open phone filter sheet
// inside the Usage header.
type UsageFilterSheetKind uint8

const (
	UsageFilterSheetNone UsageFilterSheetKind = iota
	UsageFilterSheetHosts
	UsageFilterSheetProviders
	UsageFilterSheetPeriod
)

type HostSnapshotsState struct {
	SelectedHosts     map[string]bool // nil = all hosts
	ActiveFilterSheet UsageFilterSheetKind
	UnpricedInfoOpen  bool
	Summaries         map[string]kongproto.Summary
	SummaryErr        map[string]string
	SummaryLoading    map[string]bool
	SummarySeq        map[string]uint64
	LimitsErr         map[string]string
	LimitsLoading     map[string]bool
	LimitsForcing     map[string]bool // hosts with a live provider read in flight
	LimitsSeq         map[string]uint64
	LimitsLastAutoAt  map[string]time.Time
	LimitsNow         time.Time
	SettingsByHost    map[string]kongproto.UsageSettings
	HostIncompatible  map[string]bool
	SummaryGen        uint64
	LimitsGen         uint64
	LoadedWinID       string
	RedeemDialogOpen  bool
	RedeemBusy        bool
	RedeemStatus      string
	RedeemErr         string
	RedeemConfirmDesc string
	RedeemInput       kongproto.ConsumeResetCreditInput
	RedeemHostID      string
}

type DialogsState struct {
	ModelDialogOpen         bool
	ActiveModelProvider     kongproto.ProviderKind
	ActiveModelID           string
	PriceDialogOpen         bool
	PriceDialogInitialModel string
	PriceDialogRows         []PriceDraftRow
	PriceDialogTargets      map[string]bool
	PriceDialogErr          string
	PriceDialogSaving       bool
	PriceDialogRowSeq       int
}

// Controller manages Usage modal state, RPC fetching, and sub-dialog coordination.
type Controller struct {
	host                 Host
	Open                 bool
	HostData             HostSnapshotsState
	Limits               map[string]kongproto.LimitsSnapshot
	Refreshing           bool
	Scroll               ui.ScrollState
	ChartPlotHandle      ui.Handle
	ModelChartPlotHandle ui.Handle
	ChartHoverIdx        int
	ChartHoverPt         ui.Point
	Dialogs              DialogsState
	Magpie               MagpieView
	RevealedEmails       map[string]bool
	ActiveSegKey         string
	LimitPopoverOpen     bool
	MetricSeg            int
	MetricSegSync        string
	WindowSeg            int
	WindowSegSync        int
	BreakdownSeg         int
	BreakdownSegSync     string
}

// New constructs a Usage Controller backed by host.
func New(host Host) *Controller {
	return &Controller{
		host:           host,
		Limits:         make(map[string]kongproto.LimitsSnapshot),
		RevealedEmails: make(map[string]bool),
		ChartHoverIdx:  -1,
		HostData: HostSnapshotsState{
			Summaries:        make(map[string]kongproto.Summary),
			SummaryErr:       make(map[string]string),
			SummaryLoading:   make(map[string]bool),
			SummarySeq:       make(map[string]uint64),
			LimitsErr:        make(map[string]string),
			LimitsLoading:    make(map[string]bool),
			LimitsForcing:    make(map[string]bool),
			LimitsSeq:        make(map[string]uint64),
			LimitsLastAutoAt: make(map[string]time.Time),
			SettingsByHost:   make(map[string]kongproto.UsageSettings),
			HostIncompatible: make(map[string]bool),
		},
	}
}

// ResetForGatewaySwitch clears host-indexed usage caches when switching gateways.
func (u *Controller) ResetForGatewaySwitch() {
	if u == nil {
		return
	}
	u.HostData.SummaryGen++
	u.HostData.LimitsGen++
	u.HostData.SelectedHosts = nil
	u.HostData.ActiveFilterSheet = UsageFilterSheetNone
	u.HostData.UnpricedInfoOpen = false
	u.HostData.Summaries = make(map[string]kongproto.Summary)
	u.HostData.SummaryErr = make(map[string]string)
	u.HostData.SummaryLoading = make(map[string]bool)
	u.HostData.SummarySeq = make(map[string]uint64)
	u.HostData.LimitsErr = make(map[string]string)
	u.HostData.LimitsLoading = make(map[string]bool)
	u.HostData.LimitsForcing = make(map[string]bool)
	u.HostData.LimitsSeq = make(map[string]uint64)
	u.HostData.LimitsLastAutoAt = make(map[string]time.Time)
	u.HostData.SettingsByHost = make(map[string]kongproto.UsageSettings)
	u.HostData.HostIncompatible = make(map[string]bool)
	u.HostData.LoadedWinID = ""
	u.HostData.RedeemDialogOpen = false
	u.HostData.RedeemBusy = false
	u.HostData.RedeemStatus = ""
	u.HostData.RedeemErr = ""
	u.HostData.RedeemConfirmDesc = ""
	u.HostData.RedeemInput = kongproto.ConsumeResetCreditInput{}
	u.HostData.RedeemHostID = ""
	u.Limits = make(map[string]kongproto.LimitsSnapshot)
	u.Magpie = MagpieView{gen: u.Magpie.gen + 1}
	u.Refreshing = false
	u.ChartHoverIdx = -1
	clear(u.RevealedEmails)
	if u.isVisible() && u.host != nil {
		u.host.InvalidateAllWindows()
	}
}

func (u *Controller) isVisible() bool {
	return u.Open || (u.host != nil && u.host.EmbeddedVisible())
}

// IsVisible reports whether Usage is visible either as a modal overlay or
// embedded inside the phone home dock.
func (u *Controller) IsVisible() bool {
	return u != nil && u.isVisible()
}

// HasOpenSubDialog reports whether a Usage sub-dialog, popover, or phone filter
// sheet is currently open.
func (u *Controller) HasOpenSubDialog() bool {
	if u == nil {
		return false
	}
	return u.Dialogs.ModelDialogOpen ||
		u.Dialogs.PriceDialogOpen ||
		u.HostData.RedeemDialogOpen ||
		u.Magpie.address.open ||
		u.LimitPopoverOpen ||
		u.HostData.ActiveFilterSheet != UsageFilterSheetNone
}

// IsBlockingOverlayOpen reports whether the standalone Usage modal or any
// Usage sub-dialog/sheet is currently covering the screen.
func (u *Controller) IsBlockingOverlayOpen() bool {
	if u == nil {
		return false
	}
	return u.Open || u.HasOpenSubDialog()
}

// ScrollToTop resets or glides the Usage body scroll offset back to the top.
func (u *Controller) ScrollToTop(anim ui.Animation, disableMotion bool) {
	if u == nil || u.Scroll.Y <= 1 {
		return
	}
	if disableMotion {
		u.Scroll.Y = 0
		return
	}
	u.Scroll.ScrollTo(0, 0, anim)
}

// ActivateEmbedded prepares the controller for embedded display in the phone
// home dock without opening the standalone modal overlay.
func (u *Controller) ActivateEmbedded() {
	u.Open = false
	u.HostData.LimitsNow = time.Now()
	u.ChartHoverIdx = -1
	u.loadShownUsage()
	if u.host != nil {
		u.host.InvalidateAllWindows()
	}
}

// DeactivateEmbedded clears transient popovers, non-busy sub-dialogs, and
// pull-to-refresh state when leaving the embedded phone Usage tab.
func (u *Controller) DeactivateEmbedded() {
	u.HostData.ActiveFilterSheet = UsageFilterSheetNone
	u.HostData.UnpricedInfoOpen = false
	u.LimitPopoverOpen = false
	u.Dialogs.ModelDialogOpen = false
	if !u.Dialogs.PriceDialogSaving {
		u.Dialogs.PriceDialogOpen = false
	}
	u.Magpie.whole()
	u.closeMagpieAddress()
	if !u.HostData.RedeemBusy {
		u.HostData.RedeemDialogOpen = false
	}
	u.ChartHoverIdx = -1
	if u.host != nil {
		if rc := u.host.RefreshControl(); rc != nil {
			rc.Refreshing = false
		}
	}
}

func (u *Controller) OpenModal() {
	u.host.CloseCompactSidebar()
	if u.host.ActivateEmbeddedHost() {
		u.ActivateEmbedded()
		u.host.ShowMainWindow()
		return
	}
	u.Open = true
	u.HostData.LimitsNow = time.Now()
	u.ChartHoverIdx = -1
	u.host.ShowMainWindow()
	u.loadShownUsage()
	u.host.InvalidateAllWindows()
}

func (u *Controller) Close() {
	if !u.Open {
		return
	}
	u.Open = false
	u.HostData.ActiveFilterSheet = UsageFilterSheetNone
	u.HostData.UnpricedInfoOpen = false
	u.Dialogs.ModelDialogOpen = false
	u.Dialogs.PriceDialogOpen = false
	u.Magpie.whole()
	u.closeMagpieAddress()
	u.HostData.RedeemDialogOpen = false
	u.LimitPopoverOpen = false
	u.ChartHoverIdx = -1
	if rc := u.host.RefreshControl(); rc != nil {
		rc.Refreshing = false
	}
	if off := u.host.DismissOffset(); off != nil {
		*off = ui.Point{}
	}
	u.host.MarkVisibleActiveSessionRead()
	u.host.InvalidateAllWindows()
}

func (u *Controller) Toggle() {
	if u.Open {
		u.Close()
		return
	}
	if u.host != nil && u.host.EmbeddedVisible() {
		u.refreshUsageActive()
		return
	}
	u.OpenModal()
}

func (u *Controller) HandleCloseShortcut() bool {
	if !u.isVisible() {
		return false
	}
	if u.Dialogs.PriceDialogOpen {
		u.Dialogs.PriceDialogOpen = false
		u.host.InvalidateAllWindows()
		return true
	}
	if u.Dialogs.ModelDialogOpen {
		u.Dialogs.ModelDialogOpen = false
		u.host.InvalidateAllWindows()
		return true
	}
	if u.HostData.RedeemDialogOpen {
		if !u.HostData.RedeemBusy {
			u.HostData.RedeemDialogOpen = false
			u.host.InvalidateAllWindows()
		}
		return true
	}
	if u.closeMagpieAddress() || u.closeMagpieSpan() {
		return true
	}
	if u.Open {
		u.Close()
		return true
	}
	if u.HostData.ActiveFilterSheet != UsageFilterSheetNone {
		u.HostData.ActiveFilterSheet = UsageFilterSheetNone
		u.host.InvalidateAllWindows()
		return true
	}
	if u.LimitPopoverOpen {
		u.LimitPopoverOpen = false
		u.host.InvalidateAllWindows()
		return true
	}
	return false
}

func (u *Controller) selectUsageMetric(metric string) {
	if !slices.Contains(usageMetrics, metric) || metric == "magpie" && !u.magpieShown() {
		return
	}
	up := u.host.UsagePrefs()
	if up.Metric == metric {
		return
	}
	up.Metric = metric
	u.ChartHoverIdx = -1
	u.LimitPopoverOpen = false
	if metric == "limits" {
		u.HostData.LimitsNow = time.Now()
	}
	u.host.PreferencesChanged()
	if u.isVisible() {
		u.fetchUsageActive(metric == "limits")
	}
}

func (u *Controller) syncUsageSegments() {
	up := u.host.UsagePrefs()
	if metric := u.metric(); u.MetricSegSync != metric {
		u.MetricSegSync = metric
		u.MetricSeg = max(0, slices.Index(usageMetrics, metric))
	}
	if u.WindowSegSync != up.WindowDays {
		u.WindowSegSync = up.WindowDays
		switch up.WindowDays {
		case 1:
			u.WindowSeg = 0
		case 7:
			u.WindowSeg = 1
		case 90:
			u.WindowSeg = 3
		default:
			u.WindowSeg = 2
		}
	}
	if u.BreakdownSegSync != up.BreakdownTab {
		u.BreakdownSegSync = up.BreakdownTab
		if up.BreakdownTab == "time" {
			u.BreakdownSeg = 1
		} else {
			u.BreakdownSeg = 0
		}
	}
}

func (u *Controller) selectUsageWindowDays(days int) {
	if days != 1 && days != 7 && days != 30 && days != 90 {
		return
	}
	up := u.host.UsagePrefs()
	if up.WindowDays == days && u.metric() != "limits" && len(u.Magpie.opened) == 0 {
		return
	}
	up.WindowDays = days
	u.ChartHoverIdx = -1
	u.Magpie.opened, u.Magpie.marked = nil, 0
	u.host.PreferencesChanged()
	if u.isVisible() && u.metric() != "limits" {
		u.fetchUsageActive(false)
	}
}

func (u *Controller) selectUsageBreakdownTab(tab string) {
	if tab != "model" && tab != "time" {
		return
	}
	up := u.host.UsagePrefs()
	if up.BreakdownTab == tab {
		return
	}
	up.BreakdownTab = tab
	u.host.PreferencesChanged()
}

func (u *Controller) usageHiddenProvidersSet() map[kongproto.ProviderKind]bool {
	up := u.host.UsagePrefs()
	if len(up.HiddenProviders) == 0 {
		return nil
	}
	out := make(map[kongproto.ProviderKind]bool, len(up.HiddenProviders))
	for _, raw := range up.HiddenProviders {
		out[kongproto.ProviderKind(raw)] = true
	}
	return out
}

// usageListedProviders are the providers the page can show: Kong's own, and
// for quotas also those that only a Magpie has accounts of.
func (u *Controller) usageListedProviders() []kongproto.NamedProvider {
	var out []kongproto.NamedProvider
	for _, prov := range kongproto.AllProviders {
		out = append(out, kongproto.NamedProvider{Kind: prov, Name: usageProviderDisplayName(prov)})
	}
	if u.metric() != "limits" {
		return out
	}
	var accounts []kongproto.ProviderAccountLimits
	for _, sid := range u.usageSelectedHostIDs() {
		accounts = append(accounts, u.Limits[sid].Accounts...)
	}
	return append(out, kongproto.OtherProviders(slices.Values(accounts))...)
}

func (u *Controller) toggleUsageProviderHidden(prov kongproto.ProviderKind) {
	up := u.host.UsagePrefs()
	if i := slices.Index(up.HiddenProviders, string(prov)); i >= 0 {
		up.HiddenProviders = slices.Delete(slices.Clone(up.HiddenProviders), i, i+1)
	} else {
		up.HiddenProviders = append(slices.Clone(up.HiddenProviders), string(prov))
	}
	u.ChartHoverIdx = -1
	u.host.PreferencesChanged()
}

func (u *Controller) setUsageAllProvidersVisible() {
	up := u.host.UsagePrefs()
	if len(up.HiddenProviders) == 0 {
		return
	}
	up.HiddenProviders = nil
	u.ChartHoverIdx = -1
	u.host.PreferencesChanged()
}

func (u *Controller) usageSelectedHostIDs() []string {
	all := u.host.AllHostIDs()
	if u.HostData.SelectedHosts == nil {
		return all
	}
	var out []string
	for _, id := range all {
		if u.HostData.SelectedHosts[id] {
			out = append(out, id)
		}
	}
	return out
}

// loadShownUsage loads the page that was just opened. Quota windows move by
// the minute, so opening them always reads the providers again. The Magpies are
// asked whatever tab is open: the answers decide whether theirs is there.
func (u *Controller) loadShownUsage() {
	metric := u.metric()
	u.fetchUsageActive(metric == "limits")
	if metric != "magpie" {
		u.fetchMagpie(false)
	}
}

func (u *Controller) fetchUsageActive(force bool) {
	switch u.metric() {
	case "limits":
		u.FetchLimits(force)
	case "magpie":
		u.fetchMagpie(force)
	default:
		u.fetchUsageSummaries(force)
	}
}

func (u *Controller) refreshUsageActive() {
	if u.Refreshing {
		return
	}
	if u.metric() == "limits" {
		u.HostData.LimitsNow = time.Now()
	}
	u.fetchUsageActive(true)
}

func (u *Controller) fetchUsageSummaries(force bool) {
	win := kongproto.MakeWindow(u.host.UsagePrefs().WindowDays, time.Now(), nil)
	winID := win.SinceDay + "|" + win.UntilDay + "|" + string(win.Resolution) + "|" + win.TimeZone
	targetIDs := u.usageSelectedHostIDs()
	if len(targetIDs) == 0 {
		return
	}

	if !force && u.HostData.LoadedWinID == winID {
		allHave := true
		for _, sid := range targetIDs {
			conn, _, _ := u.host.HostReady(sid)
			if conn {
				if _, ok := u.HostData.Summaries[sid]; !ok && !u.HostData.SummaryLoading[sid] {
					allHave = false
					break
				}
			}
		}
		if allHave {
			return
		}
	}

	u.HostData.SummaryGen++
	gen := u.HostData.SummaryGen
	u.HostData.LoadedWinID = winID
	if force {
		u.Refreshing = true
	}

	var queued []string
	for _, sid := range targetIDs {
		conn, _, _ := u.host.HostReady(sid)
		if !conn {
			continue
		}
		u.HostData.SummaryLoading[sid] = true
		delete(u.HostData.SummaryErr, sid)
		queued = append(queued, sid)
	}
	if len(queued) == 0 {
		u.Refreshing = false
		u.host.InvalidateAllWindows()
		return
	}
	u.host.InvalidateAllWindows()

	in := win.ToInput(force)
	remaining := len(queued)
	for _, sid := range queued {
		hostID := sid
		u.HostData.SummarySeq[hostID]++
		token := u.HostData.SummarySeq[hostID]
		u.host.RunAsync(func() {
			var sum kongproto.Summary
			ctx := context.Background()
			err := u.host.CallUsageRPC(ctx, hostID, "usage.summary", in, &sum)

			u.host.PublishUI(func() {
				latest := u.HostData.SummarySeq[hostID] == token
				if u.HostData.SummaryGen != gen {
					// A newer request owns the list now, but this host must
					// not stay marked as loading forever.
					if latest {
						delete(u.HostData.SummaryLoading, hostID)
					}
					return
				}
				delete(u.HostData.SummaryLoading, hostID)
				if err != nil {
					if kongproto.IsUnsupportedByPeer(err) {
						u.HostData.HostIncompatible[hostID] = true
						u.HostData.SummaryErr[hostID] = u.host.Msg().UsageHostNeedsUpdate()
					} else {
						delete(u.HostData.HostIncompatible, hostID)
						u.HostData.SummaryErr[hostID] = u.host.FormatAppError(u.host.Msg(), err)
					}
				} else {
					delete(u.HostData.HostIncompatible, hostID)
					delete(u.HostData.SummaryErr, hostID)
					u.HostData.Summaries[hostID] = sum
					u.HostData.SettingsByHost[hostID] = sum.Settings.Clone()
				}
				remaining--
				if remaining <= 0 || len(u.HostData.SummaryLoading) == 0 {
					u.Refreshing = false
				}
				u.host.InvalidateAllWindows()
			})
		})
	}
}

func (u *Controller) FetchLimits(force bool) {
	now := time.Now()
	queued := false
	for _, sid := range u.usageSelectedHostIDs() {
		conn, _, _ := u.host.HostReady(sid)
		if !conn {
			continue
		}
		if force {
			// A live read already on its way answers this request too.
			if u.HostData.LimitsForcing[sid] {
				continue
			}
			u.Refreshing = true
		} else {
			if u.HostData.LimitsLoading[sid] {
				continue
			}
			if snap, ok := u.Limits[sid]; ok && usageLimitsNeedAuth(snap, now) {
				continue
			}
			// Apply the cooldown to failed probes as well. Otherwise a failed
			// usage.limits RPC retries on every render of a visible card.
			if last, ok := u.HostData.LimitsLastAutoAt[sid]; ok && now.Sub(last) < usageAutoLimitsCooldown {
				continue
			}
		}
		u.requestLimits(sid, force)
		queued = true
	}
	if queued {
		u.host.InvalidateAllWindows()
	}
}

// EnsureLimitsForServer fetches a single server's usage.limits snapshot in the
// background when needed, respecting the auto-refresh cooldown without canceling
// concurrent fetches for other hosts.
func (u *Controller) EnsureLimitsForServer(serverID string) {
	if u == nil || u.host == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	conn, _, _ := u.host.HostReady(sid)
	if !conn {
		return
	}
	now := time.Now()
	if u.HostData.LimitsLoading[sid] {
		return
	}
	if snap, ok := u.Limits[sid]; ok && usageLimitsNeedAuth(snap, now) {
		return
	}
	if last, ok := u.HostData.LimitsLastAutoAt[sid]; ok && now.Sub(last) < usageAutoLimitsCooldown {
		return
	}
	u.requestLimits(sid, false)
}

// requestLimits reads one host's quota windows. A later request for the same
// host supersedes this one.
func (u *Controller) requestLimits(sid string, refresh bool) {
	gen := u.HostData.LimitsGen
	u.HostData.LimitsSeq[sid]++
	token := u.HostData.LimitsSeq[sid]
	u.HostData.LimitsLoading[sid] = true
	if refresh {
		u.HostData.LimitsForcing[sid] = true
	}
	delete(u.HostData.LimitsErr, sid)
	u.HostData.LimitsLastAutoAt[sid] = time.Now()

	u.host.RunAsync(func() {
		var snap kongproto.LimitsSnapshot
		ctx := context.Background()
		err := u.host.CallUsageRPC(ctx, sid, "usage.limits", map[string]bool{"refresh": refresh}, &snap)
		u.host.PublishUI(func() {
			if u.HostData.LimitsGen != gen || u.HostData.LimitsSeq[sid] != token {
				return
			}
			delete(u.HostData.LimitsLoading, sid)
			if err != nil {
				if kongproto.IsUnsupportedByPeer(err) {
					u.HostData.HostIncompatible[sid] = true
					u.HostData.LimitsErr[sid] = u.host.Msg().UsageHostNeedsUpdate()
				} else {
					delete(u.HostData.HostIncompatible, sid)
					u.HostData.LimitsErr[sid] = u.host.FormatAppError(u.host.Msg(), err)
				}
			} else {
				delete(u.HostData.HostIncompatible, sid)
				delete(u.HostData.LimitsErr, sid)
				u.Limits[sid] = snap
				u.HostData.LimitsNow = time.Now()
			}
			if refresh {
				delete(u.HostData.LimitsForcing, sid)
				if len(u.HostData.LimitsForcing) == 0 {
					u.Refreshing = false
				}
			}
			u.host.InvalidateAllWindows()
		})
	})
}

func (u *Controller) ApplySettingsEvent(serverID string, settings kongproto.UsageSettings) {
	sid := kit.NormalizeServerID(serverID)
	u.HostData.SettingsByHost[sid] = settings.Clone()
	if _, answered := u.Magpie.newest[sid]; answered && settings.MagpieEndpoint != u.magpieSetAddress(sid) {
		// Another device moved it.
		u.forgetMagpieAnswers(sid)
		if u.isVisible() {
			u.fetchMagpie(false)
		}
	}
	if metric := u.metric(); u.isVisible() && (metric == "cost" || metric == "tokens") {
		u.HostData.LoadedWinID = ""
		u.fetchUsageSummaries(false)
	}
}

func (u *Controller) ApplyRateLimitsEvent(serverID string, acct kongproto.ProviderAccountLimits) {
	if u == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	if u.Limits == nil {
		u.Limits = make(map[string]kongproto.LimitsSnapshot)
	}
	snap := u.Limits[sid]
	next, updated := kongproto.UpsertProviderAccountLimit(snap.Accounts, acct)
	if !updated {
		return
	}
	snap.Accounts = next
	snap.ReadAt = time.Now().UTC().Format(time.RFC3339Nano)
	u.Limits[sid] = snap
	if u.host != nil && u.isVisible() && u.metric() == "limits" {
		u.HostData.LimitsNow = time.Now()
		u.host.InvalidateAllWindows()
	}
}

func (u *Controller) currentMergedUsage() (kongproto.Window, kongproto.MergedUsage, bool) {
	win := kongproto.MakeWindow(u.host.UsagePrefs().WindowDays, time.Now(), nil)
	targetIDs := u.usageSelectedHostIDs()
	envs := make([]kongproto.EnvSummaryInput, 0, len(targetIDs))
	loading := false
	for _, sid := range targetIDs {
		if u.HostData.SummaryLoading[sid] {
			loading = true
		}
		if sum, ok := u.HostData.Summaries[sid]; ok {
			envs = append(envs, kongproto.EnvSummaryInput{
				ServerID:    sid,
				ServerLabel: u.host.ServerLabel(sid),
				Summary:     sum,
			})
		}
	}
	merged := kongproto.MergeSummaries(envs, u.usageHiddenProvidersSet())
	return win, merged, loading
}

func (u *Controller) currentLimitPools() ([]kongproto.LimitPool, bool) {
	targetIDs := u.usageSelectedHostIDs()
	hidden := u.usageHiddenProvidersSet()
	var accounts []kongproto.HostLimitAccount
	loading := false
	for _, sid := range targetIDs {
		if u.HostData.LimitsLoading[sid] {
			loading = true
		}
		snap, ok := u.Limits[sid]
		if !ok {
			continue
		}
		label := u.host.ServerLabel(sid)
		for _, acct := range snap.Accounts {
			if hidden[acct.Driver] {
				continue
			}
			accounts = append(accounts, kongproto.HostLimitAccount{
				ServerID:    sid,
				ServerLabel: label,
				Account:     acct,
			})
		}
	}
	now := u.HostData.LimitsNow
	if now.IsZero() {
		now = time.Now()
	}
	return kongproto.CollectLimitPools(accounts, now), loading
}

func usageProviderDisplayName(p kongproto.ProviderKind) string {
	switch p {
	case kongproto.ProviderCodex:
		return "Codex"
	case kongproto.ProviderClaude:
		return "Claude Code"
	case kongproto.ProviderGrok:
		return "Grok Build"
	case kongproto.ProviderCursor:
		return "Cursor"
	case kongproto.ProviderOpenCode:
		return "OpenCode"
	case kongproto.ProviderAntigravity:
		return "Antigravity"
	case kongproto.ProviderPi:
		return "Pi"
	case kongproto.ProviderMuse:
		return "Muse Code"
	default:
		return string(p)
	}
}

func usageProviderIcon(p kongproto.ProviderKind) kit.IconRef {
	switch p {
	case kongproto.ProviderCodex:
		return kit.CodexBrandIcon
	case kongproto.ProviderClaude:
		return kit.ClaudeCodeBrandIcon
	case kongproto.ProviderGrok:
		return kit.GrokBrandIcon
	case kongproto.ProviderCursor:
		return kit.CursorBrandIcon
	case kongproto.ProviderOpenCode:
		return kit.OpenCodeBrandIcon
	case kongproto.ProviderAntigravity:
		return kit.AntigravityBrandIcon
	case kongproto.ProviderPi:
		return kit.PiBrandIcon
	case kongproto.ProviderMuse:
		return kit.MuseBrandIcon
	case "kimi", "kimi-code", "moonshot":
		return kit.KimiBrandIcon
	default:
		return kit.AgentSparkIcon
	}
}

func usageProviderSeriesColor(t *ui.Theme, p kit.Palette, prov kongproto.ProviderKind) ui.Color {
	switch prov {
	case kongproto.ProviderCodex:
		return p.Text
	case kongproto.ProviderClaude:
		return ui.Hex("#d97757")
	case kongproto.ProviderGrok:
		if t != nil && t.Dark {
			return ui.Hex("#a5b4fc")
		}
		return ui.Hex("#4f46e5")
	case kongproto.ProviderCursor:
		return ui.Hex("#8b8b8b")
	case kongproto.ProviderOpenCode:
		return ui.Hex("#5b9bbd")
	case kongproto.ProviderAntigravity:
		return ui.Hex("#8c7bd1")
	case kongproto.ProviderPi:
		return ui.Hex("#4d9f8a")
	case kongproto.ProviderMuse:
		return ui.Hex("#0866ff")
	default:
		return p.Muted
	}
}

func usageLocaleIsZH(tx locales.Messages) bool {
	return tx.UsageMetricCost() == "费用"
}

func usageFormatDayLabel(day string, tx locales.Messages) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	if usageLocaleIsZH(tx) {
		return t.Format("1月2日")
	}
	return t.Format("Jan 2")
}

func usageFormatHourLabel(hourISO string, tx locales.Messages) string {
	t, err := time.Parse(time.RFC3339, hourISO)
	if err != nil {
		return hourISO
	}
	loc := t.Local()
	if usageLocaleIsZH(tx) {
		return loc.Format("15:04")
	}
	return loc.Format("3 PM")
}

func usageFormatDateTimeShort(iso string, tx locales.Messages) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	loc := t.Local()
	if usageLocaleIsZH(tx) {
		return loc.Format("1月2日 15:04")
	}
	return loc.Format("Jan 2, 3:04 PM")
}

func usageResetCountdownText(resetsAt string, now time.Time, tx locales.Messages) string {
	if strings.TrimSpace(resetsAt) == "" {
		return ""
	}
	rt, err := time.Parse(time.RFC3339, resetsAt)
	if err != nil {
		if rt2, err2 := time.Parse(time.RFC3339Nano, resetsAt); err2 == nil {
			rt = rt2
		} else {
			return ""
		}
	}
	rem := rt.Sub(now)
	if rem <= 0 {
		return tx.UsageLimitsResetsNow()
	}
	if rem < time.Minute {
		return tx.UsageLimitsResetsSoon()
	}
	return tx.UsageLimitsResetsIn(kongproto.FormatCompactDuration(rem))
}
