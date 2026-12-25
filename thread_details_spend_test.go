package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// The thread details card sums up one usage window. A monthly spend cap is
// money there as well: an account without a cap shows what it spent and no
// bar, where its compatibility percentage would read a misleading zero. A
// window without amounts keeps its percentage beside the window's name.
func TestThreadDetailsUsageSectionReadsSpendAsMoney(t *testing.T) {
	for _, tc := range []struct {
		name    string
		spend   *kongproto.SpendCap
		label   string
		usedPct float64
		want    string
	}{
		{
			name:    "uncapped",
			spend:   &kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Limit: "unlimited", Used: "12.3456789", Unlimited: true},
			usedPct: 0,
			want:    "$12.34 spent",
		},
		{
			name:    "capped",
			spend:   &kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Limit: "20.00", Used: "12.00"},
			usedPct: 60,
			want:    "$12.00 of $20.00",
		},
		{
			// A name longer than the card keeps the amount on its own line.
			name:    "long name",
			spend:   &kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Limit: "20.00", Used: "12.00"},
			label:   "Monthly spend limit for the workspace and every member of it",
			usedPct: 60,
			want:    "$12.00 of $20.00",
		},
		{
			name:    "percentage window",
			label:   "Session",
			usedPct: 60,
			want:    "60%",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp()
			defer a.term.Shutdown()
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Motion = int(kit.MotionOff)
			a.motion = int(kit.MotionOff)
			a.prefs.Interface.ThreadDetailsOpen = true

			svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			gw := a.setTestAgentService(svc)
			now := time.Now().UTC()
			windowLabel, windowKind := tc.label, kongproto.LimitWindowSession
			if windowLabel == "" {
				windowLabel, windowKind = "Monthly spend limit", kongproto.LimitWindowMonthly
			}
			limits := kongproto.LimitsSnapshot{
				HostID: kit.LocalServerID,
				ReadAt: now.Format(time.RFC3339),
				Accounts: []kongproto.ProviderAccountLimits{{
					Driver:     kongproto.ProviderCodex,
					AccountKey: "codex:dev@example.com",
					Email:      "dev@example.com",
					CheckedAt:  now.Format(time.RFC3339),
					Windows: []kongproto.LimitWindow{{
						ID: "window", Kind: windowKind, Label: windowLabel,
						UsedPercent: tc.usedPct, ResetsAt: now.Add(12 * 24 * time.Hour).Format(time.RFC3339), Spend: tc.spend,
					}},
				}},
			}
			gw.Handle("usage.limits", func(context.Context, string, json.RawMessage) (any, error) {
				return limits, nil
			})

			proj, _, err := svc.AddProject("demo", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			sess, index, err := svc.CreateSession(proj.ID, "Spend Test", "", "")
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(index)
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			for _, id := range []string{
				"runContext", "openIn", "scripts", "branch", "gitActions", "diff", "tasks", "servers",
				"automations", "lineage", "sideChats", "contextWindow",
			} {
				a.gwMgr().SetThreadDetailsItemVisible(id, false)
			}
			// Usage limits stay hidden until they are picked under "Choose what to show".
			a.gwMgr().SetThreadDetailsItemVisible("usageLimits", true)

			tt := testpreview.NewTester(t, a.view, 1360, 840)
			tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
			waitText := func(want string) {
				t.Helper()
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					if tt.HasText(want) {
						return
					}
					tt.Frame()
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatalf("timed out waiting for %q, texts=%v", want, tt.Texts())
			}

			// The card fetches the limits itself once the section is visible.
			waitText(a.msg().TdItemUsageLimits())
			waitText(tc.want)
			if got := gw.CallCount("usage.limits"); got == 0 {
				t.Fatalf("usage.limits RPC calls = %d, want at least 1", got)
			}
			for _, banned := range []string{"0%", "100%"} {
				if slices.Contains(tt.Texts(), banned) {
					t.Fatalf("a spend cap is shown as a percentage: %v", tt.Texts())
				}
			}
			saveWorkspaceSnapshot(t, tt, "thread-details-spend-"+tc.name)
		})
	}
}
