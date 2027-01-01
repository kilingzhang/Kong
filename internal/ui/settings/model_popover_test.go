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
	engine, model, effort, tier := agentproto.EngineCodex, "", "", ""
	var picker kit.ModelPickerUI
	host := newFakeHost()
	s := New(host)
	tt := ui.NewTester(func() {
		s.RenderModelRuntimeFields(kit.Colors(false), s.host.Tx(), kit.ModelRuntimeFieldsOpts{
			Key: "test", ServerID: kit.LocalServerID, Engine: &engine, Model: &model, Effort: &effort, ServiceTier: &tier, Picker: &picker,
		})
	}, 600, 300)
	tt.Frame()
	show := func() {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton {
				tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
				break
			}
		}
		tt.Frame()
		if !picker.Open || host.modelPopover == nil {
			t.Fatal("the list did not open")
		}
	}
	closed := func(how string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		if picker.Open {
			t.Fatalf("%s should close the list", how)
		}
	}
	show()
	host.modelPopover.Picker.Open = false
	closed("Done")
	show()
	host.modelPopover.OnSelectModel(agentproto.EngineCodex, "gpt-6", true)
	closed("a pick on the phone")
	show()
	host.modelPopover.OnSelectModel(agentproto.EngineCodex, "gpt-6", false)
	tt.Frame()
	if !picker.Open {
		t.Fatal("the Mac keeps the list open for the effort")
	}
}
