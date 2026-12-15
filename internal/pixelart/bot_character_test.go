package pixelart

import (
	"testing"
	"time"
)

// Every pose holds exactly until the next one is due, so a character asks for
// a frame only when it moves.
func TestBotPoseHoldsUntilNext(t *testing.T) {
	for _, mood := range []BotMood{BotAtRest, BotThinking, BotWorking, BotNeedsYou} {
		changes := 0
		for at := time.Duration(0); at < 40*time.Second; {
			pose := poseBot(mood, at, at)
			if pose.next <= 0 {
				t.Fatalf("mood %d at %s never moves again", mood, at)
			}
			last := poseBot(mood, at+pose.next-time.Nanosecond, at)
			if last.y != pose.y || last.shut != pose.shut || last.lookX != pose.lookX || last.dots != pose.dots {
				t.Fatalf("mood %d at %s moved before its next pose", mood, at)
			}
			at += pose.next
			changes++
		}
		if mood == BotAtRest && changes > 45 {
			t.Errorf("a resting bot asks for %d frames in 40 seconds", changes)
		}
	}
}

func TestBotPoseActsOutItsMood(t *testing.T) {
	if pose := poseBot(BotAtRest, 0, 0); !pose.shut {
		t.Error("a resting bot never blinks")
	}
	if pose := poseBot(BotAtRest, time.Second, 0); pose.shut || pose.y != 0 {
		t.Error("a resting bot does not rest")
	}
	if pose := poseBot(BotNeedsYou, 200*time.Millisecond, 0); !pose.mark || pose.y >= 0 {
		t.Error("a bot that needs you does not hop with its mark")
	}
	if pose := poseBot(BotDone, 0, 225*time.Millisecond); pose.y > -1.5 || pose.spark < 0 {
		t.Error("a bot that is done does not jump")
	}
	if pose := poseBot(BotDone, time.Second, time.Minute); pose.y != 0 || pose.spark >= 0 {
		t.Error("a bot that is done never comes to rest")
	}
	if pose := poseBot(BotAsleep, time.Second, 0); !pose.shut || pose.next != 0 {
		t.Error("a sleeping bot does not sleep")
	}
}
