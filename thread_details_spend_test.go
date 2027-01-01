package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// In the usage section of the thread details card, a monthly spend cap is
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

			tt := testpreview.NewTester(t, a.inWindow(), 1360, 840)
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
			waitText(a.tx().TdItemUsageLimits())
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

// The usage section shows the account this chat uses and nothing else, with its
// 5-hour and weekly windows told apart.
func TestThreadDetailsUsageSectionShowsTheAccountOfTheChat(t *testing.T) {
	session := func(pct float64) kongproto.LimitWindow {
		return kongproto.LimitWindow{ID: "five_hour", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: pct, WindowDurationMins: 300}
	}
	fable := kongproto.LimitWindow{ID: "seven_day_fable", Kind: kongproto.LimitWindowWeekly, Label: "Weekly · Fable", UsedPercent: 88, WindowDurationMins: 7 * 24 * 60}
	weekly := func(pct float64) kongproto.LimitWindow {
		return kongproto.LimitWindow{ID: "seven_day", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", UsedPercent: pct, WindowDurationMins: 7 * 24 * 60}
	}
	now := time.Now().UTC()
	for _, tc := range []struct {
		name, login, snapshot string
		accounts              []kongproto.ProviderAccountLimits
		want, banned          []string
	}{
		{
			name: "the login of the chat", login: "claude:work", snapshot: "thread-details-usage-windows",
			accounts: []kongproto.ProviderAccountLimits{
				{Driver: kongproto.ProviderCodex, AccountKey: "codex:1", Email: "dev@example.com", Windows: []kongproto.LimitWindow{weekly(42)}},
				{Driver: kongproto.ProviderClaude, AccountKey: "claude:1", InstanceIDs: []string{"default"}, Email: "dev@example.com", Windows: []kongproto.LimitWindow{session(3), weekly(61)}},
				{Driver: kongproto.ProviderClaude, AccountKey: "claude:2", InstanceIDs: []string{"work"}, Email: "other@example.com", Windows: []kongproto.LimitWindow{session(39), weekly(78), fable}},
			},
			want: []string{"39%", "78%"}, banned: []string{"Codex", "42%", "3%", "61%", "88%"},
		},
		{
			// A computer with an older Kong sends both readings of the account.
			name: "one account read twice", snapshot: "thread-details-usage-read-twice",
			accounts: []kongproto.ProviderAccountLimits{
				{Driver: kongproto.ProviderClaude, AccountKey: "claude:dev@example.com", Email: "dev@example.com", WorkspaceID: "org", PlanType: "Claude Max", CheckedAt: now.Add(-24 * time.Hour).Format(time.RFC3339), Windows: []kongproto.LimitWindow{session(1), weekly(15)}},
				{Driver: kongproto.ProviderClaude, AccountKey: "dev@example.com", Email: "dev@example.com", WorkspaceID: "org", AuthMode: "oauth", CheckedAt: now.Format(time.RFC3339), Windows: []kongproto.LimitWindow{session(2), weekly(16)}},
			},
			want: []string{"2%", "16%"}, banned: []string{"1%", "15%"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp()
			defer a.term.Shutdown()
			a.prefs.Interface.Language = "zh-Hans"
			a.prefs.Interface.Motion = int(kit.MotionOff)
			a.motion = int(kit.MotionOff)
			a.prefs.Interface.ThreadDetailsOpen = true
			svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			gw := a.setTestAgentService(svc)
			gw.Handle("usage.limits", func(context.Context, string, json.RawMessage) (any, error) {
				return kongproto.LimitsSnapshot{HostID: kit.LocalServerID, ReadAt: now.Format(time.RFC3339), Accounts: tc.accounts}, nil
			})
			proj, _, err := svc.AddProject("demo", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			sess, index, err := svc.CreateSession(proj.ID, "Windows Test", "", "")
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(index)
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			idx := a.chatCtrl().State.Index
			for i := range idx.Sessions {
				if idx.Sessions[i].ID == sess.ID {
					idx.Sessions[i].UserSelection = agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "claude-opus-4-6", "", "")
					idx.Sessions[i].UserSelection.ProviderInstanceID = tc.login
				}
			}
			a.chatCtrl().ApplyAgentIndex(idx)

			tt := testpreview.NewTester(t, a.inWindow(), 1360, 840)
			tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
			last := tc.want[len(tc.want)-1]
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && !tt.HasText(last); time.Sleep(10 * time.Millisecond) {
				tt.Frame()
			}
			// The account of the chat is the only one, so its provider names it.
			texts := tt.Texts()
			for _, want := range append([]string{"Claude Code", "5 小时", "每周"}, tc.want...) {
				if !slices.Contains(texts, want) {
					t.Errorf("missing %q in %v", want, texts)
				}
			}
			for _, banned := range tc.banned {
				if slices.Contains(texts, banned) {
					t.Errorf("%q belongs to another account, model or time: %v", banned, texts)
				}
			}
			saveWorkspaceSnapshot(t, tt, tc.snapshot)
		})
	}
}
