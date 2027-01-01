//go:build ios || android

package main

import (
	"context"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/camera"
	"github.com/egoist/mygo/plugins/imagepicker"
	"github.com/egoist/mygo/plugins/permissionflow"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type mobileQRScannerState struct {
	open    bool
	loading bool
	err     string
	cam     *camera.Camera
}

func ensureMobileCameraPermission(ctx context.Context) (bool, error) {
	st, err := permissionflow.Check(permissionflow.Camera)
	if err == nil && st != permissionflow.Granted {
		st, err = permissionflow.Request(ctx, permissionflow.Camera)
		if err == nil && st != permissionflow.Granted {
			go func() {
				gctx, gcancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer gcancel()
				_, _ = permissionflow.Guide(gctx, permissionflow.Camera, permissionflow.GuideOptions{})
			}()
		}
	}
	if err != nil {
		return false, err
	}
	return st == permissionflow.Granted, nil
}

func ensureMobilePhotosPermission(ctx context.Context) bool {
	st, err := permissionflow.Check(permissionflow.Photos)
	if err == nil && st == permissionflow.Granted {
		return true
	}
	if err == nil && st != permissionflow.Denied {
		st, err = permissionflow.Request(ctx, permissionflow.Photos)
		if err == nil && st == permissionflow.Granted {
			return true
		}
	}
	return false
}

func (a *app) openMobileQRScanner() {
	if a.subsystems.qrScanner.open || a.subsystems.qrScanner.loading {
		return
	}
	a.subsystems.qrScanner.loading = true
	a.subsystems.qrScanner.err = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		granted, err := ensureMobileCameraPermission(ctx)
		mygo.RunOnMain(func() {
			a.subsystems.qrScanner.loading = false
			if err != nil {
				a.shell().ActionBlockedToast(a.tx().RemoteScanQR(), err.Error())
				return
			}
			if !granted {
				return
			}
			if a.win == nil || a.win.IsDestroyed() {
				return
			}
			cam, camErr := camera.New(a.win, camera.Options{OnCode: func(code camera.Code) {
				if _, err := kongproto.ParseJoinLink(code.Text); err != nil {
					return
				}
				a.closeMobileQRScanner()
				a.subsystems.devices.JoinWithLink(code.Text)
				a.invalidateAllWindows()
			}})
			if camErr != nil {
				a.shell().ActionBlockedToast(a.tx().RemoteScanQR(), camErr.Error())
				return
			}
			a.closeMobileQRScanner()
			a.subsystems.qrScanner.cam = cam
			a.subsystems.qrScanner.open = true
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) closeMobileQRScanner() {
	if a.subsystems.qrScanner.cam != nil {
		a.subsystems.qrScanner.cam.Destroy()
		a.subsystems.qrScanner.cam = nil
	}
	a.subsystems.qrScanner.open = false
	a.subsystems.qrScanner.loading = false
}

// renderPlatformQRScanner shows what the camera sees, to scan the code another
// device shows.
func (a *app) renderPlatformQRScanner(p kit.Palette) {
	tx, scanner := a.tx(), &a.subsystems.qrScanner
	_, ground, _, _, _, _, _, _ := kit.AppSettingsSurfaces(kit.IsDark(), p)
	kit.Dialog(live.Field(func() *bool { return &scanner.open }), kit.DialogOpts{
		Key: "mobile-qr-scanner", Title: tx.RemoteScanQR(), Width: 420, Radius: 16, Top: 16, Side: 16, Bottom: 16, Gap: 12,
		Ground: ground, Edge: p.BorderStrong, Shade: 0.56, Shut: a.closeMobileQRScanner,
	}, func(panel ui.Element, room kit.DialogRoom) {
		if !room.Sheet {
			panel.Style(s.Height(live.Of(func() float32 { return min(max(240, a.viewport.UsableH-32), 480) })))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Text(tx.RemoteScanQR()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1))
			kit.SettingsHeaderActionButton("qr-scan-cancel", p, tx.ServerCancel()).OnClick(a.closeMobileQRScanner)
		})
		ui.Box().Key("qr-camera-frame").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(live.Of(func() float32 { return max(180, min(320, room.Height())) })),
			s.Radius(12), s.Overflow(s.Clip), s.Background(s.RGB(0, 0, 0)), s.BorderWidth(1.5), s.BorderColor(p.Accent.Alpha(0.65))).Children(func() {
			live.From(func() *camera.Camera { return scanner.cam }, func(cam *camera.Camera) {
				if cam != nil {
					ui.WebView(cam).Style(s.Width(s.Fill), s.Height(s.Fill))
				}
			})
		})
		ui.Text(tx.RemoteScanQRHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		kit.SettingsButton("qr-scan-paste", p, tx.DevicesJoinPasteLink()).Style(s.Width(s.Fill), s.MinHeight(44)).OnClick(func() {
			link := ui.Current().Clipboard().Text()
			a.closeMobileQRScanner()
			a.subsystems.devices.JoinWithLink(link)
		})
	})
}

func (a *app) openSettings() {
	a.gwMgr().RefreshServerStatus()
	a.settingsCtrl().OpenInWindow()
	a.settingsCtrl().RefreshActiveSettingsTargetData(false)
	a.invalidateAllWindows()
}

func (a *app) renderPlatformSettings(p kit.Palette) {
	a.settingsCtrl().RenderInWindow(p)
}

func (*app) openRemoteDesktopWindow(string) bool        { return false }
func (*app) closeRemoteDesktopWindow()                  {}
func (*app) toggleRemoteDesktopFullScreen()             {}
func (*app) isRemoteDesktopFullScreen() bool            { return false }
func (*app) resizeRemoteDesktopWindowToAspect(int, int) {}

func (a *app) bindPlatformAttachmentPicker(p kit.Palette, btn ui.Element, blockID string) {
	a.chatCtrl().BindMobileAttachmentPickerSheet(p, btn, blockID)
}

func (a *app) bindFeedbackAttachmentPicker(p kit.Palette, btn ui.Element) {
	a.bindFeedbackAttachmentSheet(p, btn)
}

func (a *app) feedbackPickImages(camera bool) {
	a.pickPictures(camera, a.tx().FeedbackAddAttachmentsAction(), func(paths []string) { a.shell().AddFeedbackAttachments(paths...) })
}

func mobilePhotoLibraryPickerOptions() imagepicker.Options {
	return imagepicker.Options{
		Kind:  imagepicker.Any,
		Limit: -1,
	}
}

func mobileCameraCaptureOptions() imagepicker.Options {
	return imagepicker.Options{
		Kind: imagepicker.Any,
	}
}

func (a *app) agentPickImages(blockID string, camera bool) {
	a.pickPictures(camera, a.tx().AgentAttachFiles(), func(paths []string) { a.chatCtrl().AgentAttachFiles(blockID, paths...) })
}

// pickPhotos asks for photos and videos from the phone's library.
func (a *app) pickPhotos(what string, receive func([]string)) { a.pickPictures(false, what, receive) }

// pickPictures asks for photos and videos, from the camera or the phone's
// library, and hands on what the user chose. what names it in a message when
// that fails.
func (a *app) pickPictures(camera bool, what string, receive func([]string)) {
	go func() {
		var paths []string
		var err error
		if camera {
			pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Second)
			granted, permErr := ensureMobileCameraPermission(pctx)
			pcancel()
			if permErr != nil {
				a.agentRunOnMain(func() {
					a.shell().ActionBlockedToast(a.tx().AgentAttachTakePhoto(), permErr.Error())
				})
				return
			}
			if !granted {
				return
			}
			var path string
			path, err = imagepicker.CaptureWithOptions(context.Background(), mobileCameraCaptureOptions())
			if path != "" {
				paths = []string{path}
			}
		} else {
			paths, err = imagepicker.Pick(context.Background(), mobilePhotoLibraryPickerOptions())
			if runtime.GOOS == "ios" {
				paths = libraryNames(paths)
			}
		}
		a.agentRunOnMain(func() {
			if err != nil {
				a.shell().ActionBlockedToast(what, err.Error())
			} else if len(paths) > 0 {
				receive(paths)
			}
		})
	}()
}

// pickBotPicture asks for one picture from the phone's library.
func (a *app) pickBotPicture(onPick func(data []byte)) {
	go func() {
		paths, err := imagepicker.Pick(context.Background(), imagepicker.Options{Kind: imagepicker.Images, Limit: 1})
		a.usePickedPicture(paths, err, onPick)
	}()
}

// runScreenApp is a desktop's (screen_app.go): a phone has one app, one screen.
func runScreenApp() int { return 1 }
