package chat

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestFormatAgentReconnectNoticeKeepsDetailOutOfLabel(t *testing.T) {
	tx := locales.In("zh-Hans")
	sv := &SessionView{SessionCore: agentchat.SessionCore{
		Hydration: agentchat.SessionHydrateState{
			RetryNotice: "Reconnecting... 2/5 waiting for network",
		},
	}}

	label, tooltip := formatAgentReconnectNotice(tx, sv)
	if label != "正在重连（2/5）…" {
		t.Fatalf("label = %q", label)
	}
	if tooltip != "连接问题：waiting for network" {
		t.Fatalf("tooltip = %q", tooltip)
	}
}

func TestFormatAgentReconnectNoticeIgnoresEmptyState(t *testing.T) {
	label, tooltip := formatAgentReconnectNotice(locales.In("zh-Hans"), nil)
	if label != "" || tooltip != "" {
		t.Fatalf("label/tooltip = %q/%q, want empty", label, tooltip)
	}
}

func TestRenderAgentConnectionBannerUsesSingleNonDismissibleSurface(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	renderDir := os.Getenv("KONG_RENDER_DIR")

	for _, dark := range []bool{false, true} {
		name := "agent-connection-banner-light.png"
		if dark {
			name = "agent-connection-banner-dark.png"
		}
		tt := ui.NewTester(func(c *ui.Context) {
			p := kit.Colors(dark)
			ui.Column(c).Fill().Background(p.Canvas).Padding(12).Children(func() {
				ctrl.renderAgentConnectionBanner(c, p, "connection", "正在重连（2/5）…", "连接问题：waiting for network", false)
			})
		}, 520, 64)
		tt.SetDark(dark)
		tt.Frame()

		if !tt.HasText("正在重连（2/5）…") {
			t.Fatalf("%s: missing reconnect label: %v", name, tt.Texts())
		}
		if tt.HasText("连接问题：waiting for network") {
			t.Fatalf("%s: detail leaked into the label: %v", name, tt.Texts())
		}
		if tt.HasText("关闭") || tt.HasText("Dismiss") {
			t.Fatalf("%s: connection banner must not be dismissible: %v", name, tt.Texts())
		}

		if renderDir != "" {
			if err := os.MkdirAll(renderDir, 0o755); err != nil {
				t.Fatalf("%s: mkdir render dir: %v", name, err)
			}
			f, err := os.Create(filepath.Join(renderDir, name))
			if err != nil {
				t.Fatalf("%s: create png: %v", name, err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				_ = f.Close()
				t.Fatalf("%s: encode png: %v", name, err)
			}
			_ = f.Close()
		}
	}
}
