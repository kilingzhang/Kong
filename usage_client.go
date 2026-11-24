package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/usagesvc"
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
	open       bool
	localSvcMu sync.Mutex
	localSvc   *usagesvc.Service

	selectedHosts     map[string]bool // nil = all hosts
	hostsMenuOpen     bool
	providersMenuOpen bool
	unpricedInfoOpen  bool

	summaries        map[string]usagesvc.Summary
	summaryErr       map[string]string
	summaryLoading   map[string]bool
	limits           map[string]usagesvc.LimitsSnapshot
	limitsErr        map[string]string
	limitsLoading    map[string]bool
	limitsLastAutoAt map[string]time.Time
	limitsNow        time.Time
	settingsByHost   map[string]usagesvc.UsageSettings
	hostIncompatible map[string]bool

	summaryGen  uint64
	limitsGen   uint64
	refreshing  bool
	loadedWinID string

	scroll               ui.ScrollState
	chartPlotHandle      ui.Handle
	modelChartPlotHandle ui.Handle
	chartHoverIdx        int
	chartHoverPt         ui.Point

	modelDialogOpen     bool
	activeModelProvider usagesvc.ProviderKind
	activeModelID       string

	priceDialogOpen         bool
	priceDialogInitialModel string
	priceDialogRows         []usagePriceDraftRow
	priceDialogTargets      map[string]bool
	priceDialogErr          string
	priceDialogSaving       bool
	priceDialogRowSeq       int

	hubsDialogOpen      bool
	hubsTargetHost      string
	hubsAddURL          string
	hubsAddKey          string
	hubsAddLabel        string
	hubsSaving          bool
	hubsErr             string
	hubsConfirmRemoveID string

	redeemDialogOpen  bool
	redeemBusy        bool
	redeemStatus      string
	redeemErr         string
	redeemConfirmDesc string
	redeemInput       usagesvc.ConsumeResetCreditInput
	redeemHostID      string

	revealedEmails   map[string]bool
	activeSegKey     string
	limitPopoverOpen bool

	metricSeg        int
	metricSegSync    string
	windowSeg        int
	windowSegSync    int
	breakdownSeg     int
	breakdownSegSync string
}

func newUsageState() usageState {
	return usageState{
		summaries:        make(map[string]usagesvc.Summary),
		summaryErr:       make(map[string]string),
		summaryLoading:   make(map[string]bool),
		limits:           make(map[string]usagesvc.LimitsSnapshot),
		limitsErr:        make(map[string]string),
		limitsLoading:    make(map[string]bool),
		limitsLastAutoAt: make(map[string]time.Time),
		settingsByHost:   make(map[string]usagesvc.UsageSettings),
		hostIncompatible: make(map[string]bool),
		revealedEmails:   make(map[string]bool),
		chartHoverIdx:    -1,
	}
}

func isUsageMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == kongd.ErrCodeMethodNotFound {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), kongd.ErrCodeMethodNotFound)
}

func (a *app) ensureLocalUsageSvc() *usagesvc.Service {
	a.usage.localSvcMu.Lock()
	defer a.usage.localSvcMu.Unlock()
	if a.usage.localSvc != nil {
		return a.usage.localSvc
	}
	var opts usagesvc.Options
	if svc, ok := a.agent.localSvc.(interface {
		StateDir() string
		ResolveTurnSpeed(sessionID, turnID, model string) usagesvc.Speed
		UsageLimits(context.Context, bool) usagesvc.ProviderAccountLimits
		ConsumeResetCredit(context.Context, string) (string, error)
	}); ok {
		opts.StateDir = svc.StateDir()
		opts.ServiceTierResolver = svc.ResolveTurnSpeed
		var claudeSnaps func() []usagesvc.ProviderAccountLimits
		if cs, okC := a.agent.localSvc.(interface {
			ResolveClaudeBinaryPath(context.Context) string
			ClaudeConfigDirs() []string
			ClaudeUsageLimitsSnapshots() []usagesvc.ProviderAccountLimits
		}); okC {
			opts.ClaudeBinaryResolver = cs.ResolveClaudeBinaryPath
			opts.ClaudeConfigDirs = cs.ClaudeConfigDirs
			claudeSnaps = cs.ClaudeUsageLimitsSnapshots
		}
		if gs, okG := a.agent.localSvc.(interface {
			ResolveExternalCLIBinaryPath(context.Context, string) string
		}); okG {
			opts.GrokBinaryResolver = func(ctx context.Context) string {
				return gs.ResolveExternalCLIBinaryPath(ctx, "grok")
			}
		}
		opts.LimitsProvider = func(ctx context.Context, refresh bool) []usagesvc.ProviderAccountLimits {
			list := []usagesvc.ProviderAccountLimits{svc.UsageLimits(ctx, refresh)}
			if claudeSnaps != nil {
				list = append(list, claudeSnaps()...)
			}
			return list
		}
		opts.CodexRedeemFunc = svc.ConsumeResetCredit
	} else if svc, ok := a.agent.localSvc.(interface {
		StateDir() string
		ResolveTurnSpeed(sessionID, turnID, model string) usagesvc.Speed
		UsageLimits(context.Context, bool) usagesvc.ProviderAccountLimits
	}); ok {
		opts.StateDir = svc.StateDir()
		opts.ServiceTierResolver = svc.ResolveTurnSpeed
		opts.LimitsProvider = func(ctx context.Context, refresh bool) []usagesvc.ProviderAccountLimits {
			return []usagesvc.ProviderAccountLimits{svc.UsageLimits(ctx, refresh)}
		}
	}
	if opts.StateDir == "" {
		if resolved, err := kongd.ResolveConfig(kongd.Config{StateDir: a.server.cfg.StateDir}); err == nil {
			opts.StateDir = resolved.StateDir
		}
	}
	opts.AllowNetworkFetch = a.runtimeReady
	u, err := usagesvc.New(opts)
	if err != nil {
		return nil
	}
	a.usage.localSvc = u
	return u
}

func (a *app) openUsage() {
	a.compactSidebarOpen = false
	a.usage.open = true
	a.usage.limitsNow = time.Now()
	a.usage.chartHoverIdx = -1
	if a.runtimeReady && a.win != nil && !a.win.IsDestroyed() {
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
	a.usage.hostsMenuOpen = false
	a.usage.providersMenuOpen = false
	a.usage.unpricedInfoOpen = false
	a.usage.modelDialogOpen = false
	a.usage.priceDialogOpen = false
	a.usage.hubsDialogOpen = false
	a.usage.redeemDialogOpen = false
	a.usage.limitPopoverOpen = false
	a.usage.chartHoverIdx = -1
	a.usageRefresh.Refreshing = false
	a.usageDismissOffset = ui.Point{}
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
		a.usage.limitsNow = time.Now()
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

func (a *app) usageHiddenProvidersSet() map[usagesvc.ProviderKind]bool {
	if len(a.prefs.Usage.HiddenProviders) == 0 {
		return nil
	}
	out := make(map[usagesvc.ProviderKind]bool, len(a.prefs.Usage.HiddenProviders))
	for _, raw := range a.prefs.Usage.HiddenProviders {
		out[usagesvc.ProviderKind(raw)] = true
	}
	return out
}

func (a *app) toggleUsageProviderHidden(prov usagesvc.ProviderKind) {
	hidden := a.usageHiddenProvidersSet()
	if hidden == nil {
		hidden = make(map[usagesvc.ProviderKind]bool)
	}
	if hidden[prov] {
		delete(hidden, prov)
	} else {
		hidden[prov] = true
	}
	var next []string
	for _, p := range usagesvc.AllProviders {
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
	if a.usage.selectedHosts == nil {
		return all
	}
	var out []string
	for _, id := range all {
		if a.usage.selectedHosts[id] {
			out = append(out, id)
		}
	}
	return out
}

func (a *app) usageHostReady(sid string) (connected bool, connecting bool, errMsg string) {
	sid = normalizeServerID(sid)
	if sid == localServerID {
		if a.agentUseLocalFallback(localServerID) {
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
		a.usage.limitsNow = time.Now()
	}
	a.fetchUsageActive(true)
}

func (a *app) usageRunOffMain(fn func(apply func())) {
	if !a.runtimeReady {
		fn(func() {})
		return
	}
	go fn(func() {})
}

func (a *app) publishUsage(fn func()) {
	if a.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func (a *app) fetchUsageSummaries(force bool) {
	win := usagesvc.MakeWindow(a.prefs.Usage.WindowDays, time.Now(), nil)
	winID := win.SinceDay + "|" + win.UntilDay + "|" + string(win.Resolution) + "|" + win.TimeZone
	targetIDs := a.usageSelectedHostIDs()
	if len(targetIDs) == 0 {
		return
	}

	if !force && a.usage.loadedWinID == winID {
		allHave := true
		for _, sid := range targetIDs {
			conn, _, _ := a.usageHostReady(sid)
			if conn {
				if _, ok := a.usage.summaries[sid]; !ok {
					allHave = false
					break
				}
			}
		}
		if allHave {
			return
		}
	}

	a.usage.summaryGen++
	gen := a.usage.summaryGen
	a.usage.loadedWinID = winID
	if force {
		a.usage.refreshing = true
	}

	var queued []string
	for _, sid := range targetIDs {
		conn, _, _ := a.usageHostReady(sid)
		if !conn {
			continue
		}
		a.usage.summaryLoading[sid] = true
		delete(a.usage.summaryErr, sid)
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
			var sum usagesvc.Summary
			var err error
			runLocal := func() (usagesvc.Summary, error) {
				svc := a.ensureLocalUsageSvc()
				if svc == nil {
					return usagesvc.Summary{}, context.Canceled
				}
				return svc.GetSummary(context.Background(), in)
			}
			if hostID == localServerID && a.agentUseLocalFallback(localServerID) {
				sum, err = runLocal()
			} else {
				cli := a.serverClientFor(hostID)
				if cli == nil {
					err = hostNotConnectedError{serverID: hostID}
				} else {
					ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
					_, err = cli.Call(ctx, "usage.summary", in, &sum)
					cancel()
					if err != nil && hostID == localServerID && isUsageMethodNotFound(err) {
						sum, err = runLocal()
					}
				}
			}

			a.publishUsage(func() {
				if a.usage.summaryGen != gen {
					return
				}
				delete(a.usage.summaryLoading, hostID)
				if err != nil {
					if isUsageMethodNotFound(err) {
						a.usage.hostIncompatible[hostID] = true
						a.usage.summaryErr[hostID] = a.msg().UsageHostNeedsUpdate()
					} else {
						delete(a.usage.hostIncompatible, hostID)
						a.usage.summaryErr[hostID] = a.formatAppError(err)
					}
				} else {
					delete(a.usage.hostIncompatible, hostID)
					delete(a.usage.summaryErr, hostID)
					a.usage.summaries[hostID] = sum
					a.usage.settingsByHost[hostID] = sum.Settings.Clone()
				}
				remaining--
				if remaining <= 0 || len(a.usage.summaryLoading) == 0 {
					a.usage.refreshing = false
				}
				a.invalidateAllWindows()
			})
		}
		if !a.runtimeReady && hostID == localServerID && a.agentUseLocalFallback(localServerID) {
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
				if last, ok := a.usage.limitsLastAutoAt[sid]; ok && now.Sub(last) < usageAutoLimitsCooldown {
					continue
				}
			}
		}
		queued = append(queued, sid)
	}
	if len(queued) == 0 {
		return
	}

	a.usage.limitsGen++
	gen := a.usage.limitsGen
	if force {
		a.usage.refreshing = true
	}
	for _, sid := range queued {
		a.usage.limitsLoading[sid] = true
		delete(a.usage.limitsErr, sid)
		a.usage.limitsLastAutoAt[sid] = now
	}
	a.invalidateAllWindows()

	remaining := len(queued)
	for _, sid := range queued {
		hostID := sid
		run := func() {
			var snap usagesvc.LimitsSnapshot
			var err error
			runLocal := func() (usagesvc.LimitsSnapshot, error) {
				svc := a.ensureLocalUsageSvc()
				if svc == nil {
					return usagesvc.LimitsSnapshot{}, context.Canceled
				}
				return svc.Limits(context.Background(), force), nil
			}
			if hostID == localServerID && a.agentUseLocalFallback(localServerID) {
				snap, err = runLocal()
			} else {
				cli := a.serverClientFor(hostID)
				if cli == nil {
					err = hostNotConnectedError{serverID: hostID}
				} else {
					ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					_, err = cli.Call(ctx, "usage.limits", map[string]bool{"refresh": force}, &snap)
					cancel()
					if err != nil && hostID == localServerID && isUsageMethodNotFound(err) {
						snap, err = runLocal()
					}
				}
			}
			a.publishUsage(func() {
				if a.usage.limitsGen != gen {
					return
				}
				delete(a.usage.limitsLoading, hostID)
				if err != nil {
					if isUsageMethodNotFound(err) {
						a.usage.hostIncompatible[hostID] = true
						a.usage.limitsErr[hostID] = a.msg().UsageHostNeedsUpdate()
					} else {
						delete(a.usage.hostIncompatible, hostID)
						a.usage.limitsErr[hostID] = a.formatAppError(err)
					}
				} else {
					delete(a.usage.hostIncompatible, hostID)
					delete(a.usage.limitsErr, hostID)
					a.usage.limits[hostID] = snap
				}
				remaining--
				if remaining <= 0 || len(a.usage.limitsLoading) == 0 {
					a.usage.refreshing = false
				}
				a.invalidateAllWindows()
			})
		}
		if !a.runtimeReady && hostID == localServerID && a.agentUseLocalFallback(localServerID) {
			run()
		} else {
			go run()
		}
	}
}

func (a *app) applyUsageSettingsEvent(serverID string, settings usagesvc.UsageSettings) {
	sid := normalizeServerID(serverID)
	a.usage.settingsByHost[sid] = settings.Clone()
	if a.usage.open && a.prefs.Usage.Metric != "limits" {
		a.usage.loadedWinID = ""
		a.fetchUsageSummaries(false)
	}
}

func (a *app) applyUsageRateLimitsEvent(serverID string, acct usagesvc.ProviderAccountLimits) {
	sid := normalizeServerID(serverID)
	snap := a.usage.limits[sid]
	mergePreservingMeta := func(prev, next usagesvc.ProviderAccountLimits) usagesvc.ProviderAccountLimits {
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
	if !replaced && acct.Driver == usagesvc.ProviderCodex && acct.Email == "" && acct.AccountKey == "codex-default" {
		agentIdx := -1
		codexCount := 0
		for i := range snap.Accounts {
			if snap.Accounts[i].Driver == usagesvc.ProviderCodex {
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
		a.usage.limitsNow = time.Now()
		a.invalidateAllWindows()
	}
}

func (a *app) currentMergedUsage() (usagesvc.Window, usagesvc.MergedUsage, bool) {
	win := usagesvc.MakeWindow(a.prefs.Usage.WindowDays, time.Now(), nil)
	targetIDs := a.usageSelectedHostIDs()
	envs := make([]usagesvc.EnvSummaryInput, 0, len(targetIDs))
	loading := false
	for _, sid := range targetIDs {
		if a.usage.summaryLoading[sid] {
			loading = true
		}
		if sum, ok := a.usage.summaries[sid]; ok {
			envs = append(envs, usagesvc.EnvSummaryInput{
				ServerID:    sid,
				ServerLabel: a.serverLabel(sid),
				Summary:     sum,
			})
		}
	}
	merged := usagesvc.MergeSummaries(envs, a.usageHiddenProvidersSet())
	return win, merged, loading
}

func (a *app) currentLimitPools() ([]usagesvc.LimitPool, bool) {
	targetIDs := a.usageSelectedHostIDs()
	hidden := a.usageHiddenProvidersSet()
	var accounts []usagesvc.HostLimitAccount
	loading := false
	for _, sid := range targetIDs {
		if a.usage.limitsLoading[sid] {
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
			accounts = append(accounts, usagesvc.HostLimitAccount{
				ServerID:    sid,
				ServerLabel: label,
				Account:     acct,
			})
		}
	}
	now := a.usage.limitsNow
	if now.IsZero() {
		now = time.Now()
	}
	return usagesvc.CollectLimitPools(accounts, now), loading
}

func usageProviderDisplayName(p usagesvc.ProviderKind) string {
	switch p {
	case usagesvc.ProviderCodex:
		return "Codex"
	case usagesvc.ProviderClaude:
		return "Claude Code"
	case usagesvc.ProviderGrok:
		return "Grok Build"
	case usagesvc.ProviderCursor:
		return "Cursor"
	case usagesvc.ProviderOpenCode:
		return "OpenCode"
	case usagesvc.ProviderAntigravity:
		return "Antigravity"
	case usagesvc.ProviderPi:
		return "Pi"
	case usagesvc.ProviderMuse:
		return "Muse Code"
	default:
		return string(p)
	}
}

func usageProviderIcon(p usagesvc.ProviderKind) iconRef {
	switch p {
	case usagesvc.ProviderCodex:
		return codexBrandIcon
	case usagesvc.ProviderClaude:
		return claudeCodeBrandIcon
	case usagesvc.ProviderGrok:
		return grokBrandIcon
	case usagesvc.ProviderCursor:
		return cursorBrandIcon
	case usagesvc.ProviderOpenCode:
		return openCodeBrandIcon
	case usagesvc.ProviderAntigravity:
		return antigravityBrandIcon
	case usagesvc.ProviderPi:
		return piBrandIcon
	case usagesvc.ProviderMuse:
		return museBrandIcon
	default:
		return codexBrandIcon
	}
}

func usageProviderSeriesColor(t *ui.Theme, p uiPalette, prov usagesvc.ProviderKind) ui.Color {
	switch prov {
	case usagesvc.ProviderCodex:
		return p.Text
	case usagesvc.ProviderClaude:
		return ui.Hex("#d97757")
	case usagesvc.ProviderGrok:
		if t != nil && t.Dark {
			return ui.Hex("#a5b4fc")
		}
		return ui.Hex("#4f46e5")
	case usagesvc.ProviderCursor:
		return ui.Hex("#8b8b8b")
	case usagesvc.ProviderOpenCode:
		return ui.Hex("#5b9bbd")
	case usagesvc.ProviderAntigravity:
		return ui.Hex("#8c7bd1")
	case usagesvc.ProviderPi:
		return ui.Hex("#4d9f8a")
	case usagesvc.ProviderMuse:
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
	return tx.UsageLimitsResetsIn(usagesvc.FormatCompactDuration(rem))
}

func usageHasMixedSettings(byHost map[string]usagesvc.UsageSettings, hostIDs []string) bool {
	if len(hostIDs) <= 1 {
		return false
	}
	first := byHost[hostIDs[0]]
	for _, sid := range hostIDs[1:] {
		if !maps.Equal(first.ModelAliases, byHost[sid].ModelAliases) || !maps.Equal(first.PriceOverrides, byHost[sid].PriceOverrides) {
			return true
		}
	}
	return false
}
