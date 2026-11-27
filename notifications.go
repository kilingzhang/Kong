package main

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/notices"
	"kong/locales"
	"runtime"
	"strings"
	"sync"
	"time"
)

type statusNotificationPreferences struct {
	Enabled   bool   `json:"enabled"`
	Tabs      bool   `json:"tabs"`
	System    bool   `json:"system"`
	Dock      bool   `json:"dock"`
	Sound     bool   `json:"sound"`
	SoundName string `json:"soundName"`
}

//archlint:allow ARCH-STATE flat user preferences.json persistence schema
type notificationPreferences struct {
	Position          int                           `json:"position"`
	Tabs              bool                          `json:"tabs"`
	System            bool                          `json:"system"`
	Dock              bool                          `json:"dock"`
	Sounds            bool                          `json:"sounds"`
	Terminal          bool                          `json:"terminal"`
	TailscaleSignIn   bool                          `json:"tailscaleSignIn"`
	TailscaleApproval bool                          `json:"tailscaleApproval"`
	TailscaleFailures bool                          `json:"tailscaleFailures"`
	Volume            float64                       `json:"volume"`
	Working           statusNotificationPreferences `json:"working"`
	Blocked           statusNotificationPreferences `json:"blocked"`
	Error             statusNotificationPreferences `json:"error"`
	Done              statusNotificationPreferences `json:"done"`
}

func defaultNotificationPreferences() notificationPreferences {
	active := statusNotificationPreferences{true, true, true, true, true, "Attention"}
	p := notificationPreferences{
		Position:          5,
		Tabs:              true,
		System:            true,
		Dock:              true,
		Sounds:            false,
		Terminal:          false,
		TailscaleSignIn:   true,
		TailscaleApproval: true,
		TailscaleFailures: true,
		Volume:            .6,
		Blocked:           active,
		Error:             active,
		Done:              active,
	}
	p.Working = statusNotificationPreferences{Enabled: true, Tabs: true, SoundName: "Loading"}
	p.Error.SoundName = "Error"
	p.Done.SoundName = "Success"
	return p
}

func notificationStatusAlias(name string) string {
	switch name {
	case "warning":
		return "blocked"
	case "danger":
		return "error"
	case "success":
		return "done"
	default:
		return name
	}
}

func (p *notificationPreferences) status(name string) *statusNotificationPreferences {
	switch notificationStatusAlias(name) {
	case "working":
		return &p.Working
	case "blocked":
		return &p.Blocked
	case "error":
		return &p.Error
	case "done":
		return &p.Done
	}
	return nil
}

func notificationSoundsSupported() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows" || runtime.GOOS == "linux"
}

func (p notificationPreferences) soundEnabled(s *statusNotificationPreferences) bool {
	return s != nil && s.Enabled && p.Sounds && s.Sound
}

func notificationSoundOptions(tx locales.Messages) []selectOption {
	return []selectOption{
		{Value: "Attention", Label: tx.NotifSoundAttention()},
		{Value: "Warning", Label: tx.NotifSoundWarning()},
		{Value: "Error", Label: tx.NotifSoundError()},
		{Value: "Success", Label: tx.NotifSoundSuccess()},
		{Value: "Ready", Label: tx.NotifSoundReady()},
		{Value: "Loading", Label: tx.NotifSoundLoading()},
		{Value: "Tap", Label: tx.NotifSoundTap()},
	}
}

func notificationSoundLabel(tx locales.Messages, name string) string {
	for _, option := range notificationSoundOptions(tx) {
		if option.Value == name {
			return option.Label
		}
	}
	if name == "" {
		return tx.NotifSoundAttention()
	}
	return name
}

func notificationStatusSummary(tx locales.Messages, n notificationPreferences, s *statusNotificationPreferences) []string {
	if s == nil || !s.Enabled {
		return nil
	}
	var summary []string
	if n.Tabs && s.Tabs {
		summary = append(summary, tx.NotifSummaryTabs())
	}
	if n.System && s.System {
		summary = append(summary, tx.NotifSummaryNotifications())
	}
	if runtime.GOOS == "darwin" && n.Dock && s.Dock {
		summary = append(summary, tx.NotifSummaryDockBadge())
	}
	if notificationSoundsSupported() && n.soundEnabled(s) {
		summary = append(summary, tx.NotifSummarySound(notificationSoundLabel(tx, s.SoundName)))
	}
	return summary
}

func notificationSoundPreviewButton(c *ui.Context, p uiPalette, key, label, accessibility string, disabled bool) ui.Element {
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	foreground := p.Text
	if disabled {
		foreground = p.Muted.Alpha(.45)
	}
	h := workspaceControlSize(c, 26)
	r := float32(7)
	if usesTouchControls(c) {
		h = max(h, 38)
		r = 9
	}
	b := ui.ButtonBase(c.Key(key)).Label(accessibility).Height(h).Padding(0, 10).Radius(r).
		Gap(6).Center().Shrink(0).Disabled(disabled)
	b.Background(settingsButtonFill(t, segmentColor, touchHover(c, b), b.Pressed())).Border(1, t.Text.Alpha(.12))
	applyTouchPressScale(c, b, 0.95, c.Preferences().ReduceMotion)
	if b.Clicked() {
		playTouchHapticSelection(c)
	}
	b.Children(func() {
		playIcon.standardView(c, foreground)
		ui.Text(c, label).FontSize(12.5).SingleLine().TextColor(foreground)
	})
	return b
}

func notificationPositionLabel(tx locales.Messages, index int) string {
	switch max(0, min(5, index)) {
	case 0:
		return tx.NotifPosTopLeft()
	case 1:
		return tx.NotifPosTopCenter()
	case 2:
		return tx.NotifPosTopRight()
	case 3:
		return tx.NotifPosBottomLeft()
	case 4:
		return tx.NotifPosBottomCenter()
	default:
		return tx.NotifPosBottomRight()
	}
}

func notifStatusTitle(tx locales.Messages, name string) string {
	switch name {
	case "working":
		return tx.NotifStatusWorking()
	case "blocked":
		return tx.NotifStatusBlocked()
	case "error":
		return tx.NotifStatusError()
	case "done":
		return tx.NotifStatusDone()
	default:
		return name
	}
}

func notifStatusDesc(tx locales.Messages, name string) string {
	switch name {
	case "working":
		return tx.NotifStatusWorkingDesc()
	case "blocked":
		return tx.NotifStatusBlockedDesc()
	case "error":
		return tx.NotifStatusErrorDesc()
	case "done":
		return tx.NotifStatusDoneDesc()
	default:
		return ""
	}
}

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

func notifPermissionText(tx locales.Messages, state string, err error) string {
	if err != nil {
		return tx.NotifPermCheckError(err.Error())
	}
	switch state {
	case "authorized":
		return tx.NotifPermAuthorized()
	case "denied":
		return tx.NotifPermDenied()
	case "not-determined":
		return tx.NotifPermNotDetermined()
	case "unknown":
		return tx.NotifPermUnknown()
	case "":
		return tx.NotifPermUnchecked()
	default:
		return state
	}
}

func (a *app) notificationService() (notices.Service, error) {
	if a.subsystems.notices.service != nil {
		return a.subsystems.notices.service, nil
	}
	s, err := notices.NewService()
	if errors.Is(err, errors.ErrUnsupported) && notificationSoundsSupported() {
		if audioSvc := notices.NewAudioService(); audioSvc != nil {
			s = audioSvc
			err = nil
		}
	}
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

func notificationPermissionMissing(state string) bool {
	return state == "denied" || state == "not-determined"
}

func (a *app) previewNotificationSoundWith(c *ui.Context, n *notificationPreferences, name string) {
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

func (p *notificationPreferences) activityPolicy(e ActivityEvent) (s *statusNotificationPreferences, inAppOnly bool) {
	switch e.Status {
	case "progress", "downloading", "loading", "available", "info", "accent":
		return &p.Working, true
	case "working":
		return &p.Working, e.Progress != nil
	default:
		return p.status(e.Status), false
	}
}

func (a *app) HandleActivity(e ActivityEvent) {
	e.Title = displayHomeText(e.Title)
	e.Body = displayHomeText(e.Body)
	p := a.prefs.Notifications
	s, inAppOnly := p.activityPolicy(e)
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
	if !inAppOnly && !sameActiveEvent && notificationSoundsSupported() && p.soundEnabled(s) && (a.win != nil || a.subsystems.notices.service != nil) {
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
		if s := p.status(e.Status); s != nil && s.Enabled && s.Dock {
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
