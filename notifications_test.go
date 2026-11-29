package main

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestNotificationPermissionDeniedIsRecognized(t *testing.T) {
	if !notificationPermissionDenied(errors.New("mygo: the user does not allow notifications")) {
		t.Fatal("expected notification permission denial")
	}
	if notificationPermissionDenied(errors.New("notification image is invalid")) {
		t.Fatal("unrelated failures must stay visible")
	}
	if notificationPermissionDenied(nil) {
		t.Fatal("nil error must not count as a denial")
	}
}

func TestSystemNotificationRowsExplainMissingPermission(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.subsystems.notices.permission = "not-determined"
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.generalNotificationsMainSection(c, kit.Colors(false), ui.Hex("#eae6ef")) })
	}, 680, 900)
	tt.Frame()
	if !tt.HasText(a.msg().NotifSystemNeedsPermission()) {
		t.Fatal("system notification master does not explain the missing permission")
	}
}

func TestTerminalNotifications(t *testing.T) {
	for _, tt := range []struct {
		input, title, body string
		ok                 bool
	}{{"\x1b]9;Finished\a", "Terminal", "Finished", true}, {"\x1b]777;notify;Build;Complete\x1b\\", "Build", "Complete", true}, {"777;notify;Build;Complete;extra", "Build", "Complete;extra", true}, {"777;notify;missing", "", "", false}, {"9;", "Terminal", "", false}, {"8;url", "", "", false}} {
		e, ok := parseTerminalNotification(tt.input)
		if ok != tt.ok || e.Title != tt.title || e.Body != tt.body {
			t.Errorf("%q: %+v %v", tt.input, e, ok)
		}
	}
}
func TestStatusPreferencesAreIndependent(t *testing.T) {
	p := prefs.DefaultNotificationPreferences()
	p.Status("blocked").Enabled = false
	if !p.Done.Enabled || !p.Error.Enabled || !p.Working.Enabled {
		t.Fatal("status preferences share storage")
	}
	if p.Status("unknown") != nil {
		t.Fatal("unknown status accepted")
	}
	if p.Working.System || p.Working.Sound || !p.Working.Tabs {
		t.Fatal("Working defaults differ from observed the reference app state")
	}
}

func TestNotificationSoundsDefaultToSilent(t *testing.T) {
	if prefs.DefaultNotificationPreferences().Sounds {
		t.Fatal("new installations should not play notification sounds before opt-in")
	}
}

func TestHeadlessActivityUsesMemoryWithoutNativeServices(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.HandleActivity(ActivityEvent{ID: "build", Title: "Build", Body: "Complete", Status: "done"})
	if len(a.subsystems.notices.events) != 1 || a.subsystems.notices.toast == nil {
		t.Fatal("headless activity was not consumed")
	}
	if a.subsystems.notices.service != nil {
		t.Fatal("headless activity created a native sound service")
	}
	a.ClearActivity("build")
	if len(a.subsystems.notices.events) != 0 {
		t.Fatal("activity was not cleared")
	}
	a.prefs.Notifications.Done.Enabled = false
	a.HandleActivity(ActivityEvent{ID: "muted", Status: "done"})
	if len(a.subsystems.notices.events) != 0 {
		t.Fatal("disabled status was consumed")
	}
}

func TestStatusAliasesUseCanonicalChannels(t *testing.T) {
	p := prefs.DefaultNotificationPreferences()
	for alias, target := range map[string]string{
		"warning": "blocked",
		"danger":  "error",
		"success": "done",
	} {
		status, inAppOnly := p.ActivityPolicy(alias, false)
		if inAppOnly {
			t.Fatalf("%s is still in-app only", alias)
		}
		if status != p.Status(target) {
			t.Fatalf("%s did not use the %s channel", alias, target)
		}
	}
	if status, inAppOnly := p.ActivityPolicy("loading", false); !inAppOnly || status != &p.Working {
		t.Fatal("loading should stay an in-app Working event")
	}
}

func TestDisablingStatusRetractsActivity(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.HandleActivity(ActivityEvent{ID: "done-1", Title: "Done", Status: "done"})
	if a.subsystems.notices.toast == nil || len(a.subsystems.notices.events) != 1 {
		t.Fatal("activity setup failed")
	}

	a.prefs.Notifications.Done.Enabled = false
	a.notificationPreferencesChanged()
	if a.subsystems.notices.toast != nil || len(a.subsystems.notices.events) != 0 {
		t.Fatal("disabling the status did not retract its activity")
	}

	a.prefs.Notifications.Done.Enabled = true
	a.HandleActivity(ActivityEvent{ID: "done-2", Title: "Done", Status: "done"})
	a.prefs.Notifications.Done.Tabs = false
	a.notificationPreferencesChanged()
	if a.subsystems.notices.toast != nil {
		t.Fatal("disabling in-app notifications did not hide the active card")
	}
	if len(a.subsystems.notices.events) != 1 {
		t.Fatal("in-app-only visibility should keep the event for other channels")
	}
}

func TestEphemeralActivityExpiresFromDockCount(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.HandleActivity(ActivityEvent{ID: "ephemeral", Title: "Done", Status: "done"})
	deadline, ok := a.subsystems.notices.eventUntil["ephemeral"]
	if !ok {
		t.Fatal("ephemeral activity has no expiry")
	}
	a.expireActivity("ephemeral", deadline)
	if len(a.subsystems.notices.events) != 0 || a.subsystems.notices.toast != nil {
		t.Fatal("expired activity still counts or renders")
	}
}

func TestAgentTurnDrivesWorkingActivity(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.applyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{ID: "s1", ProjectID: "p1", Title: "Fix notifications", Status: "idle"}},
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s1", TurnID: "t1"})
	id := agentWorkingActivityID("s1")
	event, ok := a.subsystems.notices.events[id]
	if !ok || event.Status != "working" || event.Body != "Fix notifications" {
		t.Fatalf("turn start did not produce Working activity: %+v", event)
	}
	if a.subsystems.notices.toast == nil || a.subsystems.notices.toast.ID != id {
		t.Fatal("Working activity did not render")
	}

	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: "s1", TurnID: "t1", Status: "completed"})
	if _, ok := a.subsystems.notices.events[id]; ok {
		t.Fatal("turn completion left Working activity behind")
	}
	if a.subsystems.notices.toast != nil && a.subsystems.notices.toast.ID == id {
		t.Fatal("turn completion left the Working card on screen")
	}
}

func TestWorkingActivitySoundPlaysOnceAcrossWakeupTurnsAndSkipsReplay(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Sounds = true
	a.prefs.Notifications.Working.Enabled = true
	a.prefs.Notifications.Working.Tabs = true
	a.prefs.Notifications.Working.Sound = true
	a.prefs.Notifications.Working.SoundName = "Loading"
	svc := &recordingNoticeService{}
	a.subsystems.notices.service = svc

	a.applyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{
			{ID: "s1", ProjectID: "p1", Title: "Out-of-turn wakeups", Status: "idle"},
			{ID: "s2", ProjectID: "p1", Title: "Already running at connect", Status: "running"},
		},
	})
	// Simulate initial connect where s2 was already running before the client attached.
	a.onAgentServerConnected(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{
			{ID: "s1", ProjectID: "p1", Title: "Out-of-turn wakeups", Status: "idle"},
			{ID: "s2", ProjectID: "p1", Title: "Already running at connect", Status: "running"},
		},
	}, true)

	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s1", TurnID: "t1"})
	id := agentWorkingActivityID("s1")
	if _, ok := a.subsystems.notices.events[id]; !ok {
		t.Fatal("expected Working activity recorded on first turn_started")
	}
	if _, hasExpiry := a.subsystems.notices.eventUntil[id]; hasExpiry {
		t.Fatal("expected Working activity to stay active until cleared rather than expiring in 4s")
	}
	if runtime.GOOS == "darwin" && len(svc.played) != 1 {
		t.Fatalf("expected 1 sound on initial turn_started, got %v", svc.played)
	}

	// Out-of-turn / background continuation cycles keep the session active and must not chime again.
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:                "turn_completed",
		SessionID:           "s1",
		TurnID:              "t1",
		Status:              "completed",
		WillContinue:        true,
		BackgroundTaskCount: 1,
	})
	a.subsystems.notices.mu.Lock()
	a.subsystems.notices.toast = nil
	a.subsystems.notices.mu.Unlock()
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s1", TurnID: "t2"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{
		Type:                    "turn_completed",
		SessionID:               "s1",
		TurnID:                  "t2",
		Status:                  "completed",
		WillContinue:            true,
		BackgroundWakeupPending: true,
	})
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s1", TurnID: "t3"})
	if runtime.GOOS == "darwin" && len(svc.played) != 1 {
		t.Fatalf("expected no repeated Working sounds across continuation turns, got %v", svc.played)
	}
	if a.subsystems.notices.toast != nil {
		t.Fatalf("expected continuation turn_started not to re-pop dismissed toast, got %+v", a.subsystems.notices.toast)
	}

	// Pre-existing running session at connect must not chime on subsequent wakeup turn_started.
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s2", TurnID: "s2-t2"})
	if runtime.GOOS == "darwin" && len(svc.played) != 1 {
		t.Fatalf("expected pre-existing running session not to chime on wakeup, got %v", svc.played)
	}

	// Final settlement clears the working notification state.
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: "s1", TurnID: "t3", Status: "completed"})
	if _, ok := a.subsystems.notices.events[id]; ok {
		t.Fatal("expected final turn_completed to clear Working activity")
	}

	// Replaying buffered events on attach/switch must never play notification sounds.
	a.agent.replayingEvents++
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s1", TurnID: "t-replay"})
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: "s1", TurnID: "t-replay", Status: "completed"})
	a.agent.replayingEvents--
	if runtime.GOOS == "darwin" && len(svc.played) != 1 {
		t.Fatalf("expected buffered replay not to play sounds, got %v", svc.played)
	}

	// A genuine new turn after settling notifies once again.
	a.applyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: "s1", TurnID: "t4"})
	if runtime.GOOS == "darwin" && len(svc.played) != 2 {
		t.Fatalf("expected new turn after idle to play Working sound once, got %v", svc.played)
	}
}

func TestHandleActivityDeduplicatesSameActiveEventSound(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Sounds = true
	a.prefs.Notifications.Working.Enabled = true
	a.prefs.Notifications.Working.Sound = true
	a.prefs.Notifications.Working.SoundName = "Loading"
	a.prefs.Notifications.Done.Enabled = true
	a.prefs.Notifications.Done.Sound = true
	a.prefs.Notifications.Done.SoundName = "Success"
	svc := &recordingNoticeService{}
	a.subsystems.notices.service = svc

	a.HandleActivity(ActivityEvent{ID: "job-1", Title: "Working", Status: "working", KeepUntilCleared: true})
	a.HandleActivity(ActivityEvent{ID: "job-1", Title: "Working", Status: "working", KeepUntilCleared: true})
	if runtime.GOOS == "darwin" && len(svc.played) != 1 {
		t.Fatalf("expected repeated same-status HandleActivity to play sound once, got %v", svc.played)
	}

	a.HandleActivity(ActivityEvent{ID: "job-1", Title: "Done", Status: "done"})
	if runtime.GOOS == "darwin" && (len(svc.played) != 2 || svc.played[1] != "Success") {
		t.Fatalf("expected status transition to done to play Success, got %v", svc.played)
	}
}

func TestNotificationPermissionActionLabel(t *testing.T) {
	tx := newApp().msg()
	if got := notificationPermissionActionLabel(tx, ""); got != tx.NotifCheck() {
		t.Fatalf("unchecked permission action = %q", got)
	}
	if got := notificationPermissionActionLabel(tx, "not-determined"); got != tx.NotifAllow() {
		t.Fatalf("undetermined permission action = %q", got)
	}
	if got := notificationPermissionActionLabel(tx, "denied"); got != tx.NotifOpenSettings() {
		t.Fatalf("denied permission action = %q", got)
	}
	if got := notificationPermissionActionLabel(tx, "authorized"); got != tx.NotifCheck() {
		t.Fatalf("authorized permission action = %q", got)
	}
}

func TestTerminalNotificationsFollowDoneStatus(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Done.Enabled = false
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.generalNotificationsSubpage(c, kit.Colors(false), ui.Hex("#eae6ef")) })
	}, 680, 1200)
	tt.Frame()
	terminal, ok := tt.AccessByRole(ui.RoleSwitch, a.msg().NotifTerminal())
	if !ok || !terminal.Disabled {
		t.Fatal("terminal notifications stay enabled without the Done status")
	}
	if !tt.HasText(a.msg().NotifTerminalNeedsDone()) {
		t.Fatal("terminal notifications do not explain the Done dependency")
	}
}

func TestTailscaleAlertsFollowTheirStatuses(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Blocked.Enabled = false
	a.prefs.Notifications.Error.Enabled = false
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.generalNotificationsSubpage(c, kit.Colors(false), ui.Hex("#eae6ef")) })
	}, 680, 1200)
	tt.Frame()
	tsSwitch, ok := tt.AccessByRole(ui.RoleSwitch, a.msg().NotifTailscaleAlerts())
	if !ok || !tsSwitch.Disabled {
		t.Fatal("Tailscale alerts stay enabled without Blocked/Error statuses")
	}
	if !tt.HasText(a.msg().NotifTailscaleUsesStatuses()) {
		t.Fatal("Tailscale alerts do not explain the status dependency")
	}
}

func TestSoundMasterGatesPreview(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Sounds = false
	service := &recordingNoticeService{}
	a.subsystems.notices.service = service
	a.previewNotificationSound(nil, "Attention")
	if len(service.played) != 0 {
		t.Fatal("preview bypassed the master sound switch")
	}
}

func TestActivityShowsNotificationWithoutSidebarText(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)

	a.HandleActivity(ActivityEvent{ID: "workspace", Title: "Kong", Body: "Action completed", Status: "done"})
	tt.Frame()

	if !tt.HasText("Action completed") {
		t.Fatal("expected in-app notification toast body to render")
	}
	if tt.HasText("Kong: Done") || tt.HasText("Activity") {
		t.Fatal("sidebar activity text should not be rendered")
	}
}

func TestNotificationCheckShowsTestNotificationOnEveryClick(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.subsystems.notices.permission = "authorized"
	svc := &recordingNoticeService{authState: "authorized"}
	a.subsystems.notices.service = svc

	var mu sync.Mutex
	var shown []mygo.NotificationOptions
	var showErr error
	done := make(chan struct{}, 4)
	a.subsystems.notices.showSystemNotification = func(opts mygo.NotificationOptions) error {
		mu.Lock()
		defer mu.Unlock()
		if showErr != nil {
			return showErr
		}
		shown = append(shown, opts)
		return nil
	}
	a.subsystems.notices.runOnMain = func(fn func()) {
		fn()
		done <- struct{}{}
	}
	waitAction := func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for permission check completion")
		}
	}

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.generalNotificationsSubpage(c, kit.Colors(false), ui.Hex("#eae6ef")) })
	}, 680, 1200)
	tt.Frame()

	for i := 0; i < 3; i++ {
		if err := tt.Click(a.msg().NotifCheck()); err != nil {
			t.Fatalf("click %d failed: %v", i+1, err)
		}
		waitAction()
		tt.Frame()
	}
	mu.Lock()
	if len(shown) != 3 {
		mu.Unlock()
		t.Fatalf("expected 3 test notifications for 3 clicks, got %d", len(shown))
	}
	for i, opts := range shown {
		if opts.ID != "" {
			mu.Unlock()
			t.Fatalf("notification %d set fixed ID %q; empty ID is required to pop each click", i, opts.ID)
		}
		if opts.Title != a.msg().NotifTestTitle() || opts.Body != a.msg().NotifTestBody() || !opts.Silent {
			mu.Unlock()
			t.Fatalf("unexpected notification %d options: %+v", i, opts)
		}
	}
	mu.Unlock()

	a.setLanguage("zh-Hans")
	tt.Frame()
	if err := tt.Click(a.msg().NotifCheck()); err != nil {
		t.Fatalf("zh-Hans click failed: %v", err)
	}
	waitAction()
	tt.Frame()
	mu.Lock()
	last := shown[len(shown)-1]
	mu.Unlock()
	if last.Title != a.msg().NotifTestTitle() || last.Body != a.msg().NotifTestBody() {
		t.Fatalf("expected localized zh-Hans test notification, got %+v", last)
	}

	mu.Lock()
	showErr = errors.New("notification center unavailable")
	mu.Unlock()
	if err := tt.Click(a.msg().NotifCheck()); err != nil {
		t.Fatalf("error click failed: %v", err)
	}
	waitAction()
	tt.Frame()
	if !tt.HasText("notification center unavailable") {
		t.Fatal("expected delivery problem message to render")
	}

	mu.Lock()
	showErr = nil
	svc.authState = "denied"
	mu.Unlock()
	if err := tt.Click(a.msg().NotifCheck()); err != nil {
		t.Fatalf("denied click failed: %v", err)
	}
	waitAction()
	tt.Frame()
	if a.subsystems.notices.permission != "denied" || !tt.HasText(a.msg().NotifOpenSettings()) {
		t.Fatalf("expected permission state to update to denied/Open Settings, got %q", a.subsystems.notices.permission)
	}
	mu.Lock()
	if len(shown) != 4 {
		mu.Unlock()
		t.Fatalf("denied check must not send a test notification, count=%d", len(shown))
	}
	mu.Unlock()
}

type recordingNoticeService struct {
	authState string
	authErr   error
	played    []string
	volumes   []float64
	requested int
	opened    int
}

func (s *recordingNoticeService) Authorization(context.Context) (string, error) {
	if s.authErr != nil {
		return "", s.authErr
	}
	if s.authState != "" {
		return s.authState, nil
	}
	return "authorized", nil
}

func (s *recordingNoticeService) RequestAuthorization(context.Context) (string, error) {
	s.requested++
	return "authorized", nil
}

func (s *recordingNoticeService) OpenSettings(context.Context) error {
	s.opened++
	return nil
}

func (s *recordingNoticeService) Play(name string, volume float64) error {
	s.played = append(s.played, name)
	s.volumes = append(s.volumes, volume)
	return nil
}

func (a *app) previewNotificationSound(c *ui.Context, name string) {
	a.previewNotificationSoundWith(c, &a.prefs.Notifications, name)
}
