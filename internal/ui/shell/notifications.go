package shell

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/notices"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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
	// Message marks what somebody has to tell the user: it is also told while
	// no window is open, and the notice shows the whole message at once.
	Message bool
	// Bot marks the message of a bot. The Dock badge counts its bot instead of
	// it, and Face is the bot's.
	Bot  bool
	Face *kit.BotFace
}

const (
	noticeTime        = 4 * time.Second
	messageNoticeTime = 8 * time.Second // a message takes longer to read
)

type NotificationRuntime struct {
	Mu                     sync.Mutex
	hasToast               atomic.Bool
	Service                notices.Service
	ShowSystemNotification func(mygo.NotificationOptions) error
	RunOnMain              func(func())
	Events                 map[string]ActivityEvent
	EventUntil             map[string]time.Time
	Toast                  *ActivityEvent
	PreviewPos             int
	InstanceSeq            uint64
	Expanded               bool
	Until                  time.Time
	HoldRefreshAt          time.Time
	ShownAt                time.Time
	PendingReveal          bool
	Permission, Problem    string
	PermissionErr          error
}

func (ctl *Controller) notificationService() (notices.Service, error) {
	if ctl.Notices.Service != nil {
		return ctl.Notices.Service, nil
	}
	s, err := notices.NewService()
	if err == nil {
		ctl.Notices.Service = s
	}
	return s, err
}

func (ctl *Controller) notificationAuthorization() (string, error) {
	s, err := ctl.notificationService()
	if err != nil {
		return "", err
	}
	return s.Authorization(context.Background())
}

func (ctl *Controller) requestNotificationAuthorization() (string, error) {
	s, err := ctl.notificationService()
	if err != nil {
		return "", err
	}
	return s.RequestAuthorization(context.Background())
}

func (ctl *Controller) sendSystemNotification(opts mygo.NotificationOptions) error {
	if ctl.Notices.ShowSystemNotification != nil {
		return ctl.Notices.ShowSystemNotification(opts)
	}
	if !mygo.App.IsReady() {
		return nil
	}
	return mygo.NewNotification(opts).Show()
}

func (ctl *Controller) runNoticesOnMain(fn func()) {
	if ctl.Notices.RunOnMain != nil {
		ctl.Notices.RunOnMain(fn)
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

func (ctl *Controller) PreviewNotificationSoundWith(c *ui.Context, n *prefs.NotificationPreferences, name string) {
	if n == nil {
		n = &ctl.host.Prefs().Notifications
	}
	if !n.Sounds {
		return
	}
	s, err := ctl.notificationService()
	if err == nil {
		err = s.Play(name, n.Volume)
	}
	if err != nil && c != nil {
		c.Toast(err.Error())
	}
}

func (ctl *Controller) HandleActivity(e ActivityEvent) {
	e.Title = pathfmt.ShortenHomeInText(e.Title)
	e.Body = pathfmt.ShortenHomeInText(e.Body)
	p := ctl.host.Prefs().Notifications
	s, inAppOnly := p.ActivityPolicy(e.Status, e.Progress != nil)
	if s == nil || !s.Enabled {
		ctl.ClearActivity(e.ID)
		return
	}
	now := time.Now()
	var deadline time.Time
	if !inAppOnly && !e.Persist && !e.KeepUntilCleared {
		deadline = now.Add(noticeTime)
	}
	ctl.Notices.Mu.Lock()
	if ctl.Notices.Events == nil {
		ctl.Notices.Events = map[string]ActivityEvent{}
	}
	sameActiveEvent := false
	if !inAppOnly {
		if prevEv, ok := ctl.Notices.Events[e.ID]; ok && prevEv.Status == e.Status {
			sameActiveEvent = true
		}
		ctl.Notices.Events[e.ID] = e
		if deadline.IsZero() {
			delete(ctl.Notices.EventUntil, e.ID)
		} else {
			if ctl.Notices.EventUntil == nil {
				ctl.Notices.EventUntil = map[string]time.Time{}
			}
			ctl.Notices.EventUntil[e.ID] = deadline
		}
	}
	// A message shows once: the system's notice is enough.
	bySystem := e.Message && kit.PlatformDesktop && p.System && s.System && (runtime.GOOS != "darwin" || ctl.Notices.Permission == "authorized")
	if p.Tabs && s.Tabs && !sameActiveEvent && !bySystem {
		prev := ctl.Notices.Toast
		sameActiveToast := e.ID != "" && prev != nil && prev.ID == e.ID && ctl.Notices.PreviewPos < 0 && !time.Now().After(ctl.Notices.Until)
		cp := e
		if e.Progress != nil {
			val := *e.Progress
			cp.Progress = &val
		}
		ctl.Notices.Toast = &cp
		ctl.Notices.hasToast.Store(true)
		ctl.Notices.PreviewPos = -1
		if !sameActiveToast {
			ctl.Notices.InstanceSeq++
			ctl.Notices.Expanded = e.Message
			ctl.Notices.ShownAt = time.Time{}
			ctl.Notices.PendingReveal = true
		}
		switch {
		case e.Persist:
			ctl.Notices.Until = now.Add(24 * time.Hour)
		case e.Message:
			ctl.Notices.Until = now.Add(messageNoticeTime)
		default:
			ctl.Notices.Until = now.Add(noticeTime)
		}
	}
	// The event of a message stays, so its notice needs a push to go away.
	passes := e.Message && !e.Persist && ctl.Notices.Toast != nil && ctl.Notices.Toast.ID == e.ID
	count := ctl.notificationDockCountLocked()
	ctl.Notices.Mu.Unlock()
	if passes {
		time.AfterFunc(messageNoticeTime, func() { mygo.RunOnMain(ctl.host.RefreshMain) })
	}
	if !deadline.IsZero() {
		time.AfterFunc(noticeTime, func() {
			mygo.RunOnMain(func() { ctl.expireActivity(e.ID, deadline) })
		})
	}
	win := ctl.host.MainWindow()
	if win != nil {
		mygo.App.SetBadgeCount(count)
	}
	reachable := win != nil || e.Message && mygo.App.IsReady()
	if !inAppOnly && !sameActiveEvent && prefs.NotificationSoundsSupported() && p.SoundEnabled(s) && (reachable || ctl.Notices.Service != nil) {
		if svc, err := ctl.notificationService(); err == nil {
			if err = svc.Play(s.SoundName, p.Volume); err != nil {
				ctl.Notices.Problem = err.Error()
			}
		}
	}
	if !reachable {
		return
	}
	if !inAppOnly && !sameActiveEvent && p.System && s.System {
		ctl.dispatchSystemNotificationAsync(e)
	}
	ctl.host.RefreshMain()
}

// SystemNotificationID is the system's ID for an activity's notification.
func SystemNotificationID(activityID string) string { return "kong-activity-" + activityID }

func (ctl *Controller) dispatchSystemNotificationAsync(e ActivityEvent) {
	go func() {
		if runtime.GOOS == "darwin" {
			state, authErr := ctl.notificationAuthorization()
			if e.Message && authErr == nil && state == "not-determined" {
				// The first message is the moment to ask.
				state, authErr = ctl.requestNotificationAuthorization()
			}
			if authErr != nil {
				mygo.RunOnMain(func() {
					ctl.Notices.Permission = ""
					ctl.Notices.PermissionErr = authErr
					ctl.host.InvalidateSettingsWindow()
				})
				return
			}
			mygo.RunOnMain(func() {
				ctl.Notices.Permission = state
				ctl.Notices.PermissionErr = nil
				ctl.host.InvalidateSettingsWindow()
			})
			if state != "authorized" {
				return
			}
		}
		err := mygo.NewNotification(mygo.NotificationOptions{ID: SystemNotificationID(e.ID), Title: e.Title, Body: e.Body, Silent: true}).Show()
		mygo.RunOnMain(func() {
			if err != nil && !notificationPermissionDenied(err) {
				ctl.Notices.Problem = err.Error()
			}
			ctl.host.RefreshMain()
		})
	}()
}

// ClearActivity acknowledges a process notification and recomputes the Dock badge.
func (ctl *Controller) ClearActivity(id string) {
	ctl.Notices.Mu.Lock()
	delete(ctl.Notices.Events, id)
	delete(ctl.Notices.EventUntil, id)
	if ctl.Notices.Toast != nil && ctl.Notices.Toast.ID == id {
		ctl.Notices.Toast = nil
		ctl.Notices.hasToast.Store(false)
		ctl.Notices.PreviewPos = -1
		ctl.Notices.Expanded = false
		ctl.Notices.PendingReveal = false
		ctl.Notices.ShownAt = time.Time{}
	}
	n := ctl.notificationDockCountLocked()
	ctl.Notices.Mu.Unlock()
	if ctl.host.MainWindow() == nil {
		return
	}
	mygo.App.SetBadgeCount(n)
	ctl.host.RefreshMain()
}

// ClearActivityIfPresent clears id only when an active activity record exists.
func (ctl *Controller) ClearActivityIfPresent(id string) {
	ctl.Notices.Mu.Lock()
	_, exists := ctl.Notices.Events[id]
	ctl.Notices.Mu.Unlock()
	if exists {
		ctl.ClearActivity(id)
	}
}

func (ctl *Controller) notificationDockCountLocked() int {
	p := ctl.host.Prefs().Notifications
	if !p.Dock {
		return 0
	}
	count := ctl.host.UnreadBotCount()
	for _, e := range ctl.Notices.Events {
		if s := p.Status(e.Status); !e.Bot && s != nil && s.Enabled && s.Dock {
			count++
		}
	}
	return count
}

// SyncBadge puts the current count on the Dock badge.
func (ctl *Controller) SyncBadge() {
	if !mygo.App.IsReady() {
		return
	}
	ctl.Notices.Mu.Lock()
	count := ctl.notificationDockCountLocked()
	ctl.Notices.Mu.Unlock()
	mygo.App.SetBadgeCount(count)
}

func (ctl *Controller) expireActivity(id string, deadline time.Time) {
	ctl.Notices.Mu.Lock()
	current, ok := ctl.Notices.EventUntil[id]
	if !ok || !current.Equal(deadline) {
		ctl.Notices.Mu.Unlock()
		return
	}
	delete(ctl.Notices.Events, id)
	delete(ctl.Notices.EventUntil, id)
	if ctl.Notices.Toast != nil && ctl.Notices.Toast.ID == id {
		ctl.Notices.Toast = nil
		ctl.Notices.hasToast.Store(false)
		ctl.Notices.PreviewPos = -1
		ctl.Notices.Expanded = false
		ctl.Notices.PendingReveal = false
		ctl.Notices.ShownAt = time.Time{}
	}
	count := ctl.notificationDockCountLocked()
	ctl.Notices.Mu.Unlock()
	if ctl.host.MainWindow() == nil {
		return
	}
	mygo.App.SetBadgeCount(count)
	ctl.host.RefreshMain()
}

// HandleTerminalNotification accepts a complete OSC 9 or OSC 777 sequence.
func (ctl *Controller) HandleTerminalNotification(id, sequence string) bool {
	p := ctl.host.Prefs().Notifications
	if !p.Terminal || !p.Done.Enabled {
		return false
	}
	e, ok := parseTerminalNotification(sequence)
	if !ok {
		return false
	}
	e.ID = id
	ctl.HandleActivity(e)
	return true
}

func AgentWorkingActivityID(sessionID string) string {
	return "codex-work-" + sessionID
}

// NotifyAgentTurnStarted reports real agent work. The event clears when the
// session leaves the running state.
func (ctl *Controller) NotifyAgentTurnStarted(sessionID, workingTitle string) bool {
	body, ok := ctl.host.SessionNotifyTarget(sessionID)
	if !ok {
		return false
	}
	ctl.HandleActivity(ActivityEvent{
		ID:               AgentWorkingActivityID(sessionID),
		Title:            workingTitle,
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
