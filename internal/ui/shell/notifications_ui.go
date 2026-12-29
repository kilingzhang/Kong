package shell

import (
	"context"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (ctl *Controller) NotificationPermission() (string, string, error) {
	return ctl.Notices.Permission, ctl.Notices.Problem, ctl.Notices.PermissionErr
}

func (ctl *Controller) SetNotificationPositionPreview(pos int, previewTitle, label string) {
	n := &ctl.Notices
	n.Mu.Lock()
	n.PreviewPos = pos
	n.InstanceSeq++
	n.Expanded = false
	n.Toast = &ActivityEvent{ID: "notif-pos-preview", Title: previewTitle, Body: label, Status: "info"}
	n.hasToast.Store(true)
	n.ShownAt = time.Time{}
	n.PendingReveal = true
	n.Until = time.Now().Add(4 * time.Second)
	n.Mu.Unlock()
	ctl.host.RefreshMain()
}

func (ctl *Controller) NotificationOverlay(c *ui.Context, p kit.Palette) {
	if !ctl.Notices.hasToast.Load() {
		return
	}
	tx := ctl.host.Messages(c)
	ctl.Notices.Mu.Lock()
	var ev ActivityEvent
	hasToast := ctl.Notices.Toast != nil
	if hasToast {
		ev = *ctl.Notices.Toast
		if ctl.Notices.Toast.Progress != nil {
			pv := *ctl.Notices.Toast.Progress
			ev.Progress = &pv
		}
	}
	previewPos := ctl.Notices.PreviewPos
	until := ctl.Notices.Until
	seq := ctl.Notices.InstanceSeq
	expanded := ctl.Notices.Expanded
	var shownAt time.Time
	expired := !hasToast || (!ev.Persist && time.Now().After(until))
	if !expired && previewPos < 0 {
		status, _ := ctl.host.Prefs().Notifications.ActivityPolicy(ev.Status, ev.Progress != nil)
		expired = !ctl.host.Prefs().Notifications.Tabs || status == nil || !status.Enabled || !status.Tabs
	}
	if !expired {
		if ctl.Notices.PendingReveal || ctl.Notices.ShownAt.IsZero() {
			ctl.Notices.ShownAt = c.Now()
			ctl.Notices.PendingReveal = false
		}
		shownAt = ctl.Notices.ShownAt
	}
	ctl.Notices.Mu.Unlock()
	if expired {
		return
	}
	title, body := ev.Title, ev.Body
	if previewPos >= 0 {
		title = tx.NotifPreviewTitle()
		body = ctl.host.NotificationPositionLabel(tx, previewPos)
	}
	disableMotion := ctl.host.MotionDisabled(c)
	vp := ctl.host.Viewport()
	if vp.WindowW == 0 {
		vp = ctl.host.UpdateViewportProfile(c)
	}
	pos, topPad := ctl.noticePlace(vp)
	rightPad := max(float32(16), vp.SafeRight+8)
	bottomPad := max(float32(16), vp.SafeBottom+8)
	leftPad := max(float32(16), vp.SafeLeft+8)
	availW := max(float32(180), vp.WindowW-leftPad-rightPad)
	overlay := ui.Column(c.Key("activity-notification")).Absolute().Left(0).Right(0).Top(0).Bottom(0).
		Padding(topPad, rightPad, bottomPad, leftPad).PassThrough()
	if pos < 3 {
		overlay.Justify(ui.Start)
	} else {
		overlay.Justify(ui.End)
	}
	switch pos % 3 {
	case 0:
		overlay.AlignItems(ui.Start)
	case 1:
		overlay.AlignItems(ui.Center)
	case 2:
		overlay.AlignItems(ui.End)
	}
	var lead func(*ui.Context)
	if ev.Face != nil {
		lead = func(c *ui.Context) { kit.RenderBotFace(c, *ev.Face, kit.PillIndicatorSize).Shrink(0) }
	}
	overlay.Children(func() {
		var needHoldTimer bool
		kit.RenderPillToastCard(c, kit.PillToastCardArgs{
			Palette:     p,
			CardKey:     "activity-notification-card",
			InstanceSeq: seq,
			Model: kit.PillToastModel{
				ID:               ev.ID,
				Title:            title,
				Body:             body,
				Status:           ev.Status,
				Progress:         ev.Progress,
				ActionLabel:      ev.ActionLabel,
				OnAction:         ev.OnAction,
				KeepOpenOnAction: ev.KeepOpenOnAction,
				HideClose:        ev.HideClose,
				Lead:             lead,
				Open:             ev.Message,
				OnClose: func() {
					ctl.Notices.Mu.Lock()
					ctl.Notices.Toast = nil
					ctl.Notices.hasToast.Store(false)
					ctl.Notices.PreviewPos = -1
					ctl.Notices.Expanded = false
					ctl.Notices.PendingReveal = false
					ctl.Notices.ShownAt = time.Time{}
					ctl.Notices.Mu.Unlock()
					ctl.ClearActivity(ev.ID)
				},
			},
			Expanded: expanded,
			OnToggleExpand: func() {
				ctl.Notices.Mu.Lock()
				if ctl.Notices.Toast != nil && ctl.Notices.InstanceSeq == seq {
					ctl.Notices.Expanded = !ctl.Notices.Expanded
				}
				ctl.Notices.Mu.Unlock()
			},
			CloseLabel:    tx.NotifDismiss(),
			ExpandHint:    tx.PillExpandDetails(),
			CollapseHint:  tx.PillCollapseDetails(),
			Pos:           pos,
			ShownAt:       shownAt,
			DisableMotion: disableMotion,
			GlassMaterial: *ctl.host.MaterialPtr() == 0,
			SheetAnim:     ctl.host.GestureSheetAnim(c),
			AvailW:        availW,
			OnHoverOrFocus: func(held bool) {
				if !held || ev.Persist || previewPos >= 0 {
					return
				}
				minUntil := time.Now().Add(1500 * time.Millisecond)
				ctl.Notices.Mu.Lock()
				if ctl.Notices.Toast != nil && ctl.Notices.InstanceSeq == seq {
					if ctl.Notices.Until.Before(minUntil) {
						ctl.Notices.Until = minUntil
					}
					if ctl.Notices.HoldRefreshAt.Before(minUntil) {
						ctl.Notices.HoldRefreshAt = minUntil.Add(120 * time.Millisecond)
						needHoldTimer = true
					}
				}
				ctl.Notices.Mu.Unlock()
			},
		})
		if needHoldTimer {
			time.AfterFunc(1700*time.Millisecond, func() { mygo.RunOnMain(ctl.host.RefreshMain) })
		}
	})
}

// StartPillDemoWorkflow drives the Lenso-style multi-stage interactive update pill
// sequence when KONG_DEMO_PILL_WORKFLOW=1 is set for remote GUI acceptance checks.
func (ctl *Controller) StartPillDemoWorkflow() {
	if ctl == nil {
		return
	}
	tx := ctl.host.Messages(nil)
	const demoID = "kong-pill-demo"
	stage := strings.TrimSpace(os.Getenv("KONG_DEMO_PILL_STAGE"))
	autoAdvance := os.Getenv("KONG_DEMO_PILL_AUTO") == "1"
	var startDownload func()
	startDownload = func() {
		go func() {
			for pct := 0; pct <= 100; pct += 16 {
				if pct > 100 {
					pct = 100
				}
				val := float64(pct)
				mygo.RunOnMain(func() {
					ctl.HandleActivity(ActivityEvent{
						ID:       demoID,
						Title:    tx.PillDemoDownloading(),
						Status:   "progress",
						Progress: &val,
						Persist:  true,
					})
				})
				time.Sleep(110 * time.Millisecond)
			}
			val := 100.0
			mygo.RunOnMain(func() {
				ctl.HandleActivity(ActivityEvent{
					ID:       demoID,
					Title:    tx.PillDemoDownloading(),
					Status:   "progress",
					Progress: &val,
					Persist:  true,
				})
			})
			time.Sleep(240 * time.Millisecond)
			mygo.RunOnMain(func() {
				ctl.HandleActivity(ActivityEvent{
					ID:          demoID,
					Title:       tx.PillDemoInstalled(),
					Body:        tx.PillDemoInstalledBody(),
					Status:      "done",
					ActionLabel: tx.PillDemoRelaunch(),
					Persist:     true,
				})
			})
		}()
	}
	switch stage {
	case "available":
		ctl.HandleActivity(ActivityEvent{
			ID:               demoID,
			Title:            tx.PillDemoAvailable(),
			Status:           "available",
			ActionLabel:      tx.PillDemoDownload(),
			KeepOpenOnAction: true,
			OnAction:         startDownload,
			Persist:          true,
		})
		return
	case "progress":
		pct := 48.0
		ctl.HandleActivity(ActivityEvent{
			ID:       demoID,
			Title:    tx.PillDemoDownloading(),
			Status:   "progress",
			Progress: &pct,
			Persist:  true,
		})
		return
	case "done":
		ctl.HandleActivity(ActivityEvent{
			ID:          demoID,
			Title:       tx.PillDemoInstalled(),
			Body:        tx.PillDemoInstalledBody(),
			Status:      "done",
			ActionLabel: tx.PillDemoRelaunch(),
			Persist:     true,
		})
		return
	}
	ctl.HandleActivity(ActivityEvent{
		ID:      demoID,
		Title:   tx.PillDemoChecking(),
		Status:  "working",
		Persist: true,
	})
	if stage == "checking" {
		return
	}
	time.AfterFunc(950*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			ctl.HandleActivity(ActivityEvent{
				ID:               demoID,
				Title:            tx.PillDemoAvailable(),
				Status:           "available",
				ActionLabel:      tx.PillDemoDownload(),
				KeepOpenOnAction: true,
				OnAction:         startDownload,
				Persist:          true,
			})
			if autoAdvance {
				time.AfterFunc(950*time.Millisecond, startDownload)
			}
		})
	})
}

// RunNotificationPermissionAction prompts only after the user asks for it.
// Querying the current state stays passive.
func (ctl *Controller) RunNotificationPermissionAction(c *ui.Context) {
	svc, err := ctl.notificationService()
	if err != nil {
		c.Toast(err.Error())
		return
	}
	tx := ctl.host.Messages(c)
	testTitle := tx.NotifTestTitle()
	testBody := tx.NotifTestBody()
	state := ctl.Notices.Permission
	go func() {
		next := state
		var err error
		var notifyErr error
		switch state {
		case "not-determined":
			next, err = svc.RequestAuthorization(context.Background())
		case "denied":
			err = svc.OpenSettings(context.Background())
		default:
			next, err = svc.Authorization(context.Background())
			if err == nil && next == "authorized" {
				notifyErr = ctl.sendSystemNotification(mygo.NotificationOptions{
					Title:  testTitle,
					Body:   testBody,
					Silent: true,
				})
			}
		}
		ctl.runNoticesOnMain(func() {
			if err != nil {
				ctl.Notices.Permission = ""
				ctl.Notices.PermissionErr = err
				ctl.Notices.Problem = ""
			} else {
				if next != "" {
					ctl.Notices.Permission = next
				}
				ctl.Notices.PermissionErr = nil
				if notifyErr != nil {
					if notificationPermissionDenied(notifyErr) {
						ctl.Notices.Permission = "denied"
						ctl.Notices.Problem = ""
					} else {
						ctl.Notices.Problem = notifyErr.Error()
					}
				} else {
					ctl.Notices.Problem = ""
				}
			}
			ctl.host.InvalidateSettingsWindow()
		})
	}()
}

// RefreshNotificationPermission reads system authorization once when settings opens.
func (ctl *Controller) RefreshNotificationPermission() {
	if runtime.GOOS != "darwin" {
		return
	}
	svc, err := ctl.notificationService()
	if err != nil {
		ctl.Notices.Permission = ""
		ctl.Notices.PermissionErr = err
		return
	}
	go func() {
		state, err := svc.Authorization(context.Background())
		mygo.RunOnMain(func() {
			if err != nil {
				ctl.Notices.Permission = ""
				ctl.Notices.PermissionErr = err
			} else {
				ctl.Notices.Permission = state
				ctl.Notices.PermissionErr = nil
			}
			ctl.host.InvalidateSettingsWindow()
		})
	}()
}

func (ctl *Controller) NotificationPreferencesChanged() {
	ctl.host.PreferencesChanged()
	p := ctl.host.Prefs().Notifications
	ctl.Notices.Mu.Lock()
	for id, e := range ctl.Notices.Events {
		s, _ := p.ActivityPolicy(e.Status, e.Progress != nil)
		if s == nil || !s.Enabled {
			delete(ctl.Notices.Events, id)
			delete(ctl.Notices.EventUntil, id)
		}
	}
	if ctl.Notices.Toast != nil {
		s, _ := p.ActivityPolicy(ctl.Notices.Toast.Status, ctl.Notices.Toast.Progress != nil)
		if s == nil || !s.Enabled || !p.Tabs || !s.Tabs {
			ctl.Notices.Toast = nil
			ctl.Notices.hasToast.Store(false)
			ctl.Notices.PreviewPos = -1
			ctl.Notices.Expanded = false
			ctl.Notices.PendingReveal = false
			ctl.Notices.ShownAt = time.Time{}
		}
	}
	count := ctl.notificationDockCountLocked()
	ctl.Notices.Mu.Unlock()
	if ctl.host.MainWindow() == nil {
		return
	}
	mygo.App.SetBadgeCount(count)
	ctl.host.RefreshMain()
}
