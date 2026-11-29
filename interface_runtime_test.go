package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestInterfaceSidebarGesturesAndUnavailablePinch(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	tt := newTester(t, a)
	if a.handleSidebarGesture(ui.InputEvent{Kind: ui.InputZoom, Scale: 1.2}) {
		t.Fatal("unavailable pinch was consumed")
	}
	tt.Scroll(150, 80, 90, 0)
	tt.Frame()
	if !a.collapsed {
		t.Fatal("trackpad horizontal swipe did not hide the sidebar")
	}
	a.handleSidebarGesture(ui.InputEvent{Kind: ui.InputScroll, Precise: true, DX: -90, Time: time.Now()})
	tt.Frame()
	if a.collapsed {
		t.Fatal("reverse horizontal swipe did not restore the sidebar")
	}
	if a.handleSidebarGesture(ui.InputEvent{Kind: ui.InputScroll, Precise: true, Mods: ui.Alt, DX: 90}) || a.collapsed {
		t.Fatal("Option-scroll was intercepted")
	}
	if a.handleSidebarGesture(ui.InputEvent{Kind: ui.InputScroll, Precise: true, Momentum: true, DX: 90}) {
		t.Fatal("momentum retriggered the gesture")
	}
	a.prefs.Interface.Trackpad = false
	if a.handleSidebarGesture(ui.InputEvent{Kind: ui.InputScroll, Precise: true, DX: 90}) || a.collapsed {
		t.Fatal("disabled gestures changed sidebar state")
	}
	a.prefs.Interface.Trackpad = true
	a.prefs.Interface.Gesture = "Off"
	if a.handleSidebarGesture(ui.InputEvent{Kind: ui.InputScroll, Precise: true, DX: 90}) || a.collapsed {
		t.Fatal("Off gesture mode changed sidebar state")
	}
}

func TestInterfaceContentRemainsClearWhenInactive(t *testing.T) {
	for _, fullscreen := range []bool{false, true} {
		for _, material := range []int{0, 1} {
			t.Run(fmt.Sprintf("fullscreen=%t/material=%d", fullscreen, material), func(t *testing.T) {
				a := newApp()
				a.prefs.Interface.Language = "zh-Hans"
				a.material = material
				a.winLifecycle.fullScreen = fullscreen
				tt := newTester(t, a)
				tt.SetWindowActive(true)
				tt.Frame()
				labels := []string{a.msg().AgentEmptyNoProjectTitle(), a.msg().AgentEmptyNoProjectBody(), a.msg().AgentAddProject()}
				sample := func() []uint32 {
					img := tt.Image()
					var pixels []uint32
					for _, label := range labels {
						r, ok := tt.Find(label)
						if !ok {
							t.Fatalf("missing content %q", label)
						}
						for y := int(r.Y); y < int(r.Y+r.H); y++ {
							for x := int(r.X); x < int(r.X+r.W); x++ {
								r, g, b, a := img.At(x, y).RGBA()
								pixels = append(pixels, r, g, b, a)
							}
						}
					}
					return pixels
				}
				active := sample()
				for _, focused := range []bool{false, true, false} {
					tt.SetWindowActive(focused)
					tt.Frame()
					if !slices.Equal(active, sample()) {
						t.Fatalf("content changed with window active=%t", focused)
					}
				}
			})
		}
	}
}

func TestInterfaceDynamicIconFollowsColorScheme(t *testing.T) {
	a := newApp()
	a.shell().AppIcon.SystemDark = true
	if !a.shell().CurrentAppIcon().Palette.Dark {
		t.Fatal("automatic scheme did not follow the dark host")
	}
	a.prefs.Interface.Scheme = 1
	a.preferencesChanged()
	if a.shell().CurrentAppIcon().Palette.Dark {
		t.Fatal("Light scheme did not use the light icon on the dark host")
	}
	a.shell().AppIcon.SystemDark = false
	a.prefs.Interface.Scheme = 2
	a.preferencesChanged()
	if !a.shell().CurrentAppIcon().Palette.Dark {
		t.Fatal("Dark scheme did not use the dark icon on the light host")
	}
	a.shell().UpdateAppIcon()
}

func TestInterfaceFocusRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	tt := newTester(t, a)
	for _, name := range []string{"active-content", "inactive-content"} {
		tt.SetWindowActive(name == "active-content")
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		err = png.Encode(f, tt.Image())
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}
