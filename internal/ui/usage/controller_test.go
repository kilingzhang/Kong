package usage

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestFetchLimitsCooldownSuppressesRetryAfterRPCError(t *testing.T) {
	h := newFakeHost()
	u := New(h)
	h.rpcHandler = func(context.Context, string, string, any, any) error {
		return fmt.Errorf("usage probe failed")
	}

	u.FetchLimits(false)
	if len(h.rpcCalls) != 1 {
		t.Fatalf("initial FetchLimits(false) RPC calls = %d, want 1", len(h.rpcCalls))
	}
	u.FetchLimits(false)
	if len(h.rpcCalls) != 1 {
		t.Fatalf("failed fetch retried inside cooldown: RPC calls = %d, want 1", len(h.rpcCalls))
	}

	u.HostData.LimitsLastAutoAt[kit.LocalServerID] = time.Now().Add(-usageAutoLimitsCooldown - time.Second)
	u.FetchLimits(false)
	if len(h.rpcCalls) != 2 {
		t.Fatalf("FetchLimits(false) after cooldown RPC calls = %d, want 2", len(h.rpcCalls))
	}
}

func TestFetchLimitsSkipsAutoRefreshWhenSignInRequired(t *testing.T) {
	h := newFakeHost()
	u := New(h)
	u.Limits[kit.LocalServerID] = kongproto.LimitsSnapshot{
		HostID: kit.LocalServerID,
		Accounts: []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderCodex,
			UnavailableReason: kongproto.UnavailableReasonAuthRequired,
		}},
	}

	u.FetchLimits(false)
	if len(h.rpcCalls) != 0 {
		t.Fatalf("auto refresh queried while sign-in is required: %v", h.rpcCalls)
	}

	u.FetchLimits(true)
	if len(h.rpcCalls) != 1 {
		t.Fatalf("explicit refresh RPC calls = %d, want 1", len(h.rpcCalls))
	}
}

func TestUsageAuthRequiredTextListsHosts(t *testing.T) {
	tx := locales.In("zh-Hans")
	one := usageAuthRequiredText(tx, kongproto.ProviderCodex, []string{"dev"})
	for _, part := range []string{"Codex", "dev", "登录已失效"} {
		if !strings.Contains(one, part) {
			t.Fatalf("single-host auth message %q missing %q", one, part)
		}
	}
	many := usageAuthRequiredText(tx, kongproto.ProviderCodex, []string{"dev", "game"})
	for _, part := range []string{"dev", "game", "这些设备"} {
		if !strings.Contains(many, part) {
			t.Fatalf("multi-host auth message %q missing %q", many, part)
		}
	}
}

func TestPriceDialogDefaultsToLocalTarget(t *testing.T) {
	h := newFakeHost()
	h.hostIDs = []string{kit.LocalServerID, "gpu-box"}
	h.hostReady[kit.LocalServerID] = true
	h.hostReady["gpu-box"] = true
	u := New(h)

	u.openUsagePriceOverridesDialog("")
	if !u.Dialogs.PriceDialogTargets[kit.LocalServerID] || len(u.Dialogs.PriceDialogTargets) != 1 {
		t.Fatalf("expected price dialog to default to this device only, got %+v", u.Dialogs.PriceDialogTargets)
	}

	// With this device offline, fall back to the first available host rather
	// than silently selecting every device.
	h.hostReady[kit.LocalServerID] = false
	u.openUsagePriceOverridesDialog("")
	if u.Dialogs.PriceDialogTargets[kit.LocalServerID] {
		t.Fatalf("offline device must not be a default write target: %+v", u.Dialogs.PriceDialogTargets)
	}
	if !u.Dialogs.PriceDialogTargets["gpu-box"] || len(u.Dialogs.PriceDialogTargets) != 1 {
		t.Fatalf("expected fallback to a single available host, got %+v", u.Dialogs.PriceDialogTargets)
	}
}

func TestLocalFallbackAndAntigravityLabels(t *testing.T) {
	tx := locales.In("en")
	if got := usageWindowTitle(kongproto.PoolWindow{
		PoolKey: "session:gemini-argon-5h",
		Kind:    kongproto.LimitWindowSession,
		Label:   "Gemini Argon · 5-hour",
	}, tx); got != "Gemini Argon · 5-hour" {
		t.Fatalf("usageWindowTitle = %q, want Gemini Argon · 5-hour", got)
	}
	if got := usageFormatPlanLabel("oauth-personal"); got != "Google Personal" {
		t.Fatalf("usageFormatPlanLabel(oauth-personal) = %q", got)
	}
	if got := usageFormatPlanLabel("oauth-business"); got != "Google Cloud" {
		t.Fatalf("usageFormatPlanLabel(oauth-business) = %q", got)
	}
	ctrl := New(newFakeHost())
	if got := ctrl.segmentDisplayName(kongproto.PoolSegment{
		ServerLabel:  "MacBook",
		ServerLabels: []string{"MacBook", "Studio"},
	}); got != "MacBook, Studio" {
		t.Fatalf("segmentDisplayName(merged anonymous) = %q, want %q", got, "MacBook, Studio")
	}
	if got := ctrl.segmentDisplayName(kongproto.PoolSegment{
		ServerLabel: "MacBook",
		Email:       "hedev@gmail.com",
	}); got != "he***@gmail.com" {
		t.Fatalf("segmentDisplayName(email) = %q, want %q", got, "he***@gmail.com")
	}
}

func TestProviderLabelsAndCursorWindowDetails(t *testing.T) {
	tx := locales.In("en")
	pal := kit.Colors(false)
	th := &ui.Theme{Dark: false, Accent: pal.Accent}

	wantNames := map[kongproto.ProviderKind]string{
		kongproto.ProviderCodex:       "Codex",
		kongproto.ProviderClaude:      "Claude Code",
		kongproto.ProviderGrok:        "Grok Build",
		kongproto.ProviderCursor:      "Cursor",
		kongproto.ProviderOpenCode:    "OpenCode",
		kongproto.ProviderAntigravity: "Antigravity",
		kongproto.ProviderPi:          "Pi",
		kongproto.ProviderMuse:        "Muse Code",
	}
	for _, p := range kongproto.AllProviders {
		if got := usageProviderDisplayName(p); got != wantNames[p] {
			t.Fatalf("usageProviderDisplayName(%q) = %q, want %q", p, got, wantNames[p])
		}
		if ic := usageProviderIcon(p); ic == (kit.IconRef{}) {
			t.Fatalf("usageProviderIcon(%q) is empty", p)
		}
		if col := usageProviderSeriesColor(th, pal, p); col.A == 0 {
			t.Fatalf("usageProviderSeriesColor(%q) has zero alpha", p)
		}
	}

	soleTitle, soleDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "totalPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 1, tx)
	if soleTitle != tx.UsageLimitsWindowMonthly() || soleDesc != "" {
		t.Fatalf("sole totalPercentUsed = (%q, %q), want (%q, \"\")", soleTitle, soleDesc, tx.UsageLimitsWindowMonthly())
	}
	ovTitle, ovDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "totalPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 2, tx)
	if ovTitle != tx.UsageLimitsCursorOverall() || ovDesc != tx.UsageLimitsCursorOverallDesc() {
		t.Fatalf("multi totalPercentUsed = (%q, %q)", ovTitle, ovDesc)
	}
	cmTitle, cmDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "autoPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 2, tx)
	if cmTitle != tx.UsageLimitsCursorModels() || cmDesc != tx.UsageLimitsCursorModelsDesc() {
		t.Fatalf("autoPercentUsed = (%q, %q)", cmTitle, cmDesc)
	}
	omTitle, omDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "apiPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 2, tx)
	if omTitle != tx.UsageLimitsCursorOtherModels() || omDesc != tx.UsageLimitsCursorOtherModelsDesc() {
		t.Fatalf("apiPercentUsed = (%q, %q)", omTitle, omDesc)
	}
	if got := usageWindowTitle(kongproto.PoolWindow{ID: "autoPercentUsed"}, tx); got != tx.UsageLimitsCursorModels() {
		t.Fatalf("usageWindowTitle(autoPercentUsed) = %q", got)
	}
	if got := usageWindowTitle(kongproto.PoolWindow{ID: "apiPercentUsed"}, tx); got != tx.UsageLimitsCursorOtherModels() {
		t.Fatalf("usageWindowTitle(apiPercentUsed) = %q", got)
	}
}

func TestControllerModalLifecycleAndCloseShortcut(t *testing.T) {
	h := newFakeHost()
	u := New(h)

	if u.HandleCloseShortcut() {
		t.Fatal("HandleCloseShortcut should return false when closed")
	}

	u.OpenModal()
	if !u.Open || h.closedSide != 1 || h.shownWin != 1 {
		t.Fatalf("OpenModal state unexpected: open=%v closedSide=%d shownWin=%d", u.Open, h.closedSide, h.shownWin)
	}

	u.Dialogs.PriceDialogOpen = true
	if !u.HandleCloseShortcut() || u.Dialogs.PriceDialogOpen || !u.Open {
		t.Fatalf("expected HandleCloseShortcut to close PriceDialog first, price=%v open=%v", u.Dialogs.PriceDialogOpen, u.Open)
	}

	u.Dialogs.ModelDialogOpen = true
	if !u.HandleCloseShortcut() || u.Dialogs.ModelDialogOpen || !u.Open {
		t.Fatalf("expected HandleCloseShortcut to close ModelDialog second, model=%v open=%v", u.Dialogs.ModelDialogOpen, u.Open)
	}

	if !u.HandleCloseShortcut() || u.Open {
		t.Fatalf("expected HandleCloseShortcut to close Usage overlay third, open=%v", u.Open)
	}

	u.openUsageLimitSourcesDialog("")
	if !u.Dialogs.HubsDialogOpen || u.Dialogs.HubsTargetHost != kit.LocalServerID {
		t.Fatalf("openUsageLimitSourcesDialog state unexpected: open=%v host=%q", u.Dialogs.HubsDialogOpen, u.Dialogs.HubsTargetHost)
	}
}

func TestControllerEmbeddedPhoneTabLifecycle(t *testing.T) {
	h := newFakeHost()
	h.prefs.Metric = "cost"
	u := New(h)

	// ActivateEmbedded fetches active metric while keeping modal overlay closed.
	u.ActivateEmbedded()
	if u.Open {
		t.Fatal("ActivateEmbedded must keep u.Open == false")
	}
	if len(h.rpcCalls) != 1 || h.rpcCalls[0] != kit.LocalServerID+":usage.summary" {
		t.Fatalf("expected single usage.summary RPC on ActivateEmbedded, got %v", h.rpcCalls)
	}

	// Simulate embedded visibility and verify metric/window updates trigger fetches even with u.Open == false.
	h.embeddedVisible = true
	h.rpcCalls = nil
	u.selectUsageWindowDays(7)
	if len(h.rpcCalls) != 1 || h.rpcCalls[0] != kit.LocalServerID+":usage.summary" {
		t.Fatalf("expected selectUsageWindowDays(7) to fetch summary while embedded, got %v", h.rpcCalls)
	}

	h.rpcCalls = nil
	u.selectUsageMetric("limits")
	if len(h.rpcCalls) != 1 || h.rpcCalls[0] != kit.LocalServerID+":usage.limits" {
		t.Fatalf("expected selectUsageMetric(limits) to fetch limits while embedded, got %v", h.rpcCalls)
	}

	// Toggle refreshes active view rather than stacking modal overlay while embedded.
	h.rpcCalls = nil
	u.Toggle()
	if u.Open {
		t.Fatal("Toggle must not open modal overlay when EmbeddedVisible is true")
	}
	if len(h.rpcCalls) != 1 || h.rpcCalls[0] != kit.LocalServerID+":usage.limits" {
		t.Fatalf("expected Toggle while embedded to refresh limits, got %v", h.rpcCalls)
	}

	// HandleCloseShortcut closes embedded sub-dialogs, filter sheets, and LimitPopoverOpen, then returns false.
	u.Dialogs.PriceDialogOpen = true
	u.Dialogs.ModelDialogOpen = true
	u.Dialogs.HubsDialogOpen = true
	u.HostData.RedeemDialogOpen = true
	u.HostData.ActiveFilterSheet = UsageFilterSheetHosts
	u.LimitPopoverOpen = true
	if !u.HasOpenSubDialog() || !u.IsBlockingOverlayOpen() {
		t.Fatal("expected HasOpenSubDialog and IsBlockingOverlayOpen true when sub-dialogs/sheets are open")
	}
	for _, step := range []struct {
		name  string
		check func() bool
	}{
		{"PriceDialog", func() bool { return !u.Dialogs.PriceDialogOpen }},
		{"ModelDialog", func() bool { return !u.Dialogs.ModelDialogOpen }},
		{"HubsDialog", func() bool { return !u.Dialogs.HubsDialogOpen }},
		{"RedeemDialog", func() bool { return !u.HostData.RedeemDialogOpen }},
		{"FilterSheet", func() bool { return u.HostData.ActiveFilterSheet == UsageFilterSheetNone }},
		{"LimitPopover", func() bool { return !u.LimitPopoverOpen }},
	} {
		if !u.HandleCloseShortcut() || !step.check() || u.Open {
			t.Fatalf("HandleCloseShortcut failed closing %s", step.name)
		}
	}
	if u.HasOpenSubDialog() || u.IsBlockingOverlayOpen() {
		t.Fatal("expected HasOpenSubDialog and IsBlockingOverlayOpen false after closing all sub-dialogs")
	}
	if u.HandleCloseShortcut() {
		t.Fatal("HandleCloseShortcut should return false when no sub-dialogs or popovers remain open")
	}

	// OpenModal activates embedded host instead of opening modal overlay when on Phone Home.
	h.embeddedVisible = false
	h.canActivateEmbedded = true
	h.rpcCalls = nil
	u.OpenModal()
	if u.Open {
		t.Fatal("OpenModal must not set u.Open when ActivateEmbeddedHost succeeds")
	}
	if h.activateEmbeddedCalls != 1 {
		t.Fatalf("expected ActivateEmbeddedHost called once, got %d", h.activateEmbeddedCalls)
	}
	if !u.IsVisible() {
		t.Fatal("expected IsVisible true after embedded activation")
	}
	h.canActivateEmbedded = false

	// In-flight SummaryLoading / LimitsLoading suppresses duplicate non-forced RPCs.
	h.rpcCalls = nil
	u.HostData.Summaries = make(map[string]kongproto.Summary)
	u.HostData.SummaryLoading[kit.LocalServerID] = true
	win := kongproto.MakeWindow(h.prefs.WindowDays, u.HostData.LimitsNow, nil)
	u.HostData.LoadedWinID = win.SinceDay + "|" + win.UntilDay + "|" + string(win.Resolution) + "|" + win.TimeZone
	u.fetchUsageSummaries(false)
	if len(h.rpcCalls) != 0 {
		t.Fatalf("expected in-flight SummaryLoading to suppress duplicate fetchUsageSummaries(false), got %v", h.rpcCalls)
	}
	u.HostData.SummaryLoading[kit.LocalServerID] = false

	delete(u.Limits, kit.LocalServerID)
	u.HostData.LimitsLoading[kit.LocalServerID] = true
	u.FetchLimits(false)
	if len(h.rpcCalls) != 0 {
		t.Fatalf("expected in-flight LimitsLoading to suppress duplicate FetchLimits(false), got %v", h.rpcCalls)
	}
	u.HostData.LimitsLoading[kit.LocalServerID] = false

	// DeactivateEmbedded clears transient popovers and non-busy dialogs while preserving busy ones.
	u.LimitPopoverOpen = true
	u.HostData.ActiveFilterSheet = UsageFilterSheetProviders
	u.HostData.UnpricedInfoOpen = true
	u.Dialogs.ModelDialogOpen = true
	u.Dialogs.PriceDialogOpen = true
	u.Dialogs.PriceDialogSaving = true
	u.Dialogs.HubsDialogOpen = true
	u.HostData.RedeemDialogOpen = true
	h.refreshCtrl.Refreshing = true
	u.DeactivateEmbedded()
	if u.LimitPopoverOpen || u.HostData.ActiveFilterSheet != UsageFilterSheetNone ||
		u.HostData.UnpricedInfoOpen || u.Dialogs.ModelDialogOpen ||
		u.Dialogs.HubsDialogOpen || u.HostData.RedeemDialogOpen || h.refreshCtrl.Refreshing {
		t.Fatal("DeactivateEmbedded did not clear all transient embedded state")
	}
	if !u.Dialogs.PriceDialogOpen {
		t.Fatal("DeactivateEmbedded must preserve in-progress PriceDialogSaving dialog")
	}
	u.Dialogs.PriceDialogSaving = false
	u.Dialogs.PriceDialogOpen = false
	_ = context.Background()
}

func TestApplyRateLimitsFreshnessAndEnsureLimitsForServer(t *testing.T) {
	h := newFakeHost()
	h.hostIDs = []string{kit.LocalServerID, "host:remote-1", "host:remote-2"}
	h.hostReady["host:remote-1"] = true
	h.hostReady["host:remote-2"] = true
	u := New(h)

	// 1. Freshness guard preserves newer snapshot + metadata.
	u.ApplyRateLimitsEvent("host:remote-1", kongproto.ProviderAccountLimits{
		Driver:       kongproto.ProviderClaude,
		AccountKey:   "claude:a@example.com",
		Email:        "a@example.com",
		PlanType:     "Max",
		CheckedAt:    "2026-12-06T10:05:00Z",
		Windows:      []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100}},
		ResetCredits: &kongproto.ResetCredits{AvailableCount: 1},
	})
	u.ApplyRateLimitsEvent("host:remote-1", kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderClaude,
		AccountKey: "claude:a@example.com",
		CheckedAt:  "2026-12-06T10:01:00Z",
		Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 10}},
	})
	got := u.Limits["host:remote-1"].Accounts
	if len(got) != 1 || got[0].Windows[0].UsedPercent != 100 || got[0].PlanType != "Max" {
		t.Fatalf("stale event overwrote newer reading: %+v", got)
	}

	// 2. EnsureLimitsForServer fetches single target, respects cooldown, and isolates concurrent hosts.
	var queuedPub []func()
	asyncH := &deferredPublishHost{
		fakeHost: newFakeHost(),
		onPublish: func(fn func()) {
			queuedPub = append(queuedPub, fn)
		},
	}
	asyncH.hostIDs = []string{kit.LocalServerID, "host:remote-1", "host:remote-2"}
	asyncH.hostReady["host:remote-1"] = true
	asyncH.hostReady["host:remote-2"] = true
	asyncH.rpcHandler = func(_ context.Context, hostID, _ string, _ any, out any) error {
		snap := out.(*kongproto.LimitsSnapshot)
		*snap = kongproto.LimitsSnapshot{
			HostID: hostID,
			Accounts: []kongproto.ProviderAccountLimits{{
				Driver:     kongproto.ProviderClaude,
				AccountKey: "claude:" + hostID,
				Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100}},
			}},
		}
		return nil
	}
	u2 := New(asyncH)

	u2.EnsureLimitsForServer("host:remote-1")
	u2.EnsureLimitsForServer("host:remote-2")
	u2.EnsureLimitsForServer("host:remote-1") // suppressed by in-flight LimitsLoading
	if len(asyncH.rpcCalls) != 2 || len(queuedPub) != 2 {
		t.Fatalf("expected 2 concurrent RPC calls and 2 queued publishes, got calls=%v pub=%d", asyncH.rpcCalls, len(queuedPub))
	}
	for _, fn := range queuedPub {
		fn()
	}
	queuedPub = nil
	if len(u2.Limits["host:remote-1"].Accounts) != 1 || len(u2.Limits["host:remote-2"].Accounts) != 1 {
		t.Fatalf("expected both concurrent hosts populated, got r1=%+v r2=%+v", u2.Limits["host:remote-1"], u2.Limits["host:remote-2"])
	}
	u2.EnsureLimitsForServer("host:remote-1") // suppressed by cooldown after completion
	if len(asyncH.rpcCalls) != 2 {
		t.Fatalf("expected cooldown to suppress repeat EnsureLimitsForServer, got calls=%v", asyncH.rpcCalls)
	}

	// 3. ResetForGatewaySwitch increments LimitsGen and drops stale in-flight result.
	u2.HostData.LimitsLastAutoAt["host:remote-1"] = time.Now().Add(-usageAutoLimitsCooldown - time.Second)
	u2.EnsureLimitsForServer("host:remote-1")
	if len(queuedPub) != 1 {
		t.Fatalf("expected 1 queued publish after cooldown, got %d", len(queuedPub))
	}
	u2.ResetForGatewaySwitch()
	queuedPub[0]()
	if len(u2.Limits["host:remote-1"].Accounts) != 0 {
		t.Fatalf("expected ResetForGatewaySwitch to discard stale EnsureLimitsForServer result, got %+v", u2.Limits["host:remote-1"])
	}
}

type deferredPublishHost struct {
	*fakeHost
	onPublish func(func())
}

func (d *deferredPublishHost) PublishUI(fn func()) { d.onPublish(fn) }
