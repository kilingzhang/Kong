package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

func TestConfigureAdaptiveDialogSheetDoesNotTrapFocusInFirstTextInput(t *testing.T) {
	h := newFakeWorkspaceHost()
	h.viewport = kit.ViewportProfile{
		WindowW:    390,
		WindowH:    844,
		UsableW:    390,
		UsableH:    844,
		WidthClass:  kit.ViewportWidthCompact,
		SinglePane:  true,
		PhoneLayout: true,
	}
	ctrl := New(h)

	open := true
	query := ""
	var inputFocused bool
	var panelBox ui.Rect

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill()
		ui.DialogBase(c.Key("test-sheet"), &open, func(backdrop, panel ui.Element) {
			sheet, _ := ctrl.ConfigureAdaptiveDialog(c, backdrop, panel, 540)
			if !sheet {
				t.Error("expected compact phone viewport to use sheet mode")
			}
			ctrl.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
				Sheet:       sheet,
				BorderColor: ui.Hex("#cccccc"),
			})
			panel.Children(func() {
				in := ui.TextInputBase(c.Key("sheet-search"), &query).
					FillWidth().Height(40).Label("Search")
				inputFocused = in.Focused()
				ui.Box(c).FillWidth().Height(120)
			})
			panelBox = panel.LayoutBounds()
		})
	}, 390, 844)
	tt.Frame()

	// 1. Opening a sheet with a TextInput first must not steal focus into it.
	if inputFocused {
		t.Fatal("opening mobile sheet forcibly focused first TextInput")
	}

	// 2. Tapping the input focuses it normally.
	if err := tt.Click("Search"); err != nil {
		t.Fatalf("click Search: %v", err)
	}
	tt.Frame()
	if !inputFocused {
		t.Fatal("clicking Search input did not focus it")
	}

	// 3. Clicking non-input sheet space moves focus back to the panel container
	// and must not bounce focus back into the TextInput on subsequent frames.
	tt.ClickAt(panelBox.X+panelBox.W/2, panelBox.Y+panelBox.H-24)
	tt.Frame()
	tt.Frame()
	if inputFocused {
		t.Fatal("blurring TextInput inside mobile sheet bounced focus back into the input")
	}

	// 4. Hardware-keyboard Tab still enters the TextInput without stopping on panel.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !inputFocused {
		t.Fatal("Tab did not advance into TextInput past TabStop(false) sheet panel")
	}
}

func TestConfigureAdaptiveDialogTouchCenteredModalDoesNotTrapFocusInFirstTextInput(t *testing.T) {
	h := newFakeWorkspaceHost()
	h.viewport = kit.ViewportProfile{
		WindowW:    1024,
		WindowH:    768,
		UsableW:    1024,
		UsableH:    768,
		WidthClass: kit.ViewportWidthExpanded,
	}
	ctrl := New(h)
	ctrl.NavB.TouchInputActive = true

	open := true
	query := ""
	var inputFocused bool
	var panelBox ui.Rect

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill()
		ui.DialogBase(c.Key("test-ipad-modal"), &open, func(backdrop, panel ui.Element) {
			sheet, _ := ctrl.ConfigureAdaptiveDialog(c, backdrop, panel, 540)
			if sheet {
				t.Error("expected wide iPad viewport to use centered dialog mode, not sheet mode")
			}
			ctrl.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
				Sheet:         sheet,
				BorderColor:   ui.Hex("#cccccc"),
				DesktopRadius: 14,
			})
			panel.Children(func() {
				in := ui.TextInputBase(c.Key("modal-search"), &query).
					FillWidth().Height(40).Label("Search")
				inputFocused = in.Focused()
				ui.Box(c).FillWidth().Height(120)
			})
			panelBox = panel.LayoutBounds()
		})
	}, 1024, 768)
	tt.Frame()

	if inputFocused {
		t.Fatal("opening touch centered dialog forcibly focused first TextInput")
	}
	if err := tt.Click("Search"); err != nil {
		t.Fatalf("click Search: %v", err)
	}
	tt.Frame()
	if !inputFocused {
		t.Fatal("clicking Search input did not focus it")
	}
	tt.ClickAt(panelBox.X+panelBox.W/2, panelBox.Y+panelBox.H-24)
	tt.Frame()
	tt.Frame()
	if inputFocused {
		t.Fatal("blurring TextInput inside touch centered dialog bounced focus back into the input")
	}
}
