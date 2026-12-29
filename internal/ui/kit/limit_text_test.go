package kit

import (
	"slices"
	"testing"

	"kong/internal/kongproto"
	"kong/locales"
)

func TestLimitWindowNameTellsWindowsApart(t *testing.T) {
	for _, tc := range []struct {
		w      kongproto.LimitWindow
		en, zh string
	}{
		{kongproto.LimitWindow{ID: "five_hour", Kind: kongproto.LimitWindowSession, Label: "Session", WindowDurationMins: 300}, "5h", "5 小时"},
		{kongproto.LimitWindow{Kind: kongproto.LimitWindowSession, WindowDurationMins: 300}, "5h", "5 小时"},
		{kongproto.LimitWindow{Kind: kongproto.LimitWindowSession, Label: "Session"}, "Session", "当前会话"},
		{kongproto.LimitWindow{Kind: kongproto.LimitWindowWeekly, Label: "Weekly"}, "Weekly", "每周"},
		{kongproto.LimitWindow{Kind: kongproto.LimitWindowWeekly, Label: "Weekly · Fable"}, "Weekly · Fable", "每周 · Fable"},
		{kongproto.LimitWindow{Kind: kongproto.LimitWindowSession, Label: "Gemini Argon · 5-hour"}, "Gemini Argon · 5h", "Gemini Argon · 5 小时"},
	} {
		if got := LimitWindowName(locales.In("en"), tc.w); got != tc.en {
			t.Errorf("%+v in English = %q, want %q", tc.w, got, tc.en)
		}
		if got := LimitWindowName(locales.In("zh-Hans"), tc.w); got != tc.zh {
			t.Errorf("%+v in Chinese = %q, want %q", tc.w, got, tc.zh)
		}
	}
}

func TestLimitAccountNamesTellAccountsApart(t *testing.T) {
	got := LimitAccountNames([]kongproto.ProviderAccountLimits{
		{Driver: kongproto.ProviderCodex, Email: "dev@example.com"},
		{Driver: kongproto.ProviderClaude, Email: "dev@example.com", PlanType: "max"},
		{Driver: kongproto.ProviderClaude, Email: "dev@example.com", WorkspaceName: "Studio"},
		{Driver: kongproto.ProviderClaude, Email: "other@example.com"},
	})
	want := []string{"Codex", "Claude Code · de***@example.com · max", "Claude Code · de***@example.com · Studio", "Claude Code · ot***@example.com"}
	if !slices.Equal(got, want) {
		t.Fatalf("names = %q, want %q", got, want)
	}
}
