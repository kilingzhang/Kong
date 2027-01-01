//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// reviewInstruction is as long and as structured as Bots write them.
const reviewInstruction = `Write the weekly review of the **greenhouse** project. Keep it short and lead with what needs a decision.

1. Read the notes of the last seven days in ` + "`notes/weekly`" + ` and sort them by topic:
   - finished work, with a link to the note
   - open questions, and who can answer them
   - anything that waits for a delivery
2. Compare the sensor readings with the week before.
   - Say only what changed by more than 10%.
   - Leave out sensors that were offline.
3. Check the [planting calendar](https://example.com/calendar) for the next two weeks.

Rules:
- Never change the notes.
- When a source is missing, say which one and go on.
- End with at most three next steps.

## How to write it

Use plain words and short sentences. Start every point with what changed, then say why it matters, then what you suggest.
Put numbers in a table only when there are more than three of them, and round them.`

// reviewRoutine is the routine of these pictures.
func (s *botsScene) reviewRoutine() agentproto.BotRoutineView {
	return agentproto.BotRoutineView{BotRoutine: agentproto.BotRoutine{
		ID: "rt_review", BotID: "b1", Name: "Weekly greenhouse review", Enabled: true, Instruction: reviewInstruction,
		Triggers: []agentproto.BotTrigger{{ID: "t_1", Type: agentproto.BotTriggerSchedule, TimeOfDay: "08:30", Weekdays: []int{1, 4}}},
	}, NextRunAtMs: s.at(24+8, 30)}
}

// runs gives a routine its last runs.
func (s *botsScene) runs(r agentproto.BotRoutineView) {
	s.gw.Handle("agent.bots.routines.get", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotRoutineDetail{BotRoutineView: r, Runs: []agentproto.BotRoutineRun{
			{ID: "run_3", Status: agentproto.BotRunSucceeded, Cause: agentproto.BotTriggerSchedule, StartedAtMs: s.at(8, 30), FinishedAtMs: s.at(8, 34)},
			{ID: "run_2", Status: agentproto.BotRunFailed, Cause: agentproto.BotTriggerSchedule, Error: agentproto.BotRunErrRestart, StartedAtMs: s.at(8-24, 30), FinishedAtMs: s.at(8-24, 31)},
			{ID: "run_1", Status: agentproto.BotRunSucceeded, Cause: agentproto.BotRunTest, StartedAtMs: s.at(-30, 12), FinishedAtMs: s.at(-30, 13)},
		}}, nil
	})
}

// routine opens the page of the review and walks through its states.
func (s *botsScene) routine(t *testing.T, name string) {
	t.Helper()
	tx, phone := s.a.tx(), strings.HasPrefix(name, "phone")
	s.a.botsUI().SetProfileOpen(true)
	s.frames(4)
	clickNamed(t, s.tt, ui.RoleButton, "Weekly greenhouse review")
	s.frames(4)
	s.shot(t, name+"-page")
	if !s.tt.HasText(tx.AgentMessageShowMore()) {
		t.Fatalf("a long instruction should be folded: %v", s.tt.Texts())
	}
	clickNamed(t, s.tt, ui.RoleButton, tx.AgentMessageShowMore())
	s.shot(t, name+"-whole")
	clickNamed(t, s.tt, ui.RoleButton, tx.BotsRoutineEdit())
	s.shot(t, name+"-edit")

	if in, _ := s.tt.AccessByRole(ui.RoleTextField, tx.BotsFieldName()); in.Focused != !phone {
		t.Fatal("only a Mac starts in the name: the keyboard of a phone waits until the user taps a field")
	}
	// What shows of the field ends at the edge of the page while more of it is
	// hidden there.
	field := func() ui.Rect {
		in, _ := s.tt.AccessByRole(ui.RoleTextField, tx.BotsRoutineInstruction())
		return in.Bounds
	}
	edge := func() float32 {
		save, _ := s.tt.AccessByRole(ui.RoleButton, tx.BotsSave())
		return save.Bounds.Y - 12
	}
	clickNamed(t, s.tt, ui.RoleTextField, tx.BotsRoutineInstruction())
	top := float32(0)
	if phone {
		top = 59
		s.tt.SetInsets(top, 0, 336, 0)
		s.shot(t, name+"-keyboard")
		if f := field(); f.H < 30 {
			t.Fatalf("the keyboard covers the text the user tapped: %v", f)
		}
	}
	// The page goes along with the caret, to the end of the text and back.
	s.tt.Key(ui.Cmd, ui.KeyDown)
	s.tt.Type("\n\nThat is all.")
	s.shot(t, name+"-typed")
	if end := field().Y + field().H; end > edge()-8 || end < edge()-120 {
		t.Fatalf("the end of the text is at %v, the page ends at %v", end, edge())
	}
	s.tt.Key(ui.Cmd, ui.KeyUp)
	s.shot(t, name+"-top")
	if f := field(); f.Y < top+8 || f.Y > edge()-40 {
		t.Fatalf("the text starts at %v, the page shows from %v to %v", f.Y, top, edge())
	}
}

func TestBotRoutineScenes(t *testing.T) {
	for name, size := range map[string][2]float32{"17-routine": {1180, 720}, "17-routine-narrow": {900, 640}} {
		t.Run(name, func(t *testing.T) {
			s := newBotsScene(t, size[0], size[1], nil)
			s.withReview()
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
			s.routine(t, name)
		})
	}
	t.Run("phone", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		s.withReview()
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
		s.routine(t, "phone-17-routine")
	})
}

// withReview puts the review first among the main Bot's routines.
func (s *botsScene) withReview() {
	r := s.reviewRoutine()
	s.runs(r)
	seedPhoneBots(s.a, s.gw, s.team(func(v *agentproto.BotView) {
		v.Routines = append([]agentproto.BotRoutineView{r}, v.Routines...)
	})...)
	s.frames(3)
}

// TestBotRoutineTriggerScenes draws the form with every kind of trigger, with
// a mistake in it, and the question before the changes are dropped.
func TestBotRoutineTriggerScenes(t *testing.T) {
	states := func(t *testing.T, s *botsScene, name string) {
		t.Helper()
		tx := s.a.tx()
		r := s.reviewRoutine()
		r.ID, r.Name, r.Instruction = "rt_kinds", "Greenhouse watch", "Say what changed, in one sentence."
		r.Triggers = []agentproto.BotTrigger{
			{ID: "t_1", Type: agentproto.BotTriggerSchedule, EveryMinutes: 120},
			{ID: "t_2", Type: agentproto.BotTriggerSchedule, RunAt: "2099-03-04T08:30:00Z"},
			{ID: "t_3", Type: agentproto.BotTriggerKongEvent, Events: []string{agentproto.BotEventSessionFinished}, Filter: "Only the planting project"},
			{ID: "t_4", Type: agentproto.BotTriggerWatch, URL: "https://example.com/seeds", EveryMinutes: 60},
			{ID: "t_5", Type: agentproto.BotTriggerWatch, Command: "cat notes/stock.txt", EveryMinutes: 30},
			{ID: "t_6", Type: agentproto.BotTriggerWebhook},
		}
		s.runs(r)
		seedPhoneBots(s.a, s.gw, s.team(func(v *agentproto.BotView) { v.Routines = []agentproto.BotRoutineView{r} })...)
		s.frames(3)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
		s.a.botsUI().SetProfileOpen(true)
		s.frames(4)
		clickNamed(t, s.tt, ui.RoleButton, r.Name)
		s.shot(t, name+"-page")
		clickNamed(t, s.tt, ui.RoleButton, tx.BotsRoutineEdit())
		s.shot(t, name+"-edit")
		clickNamed(t, s.tt, ui.RoleTextField, tx.BotsFieldName())
		s.tt.Key(ui.Cmd, ui.KeyA)
		s.tt.Key(0, ui.KeyBackspace)
		clickNamed(t, s.tt, ui.RoleButton, tx.BotsSave())
		s.shot(t, name+"-mistake")
		if !s.tt.HasText(tx.BotsRoutineNeedsName()) {
			t.Fatalf("the form should say what is missing: %v", s.tt.Texts())
		}
		clickNamed(t, s.tt, ui.RoleButton, tx.BotsCancel())
		s.shot(t, name+"-discard")
		if !s.tt.HasText(tx.BotsRoutineDiscardTitle()) {
			t.Fatal("Cancel should ask before it drops changes")
		}
	}
	t.Run("glass", func(t *testing.T) {
		s := newBotsScene(t, 1180, 720, nil)
		s.a.material = 0
		s.a.prefs.Interface.SetEffectiveMaterial(kit.PlatformDesktop, 0)
		states(t, s, "18-triggers-glass")
	})
	t.Run("mac", func(t *testing.T) { states(t, newBotsScene(t, 1180, 1120, nil), "18-triggers") })
	t.Run("phone", func(t *testing.T) { states(t, newPhoneBotsScene(t, nil), "phone-18-triggers") })
}
