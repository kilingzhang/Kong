package translation

import (
	"context"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// screen shows a part of the translation in a window.
type screen struct {
	*ui.Tester
	t      *testing.T
	window *ui.Context
}

func show(t *testing.T, w, h float32, view func(p kit.Palette)) *screen {
	t.Helper()
	x := &screen{t: t}
	x.Tester = ui.NewTester(func() {
		x.window = ui.Current()
		kit.InLook(func() { kit.SetMotionContext(kit.MotionOff) }, func() { view(kit.Colors(kit.IsDark())) })
	}, w, h)
	t.Cleanup(x.Close)
	x.settle()
	return x
}

func (x *screen) settle() {
	x.Frame()
	x.Advance(time.Second)
}

func (x *screen) set(change func()) {
	x.window.Do(func() {
		change()
		live.Changed()
	})
	x.settle()
}

// press clicks what assistive technology calls name.
func (x *screen) press(role ui.AccessRole, name string) {
	x.t.Helper()
	at, ok := x.AccessByRole(role, name)
	if !ok {
		x.t.Fatalf("no %q to press: %q", name, x.Texts())
	}
	x.ClickAt(ui.Point{X: at.Bounds.X + at.Bounds.W/2, Y: at.Bounds.Y + at.Bounds.H/2})
	x.settle()
}

func (x *screen) shows(words ...string) {
	x.t.Helper()
	for _, w := range words {
		if !x.HasText(w) {
			x.t.Fatalf("%q does not show: %q", w, x.Texts())
		}
	}
}

func (x *screen) hides(words ...string) {
	x.t.Helper()
	for _, w := range words {
		if x.HasText(w) {
			x.t.Fatalf("%q shows: %q", w, x.Texts())
		}
	}
}

func overlay(status string, change func(ov *agentproto.TurnItemOverlay)) map[string]*agentproto.TurnItemOverlay {
	ov := &agentproto.TurnItemOverlay{PluginID: PluginID, Kind: "assistant_translation", Status: status}
	if change != nil {
		change(ov)
	}
	return WithOverlay(nil, PluginID, ov)
}

const longReply = "The build works again, and the failing test was reading a file that is gone."

func TestReplyActionTranslatesAndStops(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	ctrl := NewController(host)
	at := ItemAt{SessionID: "s1", Engine: agentproto.EngineCodex, Item: ItemSnapshot{ID: "i1", Kind: "assistant", Status: "running", Text: longReply}}
	calls := make(chan string, 4)
	host.callNodeFn = func(_ context.Context, _, method string, params, _ any) error {
		if in, ok := params.(kongrpc.TranslationRetranslateInput); ok {
			method += " " + in.ItemID + " " + in.Text
		}
		calls <- method
		return nil
	}
	x := show(t, 400, 60, func(p kit.Palette) {
		ui.Row().Children(func() {
			ctrl.RenderItemAction(ItemActionOpts{P: p, Secondary: p.Muted, Tx: tx, Now: func() ItemAt { return at }})
		})
	})
	x.hides(tx.ChatTransActionTranslate())
	x.set(func() { at.Item.Status, at.Item.Completed = "completed", true })
	x.press(ui.RoleButton, tx.ChatTransActionTranslate())
	if got := <-calls; got != "plugin.translation.retranslate_item i1 "+longReply {
		t.Fatalf("asked for %q", got)
	}
	x.set(func() { at.Item.ExtensionOverlays = overlay("translating", nil) })
	x.shows(tx.ChatTransTranslating())
	x.press(ui.RoleButton, tx.AgentStop())
	if got := <-calls; got != "plugin.translation.cancel_item" {
		t.Fatalf("asked for %q", got)
	}
	x.set(func() { at.Item.ExtensionOverlays = overlay("ready", nil) })
	if len(x.Texts()) != 0 || ctrl.HasItemAction(at) {
		t.Fatalf("a translated reply still shows %q", x.Texts())
	}
}

func TestFailedTranslationSaysWhyAndTriesAgain(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	ctrl := NewController(host)
	at := ItemAt{SessionID: "s1", Item: ItemSnapshot{ID: "i1", Key: "k1", Kind: "assistant", Status: "completed", Completed: true, Text: longReply}}
	forced := make(chan bool, 1)
	host.callNodeFn = func(_ context.Context, _, _ string, params, _ any) error {
		forced <- params.(kongrpc.TranslationRetranslateInput).Force
		return nil
	}
	x := show(t, 500, 200, func(p kit.Palette) {
		ctrl.RenderAssistantOverlay(AssistantOverlayOpts{P: p, Secondary: p.Muted, Tertiary: p.Muted, CardBg: p.SurfaceRaised, CardBorder: p.Border, Tx: tx, Now: func() ItemAt { return at }})
	})
	if len(x.Texts()) != 0 {
		t.Fatalf("a plain reply shows %q", x.Texts())
	}
	x.set(func() {
		at.Item.ExtensionOverlays = overlay("error", func(ov *agentproto.TurnItemOverlay) { ov.Error = "quota used up" })
	})
	x.shows(tx.ChatTransInputFailedFmt("quota used up"))
	x.press(ui.RoleButton, tx.ChatTransRetry())
	if !<-forced {
		t.Fatal("another try took what was saved")
	}
}

func TestExpressionsUnfold(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	host.prefs.LearningEnabled = true
	ctrl, pane := NewController(host), &PaneState{}
	at := ItemAt{SessionID: "s1", Item: ItemSnapshot{ID: "i1", Key: "k1", Kind: "assistant", Status: "completed", Completed: true, Text: longReply,
		ExtensionOverlays: overlay("ready", func(ov *agentproto.TurnItemOverlay) {
			ov.Phrases = []agentproto.TranslationPhrase{{Expression: "ship it", Meaning: "发布", Example: "Let us ship it."}, {Expression: "in time", Meaning: "及时"}}
		})}}
	x := show(t, 500, 300, func(p kit.Palette) {
		ctrl.RenderAssistantOverlay(AssistantOverlayOpts{P: p, Secondary: p.Muted, Tertiary: p.Muted, CardBg: p.SurfaceRaised, CardBorder: p.Border, Tx: tx, Pane: pane, Now: func() ItemAt { return at }})
	})
	x.shows("ship it", "in time")
	x.hides("发布")
	x.press(ui.RoleButton, tx.ChatTransExpressionsFmt("2"))
	x.shows("ship it", "发布", "Let us ship it.", "in time", "及时")
	if !pane.ExprExpanded["k1"] {
		t.Fatal("the pane does not remember it")
	}
	x.press(ui.RoleButton, tx.ChatTransExpressionsFmt("2"))
	x.hides("发布")
	x.set(func() { host.prefs.LearningEnabled = false })
	x.hides("ship it")
}

func TestSentMessageShowsWhatWasSent(t *testing.T) {
	host := newFakeTranslationHost()
	ctrl := NewController(host)
	item := ItemSnapshot{ID: "u1", Kind: "user", Text: "修好它"}
	x := show(t, 500, 100, func(p kit.Palette) {
		bubble := ui.Column()
		ctrl.WidenWithSubtext(bubble, func() ItemSnapshot { return item })
		bubble.Children(func() {
			ui.Text("修好它")
			ctrl.RenderUserSubtext(p.Muted, "Sent", func() ItemSnapshot { return item })
		})
	})
	x.hides("Sent")
	x.set(func() {
		item.Text = "Fix it"
		item.ExtensionOverlays = WithOverlay(nil, PluginID, &agentproto.TurnItemOverlay{PluginID: PluginID, Kind: "user_translation", Status: "ready", OriginalText: "修好它", Translated: "Fix it"})
	})
	x.shows("Sent · Fix it")
	x.set(func() { host.prefs.ReadingMode = prefs.TranslationModeEnglish })
	x.hides("Sent")
}

func TestSelectionPopup(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	ctrl, pane := NewController(host), &PaneState{}
	var retried int
	x := show(t, 800, 600, func(p kit.Palette) {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			host := ui.Box().Style(s.Width(s.Fill), s.Grow(1))
			host.Children(func() {
				ctrl.RenderSelectionPopup(host, SelectionPopupOpts{P: p, Secondary: p.Muted, Tertiary: p.Muted, CardBg: p.SurfaceRaised, CardBorder: p.Border, PopoverBorder: p.Border, Tx: tx, Key: "b",
					Popup: func() *SelectionPopup { return pane.SelectionPopup }, Dismiss: func() { pane.SelectionPopup = nil }, Retry: func() { retried++ }})
			})
		})
	})
	open := func(sheet bool) {
		x.set(func() {
			host.sheets = sheet
			pane.SelectionPopup = &SelectionPopup{ReqID: 1, SourceText: "Ship it", Direction: "en_to_zh", Anchor: ui.Rect{X: 100, Y: 80, W: 60, H: 18}, Loading: true}
		})
		x.shows("Ship it", "EN → 中文", tx.ChatTransTranslating())
	}
	open(false)
	card, ok := x.AccessNamed(tx.ExtTransName())
	if at := card.UnclippedBounds; !ok || at.X != 100 || at.Y != 80+18 || at.W != 400 {
		t.Fatalf("it stands at %+v (%v)", at, ok)
	}
	x.set(func() {
		pop := pane.SelectionPopup
		pop.Loading, pop.Translation = false, "发布它"
		pop.Phrases = []agentproto.TranslationPhrase{{Expression: "ship", Meaning: "发布"}}
	})
	x.shows("发布它", tx.ChatTransExpressionsFmt("1"), "ship")
	x.hides(tx.ChatTransTranslating())
	x.press(ui.RoleButton, tx.ServerCopy())
	if got := x.Clipboard(); got != "发布它" {
		t.Fatalf("copied %q", got)
	}
	x.press(ui.RoleButton, tx.ChatSelectionSpeak())
	if host.speaking != "Ship it" {
		t.Fatalf("reads %q out", host.speaking)
	}
	x.shows(tx.ChatSelectionStopSpeakingTip())
	x.Key(0, ui.KeyEscape)
	x.settle()
	if pane.SelectionPopup != nil {
		t.Fatal("Escape left it open")
	}
	x.hides("Ship it")

	open(false)
	x.set(func() { pane.SelectionPopup.Loading, pane.SelectionPopup.ErrText = false, "no model" })
	x.press(ui.RoleButton, tx.ChatTransRetry())
	if retried != 1 {
		t.Fatalf("tried again %d times", retried)
	}
	x.ClickAt(ui.Point{X: 700, Y: 500})
	x.settle()
	if pane.SelectionPopup != nil {
		t.Fatal("a press outside left it open")
	}

	open(true)
	x.press(ui.RoleButton, tx.UsageClose())
	if pane.SelectionPopup != nil {
		t.Fatal("the sheet did not close")
	}
}

func TestOrbTurnsTranslationOnAndOff(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	ctrl, pane := NewController(host), &PaneState{}
	at := PaneChat{SessionID: "s1", Engine: agentproto.EngineCodex}
	x := show(t, 1200, 800, func(p kit.Palette) {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ctrl.RenderSideOrb(SideOrbOpts{P: p, Secondary: p.Muted, Tertiary: p.Muted, CardBorder: p.Border, Tx: tx, BlockID: "b", Pane: pane,
				Chat: func() PaneChat { return at }, BottomOffset: func() float32 { return 60 }})
		})
	})
	name := func(state string) string {
		return tx.ChatTransLabel() + ": " + state + " · Codex · " + tx.ExtTransModeBilingual()
	}
	if _, ok := x.AccessNamed(name(tx.ChatTransOn())); ok {
		t.Fatal("an empty chat has an orb")
	}
	x.set(func() { at.HasMessages = true })
	x.press(ui.RoleButton, name(tx.ChatTransOn()))
	if !pane.ScopeMenuOpen {
		t.Fatal("the orb opened nothing")
	}
	x.press(ui.RoleSwitch, tx.ChatTransSessionToggleLabel())
	if ctrl.EnabledFor("s1", agentproto.EngineCodex) || !ctrl.EnabledFor("s2", agentproto.EngineCodex) {
		t.Fatal("the switch did not turn off this chat alone")
	}
	x.press(ui.RoleSwitch, tx.ChatTransScopeAgentDefaultFmt("Codex"))
	if ctrl.EnabledFor("s2", agentproto.EngineCodex) || ctrl.ScopeSource("s1", agentproto.EngineCodex) != "agent" {
		t.Fatal("the agent's switch did not turn off all of its chats")
	}
	x.press(ui.RoleButton, tx.ExtTransModeEnglish())
	if got := ctrl.PrefsForServer("local").ReadingMode; got != prefs.TranslationModeEnglish {
		t.Fatalf("it reads %q", got)
	}
	x.set(func() { at.SessionID = "@studio/s1" })
	x.press(ui.RoleButton, tx.ChatTransSettings())
	if !slices.Equal(host.opened, []string{"studio tools translation"}) || pane.ScopeMenuOpen {
		t.Fatalf("opened %q (menu open: %v)", host.opened, pane.ScopeMenuOpen)
	}
}

func TestErrorBarSendsAgain(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	ctrl, pane := NewController(host), &PaneState{}
	draft := "Hello"
	x := show(t, 1200, 200, func(p kit.Palette) {
		ctrl.RenderComposerErrorBar(ComposerErrorBarOpts{Palette: p, Secondary: p.Muted, CardBorder: p.Border, Tx: tx, BlockID: "b", SessionID: live.Just("s1"), Draft: func() string { return draft }, Pane: pane})
	})
	fail := func() { x.set(func() { pane.Err, pane.FailedDraft, pane.FailedSteer = "no model", "Kept", true }) }
	x.hides("no model")
	fail()
	x.shows(tx.ChatTransInputFailedFmt("no model"))
	x.press(ui.RoleButton, tx.ChatTransRetry())
	x.set(func() { draft = " " })
	x.press(ui.RoleButton, tx.ChatTransSkipAndSend())
	if want := []string{"b: Hello (steer true, skip false)", "b: Kept (steer true, skip true)"}; !slices.Equal(host.submitted, want) {
		t.Fatalf("sent %q, not %q", host.submitted, want)
	}
	x.hides("no model")
	fail()
	x.press(ui.RoleButton, tx.AgentDismissNotice())
	x.hides("no model")
	fail()
	x.set(func() { host.prefs.Enabled = false })
	x.hides("no model")
}

// settingsWindow shows the settings of the device host is set to.
func settingsWindow(t *testing.T, host *fakeTranslationHost) (*Controller, *screen) {
	ctrl := NewController(host)
	return ctrl, show(t, 860, 900, func(p kit.Palette) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16, 20)).Children(func() {
			ctrl.RenderSettingsMainCard(p)
			ctrl.RenderSettingsAdvancedCard(p)
		})
	})
}

func enabledNode() kongproto.NodeConfig {
	nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	nc.Translation.Plugin.Enabled, nc.Translation.Enabled = true, true
	return nc
}

func TestSettingsFollowTheProvider(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	nc := enabledNode()
	nc.AI = kongproto.NodeAIConfig{DefaultProviderID: "magpie", Providers: []kongproto.AIProviderConfig{{
		ID: "magpie", Name: "Local Magpie", Protocol: kongproto.AIProtocolOpenAICompatible, Enabled: true,
		BaseURL: "http://127.0.0.1:3425/v1", DefaultModel: "magpie-qwen", AllowMeshBorrow: true, HasAPIKey: true,
	}}}
	host.nodeCfg[localServerID] = nc
	models, tests := make(chan kongrpc.TranslationModelsInput, 4), make(chan kongrpc.TranslationTestInput, 4)
	host.callNodeFn = func(_ context.Context, _, method string, params, out any) error {
		switch method {
		case "plugin.translation.models":
			*out.(*kongrpc.TranslationModelsOutput) = kongrpc.TranslationModelsOutput{Models: []string{"magpie-qwen", "gpt-4o-mini"}, AutoResolvedModel: "magpie-qwen"}
			models <- params.(kongrpc.TranslationModelsInput)
		case "plugin.translation.test":
			*out.(*kongrpc.TranslationTestOutput) = kongrpc.TranslationTestOutput{OK: true, Models: []string{"magpie-qwen"}, Model: "magpie-qwen"}
			tests <- params.(kongrpc.TranslationTestInput)
		}
		return nil
	}
	_, x := settingsWindow(t, host)
	x.shows(tx.ExtTransBackendSourceLabel(), tx.ExtTransBaseURLLabel(), tx.ExtTransAPIKeyLabel(), tx.ExtTransModelAutoOption())

	x.set(func() {
		nc.Translation.ProviderID = kongproto.TranslationProviderDefault
		host.nodeCfg[localServerID] = nc
	})
	x.hides(tx.ExtTransBaseURLLabel(), tx.ExtTransAPIKeyLabel())
	x.shows("http://127.0.0.1:3425/v1", tx.ExtTransModelFollowProviderFmt("magpie-qwen"), tx.ExtTransNodeReadyBadge())

	x.press(ui.RoleButton, tx.ExtTransModelRefresh())
	if in := <-models; in.ProviderID != kongproto.TranslationProviderDefault || in.BaseURL != "" || in.APIKey != "" {
		t.Fatalf("asked for models with %+v", in)
	}
	x.press(ui.RoleButton, tx.ExtTransTestConnection())
	if in := <-tests; in.ProviderID != kongproto.TranslationProviderDefault || in.BaseURL != "" || in.APIKey != "" {
		t.Fatalf("tested with %+v", in)
	}
	for range 100 {
		if x.set(func() {}); x.HasText(tx.ExtTransTestOKFmt("magpie-qwen")) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	x.shows(tx.ExtTransTestOKFmt("magpie-qwen"))

	x.set(func() {
		nc.AI.Providers = slices.Clone(nc.AI.Providers)
		nc.AI.Providers[0].Enabled = false
		host.nodeCfg[localServerID] = nc
	})
	x.shows(tx.ExtTransBackendDisabledWarn())
	x.set(func() {
		nc.Translation.ProviderID = "deleted-provider"
		host.nodeCfg[localServerID] = nc
	})
	x.shows(tx.ExtTransBackendMissingWarn(), "deleted-provider")
}

func TestSettingsChangeTheDevice(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	host.target, host.nodeCfg["studio"] = "studio", enabledNode()
	ctrl, x := settingsWindow(t, host)
	now := func() kongproto.NodeTranslationServiceConfig { return host.nodeCfg["studio"].Translation }

	x.press(ui.RoleButton, tx.ExtTransBackendManageAction())
	if !slices.Equal(host.opened, []string{"studio agents agent_ai_providers"}) {
		t.Fatalf("opened %q", host.opened)
	}
	x.press(ui.RoleTextField, tx.ExtTransBaseURLLabel())
	x.Key(ui.Cmd, ui.KeyA)
	x.Type("http://studio/v2")
	x.settle()
	if got := now().BaseURL; got != "http://studio/v2" {
		t.Fatalf("the address is %q", got)
	}
	if save, _ := x.AccessByRole(ui.RoleButton, tx.ExtTransAPIKeySave()); !save.Disabled {
		t.Fatal("an empty key can be saved")
	}
	x.press(ui.RoleTextField, tx.ExtTransAPIKeyLabel())
	x.Type("sk-1")
	x.settle()
	x.press(ui.RoleButton, tx.ExtTransAPIKeySave())
	if ctrl.APIKeyDraft != "" {
		t.Fatalf("the key stays in the field: %q", ctrl.APIKeyDraft)
	}
	before := now()
	x.press(ui.RoleSwitch, tx.ExtTransAllowMeshBorrowLabel())
	x.press(ui.RoleSwitch, tx.ExtTransLearningLabel())
	if now().AllowMeshBorrow == before.AllowMeshBorrow || now().Plugin.LearningEnabled == before.Plugin.LearningEnabled {
		t.Fatalf("the switches left %+v", now())
	}

	x.press(ui.RolePopUpButton, tx.ExtTransAgentsAllFmt("8"))
	x.press(ui.RoleCheckBox, "Pi")
	if ctrl.AgentEnabled("studio", agentproto.EnginePi) || !ctrl.AgentEnabled("studio", agentproto.EngineCodex) {
		t.Fatal("the list did not turn Pi off alone")
	}
	x.press(ui.RoleButton, tx.ExtTransAgentsClearAll())
	x.shows(tx.ExtTransAgentsNone())
	x.press(ui.RoleButton, tx.ExtTransAgentsSelectAll())
	x.Key(0, ui.KeyEscape)
	x.settle()
	if ctrl.AgentsMenuOpen || !ctrl.AgentEnabled("studio", agentproto.EnginePi) {
		t.Fatal("the list stayed open, or left Pi off")
	}

	x.press(ui.RoleSwitch, tx.ExtTransName())
	x.hides(tx.ExtTransBackendSourceLabel(), tx.ExtTransTestConnection())
}

func TestSummaryRowOpensTheSettings(t *testing.T) {
	tx, host := locales.In("en"), newFakeTranslationHost()
	ctrl := NewController(host)
	x := show(t, 860, 200, func(p kit.Palette) { ctrl.RenderSummaryRow(p) })
	x.press(ui.RoleSwitch, tx.ExtTransName())
	if ctrl.PrefsForServer("local").Enabled {
		t.Fatal("the switch left it on")
	}
	x.press(ui.RoleButton, tx.ToolsConfigureAction())
	if !slices.Equal(host.opened, []string{"translation"}) {
		t.Fatalf("opened %q", host.opened)
	}
}
