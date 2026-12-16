package settings

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// fakeBotsHost answers bot calls on this computer from fixed data.
type fakeBotsHost struct {
	connected bool
	list      agentproto.BotListResult
	usage     agentproto.BotUsageResult
	calls     []string
}

func (h *fakeBotsHost) NormalizeServerID(string) string            { return kit.LocalServerID }
func (h *fakeBotsHost) QualifyServerEntityID(_, raw string) string { return raw }
func (h *fakeBotsHost) HasControlBackendFor(string) bool           { return h.connected }
func (h *fakeBotsHost) ServerIDs() []string {
	if !h.connected {
		return nil
	}
	return []string{kit.LocalServerID}
}
func (h *fakeBotsHost) ServerLabel(sid string) string { return sid }
func (h *fakeBotsHost) RunAgentRPC(fn func())         { fn() }
func (h *fakeBotsHost) PostUIUpdate(fn func())        { fn() }
func (h *fakeBotsHost) InvalidateAllWindows()         {}
func (h *fakeBotsHost) CallServerNode(_ context.Context, _, method string, params, out any) error {
	if method != "agent.bots.list" {
		raw, _ := json.Marshal(params)
		h.calls = append(h.calls, strings.TrimPrefix(method, "agent.bots.")+" "+string(raw))
	}
	switch in := params.(type) {
	case agentproto.BotSettingsInput:
		h.list.TimeZoneSetting, h.list.TimeZone = *in.TimeZone, *in.TimeZone
	}
	if in, ok := params.(agentproto.BotReviewSettings); ok {
		h.list.Review = in
		*out.(*agentproto.BotReviewSettings) = in
	}
	switch out := out.(type) {
	case *agentproto.BotListResult:
		*out = h.list
	case *agentproto.BotUsageResult:
		*out = h.usage
	}
	return nil
}

// withBots connects host to a computer that has bots.
func withBots(host *fakeHost, bots ...agentproto.BotView) *fakeBotsHost {
	bh := &fakeBotsHost{connected: true, list: agentproto.BotListResult{Bots: bots, TimeZone: "Asia/Shanghai"}}
	host.bots = agentchat.NewBotsController(bh)
	return bh
}

func testBotView(id, name string, primary bool) agentproto.BotView {
	return agentproto.BotView{Bot: agentproto.Bot{ID: id, Name: name, Primary: primary, Avatar: agentproto.BotAvatarFor(uint64(len(name)))}}
}

func saveSettingsShot(tt *ui.Tester, name string) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	tt.Advance(time.Second)
	if f, err := os.Create(filepath.Join(dir, name)); err == nil {
		_ = png.Encode(f, tt.Image())
		_ = f.Close()
	}
}

func newBotsSettingsTester(host *fakeHost, s *Controller) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		_, p, _ := host.ApplyTheme(c)
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		s.RenderBody(c, p, card)
		s.renderOverlays(c, p)
	}, 920, 900)
}

// TestImportMemorySendsTheAnswerToThePrimaryBot walks Import memory: copy the
// prompt, paste another assistant's answer, and add it, which sends it to the
// primary bot's chat as the user's message and leaves Settings.
func TestImportMemorySendsTheAnswerToThePrimaryBot(t *testing.T) {
	host := newFakeHost()
	withBots(host, testBotView("b1", "Assistant", true))
	s := New(host)
	s.Window.InWindowOpen = true
	s.Navigate(CategoryIndex("bots"))
	tt := newBotsSettingsTester(host, s)
	tt.Frame()
	tx := locales.In("en")
	if !tt.HasText(tx.BotsImportMemoryTitle()) || !tt.HasText(tx.BotsImportMemoryDesc()) {
		t.Fatalf("Bots page misses Import memory, texts=%v", tt.Texts())
	}
	if err := tt.Click(tx.BotsImportMemoryStart()); err != nil {
		t.Fatalf("click Start import: %v", err)
	}
	tt.Frame()
	if !s.Bots.ImportOpen || !tt.HasText(tx.BotsImportMemoryStepCopy()) || !tt.HasText(tx.BotsImportMemoryFootnote("Assistant")) {
		t.Fatalf("import dialog did not open, texts=%v", tt.Texts())
	}
	if err := tt.Click(tx.BotsImportMemoryCopy()); err != nil {
		t.Fatalf("click Copy: %v", err)
	}
	tt.Frame()
	if tt.Clipboard() != tx.BotsImportMemoryPrompt() || !tt.HasText(tx.BotsImportMemoryCopied()) {
		t.Fatalf("clipboard = %q, want the prompt and a Copied label", tt.Clipboard())
	}
	// Nothing to add until the answer is pasted.
	_ = tt.Click(tx.BotsImportMemoryAdd())
	tt.Frame()
	if len(host.sentToPrimary) != 0 || !s.Bots.ImportOpen {
		t.Fatalf("an empty answer must not be sent: %v", host.sentToPrimary)
	}
	box, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsImportMemoryStepPaste())
	if !ok || box.Placeholder != tx.BotsImportMemoryPlaceholder() {
		t.Fatalf("answer box = %+v, %v", box, ok)
	}
	tt.ClickAt(box.Bounds.X+box.Bounds.W/2, box.Bounds.Y+box.Bounds.H/2)
	tt.Type("Name: Sam. Lives in Shanghai.")
	tt.Frame()
	if err := tt.Click(tx.BotsImportMemoryAdd()); err != nil {
		t.Fatalf("click Add to memory: %v", err)
	}
	tt.Frame()
	want := tx.BotsImportMemoryMessage("Name: Sam. Lives in Shanghai.")
	if len(host.sentToPrimary) != 1 || host.sentToPrimary[0] != want {
		t.Fatalf("sent = %q, want %q", host.sentToPrimary, want)
	}
	if s.Bots.ImportOpen || s.Window.InWindowOpen {
		t.Fatal("adding should close the dialog and leave Settings for the chat")
	}
}

// TestImportMemoryWithoutAPrimaryBotOffersSetup checks that the row explains
// that imported memory needs a primary bot and starts creating one.
func TestImportMemoryWithoutAPrimaryBotOffersSetup(t *testing.T) {
	host := newFakeHost()
	withBots(host, testBotView("b2", "Reviewer", false))
	s := New(host)
	s.Window.InWindowOpen = true
	s.Navigate(CategoryIndex("bots"))
	tt := newBotsSettingsTester(host, s)
	tt.Frame()
	tx := locales.In("en")
	if !tt.HasText(tx.BotsImportMemoryNeedsAssistant()) || tt.HasText(tx.BotsImportMemoryStart()) {
		t.Fatalf("row should explain that a primary bot is needed, texts=%v", tt.Texts())
	}
	if err := tt.Click(tx.BotsImportMemorySetUp()); err != nil {
		t.Fatalf("click Create primary Bot: %v", err)
	}
	tt.Frame()
	if host.introOpened != 1 || s.Window.InWindowOpen {
		t.Fatalf("intro opened %d times, settings open %v", host.introOpened, s.Window.InWindowOpen)
	}
}

func TestBotsTimeZoneSetting(t *testing.T) {
	host := newFakeHost()
	bh := withBots(host, testBotView("b1", "Assistant", true))
	s := New(host)
	s.Navigate(CategoryIndex("bots"))
	tt := newBotsSettingsTester(host, s)
	tt.Frame()
	tx := locales.In("en")
	if !tt.HasText(tx.BotsTimeZoneAuto("Asia/Shanghai")) {
		t.Fatalf("the zone should follow the computer at first, texts=%v", tt.Texts())
	}
	if err := tt.Click(tx.BotsTimeZoneAuto("Asia/Shanghai")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	saveSettingsShot(tt, "settings-bots-timezone.png")
	var tokyo string
	for _, opt := range botTimeZoneOptions(tx, "", "Asia/Shanghai", tt.Now()) {
		if opt.Value == "Asia/Tokyo" {
			tokyo = opt.Label
		}
	}
	if tokyo != "Asia/Tokyo (UTC+09:00)" {
		t.Fatalf("Tokyo is listed as %q", tokyo)
	}
	host.Bots().SetTimeZoneAsync("Asia/Tokyo", nil)
	if setting, zone := host.Bots().TimeZone(); setting != "Asia/Tokyo" || zone != "Asia/Tokyo" {
		t.Fatalf("zone = %q, %q; calls=%q", setting, zone, bh.calls)
	}
	// A zone set elsewhere that the list does not have is still shown.
	if opts := botTimeZoneOptions(tx, "Asia/Kathmandu", "Asia/Kathmandu", tt.Now()); opts[1].Value != "Asia/Kathmandu" {
		t.Fatalf("the chosen zone is missing: %+v", opts[:2])
	}
	for _, name := range botTimeZones {
		if !slices.ContainsFunc(botTimeZoneOptions(tx, "", "UTC", tt.Now()), func(o kit.SelectOption) bool {
			return o.Value == name && strings.Contains(o.Label, "(UTC")
		}) {
			t.Errorf("zone %s does not load", name)
		}
	}
}

func TestBotsUsageChart(t *testing.T) {
	host := newFakeHost()
	bh := withBots(host, testBotView("b1", "Assistant", true), testBotView("b2", "Reviewer", false))
	bh.usage = agentproto.BotUsageResult{
		Days: []string{"2026-12-09", "2026-12-10", "2026-12-11", "2026-12-12", "2026-12-13", "2026-12-14", "2026-12-15"},
		Rows: []agentproto.BotUsageRow{
			{Day: "2026-12-10", BotID: "b1", Source: agentproto.BotUsageChat, Tokens: 120_000},
			{Day: "2026-12-12", BotID: "b1", Source: agentproto.BotUsageCheckIn, Tokens: 40_000},
			{Day: "2026-12-13", BotID: "b2", Source: agentproto.BotUsageRoutine, Tokens: 300_000},
			{Day: "2026-12-14", BotID: "b1", Source: agentproto.BotUsageWork, Tokens: 90_000},
			{Day: "2026-12-14", BotID: "b2", Source: agentproto.BotUsageRoutine, Tokens: 210_000},
			{Day: "2026-12-15", BotID: "gone", Source: agentproto.BotUsageChat, Tokens: 30_000},
		},
	}
	s := New(host)
	s.Navigate(CategoryIndex("bots"))
	tt := newBotsSettingsTester(host, s)
	tt.Frame()
	tt.Frame()
	tx := locales.In("en")
	inOrder := func(names ...string) {
		t.Helper()
		var y float32
		for _, name := range names {
			r, ok := tt.Find(name)
			if !ok || r.Y <= y {
				t.Fatalf("%q is missing or out of order, texts=%v", name, tt.Texts())
			}
			y = r.Y
		}
	}
	inOrder("12-09", "Reviewer", "Assistant", tx.BotsUsageDeleted())
	if !tt.HasText(tx.BotsUsageTokens("510k")) {
		t.Fatalf("Reviewer's total is missing, texts=%v", tt.Texts())
	}
	saveSettingsShot(tt, "settings-bots-usage.png")

	if err := tt.Click(tx.BotsUsageBySource()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	inOrder(tx.BotsUsageSource(agentproto.BotUsageChat), tx.BotsUsageSource(agentproto.BotUsageRoutine),
		tx.BotsUsageSource(agentproto.BotUsageCheckIn), tx.BotsUsageSource(agentproto.BotUsageWork))
	tt.SetDark(true)
	tt.Frame()
	saveSettingsShot(tt, "settings-bots-usage-dark.png")

	if err := tt.Click(tx.BotsUsageDays(30)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !slices.Equal(bh.calls, []string{`usage {"days":7}`, `usage {"days":30}`}) {
		t.Fatalf("usage should be asked for once per range: %q", bh.calls)
	}

	bh.usage.Rows = nil
	s.Bots.Usage = botsUsageState{}
	tt.Frame()
	tt.Frame()
	if !tt.HasText(tx.BotsUsageEmpty()) {
		t.Fatalf("no usage should say so, texts=%v", tt.Texts())
	}
}

// TestCustomRules walks Auto-review on the Bots page: switch it on, which shows
// the rules, add one, change it, delete it, and switch the whole thing off,
// which hides the rules and keeps them.
func TestCustomRules(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		host := newFakeHost()
		host.prefs.Interface.Language = lang
		bh := withBots(host, testBotView("b1", "Assistant", true))
		bh.list.Review = agentproto.BotReviewSettings{UpdatedAtMs: 5, Rules: []agentproto.BotReviewRule{
			{ID: "r1", Text: "send any email outside the company", Action: agentproto.BotReviewAskFirst},
			{ID: "r2", Text: "run `git status` and the tests in ~/reports, whatever the branch is called, and read the log files they leave behind", Action: agentproto.BotReviewAllow},
		}}
		s := New(host)
		s.Window.InWindowOpen = true
		s.Navigate(CategoryIndex("bots"))
		tx := locales.In(lang)
		tt := newBotsSettingsTester(host, s)
		tt.Frame()
		click := func(label string) {
			t.Helper()
			if err := tt.Click(label); err != nil {
				t.Fatalf("click %s: %v", label, err)
			}
			tt.Frame()
		}
		rules := func() string {
			var out []string
			for _, r := range bh.list.Review.Rules {
				out = append(out, r.Action+":"+r.Text)
			}
			return strings.Join(out, " | ")
		}
		if bh.list.Review.On || tt.HasText(tx.BotsReviewRulesNote()) || !tt.HasText(tx.BotsReviewOffDesc()) {
			t.Fatalf("bots act without asking until the user wants a check: texts=%v", tt.Texts())
		}
		click(tx.BotsReview())
		if !bh.list.Review.On || !tt.HasText(tx.BotsReviewRulesNote()) {
			t.Fatalf("switched on: %+v, texts=%v", bh.list.Review, tt.Texts())
		}
		saveSettingsShot(tt, "bots-review-rules-"+lang+".png")
		tt.SetSize(390, 1000)
		tt.SetDark(true)
		tt.Frame()
		saveSettingsShot(tt, "bots-review-rules-"+lang+"-phone-dark.png")
		tt.SetSize(920, 900)
		tt.SetDark(false)
		tt.Frame()

		// Nothing to add until an action is described.
		_ = tt.Click(tx.BotsReviewRuleAdd())
		if len(bh.list.Review.Rules) != 2 {
			t.Fatalf("an empty rule was saved: %v", bh.calls)
		}
		box, ok := tt.AccessByRole(ui.RoleTextField, tx.BotsReviewRuleWhen())
		if !ok || box.Placeholder != tx.BotsReviewRuleHint() {
			t.Fatalf("rule box = %+v, %v", box, ok)
		}
		tt.ClickAt(box.Bounds.X+box.Bounds.W/2, box.Bounds.Y+box.Bounds.H/2)
		tt.Type("post in the team channel")
		tt.Frame()
		click(tx.BotsReviewAllowRule())
		click(tx.BotsReviewRuleAdd())
		if got := bh.list.Review.Rules; len(got) != 3 || got[2].Text != "post in the team channel" || got[2].Action != agentproto.BotReviewAllow || got[2].ID == "" {
			t.Fatalf("rules = %s", rules())
		}
		if s.Bots.Review.Add.Text != "" {
			t.Fatal("the form keeps the rule it added")
		}

		// The card's Edit rule opens the rule it names.
		s.OpenBotReview("r1")
		tt.Frame()
		tt.Type(" or chat")
		tt.Frame()
		saveSettingsShot(tt, "bots-review-edit-"+lang+".png")
		click(tx.BotsReviewRuleSave())
		if got := bh.list.Review.Rules[0]; got.ID != "r1" || got.Text != "send any email outside the company or chat" || got.Action != agentproto.BotReviewAskFirst {
			t.Fatalf("rules = %s", rules())
		}
		click(tx.BotsReviewRuleEdit())
		click(tx.BotsReviewRuleCancel())
		click(tx.BotsReviewRuleDelete())
		if got := bh.list.Review.Rules; len(got) != 2 || got[0].ID != "r2" {
			t.Fatalf("rules = %s", rules())
		}

		click(tx.BotsReview())
		if got := bh.list.Review; got.On || len(got.Rules) != 2 || tt.HasText(tx.BotsReviewRulesNote()) || !tt.HasText(tx.BotsReviewOffDesc()) {
			t.Fatalf("switched off: %+v, texts=%v", got, tt.Texts())
		}
		saveSettingsShot(tt, "bots-review-off-"+lang+".png")
	}
}
