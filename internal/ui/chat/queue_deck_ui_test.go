package chat

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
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

func (queueDeckMarkdownHost) NormalizeServerID(id string) string { return id }
func (queueDeckMarkdownHost) CanOpenInLocalHostShell(string) bool { return true }

type queueDeckTestHost struct {
	*backgroundRunningTestHost
	trans *translationui.Controller
	md    *markdownui.Controller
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
