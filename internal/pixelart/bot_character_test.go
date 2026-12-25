package pixelart

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Every pose holds exactly until the next one is due, so a character asks for
// a frame only when it moves.
func TestBotPoseHoldsUntilNext(t *testing.T) {
	for _, mood := range append([]BotMood{BotAtRest, BotThinking, BotWorking, BotNeedsYou}, BotFeelings()...) {
		changes := 0
		for at := time.Duration(0); at < 40*time.Second; {
			pose := poseBot(mood, at, at)
			next := pose.next
			if next <= 0 {
				t.Fatalf("mood %d at %s never moves again", mood, at)
			}
			last := poseBot(mood, at+next-time.Nanosecond, at)
			pose.next, last.next = 0, 0
			if !reflect.DeepEqual(last, pose) {
				t.Fatalf("mood %d at %s moved before its next pose", mood, at)
			}
			at += next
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

// Every feeling reads differently, moves, and needs no more than ten frames a
// second.
func TestFeelingsDiffer(t *testing.T) {
	seen := map[string]BotMood{}
	for _, mood := range BotFeelings() {
		still := stillBotPose(mood)
		if other, ok := seen[poseText(still)]; ok {
			t.Errorf("moods %d and %d look the same", other, mood)
		}
		seen[poseText(still)] = mood
		if first := poseBot(mood, 100*time.Millisecond, 0); reflect.DeepEqual(first, poseBot(mood, 100*time.Millisecond+first.next, 0)) {
			t.Errorf("mood %d never moves", mood)
		}
	}
	for shape := range botShapes {
		if _, ok := feltShapes[shape]; !ok {
			t.Errorf("%s has no place for a mouth", shape)
		}
		if eyes := eyesOf(botShapes[shape], eyeRowsOf(shape)); eyes[0].w == 0 || eyes[1].w == 0 || eyes[0].x+eyes[0].w > eyes[1].x {
			t.Errorf("%s has its eyes at %v", shape, eyes)
		}
	}
}

func poseText(p botPose) string { return fmt.Sprintf("%+v", p) }

// moves counts how often a character changes on screen, looking ten times a
// second.
func moves(tt *ui.Tester, looks int) int {
	n, last := 0, tt.Image()
	for range looks {
		tt.Advance(100 * time.Millisecond)
		if now := tt.Image(); !imagesEqual(last, now) {
			n, last = n+1, now
		}
	}
	return n
}

// Without motion nothing moves from the first frame on.
func TestStillCharacterHolds(t *testing.T) {
	for _, mood := range append([]BotMood{BotAtRest, BotThinking, BotWorking, BotNeedsYou}, BotFeelings()...) {
		tt := ui.NewTester(func(c *ui.Context) {
			RenderBotCharacter(c, BotCharacter{Shape: "owl", Color: "teal", Size: 27, Mood: mood, Still: true})
		}, 60, 60)
		if n := moves(tt, 60); n != 0 {
			t.Errorf("mood %d moved %d times", mood, n)
		}
	}
}

// A figure that has come to rest holds still for good.
func TestRestingCharacterDrawsNothing(t *testing.T) {
	for _, mood := range []BotMood{BotAtRest, BotTired, BotLoving} {
		start := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
		tt := ui.NewTesterWith(func(c *ui.Context) {
			RenderBotCharacter(c, BotCharacter{Shape: "fox", Color: "blue", Size: 27, Mood: mood, RestAt: start.Add(15 * time.Second)})
		}, 60, 60, ui.TesterOptions{Now: start})
		if n := moves(tt, 140); n < 4 {
			t.Errorf("mood %d moved only %d times", mood, n)
		}
		moves(tt, 60) // its last pose may hold a little longer
		if n := moves(tt, 300); n != 0 {
			t.Errorf("mood %d moved %d times at rest", mood, n)
		}
	}
}
