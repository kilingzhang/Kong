package usage

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// magpieTestHost is a host with several devices, in a language.
type magpieTestHost struct {
	*fakeHost
	locale string
	asked  []magpieAsk
	set    map[string]kongproto.UsageSettingsPatch // what each device was told
	silent bool                                    // no question is answered
}

func (h *magpieTestHost) RunAsync(fn func()) {
	if !h.silent {
		fn()
	}
}

func (h *magpieTestHost) Tx(*ui.Context) locales.Messages { return locales.In(h.locale) }
func (h *magpieTestHost) Msg() locales.Messages           { return locales.In(h.locale) }
func (h *magpieTestHost) UsesTouchUI(*ui.Context) bool    { return h.viewport.PhoneLayout }

func (h *magpieTestHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	if !h.viewport.PhoneLayout {
		return h.fakeHost.ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
	}
	backdrop.Justify(ui.End)
	panel.FillWidth()
	return true, 520
}

func magpieTotals(requests, failed int64, cost float64) kongproto.MagpieTotals {
	return kongproto.MagpieTotals{
		Requests: requests, Failed: failed, CostUSD: cost,
		InputTokens: requests * 900, CachedInputTokens: requests * 5200, OutputTokens: requests * 240,
	}
}

// magpieFixture is what a Magpie with that many requests answers to q: a bar
// per day or hour, of which the last one has everything.
func magpieFixture(q kongproto.MagpieUsageInput, requests int64) kongproto.MagpieUsage {
	row := func(id, name, provider string, share, failed int64, cost float64) kongproto.MagpieUsageRow {
		return kongproto.MagpieUsageRow{ID: id, Name: name, Provider: provider, MagpieTotals: magpieTotals(requests*share/100, failed, cost)}
	}
	out := kongproto.MagpieUsage{
		State: kongproto.MagpieRunning, Endpoint: kongproto.MagpieDefaultEndpoint, Version: "0.1.7105", Totals: magpieTotals(requests, 24, 32.75),
		Models: []kongproto.MagpieUsageRow{
			row("codex/gpt-6.3-astra", "GPT-6.3 Astra", "ChatGPT", 12, 0, 21.40),
			row("codex/gpt-6.2-sol", "GPT-6.2 Sol", "ChatGPT", 30, 3, 8.15),
			row("zcode/glm-5.4", "glm-5.4", "ZCode", 38, 0, 2.08),
			row("opencode-go/deepseek-v4.1-flash", "DeepSeek V4.1 Flash", "OpenCode Go", 20, 21, 1.12),
		},
		Providers: []kongproto.MagpieUsageRow{row("codex", "ChatGPT", "", 42, 3, 29.55), row("zcode", "ZCode", "", 38, 0, 2.08), row("opencode-go", "OpenCode Go", "", 20, 21, 1.12)},
		Apps:      []kongproto.MagpieUsageRow{row("kong", "kong", "", 60, 4, 28.10), row("codex", "Codex", "", 40, 20, 4.65)},
	}
	switch q.App {
	case "kong":
		out.Totals, out.Apps = out.Apps[0].MagpieTotals, out.Apps[:1]
	case "codex":
		out.Totals, out.Apps = out.Apps[1].MagpieTotals, out.Apps[1:]
	}
	out.Bucket = kongproto.MagpieBucketDay
	from, err := time.Parse(time.DateOnly, q.SinceDay)
	until, _ := time.Parse(time.DateOnly, q.UntilDay)
	step, format := 24*time.Hour, time.DateOnly
	if err != nil || from.Equal(until) {
		out.Bucket, step, format = kongproto.MagpieBucketHour, time.Hour, time.RFC3339
		until = from.Add(23 * time.Hour)
	}
	for at := from; !at.After(until); at = at.Add(step) {
		out.Points = append(out.Points, kongproto.MagpieUsagePoint{Start: at.Format(format)})
	}
	out.Points[len(out.Points)-1].MagpieTotals = out.Totals
	return out
}

// openMagpieTab shows the page at the Magpie tab. Two of the six devices have a
// running Magpie, and one has none.
func openMagpieTab(t *testing.T, locale string, dark, phone bool) (*Controller, *magpieTestHost, *ui.Tester) {
	t.Helper()
	h := &magpieTestHost{fakeHost: newFakeHost(), locale: locale}
	h.prefs.WindowDays, h.prefs.Metric = 30, "magpie"
	h.prefs.MagpieHosts = []string{"away"} // from another day
	h.hostIDs = []string{kit.LocalServerID, "studio", "windows", "old", "away", "plain"}
	h.serverLabels = map[string]string{kit.LocalServerID: "MacBook", "studio": "Studio", "windows": "Windows PC", "old": "Old laptop", "away": "Mini", "plain": "Plain PC"}
	h.hostReady = map[string]bool{kit.LocalServerID: true, "studio": true, "windows": true, "old": true, "plain": true}
	h.rpcHandler = func(_ context.Context, hostID, method string, params, out any) error {
		if method != "usage.magpie" {
			return nil
		}
		q, usage := params.(kongproto.MagpieUsageInput), out.(*kongproto.MagpieUsage)
		h.asked = append(h.asked, magpieAsk{q, hostID})
		switch hostID {
		case kit.LocalServerID:
			*usage = magpieFixture(q, 1200)
		case "studio":
			*usage = magpieFixture(q, 800)
		case "windows":
			usage.State = kongproto.MagpieStopped
		case "old":
			usage.State, usage.Problem = kongproto.MagpieFailed, "Magpie did not answer"
		case "plain":
			usage.State = kongproto.MagpieMissing
		}
		return nil
	}
	width, height := 1180, 820
	h.viewport = kit.ViewportProfile{WindowW: 1180, UsableW: 1180, WindowH: 820, UsableH: 820, WidthClass: kit.ViewportWidthExpanded}
	if phone {
		width, height = 390, 1900 // the whole page, without scrolling
		h.viewport = kit.ViewportProfile{WindowW: 390, UsableW: 390, WindowH: 1900, UsableH: 1900, SinglePane: true, PhoneLayout: true}
	}
	u := New(h)
	p := kit.Colors(dark)
	th := &ui.Theme{Dark: dark, Accent: p.Accent, Background: p.Canvas}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		c.Root().Background(p.Canvas)
		if phone {
			u.RenderPhoneTab(c, th, p, kit.UIMetrics{}, 44)
			return
		}
		u.RenderOverlay(c, th, p, kit.UIMetrics{})
	}, width, height, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: dark})
	u.OpenModal()
	tt.Frame()
	tt.Frame()
	return u, h, tt
}

func clickMagpie(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Move(2, 2)
	tt.Frame()
	tt.Frame()
}

func TestMagpieTabAddsUpTheDevices(t *testing.T) {
	for _, v := range []struct {
		name, locale string
		dark, phone  bool
	}{
		{"magpie-desktop-dark-zh", "zh-Hans", true, false},
		{"magpie-desktop-light-en", "en", false, false},
		{"magpie-phone-dark-zh", "zh-Hans", true, true},
		{"magpie-phone-light-en", "en", false, true},
	} {
		t.Run(v.name, func(t *testing.T) {
			_, _, tt := openMagpieTab(t, v.locale, v.dark, v.phone)
			tx := locales.In(v.locale)
			requireSpendTexts(t, tt, []string{
				"$65.50", "2,000", "48", tx.UsageMagpiePerDay(tx.UsageColCost()), // both running Magpies together
				"MacBook", "Studio", "$32.75",
				"Windows PC", tx.UsageMagpieStopped(),
				"Old laptop", "Magpie did not answer",
				"Mini", tx.UsageHostStatusOffline(),
				"GPT-6.3 Astra", "ChatGPT", "$42.80", "kong", "$56.20",
			}, []string{"Plain PC"}) // it has no Magpie
			writeSpendPanelPNG(t, v.name, tt)

			// A figure is also the switch for what everything below counts.
			clickMagpie(t, tt, tx.UsageMagpieFailed())
			requireSpendTexts(t, tt, []string{tx.UsageMagpiePerDay(tx.UsageMagpieFailed()), "42", "40"},
				[]string{"$42.80", "glm-5.4"}) // it had no failures
		})
	}
}

// A click on a bar opens its day, and Escape, the back button and another
// period lead out of it again, before Escape closes the page.
func TestMagpieBarOpensItsDay(t *testing.T) {
	u, h, tt := openMagpieTab(t, "en", true, false)
	tx := locales.In("en")
	today := time.Now().Format(time.DateOnly)
	open := func() {
		t.Helper()
		plot, ok := tt.AccessByRole(ui.RoleImage, tx.UsageMagpiePerDay(tx.UsageColCost()))
		if !ok {
			t.Fatal("no bars")
		}
		at := plot.Bounds
		tt.Move(at.X+at.W-8, at.Y+at.H/2)
		tt.Frame()
		requireSpendTexts(t, tt, []string{tx.UsageMagpieClickToOpen()}, nil)
		h.asked = nil
		tt.ClickAt(at.X+at.W-8, at.Y+at.H/2)
		tt.Move(2, 2)
		tt.Frame()
		tt.Frame()
		if len(u.Magpie.opened) != 1 || u.Magpie.opened[0] != (magpieSpan{today, today}) {
			t.Fatalf("opened %v, want %s", u.Magpie.opened, today)
		}
		requireSpendTexts(t, tt, []string{tx.UsageMagpiePerHour(tx.UsageColCost()), usageFormatDayLabel(today, tx)}, nil)
	}
	open()
	if len(h.asked) != 5 || h.asked[0].question.SinceDay != today || h.asked[0].question.UntilDay != today {
		t.Fatalf("asked %+v", h.asked)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(u.Magpie.opened) != 0 || !u.Open {
		t.Fatalf("after Escape: opened %v, page %v", u.Magpie.opened, u.Open)
	}
	open()
	clickMagpie(t, tt, tx.UsageMagpieBack())
	if len(u.Magpie.opened) != 0 {
		t.Fatal("the back button stayed in the day")
	}
	open()
	u.selectUsageWindowDays(7)
	tt.Frame()
	if len(u.Magpie.opened) != 0 {
		t.Fatal("another period stayed in the day")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if u.Open {
		t.Fatal("Escape did not close the page")
	}
}

// A click on a row narrows everything to it, except its own list, and a
// second click widens it again. Devices work the same way.
func TestMagpieRowNarrowsTheTab(t *testing.T) {
	u, h, tt := openMagpieTab(t, "en", false, false)
	tx := locales.In("en")
	h.asked = nil
	clickMagpie(t, tt, "kong $56.20")
	var questions []kongproto.MagpieUsageInput
	for _, ask := range h.asked {
		if ask.host == "studio" {
			questions = append(questions, ask.question)
		}
	}
	if len(questions) != 2 || questions[0].App != "kong" || questions[1].App != "" {
		t.Fatalf("asked %+v", questions)
	}
	requireSpendTexts(t, tt, []string{"1,200", "$56.20", "kong", "Codex", "$9.30"}, []string{"$65.50", "2,000"})
	writeSpendPanelPNG(t, "magpie-desktop-light-picked", tt)
	clickMagpie(t, tt, tx.UsageMagpieUnpick("kong"))
	requireSpendTexts(t, tt, []string{"$65.50", "2,000"}, nil)

	clickMagpie(t, tt, "Studio $32.75")
	if ids := u.usageSelectedHostIDs(); !slices.Equal(ids, []string{"studio"}) {
		t.Fatalf("shown devices: %v", ids)
	}
	requireSpendTexts(t, tt, []string{"800", "MacBook"}, []string{"$65.50"})
	clickMagpie(t, tt, "Studio $32.75")
	requireSpendTexts(t, tt, []string{"$65.50"}, nil)
	u.Close()
	if u.Magpie.pick != (magpiePick{}) || u.Magpie.opened != nil {
		t.Fatal("the closed page stays narrowed")
	}
}

// Numbers of two periods are never added up, and the shown tab asks again
// from time to time, once the answers are in.
func TestMagpieTabKeepsPeriodsApart(t *testing.T) {
	u, h, tt := openMagpieTab(t, "en", false, false)
	h.asked = nil
	h.hostReady[kit.LocalServerID] = false // only Studio answers for 24 hours
	u.selectUsageWindowDays(1)
	tt.Frame()
	if len(h.asked) != 4 || h.asked[0].question != (kongproto.MagpieUsageInput{Hours: 24}) {
		t.Fatalf("asked %+v", h.asked)
	}
	requireSpendTexts(t, tt, []string{"800"}, []string{"2,000"})

	h.asked = nil
	u.Magpie.askedAt = time.Now().Add(-magpieReadEvery)
	tt.Frame()
	if len(h.asked) != 4 {
		t.Fatalf("asked again %d times, want 4", len(h.asked))
	}
	tt.Frame()
	if len(h.asked) != 4 {
		t.Fatalf("asked before it was time: %d", len(h.asked))
	}
}

// Devices without numbers say why.
func TestMagpieTabWithoutNumbers(t *testing.T) {
	for _, sid := range []string{"windows", "old", "away"} {
		u, _, tt := openMagpieTab(t, "en", true, false)
		tx := locales.In("en")
		want := map[string]string{"windows": tx.UsageMagpieStopped(), "old": "Magpie did not answer", "away": tx.UsageHostStatusOffline()}[sid]
		u.HostData.SelectedHosts = map[string]bool{sid: true}
		tt.Frame()
		tt.Frame()
		n := 0
		for _, text := range tt.Texts() {
			if text == want {
				n++
			}
		}
		if n != 2 { // in the list of devices, and instead of the bars
			t.Fatalf("%s: %q is there %d times in %v", sid, want, n, tt.Texts())
		}
		requireSpendTexts(t, tt, nil, []string{"$65.50", "GPT-6.3 Astra"})
	}
}

func TestMagpieTicks(t *testing.T) {
	for _, v := range []struct {
		peak  float64
		whole bool
		want  string
	}{
		{0, true, "[0 1 2]"},
		{1, true, "[0 1 2]"},
		{3, true, "[0 1 2 3]"},
		{72, false, "[0 25 50 75]"},
		{100, false, "[0 25 50 75 100]"},
		{4100, true, "[0 2500 5000]"},
	} {
		if got := fmt.Sprint(magpieTicks(v.peak, v.whole)); got != v.want {
			t.Errorf("ticks to %v: %s, want %s", v.peak, got, v.want)
		}
	}
	for peak := 0.013; peak < 1e9; peak *= 1.37 {
		ticks := magpieTicks(peak, false)
		if top := ticks[len(ticks)-1]; top < peak || top > peak*2 || len(ticks) < 3 || len(ticks) > 5 {
			t.Errorf("ticks to %v: %v", peak, ticks)
		}
	}
}

// Accounts that only a Magpie holds stand in the Limits tab under their own
// name, can be hidden, and never show an email unmasked.
func TestLimitsShowMagpieAccounts(t *testing.T) {
	now := time.Now().UTC()
	at := now.Format(time.RFC3339)
	reset := now.Add(50 * time.Hour).Format(time.RFC3339)
	magpie := func(driver kongproto.ProviderKind, name, account, key string, windows ...kongproto.LimitWindow) kongproto.ProviderAccountLimits {
		return kongproto.ProviderAccountLimits{
			Driver: driver, DriverName: name, AccountName: account, AccountKey: key, CheckedAt: at,
			SourceID: kongproto.SourceMagpie, SourceLabel: "Magpie", Windows: windows,
		}
	}
	goWindow := func(id, label string, kind kongproto.LimitWindowKind, used float64) kongproto.LimitWindow {
		return kongproto.LimitWindow{ID: id, Kind: kind, Label: label, UsedPercent: used, WindowDurationMins: 10080, ResetsAt: reset}
	}
	balance := magpie("deepseek", "DeepSeek", "", "deepseek/5")
	balance.Credits = &kongproto.AccountCredits{Unit: kongproto.SpendUnitUsd, Balance: "12.3"}
	snap := kongproto.LimitsSnapshot{HostID: kit.LocalServerID, Accounts: []kongproto.ProviderAccountLimits{
		{Driver: kongproto.ProviderCodex, AccountKey: "me@example.com", Email: "me@example.com", CheckedAt: at, PlanType: "pro",
			Windows: []kongproto.LimitWindow{{ID: "secondary", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", UsedPercent: 36, WindowDurationMins: 10080, ResetsAt: reset}}},
		magpie(kongproto.ProviderOpenCode, "", "someone@example.com", "opencode-go/2",
			goWindow("go_weekly", "Go · Weekly", kongproto.LimitWindowWeekly, 20), goWindow("go_monthly", "Go · Monthly", kongproto.LimitWindowMonthly, 91)),
		magpie("mistral", "Mistral", "", "mistral/3",
			kongproto.LimitWindow{ID: "month", Kind: kongproto.LimitWindowMonthly, Label: "Monthly", UsedPercent: 11.2, ResetsAt: reset, Spend: &kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "16.88", Limit: "150"}},
			kongproto.LimitWindow{ID: "api_month", Kind: kongproto.LimitWindowMonthly, Label: "API · Monthly", ResetsAt: reset, Spend: &kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "0", Limit: "14.99"}}),
		balance,
	}}
	for _, v := range []struct {
		name, locale  string
		dark, compact bool
	}{
		{"limits-desktop-dark-zh", "zh-Hans", true, false},
		{"limits-desktop-light-en", "en", false, false},
		{"limits-phone-dark-zh", "zh-Hans", true, true},
	} {
		hs := newSpendPanelHarness(t, v.dark, v.compact, v.locale, map[string]kongproto.LimitsSnapshot{kit.LocalServerID: snap})
		tx := locales.In(v.locale)
		requireSpendTexts(t, hs.tt, []string{
			"Mistral", tx.UsageLimitsWindowSpend(), "$16.88", "API · " + tx.UsageLimitsWindowMonthly(),
			"DeepSeek", tx.UsageLimitsBalanceLabel(), "$12.30",
			// The plan stands once at the top instead of in the name of every limit.
			"Go", tx.UsageLimitsWindowMonthly(), tx.UsageLimitsRemaining("9"),
			kongproto.MaskEmail("someone@example.com"),
		}, []string{"someone@example.com", "Go · "})
		writeSpendPanelPNG(t, v.name, hs.tt)
	}

	hs := newSpendPanelHarness(t, false, false, "en", map[string]kongproto.LimitsSnapshot{kit.LocalServerID: snap})
	hs.u.host.UsagePrefs().Metric = "limits"
	var names []string
	for _, prov := range hs.u.usageListedProviders()[len(kongproto.AllProviders):] {
		names = append(names, prov.Name)
	}
	if !slices.Equal(names, []string{"DeepSeek", "Mistral"}) {
		t.Fatalf("filter lists %v after Kong's own", names)
	}
	hs.u.toggleUsageProviderHidden("mistral")
	hs.tt.Frame()
	requireSpendTexts(t, hs.tt, []string{"DeepSeek"}, []string{"Mistral"})
	// The other tabs do not list it, and leave it hidden.
	hs.u.host.UsagePrefs().Metric = "cost"
	hs.u.toggleUsageProviderHidden(kongproto.ProviderGrok)
	hs.u.toggleUsageProviderHidden(kongproto.ProviderGrok)
	if got := hs.u.host.UsagePrefs().HiddenProviders; !slices.Equal(got, []string{"mistral"}) {
		t.Fatalf("hidden = %v", got)
	}
}

// The empty page explains only the providers that are shown.
func TestHiddenProviderLeavesTheEmptyPage(t *testing.T) {
	hs := newSpendPanelHarness(t, false, false, "en", map[string]kongproto.LimitsSnapshot{kit.LocalServerID: {Accounts: []kongproto.ProviderAccountLimits{
		{Driver: kongproto.ProviderAntigravity, AccountKey: "antigravity", UnavailableReason: "authUnavailable"},
	}}})
	hs.u.host.UsagePrefs().Metric = "limits"
	tx := locales.In("en")
	hs.tt.Frame()
	requireSpendTexts(t, hs.tt, []string{tx.UsageLimitsAntigravityAuthUnavailable()}, nil)
	hs.u.toggleUsageProviderHidden(kongproto.ProviderAntigravity)
	hs.tt.Frame()
	requireSpendTexts(t, hs.tt, []string{tx.UsageLimitsEmptyBody()}, []string{tx.UsageLimitsAntigravityAuthUnavailable()})
}

// A finger marks a bar, which shows its numbers, and a button opens its day.
func TestMagpieBarUnderAFinger(t *testing.T) {
	u, _, tt := openMagpieTab(t, "en", true, true)
	tx := locales.In("en")
	plot, ok := tt.AccessByRole(ui.RoleImage, tx.UsageMagpiePerDay(tx.UsageColCost()))
	if !ok {
		t.Fatal("no bars")
	}
	r := plot.Bounds
	tap := func(x float32) {
		tt.FingerDown(x, r.Y+r.H/2)
		tt.Frame()
		tt.FingerUp(x, r.Y+r.H/2)
		tt.Frame()
		tt.Frame()
	}
	tap(r.X + r.W/2) // a day without any requests
	if len(u.Magpie.opened) != 0 || u.Magpie.marked == 0 {
		t.Fatalf("a tap opened %v and marked %d", u.Magpie.opened, u.Magpie.marked)
	}
	requireSpendTexts(t, tt, []string{"$0.00", tx.UsageMagpieOpenDay()}, []string{"$65.50"})
	tap(r.X + r.W - 4)
	requireSpendTexts(t, tt, []string{"$65.50"}, nil)
	clickMagpie(t, tt, tx.UsageMagpieOpenDay())
	if len(u.Magpie.opened) != 1 {
		t.Fatal("the button did not open the day")
	}
}

// Without a Magpie on any device nothing of it is on the page, also when its
// tab was the one left open.
func TestNoMagpieNoTab(t *testing.T) {
	for _, phone := range []bool{false, true} {
		u, h, _ := openMagpieTab(t, "en", true, phone)
		h.hostIDs = []string{"plain"}
		h.prefs.MagpieHosts, h.rpcCalls = nil, nil
		u.ResetForGatewaySwitch()
		p := kit.Colors(true)
		tt := ui.NewTesterWith(func(c *ui.Context) {
			if phone {
				u.RenderPhoneTab(c, &ui.Theme{Dark: true, Accent: p.Accent}, p, kit.UIMetrics{}, 44)
				return
			}
			u.RenderOverlay(c, &ui.Theme{Dark: true, Accent: p.Accent}, p, kit.UIMetrics{})
		}, 1180, 820, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: true})
		tt.Frame()
		tt.Frame()
		tx := locales.In("en")
		requireSpendTexts(t, tt, []string{tx.UsageMetricCost(), tx.UsageMetricLimits(), tx.UsageLimitsEmptyTitle()}, []string{"Magpie"})
		if u.MetricSeg != 2 || !slices.Contains(h.rpcCalls, "plain:usage.limits") {
			t.Fatalf("shows tab %d after asking for %v, want the limits", u.MetricSeg, h.rpcCalls)
		}
		for _, metric := range []string{"cost", "magpie"} { // there is no way to it
			u.selectUsageMetric(metric)
		}
		tt.Frame()
		requireSpendTexts(t, tt, nil, []string{"Magpie"})
		if h.prefs.Metric != "cost" {
			t.Fatalf("opened %q", h.prefs.Metric)
		}
	}
}

// The tab comes with the first device that has a Magpie, and goes with the
// last one, or while the page shows only devices without one.
func TestMagpieTabFollowsTheDevices(t *testing.T) {
	u, h, tt := openMagpieTab(t, "en", false, false)
	want := func(when string, tab bool, hosts ...string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		if got := slices.Contains(tt.Texts(), "Magpie"); got != tab {
			t.Fatalf("%s: tab shown = %v", when, got)
		}
		if hosts != nil && !slices.Equal(h.prefs.MagpieHosts, hosts) {
			t.Fatalf("%s: remembers %v, want %v", when, h.prefs.MagpieHosts, hosts)
		}
	}
	want("on the tab", true, "away", kit.LocalServerID, "studio", "windows", "old")
	u.selectUsageMetric("cost")
	want("on another tab", true)
	u.HostData.SelectedHosts = map[string]bool{"plain": true}
	want("only a device without one", false)
	u.HostData.SelectedHosts = nil

	// Only Studio is left, and lists no devices to choose from.
	h.hostIDs = []string{"plain", "studio"}
	u.selectUsageMetric("magpie")
	want("one device has one", true)
	requireSpendTexts(t, tt, []string{"$32.75"}, []string{"Plain PC", locales.In("en").UsageMagpieDevices()})

	// It loses its Magpie while the page shows it.
	answer := h.rpcHandler
	h.rpcCalls = nil
	h.rpcHandler = func(ctx context.Context, hostID, method string, params, out any) error {
		return answer(ctx, "plain", method, params, out)
	}
	u.refreshUsageActive()
	want("the last one is gone", false, "away", kit.LocalServerID, "windows", "old")
	if !slices.Contains(h.rpcCalls, "studio:usage.limits") {
		t.Fatalf("the limits in its place were not loaded: %v", h.rpcCalls)
	}

	// A device that connects later brings the tab back.
	h.hostIDs = []string{"plain", "studio", "new"}
	h.hostReady["new"] = true
	h.rpcHandler = func(ctx context.Context, hostID, method string, params, out any) error {
		if hostID == "new" {
			hostID = "studio"
		}
		return answer(ctx, hostID, method, params, out)
	}
	want("another device connects", true)
}

// openMagpieAddresses shows the page with the dialog open. The Plain PC finds a
// Magpie once it is told to look at "studio:4000" with the right key.
func openMagpieAddresses(t *testing.T, locale string, dark, phone bool) (*Controller, *magpieTestHost, *ui.Tester) {
	t.Helper()
	u, h, tt := openMagpieTab(t, locale, dark, phone)
	answer := h.rpcHandler
	h.set = make(map[string]kongproto.UsageSettingsPatch)
	h.rpcHandler = func(ctx context.Context, hostID, method string, params, out any) error {
		switch method {
		case "usage.settings.update":
			h.set[hostID] = params.(kongproto.UsageSettingsPatch)
			// Every device hears of it before the answer is there, and asks again.
			h.silent = true
			u.ApplySettingsEvent(hostID, kongproto.UsageSettings{MagpieEndpoint: *h.set[hostID].MagpieEndpoint})
			h.silent = false
			if !u.magpieSettable(hostID) {
				t.Error("the fields fold up while the address is saved")
			}
			return nil
		case "usage.magpie":
			set, ok := h.set[hostID]
			if !ok || *set.MagpieEndpoint == "" {
				return answer(ctx, hostID, method, params, out)
			}
			usage := out.(*kongproto.MagpieUsage)
			usage.State = kongproto.MagpieStopped
			if *set.MagpieEndpoint == "http://studio:4000" {
				usage.State = kongproto.MagpieLocked
				if set.MagpieKey != nil && *set.MagpieKey == "gk-1" {
					*usage = magpieFixture(params.(kongproto.MagpieUsageInput), 500)
				}
			}
			usage.Endpoint, usage.Chosen, usage.HasKey = *set.MagpieEndpoint, true, set.MagpieKey != nil
		}
		return nil
	}
	u.openMagpieAddress("")
	tt.Frame()
	tt.Frame()
	return u, h, tt
}

func typeMagpie(t *testing.T, tt *ui.Tester, field, text string) {
	t.Helper()
	in, ok := tt.AccessByRole(ui.RoleTextField, field)
	if !ok {
		t.Fatalf("no field %q", field)
	}
	tt.ClickAt(in.Bounds.X+20, in.Bounds.Y+in.Bounds.H/2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(text)
	tt.Frame()
}

// A Magpie that Kong does not find by itself is shown after its address, and
// the key it asks for, were entered.
func TestMagpieAddress(t *testing.T) {
	for _, v := range []struct {
		name, locale string
		dark, phone  bool
	}{
		{"magpie-address-dark-zh", "zh-Hans", true, false},
		{"magpie-address-light-en", "en", false, false},
		{"magpie-address-phone-dark-zh", "zh-Hans", true, true},
		{"magpie-address-phone-light-en", "en", false, true},
	} {
		t.Run(v.name, func(t *testing.T) {
			u, h, tt := openMagpieAddresses(t, v.locale, v.dark, v.phone)
			tx := locales.In(v.locale)
			requireSpendTexts(t, tt, []string{tx.UsageMagpieAddressHint(), "Plain PC", tx.UsageMagpieNotFound()}, []string{tx.UsageMagpieKey()})
			writeSpendPanelPNG(t, v.name, tt)
			clickMagpie(t, tt, "Plain PC "+tx.UsageMagpieNotFound())
			requireSpendTexts(t, tt, []string{tx.UsageMagpieAddressField(), tx.UsageMagpieKey()}, []string{tx.UsageMagpieAutomatic()})

			typeMagpie(t, tt, tx.UsageMagpieAddressField(), "ftp://studio")
			clickMagpie(t, tt, tx.UsagePriceSave())
			requireSpendTexts(t, tt, []string{tx.UsageMagpieAddressWrong("http://127.0.0.1:3425")}, nil)
			if len(h.set) != 0 {
				t.Fatalf("a wrong address was saved: %v", h.set)
			}
			typeMagpie(t, tt, tx.UsageMagpieAddressField(), "studio")
			clickMagpie(t, tt, tx.UsagePriceSave())
			requireSpendTexts(t, tt, []string{tx.UsageMagpieSilent("studio:3425"), tx.UsageMagpieAutomatic()}, nil)
			typeMagpie(t, tt, tx.UsageMagpieAddressField(), "studio:4000")
			tt.Key(0, ui.KeyEnter)
			tt.Frame()
			tt.Frame()
			requireSpendTexts(t, tt, []string{tx.UsageMagpieNeedsKey()}, nil)
			writeSpendPanelPNG(t, v.name+"-key", tt)
			if got := h.set["plain"]; *got.MagpieEndpoint != "http://studio:4000" || got.MagpieKey != nil {
				t.Fatalf("saved %+v", got)
			}

			// Once it is there, the page shows it with the others.
			u.HostData.SelectedHosts = map[string]bool{"studio": true}
			u.selectUsageMetric("limits")
			typeMagpie(t, tt, tx.UsageMagpieKey(), "gk-1")
			clickMagpie(t, tt, tx.UsagePriceSave())
			if u.Magpie.address.open || u.metric() != "magpie" {
				t.Fatalf("dialog %+v, tab %q", u.Magpie.address, u.metric())
			}
			requireSpendTexts(t, tt, []string{"Plain PC", "1,300"}, []string{tx.UsageMagpieAddressHint()})

			// And it can be left to Kong again, which forgets the key too.
			u.openMagpieAddress("plain")
			tt.Frame()
			tt.Frame()
			requireSpendTexts(t, tt, []string{tx.UsageMagpieRunning("0.1.7105") + " · studio:4000"}, nil)
			clickMagpie(t, tt, tx.UsageMagpieAutomatic())
			if got := h.set["plain"]; *got.MagpieEndpoint != "" || got.MagpieKey == nil || *got.MagpieKey != "" {
				t.Fatalf("saved %+v", got)
			}
			requireSpendTexts(t, tt, []string{tx.UsageMagpieNotFound()}, []string{tx.UsageMagpieAutomatic()})
			if slices.Contains(h.prefs.MagpieHosts, "plain") {
				t.Fatal("a device without a Magpie stays in the tab")
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if u.Magpie.address.open || !u.IsVisible() {
				t.Fatal("Escape closes the dialog and nothing else")
			}
		})
	}
}

// The way to the dialog is always there, also without a Magpie. With one
// device its fields are there at once.
func TestMagpieAddressWithOneDevice(t *testing.T) {
	u, h, tt := openMagpieTab(t, "en", false, false)
	tx := locales.In("en")
	h.hostIDs = []string{"plain"}
	h.prefs.MagpieHosts = nil
	tt.Frame()
	if slices.Contains(tt.Texts(), "Magpie") {
		t.Fatalf("there is a tab for no Magpie: %v", tt.Texts())
	}
	clickMagpie(t, tt, tx.UsageAllHosts())
	clickMagpie(t, tt, tx.UsageMagpieAddress())
	if u.Magpie.address.host != "plain" {
		t.Fatalf("dialog %+v", u.Magpie.address)
	}
	requireSpendTexts(t, tt, []string{tx.UsageMagpieAddressField(), tx.UsageMagpieKey(), tx.UsageMagpieNotFound()}, nil)
	writeSpendPanelPNG(t, "magpie-address-one-light-en", tt)
}

// What a device said before its address changed is not shown any more, whoever
// changed it, and a late answer from there neither.
func TestMagpieAddressChangedElsewhere(t *testing.T) {
	u, h, tt := openMagpieTab(t, "en", false, false)
	late := u.Magpie.gen
	question := u.magpieQuestion()
	h.asked = nil
	u.ApplySettingsEvent("studio", kongproto.UsageSettings{})
	if len(h.asked) != 0 {
		t.Fatal("asked again although nothing changed")
	}
	h.hostReady["studio"] = false // it answers no more
	u.ApplySettingsEvent("studio", kongproto.UsageSettings{MagpieEndpoint: "http://mini:3425"})
	u.keepMagpieAnswer(late, magpieAsk{question, "studio"}, magpieFixture(question, 800), nil)
	tt.Frame()
	tt.Frame()
	requireSpendTexts(t, tt, []string{"1,200"}, []string{"2,000"})
}
