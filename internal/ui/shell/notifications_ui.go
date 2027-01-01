package shell

import (
	"context"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	n.Until = time.Now().Add(4 * time.Second)
	n.Mu.Unlock()
	ctl.host.RefreshMain()
}

// notice is what the notice in the window says at now: the InstanceSeq of it, or
// 0 while there is none.
func (ctl *Controller) notice(now time.Time) (seq uint64, ev ActivityEvent) {
	n := &ctl.Notices
	n.Mu.Lock()
	defer n.Mu.Unlock()
	if n.Toast == nil || !n.Toast.Persist && n.held != n.InstanceSeq && now.After(n.Until) {
		return 0, ev
	}
	ev = *n.Toast
	if n.PreviewPos >= 0 {
		tx := ctl.host.Tx()
		ev.Title, ev.Body = tx.NotifPreviewTitle(), ctl.host.NotificationPositionLabel(tx, n.PreviewPos)
		return n.InstanceSeq, ev
	}
	prefs := &ctl.host.Prefs().Notifications
	if status, _ := prefs.ActivityPolicy(ev.Status, ev.Progress != nil); !prefs.Tabs || status == nil || !status.Enabled || !status.Tabs {
		return 0, ev
	}
	return n.InstanceSeq, ev
}

// noticeLeft is how long the notice in the window still shows, or zero while it
// does not go by itself.
func (ctl *Controller) noticeLeft(now time.Time) time.Duration {
	n := &ctl.Notices
	n.Mu.Lock()
	defer n.Mu.Unlock()
	if n.Toast == nil || n.Toast.Persist || n.held == n.InstanceSeq {
		return 0
	}
	return max(0, n.Until.Sub(now)+time.Millisecond)
}

// holdNotice keeps the notice seq while the user looks at it, and a moment longer.
func (ctl *Controller) holdNotice(seq uint64, held bool) {
	n := &ctl.Notices
	n.Mu.Lock()
	defer n.Mu.Unlock()
	switch {
	case n.Toast == nil || n.InstanceSeq != seq || n.PreviewPos >= 0:
	case held:
		n.held = seq
	case n.held == seq:
		n.held = 0
		if least := time.Now().Add(1500 * time.Millisecond); n.Until.Before(least) {
			n.Until = least
		}
	}
}

// NotificationOverlay shows what the app has to tell, one notice at a time, over
// the window.
func (ctl *Controller) NotificationOverlay(p kit.Palette) {
	c, tx := ui.Current(), ctl.host.Tx()
	live.Sync(func() {
		if left := ctl.noticeLeft(c.Now()); left > 0 {
			live.Again(left)
		}
	})
	room := live.Of(ctl.noticeRoom)
	ui.Column().Key("activity-notification").PassThrough(true).
		Style(s.Position(s.Absolute), s.Insets(0), live.Style(func() s.Attr { return room().place() })).Children(func() {
		ui.DynamicOn(live.Of(func() uint64 { seq, _ := ctl.notice(c.Now()); return seq }), func(seq uint64) {
			if seq == 0 {
				return
			}
			var last ActivityEvent // what it says while it goes
			live.Sync(func() {
				if now, ev := ctl.notice(c.Now()); now == seq {
					last = ev
				}
			})
			event := live.Of(func() ActivityEvent { return last })
			kit.PillNoticeMotion(ui.Box(), ui.Untrack(room).atTop()).Children(func() {
				kit.RenderPillToastCard(kit.PillToastCardArgs{
					Palette: p, CloseLabel: tx.NotifDismiss(), ExpandHint: tx.PillExpandDetails(), CollapseHint: tx.PillCollapseDetails(),
					Model:  func() kit.PillToastModel { return ctl.noticeModel(event()) },
					AvailW: func() float32 { return ctl.noticeWidth(room()) },
					Expanded: func() bool {
						ctl.Notices.Mu.Lock()
						defer ctl.Notices.Mu.Unlock()
						return ctl.Notices.Expanded
					},
					OnToggleExpand: func() {
						ctl.Notices.Mu.Lock()
						defer ctl.Notices.Mu.Unlock()
						if ctl.Notices.Toast != nil && ctl.Notices.InstanceSeq == seq {
							ctl.Notices.Expanded = !ctl.Notices.Expanded
						}
					},
					OnHeld: func(held bool) {
						ctl.holdNotice(seq, held)
						live.Changed()
					},
				})
			})
		})
	})
}

func (ctl *Controller) noticeModel(ev ActivityEvent) kit.PillToastModel {
	m := kit.PillToastModel{
		ID: ev.ID, Title: ev.Title, Body: ev.Body, Status: ev.Status, Progress: ev.Progress,
		ActionLabel: ev.ActionLabel, OnAction: ev.OnAction, KeepOpenOnAction: ev.KeepOpenOnAction,
		HideClose: ev.HideClose, Open: ev.Message,
		OnClose: func() {
			ctl.Notices.Mu.Lock()
			ctl.Notices.dropLocked()
			ctl.Notices.Mu.Unlock()
			ctl.ClearActivity(ev.ID)
		},
	}
	if ev.Face != nil {
		m.Lead = func() { kit.RenderBotFace(*ev.Face, kit.PillIndicatorSize).Style(s.NoShrink(true)) }
	}
	return m
}

// StartPillDemoWorkflow drives the Lenso-style multi-stage interactive update pill
// sequence when KONG_DEMO_PILL_WORKFLOW=1 is set for remote GUI acceptance checks.
func (ctl *Controller) StartPillDemoWorkflow() {
	if ctl == nil {
		return
	}
	tx := ctl.host.Tx()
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
func (ctl *Controller) RunNotificationPermissionAction() {
	svc, err := ctl.notificationService()
	if err != nil {
		ui.Current().Toast(err.Error())
		return
	}
	tx := ctl.host.Tx()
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
			ctl.Notices.dropLocked()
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
