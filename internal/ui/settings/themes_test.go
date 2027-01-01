package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The editor's buttons keep their height in a window of any size.
func TestThemeEditorButtonsKeepTheirHeight(t *testing.T) {
	for _, size := range [][2]float32{{744, 520}, {614, 400}} {
		host := newFakeHost()
		s := New(host)
		bundled, err := BundledThemes()
		if err != nil {
			t.Fatal(err)
		}
		s.OpenThemeEditor(bundled[0])
		tt := ui.NewTester(s.ThemeEditorView, size[0], size[1])
		t.Cleanup(tt.Close)
		tt.Frame()
		for _, name := range []string{host.Tx().ThemeEditorRevert(), host.Tx().ThemeEditorCancel(), host.Tx().ThemeEditorSaveApply()} {
			button, ok := tt.Find(name)
			if !ok || button.H < 26 {
				t.Errorf("%v: %q is %v", size, name, button)
			}
			if button.Y+button.H > size[1] {
				t.Errorf("%v: %q ends below the window at %v", size, name, button.Y+button.H)
			}
		}
	}
}
