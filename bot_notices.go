package main

import (
	"context"
	"math/bits"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/deviceapps"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

// A bot's home host decides who hears about its messages (docs/specs/bots.md,
// 8.6). This app tells every host where the user is, and shows what a host
// sends it.

const (
	// botDesktopIdle is how long without input a desktop still counts as in use.
	botDesktopIdle = 5 * time.Minute
	botGoneWait    = 300 * time.Millisecond

	botNoticePrefix = "bot-"
)

type botNoticeState struct {
	started      bool
	inactive     bool // another app is in front
	screenLocked bool
	reportedChat string // the chat in front when presence was last reported
	reportedRun  string // the Workflow run in front then
	frontSince   time.Time
	// active holds, newest in the lowest bit, whether the last presence
	// ticks each saw keyboard or mouse input.
	active uint8
	// idleTime replaces the system's idle time in tests. idleWas is the last
	// answer and idleAt when it was read, so a frame does not ask again.
	idleTime     func() time.Duration
	idleWas      time.Duration
	idleAt       time.Time
	openWhenHere string // the bot whose notification was clicked before its host answered
	openRun      string // and the run (flow_notices.go)
}

func (a *app) startBotNotices() {
	st := &a.subsystems.botNotices
	if st.started {
		return
	}
	st.started = true
	// Bots can use this device's own apps while Kong is open.
	if service, err := deviceapps.NewService(); err == nil {
		a.bots().UseDevice(a.gwMgr().LocalDeviceName, service)
		a.startPhoneReports(service)
	}
	report := func() {
		a.bots().ReadDeviceApps()
		a.reportBotPresence()
	}
	if kit.PlatformDesktop {
		mygo.Power.OnLockScreen(func() { st.screenLocked = true; a.reportBotPresence() })
		mygo.Power.OnUnlockScreen(func() { st.screenLocked = false; a.reportBotPresence() })
		a.shell().RefreshNotificationPermission()
	}
	mygo.App.OnDidBecomeActive(func() {
		st.inactive = false
		a.shell().RefreshNotificationPermission()
		report()
	})
	mygo.App.OnDidResignActive(func() { st.inactive = true; a.reportBotPresence() })
	go func() {
		for range time.Tick(agentproto.BotPresenceEverySeconds * time.Second) {
			mygo.RunOnMain(func() {
				a.sampleUserPace()
				report()
			})
		}
	}()
	report()
}

// noteChatInFront reports the user's presence when another chat came to the
// front. A chat that comes to the front because somebody returned to the
// computer is read from then on.
func (a *app) noteChatInFront() {
	st := &a.subsystems.botNotices
	if !st.started {
		return
	}
	a.openNoticedRun()
	front, run := a.chatCtrl().VisibleChatID(), a.runInFront()
	if front == st.reportedChat && run == st.reportedRun {
		return
	}
	if front != "" && front != st.reportedChat {
		a.chatCtrl().MarkVisibleActiveSessionRead()
	}
	a.reportBotPresence()
}

// userIdle is how long this desktop has had no keyboard or mouse input.
func (a *app) userIdle() time.Duration {
	st := &a.subsystems.botNotices
	if st.idleTime != nil {
		return st.idleTime()
	}
	if !a.winLifecycle.runtimeReady {
		return 0
	}
	if now := time.Now(); now.Sub(st.idleAt) >= time.Second {
		st.idleWas, st.idleAt = mygo.Power.IdleTime(), now
	}
	return st.idleWas
}

// nobodyHere reports whether this desktop is locked or has had no input for
// a while. What its window shows is then seen by nobody.
func (a *app) nobodyHere() bool {
	// Linux does not say how long it has been idle.
	if !kit.PlatformDesktop || runtime.GOOS == "linux" {
		return false
	}
	return a.subsystems.botNotices.screenLocked || a.userIdle() >= botDesktopIdle
}

func (a *app) reportBotPresence() {
	st := &a.subsystems.botNotices
	if !st.started || a.allowQuit {
		return
	}
	now := time.Now()
	if front, run := a.chatCtrl().VisibleChatID(), a.runInFront(); front != st.reportedChat || run != st.reportedRun || st.frontSince.IsZero() {
		st.reportedChat, st.reportedRun, st.frontSince = front, run, now
	}
	p := agentchat.BotPresence{ChatSessionID: st.reportedChat, Language: a.currentLocale(), Device: a.gwMgr().LocalDeviceName(), Front: a.chatInFront()}
	if kit.PlatformDesktop {
		p.Focused = mygo.FocusedWindow() != nil
		if runtime.GOOS != "linux" {
			p.Idle = a.userIdle()
			p.Here = !a.nobodyHere()
			p.InUse = p.Here && a.shell().Notices.Permission != "denied"
			p.Pace = userPace(st.active)
		}
	} else {
		p.Focused = !st.inactive && !a.mobileRuntime().IsInBackground()
		p.Here = p.Focused
	}
	a.bots().ReportPresence(now, p)
}

// chatInFront is what the chat in front is about, as the computer it lives
// on calls it. A bot's chat is named by its bot instead, and the page of
// Workflows by the run it shows.
func (a *app) chatInFront() agentproto.UserFront {
	st := &a.subsystems.botNotices
	if e, ok := a.flows().Get(st.reportedRun); ok {
		return agentproto.UserFront{Subject: agentproto.Subject(agentproto.SubjectFlow, e.ID), Title: strings.TrimSpace(e.Name), SinceMs: st.frontSince.UnixMilli()}
	}
	sess, ok := a.chatCtrl().AgentFindSession(st.reportedChat)
	if !ok || sess.IsBotChat() {
		return agentproto.UserFront{SinceMs: st.frontSince.UnixMilli()}
	}
	_, raw := kit.SplitServerEntityID(sess.ID)
	return agentproto.UserFront{Subject: agentproto.Subject(agentproto.SubjectSession, raw), Title: strings.TrimSpace(sess.Title), SinceMs: st.frontSince.UnixMilli()}
}

// sampleUserPace notes whether the desktop had input since the last tick.
func (a *app) sampleUserPace() {
	st := &a.subsystems.botNotices
	if !kit.PlatformDesktop || runtime.GOOS == "linux" {
		return
	}
	st.active <<= 1
	if !st.screenLocked && a.userIdle() < agentproto.BotPresenceEverySeconds*time.Second {
		st.active |= 1
	}
}

// userPace turns the last four ticks into how steadily the user types and
// clicks: input in all of them is busy, in three steady, in fewer light.
func userPace(active uint8) int {
	switch bits.OnesCount8(active & 0b1111) {
	case 0:
		return agentproto.UserPaceNone
	case 1, 2:
		return agentproto.UserPaceLight
	case 3:
		return agentproto.UserPaceSteady
	}
	return agentproto.UserPaceBusy
}

func (a *app) stopBotNotices() {
	if !a.subsystems.botNotices.started {
		return
	}
	a.subsystems.botNotices.started = false
	ctx, cancel := context.WithTimeout(context.Background(), botGoneWait)
	defer cancel()
	a.bots().ReportGone(ctx)
}

// showBotNotice shows a bot's message, or removes it once the user has seen it.
func (a *app) showBotNotice(n agentproto.BotNotice) {
	id := botNoticePrefix + n.BotID
	if n.Clear {
		a.shell().ClearActivityIfPresent(id)
		if a.winLifecycle.runtimeReady {
			removeBotNotification(n.BotID)
		}
		return
	}
	tx := a.msg()
	ev := shellui.ActivityEvent{
		ID: id, Message: true, Bot: true, Title: n.Title, Body: n.Text, Status: "done", KeepUntilCleared: true,
		ActionLabel: tx.BotsOpenChat(), OnAction: func() { a.openBotChat(n.ChatSessionID) },
	}
	if n.NeedsYou {
		ev.Status = "blocked"
	}
	if ev.Body == "" {
		ev.Body = tx.BotsStateNeedsYou()
	}
	if e, ok := a.bots().FindByChat(n.ChatSessionID); ok {
		ev.Face = &kit.BotFace{BotAvatar: e.Avatar, Picture: a.bots().Picture(e), ID: e.ID, Mood: kit.BotMoodOf(e.BotView, e.Offline), Still: true}
	}
	// A newer message of the same bot is told again.
	a.shell().ClearActivityIfPresent(id)
	a.shell().HandleActivity(ev)
}

// removeBotNotification takes a bot's notification out of Notification
// Center.
func removeBotNotification(botID string) { removeNotification(botNoticePrefix, botID) }

// removeNotification takes the notification about id out of Notification Center.
// On the phone it is the relay's alert, which carries the ID alone.
func removeNotification(prefix, id string) {
	if kit.PlatformDesktop {
		id = shellui.SystemNotificationID(prefix + id)
	}
	mygo.NewNotification(mygo.NotificationOptions{ID: id}).Close()
}

// handleNotificationClick opens what a system notification is about.
func (a *app) handleNotificationClick(id string) {
	if run, ok := strings.CutPrefix(id, shellui.SystemNotificationID(flowNoticePrefix)); ok {
		a.wsCtrl().OpenMainWindow()
		a.openRunWhenHere(run)
		return
	}
	botID, ok := strings.CutPrefix(id, shellui.SystemNotificationID(botNoticePrefix))
	if !ok {
		return
	}
	a.wsCtrl().OpenMainWindow()
	a.subsystems.botNotices.openWhenHere = botID
	a.openNoticedBot()
}

// openNoticedBot opens the bot whose notification was clicked, once its host's list is here.
func (a *app) openNoticedBot() {
	if a.subsystems.botNotices.openWhenHere == "" {
		return
	}
	for _, e := range a.bots().All() {
		if e.ID == a.subsystems.botNotices.openWhenHere {
			a.subsystems.botNotices.openWhenHere = ""
			a.openBotChat(e.ChatSessionID)
			return
		}
	}
}

func (a *app) botListChanged() {
	a.openNoticedBot()
	a.shell().SyncBadge()
	a.reportBotPresence()
}
