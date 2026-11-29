package main

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/notices"
	"runtime"
	"strings"
	"sync"
	"time"

	"kong/internal/pathfmt"
)

// ActivityEvent is the common input for process, agent and terminal activity.
// Runtime producers must deliver actual activity instead of inferring it from UI state.
type ActivityEvent struct {
	ID, Title, Body, Status string
	Progress                *float64
	ActionLabel             string
	OnAction                func()
	KeepOpenOnAction        bool
	Persist                 bool
	KeepUntilCleared        bool
	HideClose               bool
}

type notificationRuntime struct {
	mu                     sync.Mutex
	service                notices.Service
	showSystemNotification func(mygo.NotificationOptions) error
	runOnMain              func(func())
	events                 map[string]ActivityEvent
	eventUntil             map[string]time.Time
	toast                  *ActivityEvent
	previewPos             int
	instanceSeq            uint64
	expanded               bool
	until                  time.Time
	holdRefreshAt          time.Time
	shownAt                time.Time
	pendingReveal          bool
	permission, problem    string
	permissionErr          error
}

func (a *app) notificationService() (notices.Service, error) {
	if a.subsystems.notices.service != nil {
		return a.subsystems.notices.service, nil
	}
	s, err := notices.NewService()
	if err == nil {
		a.subsystems.notices.service = s
	}
	return s, err
}

func (a *app) notificationAuthorization() (string, error) {
	s, err := a.notificationService()
	if err != nil {
		return "", err
	}
	return s.Authorization(context.Background())
}

func (a *app) sendSystemNotification(opts mygo.NotificationOptions) error {
	if a.subsystems.notices.showSystemNotification != nil {
		return a.subsystems.notices.showSystemNotification(opts)
	}
	if !mygo.App.IsReady() {
		return nil
	}
	return mygo.NewNotification(opts).Show()
}

func (a *app) runNoticesOnMain(fn func()) {
	if a.subsystems.notices.runOnMain != nil {
		a.subsystems.notices.runOnMain(fn)
		return
	}
	mygo.RunOnMain(fn)
}

// notificationPermissionDenied reports whether a system notification failed
// only because the app lacks permission. The permission row already explains
// that state, so it must not appear as a separate runtime error.
func notificationPermissionDenied(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "does not allow notifications") ||
		strings.Contains(message, "notifications are not allowed")
}

func (a *app) previewNotificationSoundWith(c *ui.Context, n *prefs.NotificationPreferences, name string) {
	if n == nil {
		n = &a.prefs.Notifications
	}
	if !n.Sounds {
		return
	}
	s, err := a.notificationService()
	if err == nil {
		err = s.Play(name, n.Volume)
	}
	if err != nil {
		c.Toast(err.Error())
	}
}

func (a *app) HandleActivity(e ActivityEvent) {
	e.Title = pathfmt.ShortenHomeInText(e.Title)
	e.Body = pathfmt.ShortenHomeInText(e.Body)
	p := a.prefs.Notifications
	s, inAppOnly := p.ActivityPolicy(e.Status, e.Progress != nil)
	if s == nil || !s.Enabled {
		a.ClearActivity(e.ID)
		return
	}
	now := time.Now()
	var deadline time.Time
	if !inAppOnly && !e.Persist && !e.KeepUntilCleared {
		deadline = now.Add(4 * time.Second)
	}
	a.subsystems.notices.mu.Lock()
	if a.subsystems.notices.events == nil {
		a.subsystems.notices.events = map[string]ActivityEvent{}
	}
	sameActiveEvent := false
	if !inAppOnly {
		if prevEv, ok := a.subsystems.notices.events[e.ID]; ok && prevEv.Status == e.Status {
			sameActiveEvent = true
		}
		a.subsystems.notices.events[e.ID] = e
		if deadline.IsZero() {
			delete(a.subsystems.notices.eventUntil, e.ID)
		} else {
			if a.subsystems.notices.eventUntil == nil {
				a.subsystems.notices.eventUntil = map[string]time.Time{}
			}
			a.subsystems.notices.eventUntil[e.ID] = deadline
		}
	}
	if p.Tabs && s.Tabs && !sameActiveEvent {
		prev := a.subsystems.notices.toast
		sameActiveToast := e.ID != "" && prev != nil && prev.ID == e.ID && a.subsystems.notices.previewPos < 0 && !time.Now().After(a.subsystems.notices.until)
		copy := e
		if e.Progress != nil {
			val := *e.Progress
			copy.Progress = &val
		}
		a.subsystems.notices.toast = &copy
		a.subsystems.notices.previewPos = -1
		if !sameActiveToast {
			a.subsystems.notices.instanceSeq++
			a.subsystems.notices.expanded = false
			a.subsystems.notices.shownAt = time.Time{}
			a.subsystems.notices.pendingReveal = true
		}
		if e.Persist {
			a.subsystems.notices.until = now.Add(24 * time.Hour)
		} else {
			a.subsystems.notices.until = now.Add(4 * time.Second)
		}
	}
	count := a.notificationDockCountLocked()
	a.subsystems.notices.mu.Unlock()
	if !deadline.IsZero() {
		time.AfterFunc(4*time.Second, func() {
			mygo.RunOnMain(func() { a.expireActivity(e.ID, deadline) })
		})
	}
	if a.win != nil {
		mygo.App.SetBadgeCount(count)
	}
	if !inAppOnly && !sameActiveEvent && runtime.GOOS == "darwin" && p.SoundEnabled(s) && (a.win != nil || a.subsystems.notices.service != nil) {
		if svc, err := a.notificationService(); err == nil {
			if err = svc.Play(s.SoundName, p.Volume); err != nil {
				a.subsystems.notices.problem = err.Error()
			}
		}
	}
	if a.win == nil {
		return
	}
	if !inAppOnly && !sameActiveEvent && p.System && s.System {
		go func() {
			if runtime.GOOS == "darwin" {
				state, authErr := a.notificationAuthorization()
				if authErr != nil {
					mygo.RunOnMain(func() {
						a.subsystems.notices.permission = ""
						a.subsystems.notices.permissionErr = authErr
						if a.winLifecycle.settingsWin != nil {
							a.winLifecycle.settingsWin.Invalidate()
						}
					})
					return
				}
				mygo.RunOnMain(func() {
					a.subsystems.notices.permission = state
					a.subsystems.notices.permissionErr = nil
					if a.winLifecycle.settingsWin != nil {
						a.winLifecycle.settingsWin.Invalidate()
					}
				})
				if state != "authorized" {
					return
				}
			}
			err := mygo.NewNotification(mygo.NotificationOptions{ID: "kong-activity-" + e.ID, Title: e.Title, Body: e.Body, Silent: true}).Show()
			mygo.RunOnMain(func() {
				if err != nil {
					if !notificationPermissionDenied(err) {
						a.subsystems.notices.problem = err.Error()
					}
				}
				a.refreshMain()
			})
		}()
	}
	a.refreshMain()
}

// ClearActivity acknowledges a process notification and recomputes the Dock badge.
func (a *app) ClearActivity(id string) {
	a.subsystems.notices.mu.Lock()
	delete(a.subsystems.notices.events, id)
	delete(a.subsystems.notices.eventUntil, id)
	if a.subsystems.notices.toast != nil && a.subsystems.notices.toast.ID == id {
		a.subsystems.notices.toast = nil
		a.subsystems.notices.previewPos = -1
		a.subsystems.notices.expanded = false
		a.subsystems.notices.pendingReveal = false
		a.subsystems.notices.shownAt = time.Time{}
	}
	n := a.notificationDockCountLocked()
	a.subsystems.notices.mu.Unlock()
	if a.win == nil {
		return
	}
	mygo.App.SetBadgeCount(n)
	a.refreshMain()
}

func (a *app) notificationDockCountLocked() int {
	p := a.prefs.Notifications
	if !p.Dock {
		return 0
	}
	count := 0
	for _, e := range a.subsystems.notices.events {
		if s := p.Status(e.Status); s != nil && s.Enabled && s.Dock {
			count++
		}
	}
	return count
}

func (a *app) expireActivity(id string, deadline time.Time) {
	a.subsystems.notices.mu.Lock()
	current, ok := a.subsystems.notices.eventUntil[id]
	if !ok || !current.Equal(deadline) {
		a.subsystems.notices.mu.Unlock()
		return
	}
	delete(a.subsystems.notices.events, id)
	delete(a.subsystems.notices.eventUntil, id)
	if a.subsystems.notices.toast != nil && a.subsystems.notices.toast.ID == id {
		a.subsystems.notices.toast = nil
		a.subsystems.notices.previewPos = -1
		a.subsystems.notices.expanded = false
		a.subsystems.notices.pendingReveal = false
		a.subsystems.notices.shownAt = time.Time{}
	}
	count := a.notificationDockCountLocked()
	a.subsystems.notices.mu.Unlock()
	if a.win == nil {
		return
	}
	mygo.App.SetBadgeCount(count)
	a.refreshMain()
}

// HandleTerminalNotification accepts a complete OSC 9 or OSC 777 sequence.
func (a *app) HandleTerminalNotification(id, sequence string) bool {
	if !a.prefs.Notifications.Terminal || !a.prefs.Notifications.Done.Enabled {
		return false
	}
	e, ok := parseTerminalNotification(sequence)
	if !ok {
		return false
	}
	e.ID = id
	a.HandleActivity(e)
	return true
}

func agentWorkingActivityID(sessionID string) string {
	return "codex-work-" + sessionID
}

// notifyAgentTurnStarted reports real agent work. The event clears when the
// session leaves the running state.
func (a *app) notifyAgentTurnStarted(sessionID string) bool {
	sess, ok := a.agentFindSession(sessionID)
	if !ok || sess.IsHiddenChild() {
		return false
	}
	body := strings.TrimSpace(sess.Title)
	if body == "" {
		if project, ok := a.agentFindProject(sess.ProjectID); ok {
			body = strings.TrimSpace(project.Name)
		}
	}
	a.HandleActivity(ActivityEvent{
		ID:               agentWorkingActivityID(sessionID),
		Title:            a.msg().NotifStatusWorking(),
		Body:             body,
		Status:           "working",
		KeepUntilCleared: true,
	})
	return true
}

func parseTerminalNotification(s string) (ActivityEvent, bool) {
	s = strings.TrimSuffix(strings.TrimSuffix(s, "\a"), "\x1b\\")
	s = strings.TrimPrefix(s, "\x1b]")
	e := ActivityEvent{Status: "done", Title: "Terminal"}
	if strings.HasPrefix(s, "9;") {
		e.Body = strings.TrimPrefix(s, "9;")
		return e, e.Body != ""
	}
	if strings.HasPrefix(s, "777;notify;") {
		v := strings.SplitN(strings.TrimPrefix(s, "777;notify;"), ";", 2)
		if len(v) == 2 {
			e.Title = v[0]
			e.Body = v[1]
			return e, e.Body != ""
		}
	}
	return ActivityEvent{}, false
}
