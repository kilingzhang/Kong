//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"
	"time"
)

// TestBotHearsOfItsRooms: news of a room a bot opened reaches its chat as
// one wake, a room that keeps calling is not heard for the rest of the hour
// but its end always is, and the bot block lists the rooms at work
// (docs/specs/hive.md 7.6).
func TestBotHearsOfItsRooms(t *testing.T) {
	old := roomNewsWait
	roomNewsWait = 30 * time.Millisecond
	t.Cleanup(func() { roomNewsWait = old })
	e := newReviewEnv(t)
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
	e.svc.TellBotAboutRoom(e.bot.ID, "room-1", "Ada asks the person about T1: Which server?", false)
	e.svc.TellBotAboutRoom(e.bot.ID, "room-1", "Bo to the person: the proxy is fine", false)
	e.woken(t, "Ada asks the person", "Bo to the person")
	if got := len(e.driver.allPrompts()) - n; got != 1 {
		t.Fatalf("news that came together woke the bot %d times", got)
	}

	n = len(e.driver.allPrompts())
	for i := range maxRoomWakesPerHour + 3 {
		e.svc.TellBotAboutRoom(e.bot.ID, "room-2", "Ada to the person: once more "+strings.Repeat("!", i), false)
		time.Sleep(2 * roomNewsWait)
		waitForSessionIdle(t, e.svc, e.bot.ChatSessionID)
	}
	if got := len(e.driver.allPrompts()) - n; got > maxRoomWakesPerHour {
		t.Fatalf("one room woke the bot %d more times within the hour", got)
	}
	e.svc.TellBotAboutRoom(e.bot.ID, "room-2", "The room finished. Conclusion: fixed", true)
	e.woken(t, "The room finished. Conclusion: fixed")
	e.svc.TellBotAboutRoom("", "room-3", "nobody's", false)
}
