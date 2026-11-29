package shell

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/egoist/mygo"
)

func TestAppIconBundledAssetsAndTrayPNG(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{AppIconDefaultLight, AppIconDefaultDark} {
		data := AppIconDockData(variant)
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s dock decode: %v", variant, err)
		}
		if b := img.Bounds(); b.Dx() != 1024 || b.Dy() != 1024 {
			t.Fatalf("%s dock bounds = %v, want 1024x1024", variant, b)
		}
	}
	ctl := New(newFakeHost())
	trayPNG := ctl.CurrentAppIcon().Tray
	img, err := png.Decode(bytes.NewReader(trayPNG))
	if err != nil {
		t.Fatalf("invalid tray icon png: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 36 || b.Dy() != 36 {
		t.Fatalf("tray icon bounds = %v, want 36x36", b)
	}
	if ctl.CurrentAppIconBadge() == nil || len(ctl.CurrentAppIconDockData()) == 0 {
		t.Fatal("expected populated badge and dock icon payload")
	}
}

func TestAppIconDockVisibilityAndNativeHooks(t *testing.T) {
	t.Parallel()
	fh := newFakeHost()
	fh.runtimeReady = true
	ctl := New(fh)
	fh.prefs.Interface.IconLocation = "Dock and menu bar"
	policy := mygo.ActivationPolicyRegular
	var dockCalls, createCalls int
	ctl.AppIcon.Hooks = &AppIconHooks{
		NativeRuntimeReady: func() bool { return true },
		DockPolicy:         func() mygo.ActivationPolicy { return policy },
		SetDockVisible: func(show bool) {
			if show {
				policy = mygo.ActivationPolicyRegular
			} else {
				policy = mygo.ActivationPolicyAccessory
			}
		},
		SetDockIcon: func([]byte) error {
			dockCalls++
			return nil
		},
		CreateTray: func(*AppIconArtwork) (*mygo.Tray, error) {
			createCalls++
			return &mygo.Tray{}, nil
		},
	}
	ctl.SetupTray()
	if dockCalls != 1 || createCalls != 1 || !ctl.DockVisible() {
		t.Fatalf("SetupTray state mismatch: dockCalls=%d createCalls=%d dockVisible=%v", dockCalls, createCalls, ctl.DockVisible())
	}
}
