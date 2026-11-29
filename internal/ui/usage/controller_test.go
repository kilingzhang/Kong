package usage

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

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
	if !isUsageMethodNotFound(&kongproto.APIError{Code: kongproto.ErrCodeMethodNotFound, Status: 404, Message: `unknown method "usage.limits"`}) {
		t.Fatal("expected APIError method_not_found to match")
	}
	if isUsageMethodNotFound(fmt.Errorf("connection refused")) {
		t.Fatal("unexpected match for unrelated error")
	}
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
