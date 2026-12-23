//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// TestBotHearsOfItsRooms: news of a room a bot opened reaches its chat as
// one wake, a room that keeps calling is not heard for the rest of the hour
// but its end always is, and the bot block lists the rooms at work
// (docs/specs/hive.md 7.6).
func TestBotHearsOfItsRooms(t *testing.T) {
	old := roomNewsWait
	roomNewsWait = 30 * time.Millisecond
	t.Cleanup(func() { roomNewsWait = old })
	e := newCardEnv(t)
	// The block comes whole when a conversation begins, and what changed
	// since with each message.
	e.say(t, "Hi")
	waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	e.svc.SetBotRooms(func(botID string) []string {
		if botID != e.bot.ID {
			return nil
		}
		return []string{`- room "Fix uploads" (room-1): at work, 1 of 3 tasks done`}
	})

	e.say(t, "How is it going?")
	if told := e.driver.told(); !strings.Contains(told, `- room "Fix uploads" (room-1): at work, 1 of 3 tasks done`) {
		t.Fatalf("the bot block has no room:\n%s", told)
	}
	waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)

	n := len(e.driver.allPrompts())
	e.svc.TellBotAboutRoom("", agentproto.RoomBotNews{BotID: e.bot.ID, RoomID: "room-1", Text: "Ada asks the person about T1: Which server?", End: false})
	e.svc.TellBotAboutRoom("", agentproto.RoomBotNews{BotID: e.bot.ID, RoomID: "room-1", Text: "Bo to the person: the proxy is fine", End: false})
	e.woken(t, "Ada asks the person", "Bo to the person")
	if got := len(e.driver.allPrompts()) - n; got != 1 {
		t.Fatalf("news that came together woke the bot %d times", got)
	}

	n = len(e.driver.allPrompts())
	for i := range maxRoomWakesPerHour + 3 {
		e.svc.TellBotAboutRoom("", agentproto.RoomBotNews{BotID: e.bot.ID, RoomID: "room-2", Text: "Ada to the person: once more " + strings.Repeat("!", i), End: false})
		time.Sleep(2 * roomNewsWait)
		waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	}
	if got := len(e.driver.allPrompts()) - n; got > maxRoomWakesPerHour {
		t.Fatalf("one room woke the bot %d more times within the hour", got)
	}
	e.svc.TellBotAboutRoom("", agentproto.RoomBotNews{BotID: e.bot.ID, RoomID: "room-2", Text: "The room finished. Conclusion: fixed", End: true})
	e.woken(t, "The room finished. Conclusion: fixed")
	e.svc.TellBotAboutRoom("", agentproto.RoomBotNews{BotID: "", RoomID: "room-3", Text: "nobody's", End: false})
}
