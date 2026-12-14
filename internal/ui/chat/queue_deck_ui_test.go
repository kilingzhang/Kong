package chat

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	markdownui "kong/internal/ui/chat/markdown"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
)

func (fakeGatewayHost) IsDesktopPlatform() bool { return true }

type queueDeckMarkdownHost struct {
	markdownui.Host
}

func (queueDeckMarkdownHost) NormalizeServerID(id string) string  { return id }
func (queueDeckMarkdownHost) CanOpenInLocalHostShell(string) bool { return true }

type queueDeckTestHost struct {
	*backgroundRunningTestHost
	trans *translationui.Controller
	md    *markdownui.Controller
	tasks *agentchat.ScheduledTasksController
}

func (h *queueDeckTestHost) ContentFontSize() float32                 { return 14 }
func (h *queueDeckTestHost) ProseLineHeight() float32                 { return 1.62 }
func (h *queueDeckTestHost) MonoFontFamily() string                   { return "" }
func (h *queueDeckTestHost) UIFontFamily() string                     { return "" }
func (h *queueDeckTestHost) BlockWorkspaceServerIDByID(string) string { return gateway.LocalServerID }
func (h *queueDeckTestHost) Translation() *translationui.Controller   { return h.trans }
func (h *queueDeckTestHost) Markdown() *markdownui.Controller         { return h.md }
func (h *queueDeckTestHost) ThemePalette(_ bool, p kit.Palette) kit.Palette {
	return p
}
func (h *queueDeckTestHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(1, t, p)
}
func (h *queueDeckTestHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(1, t, p)
}
func (h *queueDeckTestHost) ServerConnected() bool { return false }
func (h *queueDeckTestHost) NewMarkdownImageLoader(string, *kongrpc.Client, string, bool) func(string) (ui.ImageSource, error) {
	return nil
}
func (h *queueDeckTestHost) ScheduledTasks() *agentchat.ScheduledTasksController { return h.tasks }
func (h *queueDeckTestHost) Bots() *agentchat.BotsController                     { return nil }
func (h *queueDeckTestHost) EngineDisplayLabel(_ locales.Messages, engine string) string {
	if engine == "" {
		return "Codex"
	}
	return engine
}

type queueScheduledTasksHost struct{}

type compactQueueDeckTestHost struct {
	*queueDeckTestHost
}

func (h *compactQueueDeckTestHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{
		WindowW: 390, WindowH: 780, UsableW: 390, UsableH: 780,
		WidthClass: kit.ViewportWidthCompact, SinglePane: true, DockedComposer: true, KeyboardOpen: true,
	}
}

func (queueScheduledTasksHost) NormalizeServerID(id string) string {
	if id == "" {
		return gateway.LocalServerID
	}
	return id
}
func (queueScheduledTasksHost) SplitServerEntityID(id string) (string, string) { return "", id }
func (queueScheduledTasksHost) QualifyServerEntityID(_, rawID string) string   { return rawID }
func (queueScheduledTasksHost) HasControlBackendFor(string) bool               { return false }
func (queueScheduledTasksHost) ServerIDs() []string                            { return []string{gateway.LocalServerID} }
func (queueScheduledTasksHost) RunAgentRPC(func())                             {}
func (queueScheduledTasksHost) CallServerNode(context.Context, string, string, any, any) error {
	return nil
}
func (queueScheduledTasksHost) PostUIUpdate(func())   {}
func (queueScheduledTasksHost) InvalidateAllWindows() {}
func (queueScheduledTasksHost) OpenScheduledTasksSettingsUI(string, *agentproto.ScheduledTask) {
}
func (queueScheduledTasksHost) IndexSnapshot() agentproto.IndexSnapshot {
	return agentproto.IndexSnapshot{}
}
func (queueScheduledTasksHost) EnsureModelCatalogsAsync(string) {}

func TestQueueDeckDesktopLightDarkVisualAndCollapse(t *testing.T) {
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	host := &queueDeckTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(queueDeckMarkdownHost{}),
	}
	ctrl.Host = host

	tx := locales.In("zh-Hans")
	blk := &kit.UIBlock{ID: "blk-queue-test", SessionID: "sess-queue-test"}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"

	longPrompt := strings.Join([]string{
		"自动审查的实际表现只在协议层验证过，先保留这套处理。",
		"如何处理更合理：补充检查边界情况，并把单元测试补齐。",
		"什么意思：展开态看清完整排队内容，收起后归位为紧凑单行条。",
	}, "\n\n")
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
		{ID: "q-1", Prompt: longPrompt},
		{ID: "q-2", Prompt: "跑完单测后顺手把文档里的配置项也更新一下。"},
	}

	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(1, tTheme, p)
		surf := kit.AgentSurfaces(1, tTheme, p)
		cardBorderW := float32(0.75)
		if !tTheme.Dark {
			cardBorderW = 0.5
		}
		ui.Column(c.Key("queue-deck-harness")).Fill().Padding(24).Justify(ui.End).Background(p.Canvas).Children(func() {
			card := workbench.ComposerCard(c.Key("mock-composer-card"), workbench.ComposerStyle{
				Radius: 18, Background: surf.PopoverBg, BorderWidth: cardBorderW, BorderColor: tones.CardBorder,
				ShadowY: 6, ShadowBlur: 24, ShadowColor: ui.RGBA(15, 18, 30, .065),
			}, nil)
			card.Children(func() {
				ctrl.renderAgentQueuedTurnsDeck(c, AgentComposerDeckArgs{
					T: tTheme, P: p, Tones: tones, Surf: surf, Tx: tx,
					Blk: blk, Pv: pv, Sv: sv, Running: true, DisableMotion: true,
				})
				ui.Column(c.Key("mock-composer-body")).FillWidth().Padding(14, 14, 14, 14).Gap(8).Children(func() {
					ui.Text(c, tx.AgentComposerPlaceholder()).FontSize(14).TextColor(tones.Tertiary)
					ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(28, 28).Center().Children(func() {
							kit.AgentPaperclipIcon.StandardView(c, tones.Secondary)
						})
						ui.Box(c).Size(28, 28).Center().Children(func() {
							kit.MicIcon.StandardView(c, tones.Secondary)
						})
						ui.Box(c).Grow(1)
						ui.Box(c).Size(28, 28).Radius(14).Center().Background(p.Danger.Alpha(0.14)).Border(0.75, p.Danger.Alpha(0.4)).Children(func() {
							ui.Box(c).Size(8, 8).Radius(2).Background(p.Danger)
						})
					})
				})
			})
		})
	}

	for _, dark := range []bool{false, true} {
		themeName := "light"
		if dark {
			themeName = "dark"
		}
		tt := ui.NewTesterWith(view, 760, 460, ui.TesterOptions{
			Preferences: ui.Preferences{ReduceMotion: true},
			Dark:        dark,
		})
		// Ensure fresh expanded state for each theme pass.
		if st := ctrl.getAgentQueueDeckState(blk.ID, false); st != nil {
			st.collapse.collapsed = false
			st.collapse.userToggled = false
		}
		tt.Frame()
		tt.Frame()

		if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); !ok {
			t.Fatalf("%s: expected expanded queue edit button, texts=%v", themeName, tt.Texts())
		}
		saveBackgroundRunningSnapshot(t, tt, "queue-deck-"+themeName+"-expanded.png")

		if err := tt.Click(tx.AgentQueueDeckTitle(2)); err != nil {
			t.Fatalf("%s: collapse queue deck: %v", themeName, err)
		}
		tt.Frame()
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); ok {
			t.Fatalf("%s: expected row edit button hidden when collapsed", themeName)
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSteerButton()); !ok {
			t.Fatalf("%s: expected quick Steer button when collapsed, texts=%v", themeName, tt.Texts())
		}
		saveBackgroundRunningSnapshot(t, tt, "queue-deck-"+themeName+"-collapsed.png")

		if err := tt.Click(tx.AgentQueueDeckTitle(2)); err != nil {
			t.Fatalf("%s: re-expand queue deck: %v", themeName, err)
		}
		tt.Frame()
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentQueueEditTooltip()); !ok {
			t.Fatalf("%s: expected edit button visible after re-expand", themeName)
		}
	}
}

func TestQueueDeckScheduledTaskBadgeRendersMarkdown(t *testing.T) {
	const rawTitle = "**Ship** `v2`"
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	tasks := agentchat.NewScheduledTasksController(queueScheduledTasksHost{})
	tasks.ApplyList(gateway.LocalServerID, agentproto.ScheduledTaskListResult{
		Tasks:    []agentproto.ScheduledTask{{ID: "task-md", Title: rawTitle}},
		TimeZone: "UTC",
	})
	host := &queueDeckTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(queueDeckMarkdownHost{}),
		tasks:                     tasks,
	}
	ctrl.Host = host

	tx := locales.In("en")
	blk := &kit.UIBlock{ID: "blk-queue-md", SessionID: "sess-queue-md"}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{
		ID: "q-md", Prompt: "Run the scheduled task", ScheduledTaskID: "task-md",
	}}

	tester := ui.NewTester(func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(1, tTheme, p)
		surf := kit.AgentSurfaces(1, tTheme, p)
		ui.Column(c.Key("queue-deck-md-harness")).Fill().Padding(24).Justify(ui.End).Background(p.Canvas).Children(func() {
			card := workbench.ComposerCard(c.Key("mock-composer-card"), workbench.ComposerStyle{
				Radius: 18, Background: surf.PopoverBg, BorderWidth: 0.75, BorderColor: tones.CardBorder,
			}, nil)
			card.Children(func() {
				ctrl.renderAgentQueuedTurnsDeck(c, AgentComposerDeckArgs{
					T: tTheme, P: p, Tones: tones, Surf: surf, Tx: tx,
					Blk: blk, Pv: pv, Sv: sv, Running: true, DisableMotion: true,
				})
				ui.Column(c.Key("mock-composer-body")).FillWidth().Padding(14).Children(func() {
					ui.Text(c, tx.AgentComposerPlaceholder()).FontSize(14).TextColor(tones.Tertiary)
				})
			})
		})
	}, 760, 460)
	tester.Frame()
	tester.Frame()

	for _, raw := range []string{rawTitle, "**Ship**", "`v2`"} {
		if tester.HasText(raw) {
			t.Fatalf("raw Markdown %q still shows; texts=%v", raw, tester.Texts())
		}
	}
	for _, rendered := range []string{"Ship", "v2"} {
		if !tester.HasText(rendered) {
			t.Fatalf("rendered Markdown %q is missing; texts=%v", rendered, tester.Texts())
		}
	}
}

func TestQueueDeckCollapsedRendersSessionReferenceChip(t *testing.T) {
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	host := &queueDeckTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(queueDeckMarkdownHost{}),
	}
	ctrl.Host = host

	tx := locales.In("zh-Hans")
	blk := &kit.UIBlock{ID: "blk-queue-ref", SessionID: "sess-queue-ref"}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	ref := AgentSessionReference{
		SessionID: "sess-8b164a497becda47",
		ThreadID:  "01a2601f-c097-71e1-b811-06db3fd1596a",
		AgentType: "codex",
		ServerID:  gateway.LocalServerID,
		// Long enough that the serialized reference alone exceeds the preview
		// budget, which used to cut it apart before it could become a chip.
		Title:   strings.Repeat("排查设备卡死与后台服务启动失败", 6),
		Project: "Kong",
	}
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{
		ID:     "q-ref",
		Prompt: ref.PromptText() + "看看你导致的这个问题",
	}}

	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(1, tTheme, p)
		surf := kit.AgentSurfaces(1, tTheme, p)
		ui.Column(c.Key("queue-deck-ref-harness")).Fill().Padding(24).Justify(ui.End).Background(p.Canvas).Children(func() {
			card := workbench.ComposerCard(c.Key("mock-composer-card"), workbench.ComposerStyle{
				Radius: 18, Background: surf.PopoverBg, BorderWidth: 0.75, BorderColor: tones.CardBorder,
			}, nil)
			card.Children(func() {
				ctrl.renderAgentQueuedTurnsDeck(c, AgentComposerDeckArgs{
					T: tTheme, P: p, Tones: tones, Surf: surf, Tx: tx,
					Blk: blk, Pv: pv, Sv: sv, Running: true, DisableMotion: true,
				})
				ui.Column(c.Key("mock-composer-body")).FillWidth().Padding(14).Children(func() {
					ui.Text(c, tx.AgentComposerPlaceholder()).FontSize(14).TextColor(tones.Tertiary)
				})
			})
		})
	}
	tester := ui.NewTesterWith(view, 760, 460, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tester.Frame()
	tester.Frame()
	if err := tester.Click(tx.AgentQueueDeckTitle(1)); err != nil {
		t.Fatalf("collapse queue deck: %v", err)
	}
	tester.Frame()
	tester.Frame()

	if tester.HasText("<session_reference>") || tester.HasText("session_id") {
		t.Fatalf("collapsed queue leaked the serialized session reference; texts=%v", tester.Texts())
	}
	for _, rendered := range []string{"排查设备卡死与后台服务启动失败", "看看你导致的这个问题"} {
		if !tester.HasText(rendered) {
			t.Fatalf("collapsed queue is missing %q; texts=%v", rendered, tester.Texts())
		}
	}
	saveBackgroundRunningSnapshot(t, tester, "queue-deck-collapsed-session-reference.png")
}

func TestAgentQueuedTurnPreviewLineKeepsWholeSessionReference(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	ref := AgentSessionReference{
		SessionID: "sess-8b164a497becda47",
		ThreadID:  "01a2601f-c097-71e1-b811-06db3fd1596a",
		AgentType: "codex",
		ServerID:  gateway.LocalServerID,
		Title:     strings.Repeat("排查设备卡死与后台服务启动失败", 6),
		Project:   "Kong",
	}
	tail := strings.Repeat("后续说明", 100)
	for name, prompt := range map[string]string{
		"same line": ref.PromptText() + tail,
		"next line": ref.PromptText() + "\n" + tail,
	} {
		line := ctrl.agentQueuedTurnPreviewLine(agentproto.QueuedTurn{Prompt: prompt})
		refs := CollectAgentPromptReferences(line)
		if len(refs) != 1 || refs[0].Session == nil || refs[0].Session.SessionID != ref.SessionID {
			t.Fatalf("%s: preview cut the session reference: %q", name, line)
		}
		if !strings.HasSuffix(line, "…") {
			t.Fatalf("%s: expected the trailing text to be truncated: %q", name, line)
		}
		if got := len([]rune(line)); got > len([]rune(ref.PromptText()))+maxQueuedTurnPreviewRunes+3 {
			t.Fatalf("%s: preview kept too much trailing text (%d runes): %q", name, got, line)
		}
	}
}

func TestQueueDeckCollapsedMobileBarRendersSessionReferenceChip(t *testing.T) {
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	host := &compactQueueDeckTestHost{queueDeckTestHost: &queueDeckTestHost{
		backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake},
		trans:                     &translationui.Controller{},
		md:                        markdownui.New(queueDeckMarkdownHost{}),
	}}
	ctrl.Host = host

	tx := locales.In("zh-Hans")
	blk := &kit.UIBlock{ID: "blk-queue-ref-mobile", SessionID: "sess-queue-ref-mobile"}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	sv := ctrl.State.EnsureSessionView(blk.SessionID)
	sv.Status = "running"
	ref := AgentSessionReference{
		SessionID: "sess-8b164a497becda47",
		ThreadID:  "01a2601f-c097-71e1-b811-06db3fd1596a",
		AgentType: "codex",
		ServerID:  gateway.LocalServerID,
		Title:     "排查设备卡死与后台服务启动失败",
		Project:   "Kong",
	}
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{
		ID:     "q-ref-mobile",
		Prompt: ref.PromptText() + "看看你导致的这个问题",
	}}

	view := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tones := kit.AgentChatTones(1, tTheme, p)
		surf := kit.AgentSurfaces(1, tTheme, p)
		ui.Column(c.Key("queue-deck-ref-mobile-harness")).Fill().Padding(12).Justify(ui.End).Background(p.Canvas).Children(func() {
			card := workbench.ComposerCard(c.Key("mock-composer-card"), workbench.ComposerStyle{
				Radius: 18, Background: surf.PopoverBg, BorderWidth: 0.75, BorderColor: tones.CardBorder,
			}, nil)
			card.Children(func() {
				ctrl.renderAgentQueuedTurnsDeck(c, AgentComposerDeckArgs{
					T: tTheme, P: p, Tones: tones, Surf: surf, Tx: tx,
					Blk: blk, Pv: pv, Sv: sv, Running: true, DisableMotion: true,
				})
			})
		})
	}
	tester := ui.NewTesterWith(view, 390, 780, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tester.Frame()
	tester.Frame()

	if tester.HasText("<session_reference>") || tester.HasText("session_id") {
		t.Fatalf("collapsed mobile queue leaked the serialized session reference; texts=%v", tester.Texts())
	}
	if !tester.HasText("排查设备卡死与后台服务启动失败") {
		t.Fatalf("collapsed mobile queue is missing the referenced session title; texts=%v", tester.Texts())
	}
	saveBackgroundRunningSnapshot(t, tester, "queue-deck-mobile-collapsed-session-reference.png")
}
