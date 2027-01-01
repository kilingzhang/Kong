package usage

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func spendBool(value bool) *bool { return &value }

// spendAccount is an account whose only window is the monthly spend cap, the
// shape a provider without plan windows reports. extra adds its plan windows.
func spendAccount(email string, cap kongproto.SpendCap, remaining int, extra ...kongproto.LimitWindow) kongproto.ProviderAccountLimits {
	now := time.Now().UTC()
	reset := now.Add(12 * 24 * time.Hour).Format(time.RFC3339)
	label := "Monthly credit limit"
	if cap.Unit == kongproto.SpendUnitUsd {
		label = "Monthly spend limit"
	}
	windows := append(slices.Clone(extra), kongproto.LimitWindow{
		ID:          "individual",
		Kind:        kongproto.LimitWindowMonthly,
		Label:       label,
		UsedPercent: float64(100 - remaining),
		ResetsAt:    reset,
		Spend:       &cap,
	})
	return kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderCodex,
		AccountKey: email,
		Email:      email,
		PlanType:   "pro",
		CheckedAt:  now.Format(time.RFC3339),
		Windows:    windows,
	}
}

type spendPanelHarness struct {
	u  *Controller
	tt *ui.Tester
}

func newSpendPanelHarness(t *testing.T, dark, compact bool, locale string, accounts map[string]kongproto.LimitsSnapshot) spendPanelHarness {
	t.Helper()
	h := newFakeHost()
	var host Host = h
	if locale != "" && locale != "en" {
		host = &localeFakeHost{fakeHost: h, locale: locale}
	}
	width, height := 1180, 780
	if compact {
		width, height = 390, 844
		h.viewport = kit.ViewportProfile{
			WindowW: float32(width), UsableW: float32(width), WindowH: float32(height), UsableH: float32(height),
		}
	}
	u := New(host)
	for serverID, snap := range accounts {
		u.Limits[serverID] = snap
	}
	tx := locales.In(locale)
	p := kit.Colors(dark)
	th := &ui.Theme{Dark: dark, Accent: p.Accent}
	tt := ui.NewTesterWith(func() {
		kit.InLook(nil, func() {
			ui.Current().Root().Style(s.Background(p.Canvas))
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(24, 24)).Children(page{Controller: u, t: th, p: p, tx: tx, compact: compact}.limits)
			})
		})
	}, float32(width), float32(height), ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: dark})
	tt.Frame()
	return spendPanelHarness{u: u, tt: tt}
}

type localeFakeHost struct {
	*fakeHost
	locale string
}

func (l *localeFakeHost) Tx() locales.Messages { return locales.In(l.locale) }

func writeSpendPanelPNG(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func requireSpendTexts(t *testing.T, tt *ui.Tester, wantExact, notWant []string) {
	t.Helper()
	texts := tt.Texts()
	for _, want := range wantExact {
		if !slices.Contains(texts, want) {
			t.Fatalf("missing text %q in %v", want, texts)
		}
	}
	for _, ban := range notWant {
		for _, text := range texts {
			if strings.Contains(text, ban) {
				t.Fatalf("unexpected text %q in %v", text, texts)
			}
		}
	}
}

// A monthly spend cap leads with money. The four shapes are the ones the
// app-server contract documents: a capped account, one without a cap, and a
// rounded zero percent that the server does and does not call reached.
func TestSpendCapPanelShowsAmountAndCapVerdict(t *testing.T) {
	planWindows := []kongproto.LimitWindow{
		{ID: "primary", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: 42, WindowDurationMins: 300},
		{ID: "secondary", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", UsedPercent: 5, WindowDurationMins: 10080},
	}
	for _, tc := range []struct {
		name      string
		cap       kongproto.SpendCap
		remaining int
		extra     []kongproto.LimitWindow
		want      []string
		notWant   []string
	}{
		{
			name: "capped",
			cap: kongproto.SpendCap{
				Unit: kongproto.SpendUnitUsd, Limit: "20.00", Used: "12.00", Reached: spendBool(false),
			},
			remaining: 40,
			extra:     planWindows,
			want:      []string{"Monthly spend limit", "$12.00", "of $20.00", "40% left"},
			notWant:   []string{"Limit reached", "Unlimited", "100% left"},
		},
		{
			name: "near cap is not reported as reached",
			cap: kongproto.SpendCap{
				Unit: kongproto.SpendUnitUsd, Limit: "12.35", Used: "12.3456789", Reached: spendBool(false),
			},
			remaining: 0,
			want:      []string{"$12.34", "of $12.35", "0% left"},
			notWant:   []string{"Limit reached"},
		},
		{
			// A server that predates the unit field reports credits.
			name: "credits name their unit",
			cap: kongproto.SpendCap{
				Limit: "25000", Used: "8000", Reached: spendBool(false),
			},
			remaining: 68,
			want:      []string{"Monthly credit limit", "8,000", "credits of 25,000", "68% left"},
			notWant:   []string{"$"},
		},
		{
			name: "zero cap is reached",
			cap: kongproto.SpendCap{
				Unit: kongproto.SpendUnitUsd, Limit: "0.00", Used: "12.3456789", Reached: spendBool(true),
			},
			remaining: 0,
			want:      []string{"$12.34", "of $0.00", "0% left", "Limit reached"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, dark := range []bool{false, true} {
				acct := spendAccount("dev@example.com", tc.cap, tc.remaining, tc.extra...)
				hs := newSpendPanelHarness(t, dark, false, "en", map[string]kongproto.LimitsSnapshot{
					kit.LocalServerID: {HostID: kit.LocalServerID, Accounts: []kongproto.ProviderAccountLimits{acct}},
				})
				requireSpendTexts(t, hs.tt, tc.want, tc.notWant)
				theme := "light"
				if dark {
					theme = "dark"
				}
				writeSpendPanelPNG(t, "spend-desktop-"+theme+"-"+strings.ReplaceAll(tc.name, " ", "-"), hs.tt)
			}
		})
	}
}

// An account without a cap has no percentage, bar or pace: its line says what
// was spent, and opens the account details.
func TestUnlimitedSpendHasNoBar(t *testing.T) {
	acct := spendAccount("dev@example.com", kongproto.SpendCap{
		Unit: kongproto.SpendUnitUsd, Limit: "unlimited", Used: "12.3456789", Unlimited: true, Reached: spendBool(false),
	}, 100)
	hs := newSpendPanelHarness(t, true, false, "en", map[string]kongproto.LimitsSnapshot{
		kit.LocalServerID: {HostID: kit.LocalServerID, Accounts: []kongproto.ProviderAccountLimits{acct}},
	})
	masked := kongproto.MaskEmail("dev@example.com")
	requireSpendTexts(t, hs.tt,
		[]string{"Monthly spend limit", "$12.34", "spent", "Unlimited", masked},
		[]string{"%"},
	)
	if hs.u.LimitPopoverOpen {
		t.Fatalf("popover opened before the line was clicked")
	}
	writeSpendPanelPNG(t, "spend-desktop-dark-unlimited", hs.tt)

	if err := hs.tt.Click("Monthly spend limit $12.34"); err != nil {
		t.Fatalf("click the line: %v", err)
	}
	hs.tt.Frame()
	if !hs.u.LimitPopoverOpen {
		t.Fatalf("the line did not open the details popover")
	}
	requireSpendTexts(t, hs.tt, []string{"Spent", "Limit"}, []string{"100% left"})
	writeSpendPanelPNG(t, "spend-desktop-dark-unlimited-popover", hs.tt)
}

// Every account has its own card, and the details of a limit say what all
// accounts with it have spent together. A cap that only some of them have is
// not a cap for all, so the total is shown as spent.
func TestLimitDetailsSumTheAccounts(t *testing.T) {
	peer := spendAccount("game@example.com", kongproto.SpendCap{
		Unit: kongproto.SpendUnitUsd, Limit: "unlimited", Used: "1", Unlimited: true, Reached: spendBool(false),
	}, 100)
	local := spendAccount("dev@example.com", kongproto.SpendCap{
		Unit: kongproto.SpendUnitUsd, Limit: "unlimited", Used: "12.3456789", Unlimited: true, Reached: spendBool(false),
	}, 100)
	hs := newSpendPanelHarness(t, false, false, "en", map[string]kongproto.LimitsSnapshot{
		kit.LocalServerID: {HostID: kit.LocalServerID, Accounts: []kongproto.ProviderAccountLimits{local}},
	})
	hs.u.Limits["peer"] = kongproto.LimitsSnapshot{HostID: "peer", Accounts: []kongproto.ProviderAccountLimits{peer}}
	hs.u.host.(*fakeHost).hostIDs = []string{kit.LocalServerID, "peer"}
	hs.u.host.(*fakeHost).hostReady["peer"] = true
	hs.u.host.(*fakeHost).serverLabels["peer"] = "Game"
	hs.tt.Frame()
	requireSpendTexts(t, hs.tt,
		[]string{"spent", "Unlimited", kongproto.MaskEmail("dev@example.com"), "$12.34", kongproto.MaskEmail("game@example.com"), "$1.00"},
		[]string{"%", "$13.34"},
	)
	if err := hs.tt.Click("Monthly spend limit $1.00"); err != nil {
		t.Fatal(err)
	}
	hs.tt.Frame()
	together := false
	for _, text := range hs.tt.Texts() {
		together = together || strings.Contains(text, "$13.34")
	}
	if !together {
		t.Fatalf("the details do not add up the accounts: %v", hs.tt.Texts())
	}
	requireSpendTexts(t, hs.tt, []string{"2 accounts together", "Game"}, []string{"%"})
	writeSpendPanelPNG(t, "spend-desktop-light-unlimited-pooled", hs.tt)
}

// On a phone the line keeps the amount and leaves the percentage to its bar
// and the details. The words around the amount come from the message catalog,
// so a language that puts them after the amount keeps its word order.
func TestSpendPanelOnPhoneInChinese(t *testing.T) {
	acct := spendAccount("dev@example.com", kongproto.SpendCap{
		Unit: kongproto.SpendUnitUsd, Limit: "20.00", Used: "12.00", Reached: spendBool(false),
	}, 40)
	hs := newSpendPanelHarness(t, true, true, "zh-Hans", map[string]kongproto.LimitsSnapshot{
		kit.LocalServerID: {HostID: kit.LocalServerID, Accounts: []kongproto.ProviderAccountLimits{acct}},
	})
	requireSpendTexts(t, hs.tt,
		[]string{"月度消费上限", "$12.00", "/ 上限 $20.00"},
		[]string{"Monthly"},
	)
	if err := hs.tt.Click("月度消费上限 $12.00"); err != nil {
		t.Fatal(err)
	}
	hs.tt.Frame()
	requireSpendTexts(t, hs.tt, []string{"剩余 40%"}, nil)
	writeSpendPanelPNG(t, "spend-phone-dark-zh-capped", hs.tt)
}
