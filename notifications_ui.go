package main

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"os"
	"runtime"
	"strings"
	"time"

	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func (a *app) notificationOverlay(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	a.subsystems.notices.mu.Lock()
	var ev ActivityEvent
	hasToast := a.subsystems.notices.toast != nil
	if hasToast {
		ev = *a.subsystems.notices.toast
		if a.subsystems.notices.toast.Progress != nil {
			pv := *a.subsystems.notices.toast.Progress
			ev.Progress = &pv
		}
	}
	previewPos := a.subsystems.notices.previewPos
	until := a.subsystems.notices.until
	seq := a.subsystems.notices.instanceSeq
	expanded := a.subsystems.notices.expanded
	var shownAt time.Time
	expired := !hasToast || (!ev.Persist && time.Now().After(until))
	if !expired && previewPos < 0 {
		status, _ := a.prefs.Notifications.ActivityPolicy(ev.Status, ev.Progress != nil)
		expired = !a.prefs.Notifications.Tabs || status == nil || !status.Enabled || !status.Tabs
	}
	if !expired {
		if a.subsystems.notices.pendingReveal || a.subsystems.notices.shownAt.IsZero() {
			a.subsystems.notices.shownAt = c.Now()
			a.subsystems.notices.pendingReveal = false
		}
		shownAt = a.subsystems.notices.shownAt
	}
	a.subsystems.notices.mu.Unlock()
	if expired {
		return
	}
	title, body := ev.Title, ev.Body
	if previewPos >= 0 {
		title = tx.NotifPreviewTitle()
		body = settingsui.NotificationPositionLabel(tx, previewPos)
	}
	pos := a.prefs.Notifications.Position
	disableMotion := a.pillMotionDisabled(c)
	vp := a.viewport
	if vp.WindowW == 0 {
		vp = a.updateViewportProfile(c)
	}
	topPad := max(float32(16), vp.SafeTop+8)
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
				OnClose: func() {
					a.subsystems.notices.mu.Lock()
					a.subsystems.notices.toast = nil
					a.subsystems.notices.previewPos = -1
					a.subsystems.notices.expanded = false
					a.subsystems.notices.pendingReveal = false
					a.subsystems.notices.shownAt = time.Time{}
					a.subsystems.notices.mu.Unlock()
					a.ClearActivity(ev.ID)
				},
			},
			Expanded: expanded,
			OnToggleExpand: func() {
				a.subsystems.notices.mu.Lock()
				if a.subsystems.notices.toast != nil && a.subsystems.notices.instanceSeq == seq {
					a.subsystems.notices.expanded = !a.subsystems.notices.expanded
				}
				a.subsystems.notices.mu.Unlock()
			},
			CloseLabel:    tx.NotifDismiss(),
			ExpandHint:    tx.PillExpandDetails(),
			CollapseHint:  tx.PillCollapseDetails(),
			Pos:           pos,
			ShownAt:       shownAt,
			DisableMotion: disableMotion,
			GlassMaterial: a.material == 0,
			SheetAnim:     a.gestureSheetAnim(c),
			AvailW:        availW,
			OnHoverOrFocus: func(held bool) {
				if !held || ev.Persist || previewPos >= 0 {
					return
				}
				minUntil := time.Now().Add(1500 * time.Millisecond)
				a.subsystems.notices.mu.Lock()
				if a.subsystems.notices.toast != nil && a.subsystems.notices.instanceSeq == seq {
					if a.subsystems.notices.until.Before(minUntil) {
						a.subsystems.notices.until = minUntil
					}
					if a.subsystems.notices.holdRefreshAt.Before(minUntil) {
						a.subsystems.notices.holdRefreshAt = minUntil.Add(120 * time.Millisecond)
						needHoldTimer = true
					}
				}
				a.subsystems.notices.mu.Unlock()
			},
		})
		if needHoldTimer {
			time.AfterFunc(1700*time.Millisecond, func() { mygo.RunOnMain(a.refreshMain) })
		}
	})
}

// startPillDemoWorkflow drives the Lenso-style multi-stage interactive update pill
// sequence when KONG_DEMO_PILL_WORKFLOW=1 is set for remote GUI acceptance checks.
func (a *app) startPillDemoWorkflow() {
	if a == nil {
		return
	}
	tx := a.msg()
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
					a.HandleActivity(ActivityEvent{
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
				a.HandleActivity(ActivityEvent{
					ID:       demoID,
					Title:    tx.PillDemoDownloading(),
					Status:   "progress",
					Progress: &val,
					Persist:  true,
				})
			})
			time.Sleep(240 * time.Millisecond)
			mygo.RunOnMain(func() {
				a.HandleActivity(ActivityEvent{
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
		a.HandleActivity(ActivityEvent{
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
		a.HandleActivity(ActivityEvent{
			ID:       demoID,
			Title:    tx.PillDemoDownloading(),
			Status:   "progress",
			Progress: &pct,
			Persist:  true,
		})
		return
	case "done":
		a.HandleActivity(ActivityEvent{
			ID:          demoID,
			Title:       tx.PillDemoInstalled(),
			Body:        tx.PillDemoInstalledBody(),
			Status:      "done",
			ActionLabel: tx.PillDemoRelaunch(),
			Persist:     true,
		})
		return
	}
	a.HandleActivity(ActivityEvent{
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
			a.HandleActivity(ActivityEvent{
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

// runNotificationPermissionAction prompts only after the user asks for it.
// Querying the current state stays passive.
func (a *app) runNotificationPermissionAction(c *ui.Context) {
	svc, err := a.notificationService()
	if err != nil {
		c.Toast(err.Error())
		return
	}
	tx := a.tx(c)
	testTitle := tx.NotifTestTitle()
	testBody := tx.NotifTestBody()
	state := a.subsystems.notices.permission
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
				notifyErr = a.sendSystemNotification(mygo.NotificationOptions{
					Title:  testTitle,
					Body:   testBody,
					Silent: true,
				})
			}
		}
		a.runNoticesOnMain(func() {
			if err != nil {
				a.subsystems.notices.permission = ""
				a.subsystems.notices.permissionErr = err
				a.subsystems.notices.problem = ""
			} else {
				if next != "" {
					a.subsystems.notices.permission = next
				}
				a.subsystems.notices.permissionErr = nil
				if notifyErr != nil {
					if notificationPermissionDenied(notifyErr) {
						a.subsystems.notices.permission = "denied"
						a.subsystems.notices.problem = ""
					} else {
						a.subsystems.notices.problem = notifyErr.Error()
					}
				} else {
					a.subsystems.notices.problem = ""
				}
			}
			if a.winLifecycle.settingsWin != nil {
				a.winLifecycle.settingsWin.Invalidate()
			}
		})
	}()
}

// refreshNotificationPermission reads system authorization once when settings opens.
func (a *app) refreshNotificationPermission() {
	if runtime.GOOS != "darwin" {
		return
	}
	svc, err := a.notificationService()
	if err != nil {
		a.subsystems.notices.permission = ""
		a.subsystems.notices.permissionErr = err
		return
	}
	go func() {
		state, err := svc.Authorization(context.Background())
		mygo.RunOnMain(func() {
			if err != nil {
				a.subsystems.notices.permission = ""
				a.subsystems.notices.permissionErr = err
			} else {
				a.subsystems.notices.permission = state
				a.subsystems.notices.permissionErr = nil
			}
			if a.winLifecycle.settingsWin != nil {
				a.winLifecycle.settingsWin.Invalidate()
			}
		})
	}()
}

func (a *app) notificationPreferencesChanged() {
	a.preferencesChanged()
	p := a.prefs.Notifications
	a.subsystems.notices.mu.Lock()
	for id, e := range a.subsystems.notices.events {
		s, _ := p.ActivityPolicy(e.Status, e.Progress != nil)
		if s == nil || !s.Enabled {
			delete(a.subsystems.notices.events, id)
			delete(a.subsystems.notices.eventUntil, id)
		}
	}
	if a.subsystems.notices.toast != nil {
		s, _ := p.ActivityPolicy(a.subsystems.notices.toast.Status, a.subsystems.notices.toast.Progress != nil)
		if s == nil || !s.Enabled || !p.Tabs || !s.Tabs {
			a.subsystems.notices.toast = nil
			a.subsystems.notices.previewPos = -1
			a.subsystems.notices.expanded = false
			a.subsystems.notices.pendingReveal = false
			a.subsystems.notices.shownAt = time.Time{}
		}
	}
	count := a.notificationDockCountLocked()
	a.subsystems.notices.mu.Unlock()
	if a.win == nil {
		return
	}
	mygo.App.SetBadgeCount(count)
	a.refreshMain()
}
