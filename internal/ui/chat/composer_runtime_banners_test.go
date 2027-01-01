package chat

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

type settingsLinkHost struct {
	*settleChatHost
	opened []string
}

func (h *settingsLinkHost) EngineDisplayLabel(_ locales.Messages, engine string) string {
	return engine
}
func (*settingsLinkHost) ClearRemoteAntigravityCallbackURL(string) {}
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
	for name, of := range map[string]func(setup) notice{
		"grok": func(u setup) notice { return u.cli("studio", agentproto.EngineGrok) },
		"antigravity": func(u setup) notice {
			u.ApplyAntigravityStatus("studio", agentproto.AntigravityStatus{Installed: true})
			return u.antigravity("studio")
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctrl, base, _ := newTestSettleHarness(t, nil)
			host := &settingsLinkHost{settleChatHost: base}
			ctrl.Host = host
			ctrl.gw.Nodes["studio"] = &gateway.MeshNodeState{}
			ctrl.gwMgr.EnsureExtCLIMaps()
			ctrl.State.BinExtB.ExtBinariesByServer["studio"] = map[string]agentproto.ProviderBinaryState{
				agentproto.EngineGrok: {Installed: true, AuthStatus: agentproto.ExternalCLIAuthUnauthenticated},
			}
			tt := ui.NewTester(func() {
				u := setup{testPane(ctrl, &kit.UIBlock{ID: "blk-1", Kind: kit.BlockKindAgentChat}, 900)}
				u.notices("setup", func() []notice { return some(of(u)) })
			}, 900, 200)
			defer tt.Close()
			tt.Frame()
			btn, ok := tt.AccessByRole(ui.RoleButton, tx.AgyBannerSettingsAction())
			if !ok {
				t.Fatalf("no Settings button: %q", tt.Texts())
			}
			tt.ClickAt(ui.Point{X: btn.Bounds.X + btn.Bounds.W/2, Y: btn.Bounds.Y + btn.Bounds.H/2})
			tt.Frame()
			if !slices.Equal(host.opened, []string{"studio agents"}) {
				t.Fatalf("Settings opened %q", host.opened)
			}
		})
	}
}
