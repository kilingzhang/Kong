package main

import (
	"context"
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
	openWhenHere string // the bot whose notification was clicked before its host answered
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
			mygo.RunOnMain(report)
		}
	}()
	report()
}

// noteChatInFront reports the user's presence when another chat came to the front.
func (a *app) noteChatInFront() {
	if st := &a.subsystems.botNotices; st.started && st.reportedChat != a.chatCtrl().VisibleChatID() {
		a.reportBotPresence()
	}
}

func (a *app) reportBotPresence() {
	st := &a.subsystems.botNotices
	if !st.started || a.allowQuit {
		return
	}
	st.reportedChat = a.chatCtrl().VisibleChatID()
	p := agentchat.BotPresence{ChatSessionID: st.reportedChat, Language: a.currentLocale()}
	if kit.PlatformDesktop {
		p.Focused = mygo.FocusedWindow() != nil
		// Linux does not say how long it has been idle.
		if runtime.GOOS != "linux" {
			p.Idle = mygo.Power.IdleTime()
			p.InUse = !st.screenLocked && p.Idle < botDesktopIdle && a.shell().Notices.Permission != "denied"
		}
	} else {
		p.Focused = !st.inactive && !a.mobileRuntime().IsInBackground()
	}
	a.bots().ReportPresence(time.Now(), p)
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
		ID: id, Bot: true, Title: n.Title, Body: n.Text, Status: "done", KeepUntilCleared: true,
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
// Center. On the phone it is the relay's alert, which carries the bot's ID.
func removeBotNotification(botID string) {
	id := botID
	if kit.PlatformDesktop {
		id = shellui.SystemNotificationID(botNoticePrefix + botID)
	}
	mygo.NewNotification(mygo.NotificationOptions{ID: id}).Close()
}

// handleNotificationClick opens what a system notification is about.
func (a *app) handleNotificationClick(id string) {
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
