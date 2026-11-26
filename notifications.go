package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/notices"
	"kong/locales"
)

type statusNotificationPreferences struct {
	Enabled   bool   `json:"enabled"`
	Tabs      bool   `json:"tabs"`
	System    bool   `json:"system"`
	Dock      bool   `json:"dock"`
	Sound     bool   `json:"sound"`
	SoundName string `json:"soundName"`
}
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
	if runtime.GOOS == "darwin" && n.soundEnabled(s) {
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
	if a.notices.service != nil {
		return a.notices.service, nil
	}
	s, err := notices.NewService()
	if err == nil {
		a.notices.service = s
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
	if a.notices.showSystemNotification != nil {
		return a.notices.showSystemNotification(opts)
	}
	if !mygo.App.IsReady() {
		return nil
	}
	return mygo.NewNotification(opts).Show()
}

func (a *app) runNoticesOnMain(fn func()) {
	if a.notices.runOnMain != nil {
		a.notices.runOnMain(fn)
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

func (a *app) previewNotificationSound(c *ui.Context, name string) {
	a.previewNotificationSoundWith(c, &a.prefs.Notifications, name)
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
	a.notices.mu.Lock()
	if a.notices.events == nil {
		a.notices.events = map[string]ActivityEvent{}
	}
	sameActiveEvent := false
	if !inAppOnly {
		if prevEv, ok := a.notices.events[e.ID]; ok && prevEv.Status == e.Status {
			sameActiveEvent = true
		}
		a.notices.events[e.ID] = e
		if deadline.IsZero() {
			delete(a.notices.eventUntil, e.ID)
		} else {
			if a.notices.eventUntil == nil {
				a.notices.eventUntil = map[string]time.Time{}
			}
			a.notices.eventUntil[e.ID] = deadline
		}
	}
	if p.Tabs && s.Tabs && !sameActiveEvent {
		prev := a.notices.toast
		sameActiveToast := e.ID != "" && prev != nil && prev.ID == e.ID && a.notices.previewPos < 0 && !time.Now().After(a.notices.until)
		copy := e
		if e.Progress != nil {
			val := *e.Progress
			copy.Progress = &val
		}
		a.notices.toast = &copy
		a.notices.previewPos = -1
		if !sameActiveToast {
			a.notices.instanceSeq++
			a.notices.expanded = false
			a.notices.shownAt = time.Time{}
			a.notices.pendingReveal = true
		}
		if e.Persist {
			a.notices.until = now.Add(24 * time.Hour)
		} else {
			a.notices.until = now.Add(4 * time.Second)
		}
	}
	count := a.notificationDockCountLocked()
	a.notices.mu.Unlock()
	if !deadline.IsZero() {
		time.AfterFunc(4*time.Second, func() {
			mygo.RunOnMain(func() { a.expireActivity(e.ID, deadline) })
		})
	}
	if a.win != nil {
		mygo.App.SetBadgeCount(count)
	}
	if !inAppOnly && !sameActiveEvent && runtime.GOOS == "darwin" && p.soundEnabled(s) && (a.win != nil || a.notices.service != nil) {
		if svc, err := a.notificationService(); err == nil {
			if err = svc.Play(s.SoundName, p.Volume); err != nil {
				a.notices.problem = err.Error()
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
						a.notices.permission = ""
						a.notices.permissionErr = authErr
						if a.settingsWin != nil {
							a.settingsWin.Invalidate()
						}
					})
					return
				}
				mygo.RunOnMain(func() {
					a.notices.permission = state
					a.notices.permissionErr = nil
					if a.settingsWin != nil {
						a.settingsWin.Invalidate()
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
						a.notices.problem = err.Error()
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
	a.notices.mu.Lock()
	delete(a.notices.events, id)
	delete(a.notices.eventUntil, id)
	if a.notices.toast != nil && a.notices.toast.ID == id {
		a.notices.toast = nil
		a.notices.previewPos = -1
		a.notices.expanded = false
		a.notices.pendingReveal = false
		a.notices.shownAt = time.Time{}
	}
	n := a.notificationDockCountLocked()
	a.notices.mu.Unlock()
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
	for _, e := range a.notices.events {
		if s := p.status(e.Status); s != nil && s.Enabled && s.Dock {
			count++
		}
	}
	return count
}

func (a *app) expireActivity(id string, deadline time.Time) {
	a.notices.mu.Lock()
	current, ok := a.notices.eventUntil[id]
	if !ok || !current.Equal(deadline) {
		a.notices.mu.Unlock()
		return
	}
	delete(a.notices.events, id)
	delete(a.notices.eventUntil, id)
	if a.notices.toast != nil && a.notices.toast.ID == id {
		a.notices.toast = nil
		a.notices.previewPos = -1
		a.notices.expanded = false
		a.notices.pendingReveal = false
		a.notices.shownAt = time.Time{}
	}
	count := a.notificationDockCountLocked()
	a.notices.mu.Unlock()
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
func (a *app) notificationOverlay(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	a.notices.mu.Lock()
	var ev ActivityEvent
	hasToast := a.notices.toast != nil
	if hasToast {
		ev = *a.notices.toast
		if a.notices.toast.Progress != nil {
			pv := *a.notices.toast.Progress
			ev.Progress = &pv
		}
	}
	previewPos := a.notices.previewPos
	until := a.notices.until
	seq := a.notices.instanceSeq
	expanded := a.notices.expanded
	var shownAt time.Time
	expired := !hasToast || (!ev.Persist && time.Now().After(until))
	if !expired && previewPos < 0 {
		status, _ := a.prefs.Notifications.activityPolicy(ev)
		expired = !a.prefs.Notifications.Tabs || status == nil || !status.Enabled || !status.Tabs
	}
	if !expired {
		if a.notices.pendingReveal || a.notices.shownAt.IsZero() {
			a.notices.shownAt = c.Now()
			a.notices.pendingReveal = false
		}
		shownAt = a.notices.shownAt
	}
	a.notices.mu.Unlock()
	if expired {
		return
	}
	title, body := ev.Title, ev.Body
	if previewPos >= 0 {
		title = tx.NotifPreviewTitle()
		body = notificationPositionLabel(tx, previewPos)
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
		a.renderPillToastCard(
			c,
			p,
			"activity-notification-card",
			seq,
			pillToastModel{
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
					a.notices.mu.Lock()
					a.notices.toast = nil
					a.notices.previewPos = -1
					a.notices.expanded = false
					a.notices.pendingReveal = false
					a.notices.shownAt = time.Time{}
					a.notices.mu.Unlock()
					a.ClearActivity(ev.ID)
				},
			},
			expanded,
			func() {
				a.notices.mu.Lock()
				if a.notices.toast != nil && a.notices.instanceSeq == seq {
					a.notices.expanded = !a.notices.expanded
				}
				a.notices.mu.Unlock()
			},
			tx.NotifDismiss(),
			tx.PillExpandDetails(),
			tx.PillCollapseDetails(),
			pos,
			shownAt,
			disableMotion,
			availW,
			func(held bool) {
				if !held || ev.Persist || previewPos >= 0 {
					return
				}
				minUntil := time.Now().Add(1500 * time.Millisecond)
				a.notices.mu.Lock()
				if a.notices.toast != nil && a.notices.instanceSeq == seq {
					if a.notices.until.Before(minUntil) {
						a.notices.until = minUntil
					}
					if a.notices.holdRefreshAt.Before(minUntil) {
						a.notices.holdRefreshAt = minUntil.Add(120 * time.Millisecond)
						needHoldTimer = true
					}
				}
				a.notices.mu.Unlock()
			},
		)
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
func (a *app) generalNotificationsMainSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	n := &a.prefs.Notifications
	commitNotif := a.notificationPreferencesChanged
	settingsHeading(c, p, tx.CatNotifications())
	settingsCard(c, card, func() {
		systemDetail := ""
		if runtime.GOOS == "darwin" {
			if notificationPermissionMissing(a.notices.permission) {
				systemDetail = tx.NotifSystemNeedsPermission()
			} else if a.notices.permission != "" || a.notices.permissionErr != nil {
				systemDetail = notifPermissionText(tx, a.notices.permission, a.notices.permissionErr)
			}
		}
		settingsRow(c, p, tx.NotifShowSystem(), systemDetail, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if runtime.GOOS == "darwin" && notificationPermissionMissing(a.notices.permission) {
					settingsButton(c, "notif-permission", p, notificationPermissionActionLabel(tx, a.notices.permission)).
						OnClick(func() { a.runNotificationPermissionAction(c) })
				}
				settingsSwitch(c.Key("notif-system"), &n.System).Label(tx.NotifShowSystem()).OnChange(commitNotif)
			})
		})
		if runtime.GOOS == "darwin" {
			settingsRule(c, p)
			settingsRow(c, p, tx.NotifPlaySounds(), "", func() {
				settingsSwitch(c.Key("notif-sounds"), &n.Sounds).Label(tx.NotifPlaySounds()).OnChange(commitNotif)
			})
		}
		settingsRule(c, p)
		posSummary := notificationPositionLabel(tx, n.Position)
		if !n.Tabs {
			posSummary = tx.MotionOff()
		}
		settingsDrillRow(c, "general-notif-triggers-row", p, tx.GeneralNotifTriggersTitle(), tx.GeneralNotifTriggersHint(), posSummary, func() {
			a.settings.navigateSubpage("notifications")
		})
	})
	if a.notices.problem != "" {
		ui.Text(c, displayHomeText(a.notices.problem)).FontSize(11.5).TextColor(p.Danger).Padding(6, 2, 0, 2).Selectable()
	}
}

func (a *app) notificationStatusSubpage(c *ui.Context, p uiPalette, card ui.Color, statusName string) {
	tx := a.tx(c)
	n := &a.prefs.Notifications
	status := n.status(statusName)
	if status == nil {
		return
	}
	commitNotif := a.notificationPreferencesChanged
	toggle := func(key, title, detail string, value *bool, disabled bool) {
		settingsRow(c, p, title, detail, func() {
			settingsSwitch(c.Key(key), value).Label(title).Disabled(disabled).OnChange(commitNotif)
		})
	}
	detail := notifStatusDesc(tx, statusName)
	settingsCard(c, card, func() {
		toggle("status-enable", tx.NotifEnableStatus(), detail, &status.Enabled, false)
		settingsRule(c, p)
		tabsDetail := ""
		if !n.Tabs {
			tabsDetail = tx.NotifChannelNeedsInApp()
		}
		toggle("status-tabs", tx.NotifShowInTabs(), tabsDetail, &status.Tabs, !status.Enabled || !n.Tabs)
		settingsRule(c, p)
		systemDetail := ""
		switch {
		case !n.System:
			systemDetail = tx.NotifChannelNeedsSystem()
		case notificationPermissionMissing(a.notices.permission):
			systemDetail = tx.NotifSystemNeedsPermission()
		}
		toggle("status-system", tx.NotifShowSystem(), systemDetail, &status.System, !status.Enabled || !n.System)
		if runtime.GOOS == "darwin" {
			settingsRule(c, p)
			dockDetail := ""
			if !n.Dock {
				dockDetail = tx.NotifChannelNeedsDock()
			}
			toggle("status-dock", tx.NotifBadgeDock(), dockDetail, &status.Dock, !status.Enabled || !n.Dock)
		}
	})
	if runtime.GOOS == "darwin" {
		settingsCardGap(c)
		settingsCard(c, card, func() {
			soundDetail := ""
			switch {
			case !status.Enabled:
				soundDetail = tx.NotifSoundNeedsStatus()
			case !n.Sounds:
				soundDetail = tx.NotifSoundNeedsMaster()
			}
			settingsRow(c, p, tx.NotifPlaySound(), soundDetail, func() {
				settingsSwitch(c.Key("status-sound"), &status.Sound).
					Label(tx.NotifPlaySound()).
					Disabled(!status.Enabled || !n.Sounds).
					OnChange(func() {
						commitNotif()
						if status.Enabled && n.Sounds && status.Sound {
							a.previewNotificationSoundWith(c, n, status.SoundName)
						}
					})
			})
			settingsRule(c, p)
			soundControlsEnabled := n.soundEnabled(status)
			settingsRow(c, p, tx.NotifSound(), tx.NotifSoundDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					settingsSelect(c.Key("notif-sound-select"), &status.SoundName, notificationSoundOptions(tx)).
						Label(tx.NotifSound()).
						MinWidth(130).
						Disabled(!soundControlsEnabled).
						OnChange(func() {
							commitNotif()
							a.previewNotificationSoundWith(c, n, status.SoundName)
						})
					settingsIconButton(c, "preview-sound", p, tx.NotifSoundPlay(), playIcon).
						Tooltip(tx.NotifSoundPlay()).
						Disabled(!soundControlsEnabled).
						OnClick(func() { a.previewNotificationSoundWith(c, n, status.SoundName) })
				})
			})
		})
	}
}

func (a *app) generalNotificationsSubpage(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, segmentColor, _ := settingsSurfacesFor(t)
	n := &a.prefs.Notifications
	commitNotif := a.notificationPreferencesChanged

	// Card 1: In-app notification area (6-position screen grid), channels & system permission.
	settingsHeading(c, p, tx.NotifInAppHeading(), true)
	settingsCard(c, card, func() {
		posLabel := notificationPositionLabel(tx, n.Position)
		positionDetail := tx.NotifDisplayedAt(posLabel)
		if !n.Tabs {
			positionDetail = tx.NotifChannelNeedsInApp()
		}
		settingsRow(c, p, tx.NotifPosition(), positionDetail, func() {
			gridW, gridH, cellW, cellH, cellR := float32(118), float32(74), float32(31), float32(18), float32(4)
			if usesTouchControls(c) {
				gridW, gridH, cellW, cellH, cellR = 160, 88, 44, 32, 6
			}
			ui.Column(c).Width(gridW).Height(gridH).Padding(6).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.14)).Justify(ui.SpaceBetween).Children(func() {
				for row := 0; row < 2; row++ {
					ui.Row(c).Gap(6).Children(func() {
						for col := 0; col < 3; col++ {
							i := row*3 + col
							label := notificationPositionLabel(tx, i)
							b := ui.ButtonBase(c.Key("notif-pos-" + string(rune('0'+i)))).Label(label).Width(cellW).Height(cellH).Radius(cellR).Center().Disabled(!n.Tabs)
							if i == n.Position {
								b.Background(p.Accent).Border(1, p.Accent)
								b.Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
							} else {
								cellBg := segmentColor
								if b.Pressed() {
									cellBg = cellBg.Mix(t.Text, .14)
								} else if touchHover(c, b) {
									cellBg = cellBg.Mix(t.Text, .08)
								}
								b.Background(cellBg).Border(1, t.Text.Alpha(.12))
							}
							applyTouchPressScale(c, b, 0.92, a.agentMotionDisabled(c))
							b.OnClick(func() {
								a.touchHapticSelection(c)
								n.Position = i
								commitNotif()
								a.notices.mu.Lock()
								a.notices.previewPos = i
								a.notices.instanceSeq++
								a.notices.expanded = false
								a.notices.toast = &ActivityEvent{ID: "notif-pos-preview", Title: tx.NotifPreviewTitle(), Body: label, Status: "info"}
								a.notices.shownAt = time.Time{}
								a.notices.pendingReveal = true
								a.notices.until = time.Now().Add(4 * time.Second)
								a.notices.mu.Unlock()
								a.refreshMain()
							})
						}
					})
				}
			})
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.NotifShowInTabs(), "", func() {
			settingsSwitch(c.Key("notif-tabs"), &n.Tabs).Label(tx.NotifShowInTabs()).OnChange(commitNotif)
		})
		if runtime.GOOS == "darwin" {
			settingsRule(c, p)
			settingsRow(c, p, tx.NotifBadgeDock(), "", func() {
				settingsSwitch(c.Key("notif-dock"), &n.Dock).Label(tx.NotifBadgeDock()).OnChange(commitNotif)
			})
			settingsRule(c, p)
			settingsRow(c, p, tx.NotifSystemPermission(), notifPermissionText(tx, a.notices.permission, a.notices.permissionErr), func() {
				settingsButton(c, "notif-permission-sub", p, notificationPermissionActionLabel(tx, a.notices.permission)).
					OnClick(func() { a.runNotificationPermissionAction(c) })
			})
		}
	})

	// Card 2: Sound master toggle, volume & cue audition library (macOS).
	if runtime.GOOS == "darwin" {
		settingsHeading(c, p, tx.NotifSound())
		settingsCard(c, card, func() {
			settingsRow(c, p, tx.NotifPlaySounds(), "", func() {
				settingsSwitch(c.Key("notif-sounds-sub"), &n.Sounds).Label(tx.NotifPlaySounds()).OnChange(commitNotif)
			})
			settingsRule(c, p)
			volume := max(0.0, min(1.0, n.Volume))
			volumeDetail := fmt.Sprintf("%d%%", int(volume*100+0.5))
			speakerColor := p.Text
			if !n.Sounds {
				speakerColor = p.Muted.Alpha(.45)
			}
			settingsRow(c, p, tx.NotifSoundVolume(), volumeDetail, func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					speakerQuietIcon.standardView(c, speakerColor)
					ui.Slider(c.Key("notif-volume"), &n.Volume, 0, 1).
						Width(160).
						Label(tx.NotifSoundVolume()).
						Disabled(!n.Sounds).
						OnChange(commitNotif)
					speakerLoudIcon.standardView(c, speakerColor)
					settingsIconButton(c, "preview-volume-sound", p, tx.NotifSoundVolumePlay(), playIcon).
						Tooltip(tx.NotifSoundVolumePlay()).
						Disabled(!n.Sounds).
						OnClick(func() { a.previewNotificationSoundWith(c, n, "Attention") })
				})
			})
			settingsRule(c, p)
			libraryDetail := tx.NotifSoundLibraryDesc()
			if !n.Sounds {
				libraryDetail = tx.NotifSoundLibraryNeedsMaster()
			}
			ui.Column(c).Padding(9, 0).Gap(8).Children(func() {
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, tx.NotifSoundLibrary()).FontSize(13).TextColor(p.Text)
					ui.Text(c, libraryDetail).FontSize(11.5).TextColor(p.Muted)
				})
				options := notificationSoundOptions(tx)
				for start := 0; start < len(options); start += 4 {
					end := min(start+4, len(options))
					ui.Row(c.Key(fmt.Sprintf("notif-sound-library-row-%d", start))).FillWidth().Wrap().Gap(6).Children(func() {
						for _, option := range options[start:end] {
							preview := notificationSoundPreviewButton(c, p,
								"notif-sound-library-"+option.Value,
								option.Label,
								tx.NotifSoundPreviewName(option.Label),
								!n.Sounds,
							)
							preview.OnClick(func() { a.previewNotificationSoundWith(c, n, option.Value) })
						}
					})
				}
			})
		})
	}

	// Card 3: Statuses (drill down into per-status channel & sound config), Terminal & Tailscale triggers.
	a.generalNotificationsAdvancedSectionWithFirst(c, p, card, false)
	if a.notices.problem != "" {
		ui.Text(c, displayHomeText(a.notices.problem)).FontSize(11.5).TextColor(p.Danger).Padding(6, 2, 0, 2).Selectable()
	}
}

func (a *app) generalNotificationsAdvancedSectionWithFirst(c *ui.Context, p uiPalette, card ui.Color, first bool) {
	tx := a.tx(c)
	prefs := &a.prefs
	n := &prefs.Notifications
	commitNotif := func() {
		a.notificationPreferencesChanged()
	}
	settingsHeading(c, p, tx.NotifStatusSectionTitle(), first)
	settingsCard(c, card, func() {
		for i, name := range []string{"working", "blocked", "error", "done"} {
			if i > 0 {
				settingsRule(c, p)
			}
			q := n.status(name)
			summary := notificationStatusSummary(tx, *n, q)
			title := notifStatusTitle(tx, name)
			statusName := name
			settingsDisclosureCustomRow(c, "notification-status-"+statusName, p, title, func() {
				a.settings.navigateSubpage(statusName)
			}, func() {
				notificationStatusGlyph(c, p, statusName)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, title).FontSize(13).TextColor(p.Text)
					if len(summary) > 0 {
						ui.Text(c, strings.Join(summary, ", ")).FontSize(11.5).TextColor(p.Muted)
					}
				})
			})
		}
		settingsRule(c, p)
		terminalDetail := tx.NotifTerminalDesc()
		if !n.Done.Enabled {
			terminalDetail = tx.NotifTerminalNeedsDone()
		}
		settingsRow(c, p, tx.NotifTerminal(), terminalDetail, func() {
			settingsSwitch(c.Key("notif-terminal"), &n.Terminal).Label(tx.NotifTerminal()).Disabled(!n.Done.Enabled).OnChange(commitNotif)
		})
		settingsRule(c, p)
		tsEnabled := n.TailscaleSignIn || n.TailscaleApproval || n.TailscaleFailures
		tsDisabled := !n.Blocked.Enabled && !n.Error.Enabled
		tsDetail := tx.NotifTailscaleAlertsDesc()
		if tsDisabled {
			tsDetail = tx.NotifTailscaleUsesStatuses()
		}
		settingsRow(c, p, tx.NotifTailscaleAlerts(), tsDetail, func() {
			settingsSwitchKeyed(c.Key("notif-ts-alerts"), &tsEnabled).
				Label(tx.NotifTailscaleAlerts()).
				Disabled(tsDisabled).
				OnChange(func() {
					n.TailscaleSignIn = tsEnabled
					n.TailscaleApproval = tsEnabled
					n.TailscaleFailures = tsEnabled
					commitNotif()
				})
		})
	})
}

func notificationPermissionActionLabel(tx locales.Messages, state string) string {
	switch state {
	case "not-determined":
		return tx.NotifAllow()
	case "denied":
		return tx.NotifOpenSettings()
	default:
		return tx.NotifCheck()
	}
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
	state := a.notices.permission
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
				a.notices.permission = ""
				a.notices.permissionErr = err
				a.notices.problem = ""
			} else {
				if next != "" {
					a.notices.permission = next
				}
				a.notices.permissionErr = nil
				if notifyErr != nil {
					if notificationPermissionDenied(notifyErr) {
						a.notices.permission = "denied"
						a.notices.problem = ""
					} else {
						a.notices.problem = notifyErr.Error()
					}
				} else {
					a.notices.problem = ""
				}
			}
			if a.settingsWin != nil {
				a.settingsWin.Invalidate()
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
		a.notices.permission = ""
		a.notices.permissionErr = err
		return
	}
	go func() {
		state, err := svc.Authorization(context.Background())
		mygo.RunOnMain(func() {
			if err != nil {
				a.notices.permission = ""
				a.notices.permissionErr = err
			} else {
				a.notices.permission = state
				a.notices.permissionErr = nil
			}
			if a.settingsWin != nil {
				a.settingsWin.Invalidate()
			}
		})
	}()
}

func (a *app) notificationPreferencesChanged() {
	a.preferencesChanged()
	p := a.prefs.Notifications
	a.notices.mu.Lock()
	for id, e := range a.notices.events {
		s, _ := p.activityPolicy(e)
		if s == nil || !s.Enabled {
			delete(a.notices.events, id)
			delete(a.notices.eventUntil, id)
		}
	}
	if a.notices.toast != nil {
		s, _ := p.activityPolicy(*a.notices.toast)
		if s == nil || !s.Enabled || !p.Tabs || !s.Tabs {
			a.notices.toast = nil
			a.notices.previewPos = -1
			a.notices.expanded = false
			a.notices.pendingReveal = false
			a.notices.shownAt = time.Time{}
		}
	}
	count := a.notificationDockCountLocked()
	a.notices.mu.Unlock()
	if a.win == nil {
		return
	}
	mygo.App.SetBadgeCount(count)
	a.refreshMain()
}
