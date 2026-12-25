package chat

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type settingsLinkHost struct {
	*settleChatHost
	opened []string
}

func (h *settingsLinkHost) AgentMotionDisabled(*ui.Context) bool { return true }
func (h *settingsLinkHost) EngineDisplayLabel(_ locales.Messages, engine string) string {
	return engine
}
func (h *settingsLinkHost) OpenSettingsCategory(cat string) {
	h.opened = append(h.opened, "this device "+cat)
}
func (h *settingsLinkHost) OpenDeviceSettingsForHost(serverID, cat string) {
	h.opened = append(h.opened, serverID+" "+cat)
}

// TestSignInNoticesOpenTheirComputersSettings checks that a notice about an
// agent on another computer opens that computer's Agents.
func TestSignInNoticesOpenTheirComputersSettings(t *testing.T) {
	tx := locales.In("en")
	for name, render := range map[string]func(*Controller, *ui.Context, kit.Palette){
		"grok": func(a *Controller, c *ui.Context, p kit.Palette) {
			a.renderSecondaryCLIAuthBanner(c, p, tx, "studio", agentproto.EngineGrok)
		},
		"antigravity": func(a *Controller, c *ui.Context, p kit.Palette) {
			a.renderAntigravitySignInBanner(c, p, tx, "studio", agentproto.AntigravityStatus{Installed: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctrl, base, _ := newTestSettleHarness(t, nil)
			host := &settingsLinkHost{settleChatHost: base}
			ctrl.Host = host
			tt := ui.NewTester(func(c *ui.Context) { render(ctrl, c, kit.Colors(false)) }, 900, 200)
			tt.Frame()
			btn, ok := tt.AccessByRole(ui.RoleButton, tx.AgyBannerSettingsAction())
			if !ok {
				t.Fatalf("no Settings button: %q", tt.Texts())
			}
			tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
			tt.Frame()
			if !slices.Equal(host.opened, []string{"studio agents"}) {
				t.Fatalf("Settings opened %q", host.opened)
			}
		})
	}
}
