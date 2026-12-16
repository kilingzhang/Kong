package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// A button in the list of models runs after the frame that drew it, such as
// Done on the phone. The list has to close all the same.
func TestModelPopoverCloses(t *testing.T) {
	prof := agentproto.ExecutionProfile{ID: agentproto.ProfileSlotExecutor, Driver: agentproto.DriverCodex, ProviderInstanceID: "codex:default"}
	engine, model, effort, tier := agentproto.EngineCodex, "", "", ""
	var picker kit.ModelPickerUI
	for name, tc := range map[string]struct {
		draw func(*Controller, *ui.Context)
		open func(*Controller) bool
	}{
		"profile": {
			func(s *Controller, c *ui.Context) {
				s.renderExecutionProfileRow(c, kit.Colors(false), s.host.Tx(c), prof)
			},
			func(s *Controller) bool { return s.Profiles.PickerOpenID != "" },
		},
		"fields": {
			func(s *Controller, c *ui.Context) {
				s.RenderModelRuntimeFields(c, kit.Colors(false), s.host.Tx(c), kit.ModelRuntimeFieldsOpts{
					Key: "test", ServerID: kit.LocalServerID, Engine: &engine, Model: &model, Effort: &effort, ServiceTier: &tier, Picker: &picker, NameAgent: true,
				})
			},
			func(*Controller) bool { return picker.Open },
		},
	} {
		t.Run(name, func(t *testing.T) {
			host := newFakeHost()
			s := New(host)
			tt := ui.NewTester(func(c *ui.Context) { tc.draw(s, c) }, 600, 300)
			tt.Frame()
			if name == "fields" && !tt.HasText("Codex") {
				t.Fatalf("the field should name the agent: %v", tt.Texts())
			}
			show := func() {
				t.Helper()
				for _, info := range tt.AccessAll() {
					if info.Role == ui.RoleButton {
						tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
						break
					}
				}
				tt.Frame()
				if !tc.open(s) || host.modelPopover == nil {
					t.Fatal("the list did not open")
				}
			}
			closed := func(how string) {
				t.Helper()
				tt.Frame()
				tt.Frame()
				if tc.open(s) {
					t.Fatalf("%s should close the list", how)
				}
			}
			show()
			*host.modelPopover.State.Open = false
			closed("Done")
			show()
			host.modelPopover.OnSelectModel(agentproto.EngineCodex, "gpt-6", true)
			closed("a pick on the phone")
			show()
			host.modelPopover.OnSelectModel(agentproto.EngineCodex, "gpt-6", false)
			tt.Frame()
			if !tc.open(s) {
				t.Fatal("the Mac keeps the list open for the effort")
			}
		})
	}
}
