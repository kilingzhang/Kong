//go:build ios || android

package main

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/camera"
	"github.com/egoist/mygo/plugins/imagepicker"
	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

type mobileQRScannerState struct {
	open    bool
	loading bool
	err     string
	cam     *camera.Camera
	offCode func()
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
				a.shell().ActionBlockedToast(a.msg().RemoteScanQR(), err.Error())
				return
			}
			if !granted {
				return
			}
			if a.win == nil || a.win.IsDestroyed() {
				return
			}
			cam, camErr := camera.New(a.win, camera.Options{ScanCodes: true})
			if camErr != nil {
				a.shell().ActionBlockedToast(a.msg().RemoteScanQR(), camErr.Error())
				return
			}
			a.closeMobileQRScanner()
			a.subsystems.qrScanner.cam = cam
			a.subsystems.qrScanner.open = true
			a.subsystems.qrScanner.offCode = cam.OnCode(func(code string) {
				if _, err := kongrpc.ParsePairingCode(code); err != nil {
					return
				}
				a.closeMobileQRScanner()
				a.subsystems.devices.PairRemoteHostFromInput(code)
			})
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) closeMobileQRScanner() {
	if a.subsystems.qrScanner.offCode != nil {
		a.subsystems.qrScanner.offCode()
		a.subsystems.qrScanner.offCode = nil
	}
	if a.subsystems.qrScanner.cam != nil {
		a.subsystems.qrScanner.cam.Destroy()
		a.subsystems.qrScanner.cam = nil
	}
	a.subsystems.qrScanner.open = false
	a.subsystems.qrScanner.loading = false
}

func (a *app) renderPlatformQRScanner(c *ui.Context, p kit.Palette) {
	if !a.subsystems.qrScanner.open {
		return
	}
	tx := a.tx(c)
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.wsCtrl().UpdateViewportProfile(c)
	}
	_, contentBg, _, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
	dialog := ui.DialogBase(c.Key("mobile-qr-scanner"), &a.subsystems.qrScanner.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.56))
		sheet, bodyMaxH := a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Column().Clip().Background(contentBg).
			Shadow(0, 20, 52, 0, ui.RGBA(0, 0, 0, 0.32)).Gap(12).Label(tx.RemoteScanQR())
		if !sheet {
			panel.Height(min(max(240, vp.UsableH-32), 480))
		}
		a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: p.BorderStrong, DesktopRadius: 16, TopPad: 16, HorizPad: 16, BottomPad: 16})
		if a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "mobile-qr-scanner", Sheet: sheet, Open: &a.subsystems.qrScanner.open, OnDismiss: a.closeMobileQRScanner, BaseAlpha: 0.56, BorderColor: p.BorderStrong}) {
			return
		}
		camH := max(float32(180), min(float32(320), bodyMaxH))
		panel.Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Shrink(0).Children(func() {
				ui.Text(c, tx.RemoteScanQR()).FontSize(16).FontWeight(600).TextColor(p.Text).Grow(1)
				kit.SettingsHeaderActionButton(c, "qr-scan-cancel", p, tx.ServerCancel()).OnClick(a.closeMobileQRScanner)
			})
			ui.Box(c.Key("qr-camera-frame")).Grow(1).FillWidth().MinHeight(camH).Radius(12).Clip().
				Background(ui.RGB(0, 0, 0)).Border(1.5, p.Accent.Alpha(0.65)).Children(func() {
				if a.subsystems.qrScanner.cam != nil {
					ui.WebView(c, a.subsystems.qrScanner.cam).Fill()
				}
			})
			ui.Text(c, tx.RemoteScanQRHint()).FontSize(12).TextColor(p.Muted)
			services := c.Services()
			kit.SettingsButton(c, "qr-scan-paste", p, tx.RemotePastePairing()).FillWidth().MinHeight(44).OnClick(func() {
				clip := services.ReadClipboard()
				a.closeMobileQRScanner()
				a.subsystems.devices.PairRemoteHostFromInput(clip)
			})
		})
	})
	if dialog.Dismissed() {
		a.closeMobileQRScanner()
	}
}

func (a *app) openSettings() {
	a.settings.Nav.ShowCategories = a.viewport.IsCompactOrShort()
	a.settings.Window.InWindowOpen = true
	a.invalidateAllWindows()
}

func (a *app) renderPlatformSettings(c *ui.Context, p kit.Palette) {
	a.renderInWindowSettings(c, p)
}

func (*app) openRemoteDesktopWindow(string) bool        { return false }
func (*app) closeRemoteDesktopWindow()                  {}
func (*app) toggleRemoteDesktopFullScreen()             {}
func (*app) isRemoteDesktopFullScreen() bool            { return false }
func (*app) resizeRemoteDesktopWindowToAspect(int, int) {}

func (a *app) bindPlatformAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element, blockID string) {
	a.chatCtrl().BindMobileAttachmentPickerSheet(c, p, btn, blockID)
}

func (a *app) bindFeedbackAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element) {
	tx := a.msg()
	fileIc := kit.FileDocIcon
	photoIc := kit.FileImageIcon
	cameraIc := kit.RDCameraIcon
	items := []kit.ActionSheetItem{
		{
			Label: tx.AgentAttachPhotos(),
			Icon:  &photoIc,
			Run:   func() { a.feedbackPickImages(false) },
		},
		{
			Label: tx.AgentAttachTakePhoto(),
			Icon:  &cameraIc,
			Run:   func() { a.feedbackPickImages(true) },
		},
		{
			Label: tx.AgentAttachChooseFiles(),
			Icon:  &fileIc,
			Run:   func() { a.shell().OpenFeedbackFilePicker() },
		},
	}
	a.wsCtrl().AttachAdaptiveMenuButton(c, p, btn, "feedback-attach-picker-sheet", tx.FeedbackAddAttachmentsAction(), items)
}

func (a *app) feedbackPickImages(camera bool) {
	go func() {
		var paths []string
		var err error
		if camera {
			pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Second)
			granted, permErr := ensureMobileCameraPermission(pctx)
			pcancel()
			if permErr != nil {
				a.agentRunOnMain(func() {
					tx := a.msg()
					a.shell().ActionBlockedToast(tx.AgentAttachTakePhoto(), permErr.Error())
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
		}
		if err != nil {
			a.agentRunOnMain(func() {
				tx := a.msg()
				a.shell().ActionBlockedToast(tx.FeedbackAddAttachmentsAction(), err.Error())
			})
			return
		}
		a.agentRunOnMain(func() { a.shell().AddFeedbackAttachments(paths...) })
	}()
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
	go func() {
		var paths []string
		var err error
		if camera {
			pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Second)
			granted, permErr := ensureMobileCameraPermission(pctx)
			pcancel()
			if permErr != nil {
				a.agentRunOnMain(func() {
					tx := a.msg()
					a.shell().ActionBlockedToast(tx.AgentAttachTakePhoto(), permErr.Error())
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
		}
		if err != nil {
			a.agentRunOnMain(func() {
				tx := a.msg()
				a.shell().ActionBlockedToast(tx.AgentAttachFiles(), err.Error())
			})
			return
		}
		a.agentRunOnMain(func() { a.chatCtrl().AgentAttachFiles(blockID, paths...) })
	}()
}
