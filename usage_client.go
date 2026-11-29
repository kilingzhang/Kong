package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

const usageAutoLimitsCooldown = 30 * time.Second

type usagePriceDraftRow struct {
	key        string
	model      string
	alias      string
	input      string
	output     string
	cacheRead  string
	cacheWrite string
	mixed      map[string]bool
	fromDisk   bool
}

type usageState struct {
	open                 bool
	hostData             usageHostSnapshotsState
	limits               map[string]kongproto.LimitsSnapshot
	refreshing           bool
	scroll               ui.ScrollState
	chartPlotHandle      ui.Handle
	modelChartPlotHandle ui.Handle
	chartHoverIdx        int
	chartHoverPt         ui.Point
	dialogs              usageDialogsState
	revealedEmails       map[string]bool
	activeSegKey         string
	limitPopoverOpen     bool
	metricSeg            int
	metricSegSync        string
	windowSeg            int
	windowSegSync        int
	breakdownSeg         int
	breakdownSegSync     string
}

type usageHostSnapshotsState struct {
	selectedHosts     map[string]bool // nil = all hosts
	hostsMenuOpen     bool
	providersMenuOpen bool
	unpricedInfoOpen  bool
	summaries         map[string]kongproto.Summary
	summaryErr        map[string]string
	summaryLoading    map[string]bool
	limitsErr         map[string]string
	limitsLoading     map[string]bool
	limitsLastAutoAt  map[string]time.Time
	limitsNow         time.Time
	settingsByHost    map[string]kongproto.UsageSettings
	hostIncompatible  map[string]bool
	summaryGen        uint64
	limitsGen         uint64
	loadedWinID       string
	redeemDialogOpen  bool
	redeemBusy        bool
	redeemStatus      string
	redeemErr         string
	redeemConfirmDesc string
	redeemInput       kongproto.ConsumeResetCreditInput
	redeemHostID      string
}

type usageDialogsState struct {
	modelDialogOpen         bool
	activeModelProvider     kongproto.ProviderKind
	activeModelID           string
	priceDialogOpen         bool
	priceDialogInitialModel string
	priceDialogRows         []usagePriceDraftRow
	priceDialogTargets      map[string]bool
	priceDialogErr          string
	priceDialogSaving       bool
	priceDialogRowSeq       int
	hubsDialogOpen          bool
	hubsTargetHost          string
	hubsAddURL              string
	hubsAddKey              string
	hubsAddLabel            string
	hubsSaving              bool
	hubsErr                 string
	hubsConfirmRemoveID     string
}

func newUsageState() usageState {
	return usageState{
		limits:         make(map[string]kongproto.LimitsSnapshot),
		revealedEmails: make(map[string]bool),
		chartHoverIdx:  -1,
		hostData: usageHostSnapshotsState{
			summaries:        make(map[string]kongproto.Summary),
			summaryErr:       make(map[string]string),
			summaryLoading:   make(map[string]bool),
			limitsErr:        make(map[string]string),
			limitsLoading:    make(map[string]bool),
			limitsLastAutoAt: make(map[string]time.Time),
			settingsByHost:   make(map[string]kongproto.UsageSettings),
			hostIncompatible: make(map[string]bool),
		},
	}
}

func isUsageMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == kongproto.ErrCodeMethodNotFound {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), kongproto.ErrCodeMethodNotFound)
}

func (a *app) callUsageRPC(ctx context.Context, hostID, method string, params, out any) error {
	if a.hasControlBackendFor(hostID) {
		_, err := a.callServerNode(ctx, hostID, method, params, out)
		return err
	}
	return hostNotConnectedError{serverID: hostID}
}

func (a *app) openUsage() {
	a.compactNavA.compactSidebarOpen = false
	a.usage.open = true
	a.usage.hostData.limitsNow = time.Now()
	a.usage.chartHoverIdx = -1
	if a.winLifecycle.runtimeReady && a.win != nil && !a.win.IsDestroyed() {
		a.win.Show()
		a.win.Focus()
	}
	a.fetchUsageActive(false)
	a.invalidateAllWindows()
}

func (a *app) closeUsage() {
	if !a.usage.open {
		return
	}
	a.usage.open = false
	a.usage.hostData.hostsMenuOpen = false
	a.usage.hostData.providersMenuOpen = false
	a.usage.hostData.unpricedInfoOpen = false
	a.usage.dialogs.modelDialogOpen = false
	a.usage.dialogs.priceDialogOpen = false
	a.usage.dialogs.hubsDialogOpen = false
	a.usage.hostData.redeemDialogOpen = false
	a.usage.limitPopoverOpen = false
	a.usage.chartHoverIdx = -1
	a.compactNavB.usageRefresh.Refreshing = false
	a.compactNavB.usageDismissOffset = ui.Point{}
	a.markVisibleActiveSessionRead()
	a.invalidateAllWindows()
}

func (a *app) toggleUsage() {
	if a.usage.open {
		a.closeUsage()
		return
	}
	a.openUsage()
}

func (a *app) selectUsageMetric(metric string) {
	if metric != "cost" && metric != "tokens" && metric != "limits" {
		return
	}
	if a.prefs.Usage.Metric == metric {
		return
	}
	a.prefs.Usage.Metric = metric
	a.usage.chartHoverIdx = -1
	a.usage.limitPopoverOpen = false
	if metric == "limits" {
		a.usage.hostData.limitsNow = time.Now()
	}
	a.preferencesChanged()
	if a.usage.open {
		a.fetchUsageActive(false)
	}
}

func (a *app) syncUsageSegments() {
	if a.usage.metricSegSync != a.prefs.Usage.Metric {
		a.usage.metricSegSync = a.prefs.Usage.Metric
		switch a.prefs.Usage.Metric {
		case "cost":
			a.usage.metricSeg = 0
		case "tokens":
			a.usage.metricSeg = 1
		default:
			a.usage.metricSeg = 2
		}
	}
	if a.usage.windowSegSync != a.prefs.Usage.WindowDays {
		a.usage.windowSegSync = a.prefs.Usage.WindowDays
		switch a.prefs.Usage.WindowDays {
		case 1:
			a.usage.windowSeg = 0
		case 7:
			a.usage.windowSeg = 1
		case 90:
			a.usage.windowSeg = 3
		default:
			a.usage.windowSeg = 2
		}
	}
	if a.usage.breakdownSegSync != a.prefs.Usage.BreakdownTab {
		a.usage.breakdownSegSync = a.prefs.Usage.BreakdownTab
		if a.prefs.Usage.BreakdownTab == "time" {
			a.usage.breakdownSeg = 1
		} else {
			a.usage.breakdownSeg = 0
		}
	}
}

func (a *app) selectUsageWindowDays(days int) {
	if days != 1 && days != 7 && days != 30 && days != 90 {
		return
	}
	if a.prefs.Usage.WindowDays == days && a.prefs.Usage.Metric != "limits" {
		return
	}
	a.prefs.Usage.WindowDays = days
	a.usage.chartHoverIdx = -1
	a.preferencesChanged()
	if a.usage.open && a.prefs.Usage.Metric != "limits" {
		a.fetchUsageSummaries(false)
	}
}

func (a *app) selectUsageBreakdownTab(tab string) {
	if tab != "model" && tab != "time" {
		return
	}
	if a.prefs.Usage.BreakdownTab == tab {
		return
	}
	a.prefs.Usage.BreakdownTab = tab
	a.preferencesChanged()
}

func (a *app) usageHiddenProvidersSet() map[kongproto.ProviderKind]bool {
	if len(a.prefs.Usage.HiddenProviders) == 0 {
		return nil
	}
	out := make(map[kongproto.ProviderKind]bool, len(a.prefs.Usage.HiddenProviders))
	for _, raw := range a.prefs.Usage.HiddenProviders {
		out[kongproto.ProviderKind(raw)] = true
	}
	return out
}

func (a *app) toggleUsageProviderHidden(prov kongproto.ProviderKind) {
	hidden := a.usageHiddenProvidersSet()
	if hidden == nil {
		hidden = make(map[kongproto.ProviderKind]bool)
	}
	if hidden[prov] {
		delete(hidden, prov)
	} else {
		hidden[prov] = true
	}
	var next []string
	for _, p := range kongproto.AllProviders {
		if hidden[p] {
			next = append(next, string(p))
		}
	}
	a.prefs.Usage.HiddenProviders = next
	a.usage.chartHoverIdx = -1
	a.preferencesChanged()
}

func (a *app) setUsageAllProvidersVisible() {
	if len(a.prefs.Usage.HiddenProviders) == 0 {
		return
	}
	a.prefs.Usage.HiddenProviders = nil
	a.usage.chartHoverIdx = -1
	a.preferencesChanged()
}

func (a *app) usageAllHostIDs() []string {
	ids := []string{localServerID}
	for _, h := range a.remoteHostsSnapshot() {
		if h.Disabled {
			continue
		}
		sid := normalizeServerID(h.ID)
		if sid != localServerID && !slices.Contains(ids, sid) {
			ids = append(ids, sid)
		}
	}
	return ids
}

func (a *app) usageSelectedHostIDs() []string {
	all := a.usageAllHostIDs()
	if a.usage.hostData.selectedHosts == nil {
		return all
	}
	var out []string
	for _, id := range all {
		if a.usage.hostData.selectedHosts[id] {
			out = append(out, id)
		}
	}
	return out
}

func (a *app) usageHostReady(sid string) (connected bool, connecting bool, errMsg string) {
	sid = normalizeServerID(sid)
	if sid == localServerID {
		if gw := a.gateway(); gw != nil && gw.Connected() {
			return true, false, ""
		}
		if a.server.connected {
			return true, false, ""
		}
		return false, a.server.connecting, a.server.lastErr
	}
	st, ok := a.remoteConnSnapshot(sid)
	if !ok {
		return false, false, ""
	}
	return st.connected, st.connecting, st.lastErr
}

func (a *app) fetchUsageActive(force bool) {
	if a.prefs.Usage.Metric == "limits" {
		a.fetchUsageLimits(force)
		return
	}
	a.fetchUsageSummaries(force)
}

func (a *app) refreshUsageActive() {
	if a.usage.refreshing {
		return
	}
	if a.prefs.Usage.Metric == "limits" {
		a.usage.hostData.limitsNow = time.Now()
	}
	a.fetchUsageActive(true)
}

func (a *app) publishUsage(fn func()) {
	if a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func (a *app) fetchUsageSummaries(force bool) {
	win := kongproto.MakeWindow(a.prefs.Usage.WindowDays, time.Now(), nil)
	winID := win.SinceDay + "|" + win.UntilDay + "|" + string(win.Resolution) + "|" + win.TimeZone
	targetIDs := a.usageSelectedHostIDs()
	if len(targetIDs) == 0 {
		return
	}

	if !force && a.usage.hostData.loadedWinID == winID {
		allHave := true
		for _, sid := range targetIDs {
			conn, _, _ := a.usageHostReady(sid)
			if conn {
				if _, ok := a.usage.hostData.summaries[sid]; !ok {
					allHave = false
					break
				}
			}
		}
		if allHave {
			return
		}
	}

	a.usage.hostData.summaryGen++
	gen := a.usage.hostData.summaryGen
	a.usage.hostData.loadedWinID = winID
	if force {
		a.usage.refreshing = true
	}

	var queued []string
	for _, sid := range targetIDs {
		conn, _, _ := a.usageHostReady(sid)
		if !conn {
			continue
		}
		a.usage.hostData.summaryLoading[sid] = true
		delete(a.usage.hostData.summaryErr, sid)
		queued = append(queued, sid)
	}
	if len(queued) == 0 {
		a.usage.refreshing = false
		a.invalidateAllWindows()
		return
	}
	a.invalidateAllWindows()

	in := win.ToInput(force)
	remaining := len(queued)
	for _, sid := range queued {
		hostID := sid
		run := func() {
			var sum kongproto.Summary
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			err := a.callUsageRPC(ctx, hostID, "usage.summary", in, &sum)
			cancel()

			a.publishUsage(func() {
				if a.usage.hostData.summaryGen != gen {
					return
				}
				delete(a.usage.hostData.summaryLoading, hostID)
				if err != nil {
					if isUsageMethodNotFound(err) {
						a.usage.hostData.hostIncompatible[hostID] = true
						a.usage.hostData.summaryErr[hostID] = a.msg().UsageHostNeedsUpdate()
					} else {
						delete(a.usage.hostData.hostIncompatible, hostID)
						a.usage.hostData.summaryErr[hostID] = a.formatAppError(err)
					}
				} else {
					delete(a.usage.hostData.hostIncompatible, hostID)
					delete(a.usage.hostData.summaryErr, hostID)
					a.usage.hostData.summaries[hostID] = sum
					a.usage.hostData.settingsByHost[hostID] = sum.Settings.Clone()
				}
				remaining--
				if remaining <= 0 || len(a.usage.hostData.summaryLoading) == 0 {
					a.usage.refreshing = false
				}
				a.invalidateAllWindows()
			})
		}
		if !a.winLifecycle.runtimeReady {
			run()
		} else {
			go run()
		}
	}
}

func (a *app) fetchUsageLimits(force bool) {
	now := time.Now()
	targetIDs := a.usageSelectedHostIDs()
	if len(targetIDs) == 0 {
		return
	}
	var queued []string
	for _, sid := range targetIDs {
		conn, _, _ := a.usageHostReady(sid)
		if !conn {
			continue
		}
		if !force {
			if _, has := a.usage.limits[sid]; has {
				if last, ok := a.usage.hostData.limitsLastAutoAt[sid]; ok && now.Sub(last) < usageAutoLimitsCooldown {
					continue
				}
			}
		}
		queued = append(queued, sid)
	}
	if len(queued) == 0 {
		return
	}

	a.usage.hostData.limitsGen++
	gen := a.usage.hostData.limitsGen
	if force {
		a.usage.refreshing = true
	}
	for _, sid := range queued {
		a.usage.hostData.limitsLoading[sid] = true
		delete(a.usage.hostData.limitsErr, sid)
		a.usage.hostData.limitsLastAutoAt[sid] = now
	}
	a.invalidateAllWindows()

	remaining := len(queued)
	for _, sid := range queued {
		hostID := sid
		run := func() {
			var snap kongproto.LimitsSnapshot
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := a.callUsageRPC(ctx, hostID, "usage.limits", map[string]bool{"refresh": force}, &snap)
			cancel()
			a.publishUsage(func() {
				if a.usage.hostData.limitsGen != gen {
					return
				}
				delete(a.usage.hostData.limitsLoading, hostID)
				if err != nil {
					if isUsageMethodNotFound(err) {
						a.usage.hostData.hostIncompatible[hostID] = true
						a.usage.hostData.limitsErr[hostID] = a.msg().UsageHostNeedsUpdate()
					} else {
						delete(a.usage.hostData.hostIncompatible, hostID)
						a.usage.hostData.limitsErr[hostID] = a.formatAppError(err)
					}
				} else {
					delete(a.usage.hostData.hostIncompatible, hostID)
					delete(a.usage.hostData.limitsErr, hostID)
					a.usage.limits[hostID] = snap
				}
				remaining--
				if remaining <= 0 || len(a.usage.hostData.limitsLoading) == 0 {
					a.usage.refreshing = false
				}
				a.invalidateAllWindows()
			})
		}
		if !a.winLifecycle.runtimeReady {
			run()
		} else {
			go run()
		}
	}
}

func (a *app) applyUsageSettingsEvent(serverID string, settings kongproto.UsageSettings) {
	sid := normalizeServerID(serverID)
	a.usage.hostData.settingsByHost[sid] = settings.Clone()
	if a.usage.open && a.prefs.Usage.Metric != "limits" {
		a.usage.hostData.loadedWinID = ""
		a.fetchUsageSummaries(false)
	}
}

func (a *app) applyUsageRateLimitsEvent(serverID string, acct kongproto.ProviderAccountLimits) {
	sid := normalizeServerID(serverID)
	snap := a.usage.limits[sid]
	mergePreservingMeta := func(prev, next kongproto.ProviderAccountLimits) kongproto.ProviderAccountLimits {
		if next.ResetCredits == nil {
			next.ResetCredits = prev.ResetCredits
		}
		if next.Credits == nil {
			next.Credits = prev.Credits
		}
		if next.Email == "" && prev.Email != "" {
			next.Email = prev.Email
		}
		if next.WorkspaceID == "" && prev.WorkspaceID != "" {
			next.WorkspaceID = prev.WorkspaceID
		}
		if next.WorkspaceName == "" && prev.WorkspaceName != "" {
			next.WorkspaceName = prev.WorkspaceName
		}
		if next.PlanType == "" && prev.PlanType != "" {
			next.PlanType = prev.PlanType
		}
		if next.AccountKey == "" || (next.AccountKey == "codex-default" && prev.AccountKey != "") {
			next.AccountKey = prev.AccountKey
		}
		next.Redeemable = next.Redeemable || prev.Redeemable
		next.SubscriptionSharing = next.SubscriptionSharing || prev.SubscriptionSharing
		return next
	}
	wsCompatible := func(aWS, bWS string) bool {
		aWS = strings.TrimSpace(aWS)
		bWS = strings.TrimSpace(bWS)
		return aWS == "" || bWS == "" || strings.EqualFold(aWS, bWS)
	}
	replaced := false
	for i := range snap.Accounts {
		cur := snap.Accounts[i]
		if cur.Driver != acct.Driver || !wsCompatible(cur.WorkspaceID, acct.WorkspaceID) {
			continue
		}
		if cur.AccountKey == acct.AccountKey || (acct.Email != "" && strings.EqualFold(cur.Email, acct.Email)) {
			snap.Accounts[i] = mergePreservingMeta(cur, acct)
			replaced = true
			break
		}
	}
	if !replaced && acct.Driver == kongproto.ProviderCodex && acct.Email == "" && acct.AccountKey == "codex-default" {
		agentIdx := -1
		codexCount := 0
		for i := range snap.Accounts {
			if snap.Accounts[i].Driver == kongproto.ProviderCodex {
				agentIdx = i
				codexCount++
			}
		}
		if codexCount == 1 {
			snap.Accounts[agentIdx] = mergePreservingMeta(snap.Accounts[agentIdx], acct)
			replaced = true
		} else if codexCount == 0 && acct.WorkspaceID == "" {
			// Ignore orphan unprobed anonymous Codex events (e.g. from older remote daemons before account/read).
			return
		}
	}
	if !replaced {
		snap.Accounts = append(snap.Accounts, acct)
	}
	snap.ReadAt = time.Now().UTC().Format(time.RFC3339Nano)
	a.usage.limits[sid] = snap
	if a.usage.open && a.prefs.Usage.Metric == "limits" {
		a.usage.hostData.limitsNow = time.Now()
		a.invalidateAllWindows()
	}
}

func (a *app) currentMergedUsage() (kongproto.Window, kongproto.MergedUsage, bool) {
	win := kongproto.MakeWindow(a.prefs.Usage.WindowDays, time.Now(), nil)
	targetIDs := a.usageSelectedHostIDs()
	envs := make([]kongproto.EnvSummaryInput, 0, len(targetIDs))
	loading := false
	for _, sid := range targetIDs {
		if a.usage.hostData.summaryLoading[sid] {
			loading = true
		}
		if sum, ok := a.usage.hostData.summaries[sid]; ok {
			envs = append(envs, kongproto.EnvSummaryInput{
				ServerID:    sid,
				ServerLabel: a.serverLabel(sid),
				Summary:     sum,
			})
		}
	}
	merged := kongproto.MergeSummaries(envs, a.usageHiddenProvidersSet())
	return win, merged, loading
}

func (a *app) currentLimitPools() ([]kongproto.LimitPool, bool) {
	targetIDs := a.usageSelectedHostIDs()
	hidden := a.usageHiddenProvidersSet()
	var accounts []kongproto.HostLimitAccount
	loading := false
	for _, sid := range targetIDs {
		if a.usage.hostData.limitsLoading[sid] {
			loading = true
		}
		snap, ok := a.usage.limits[sid]
		if !ok {
			continue
		}
		label := a.serverLabel(sid)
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
	now := a.usage.hostData.limitsNow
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
	default:
		return kit.CodexBrandIcon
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
		return p.Accent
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
	h := loc.Format("3 PM")
	return h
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
