package main

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func TestMinimalStreamSwitchChangesCurrentTimeline(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Timeline", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Check the build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "build"
	const earlier = "I’ll check the package first."
	const latest = "The package builds. I’ll run the checks."
	sv.Items = []*chat.AgentRenderItem{
		{ID: "user", TurnID: "build", Kind: "user", Completed: true, Text: "Check the build and tests."},
		{ID: "note1", TurnID: "build", Kind: "assistant", Completed: true, Text: earlier},
		{ID: "build", TurnID: "build", Kind: "command", Completed: true, Command: "go build ."},
		{ID: "note2", TurnID: "build", Kind: "assistant", Completed: true, Text: latest},
		{ID: "vet", TurnID: "build", Kind: "command", Completed: true, Command: "go vet .", Output: "Static checks passed."},
		{ID: "test", TurnID: "build", Kind: "command", Status: "running", Command: "go test ."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	a.settingsCtrl().Nav.Selected = settingsui.CategoryIndex("sessions")
	a.settingsCtrl().NavigateSubpage("sessions_advanced")
	settings := testpreview.NewTester(t, a.settingsView, 900, 700)
	toggle := func() {
		t.Helper()
		sw, ok := settings.AccessByRole(ui.RoleSwitch, a.msg().ExperimentalMinimalStreamTitle())
		if !ok {
			t.Fatal("missing minimal timeline switch in session settings")
		}
		settings.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
		settings.Frame()
		tt.Frame() // No new session event or reload.
	}
	checkFull := func() {
		t.Helper()
		var prevY float32
		for _, label := range []string{earlier, "Ran go build .", latest, "Ran go vet .", "Running go test ."} {
			r, ok := tt.Find(label)
			if !ok || r.Y <= prevY {
				t.Errorf("full timeline: missing or misplaced %q; texts=%v", label, tt.Texts())
				return
			}
			prevY = r.Y
		}
	}
	checkFull()
	saveSnapshot(t, tt, "timeline-standard")
	click(t, tt, "Ran go vet .") // Inspecting a step must not open the minimal timeline by default.
	toggle()
	if !a.prefs.Developer.MinimalStream {
		t.Fatal("click did not enable the minimal timeline")
	}
	if tt.HasText(earlier) || !tt.HasText(latest) || hasAccessContaining(tt, "Ran go build .") || hasAccessContaining(tt, "Ran go vet .") {
		t.Fatalf("minimal timeline must fold past notes and completed steps, not the latest note; texts=%v", tt.Texts())
	}
	live := "Running go test . · 3 steps"
	if _, ok := tt.Find("· 3 steps"); !ok {
		t.Fatalf("minimal timeline must show the current action and visible total; texts=%v", tt.Texts())
	}
	saveSnapshot(t, tt, "timeline-minimal")
	click(t, tt, live)
	if !hasAccessContaining(tt, "Ran go build .") || !hasAccessContaining(tt, "Ran go vet .") {
		t.Fatal("expanding the live row did not restore the completed steps")
	}
	click(t, tt, live)
	updates, ok := findAccessContaining(tt, "· 1 update")
	if !ok {
		t.Fatal("missing disclosure for the earlier progress note")
	}
	click(t, tt, updates.Name)
	if !tt.HasText(earlier) {
		t.Fatal("expanding the updates did not restore the earlier note")
	}
	toggle()
	checkFull()
	if !tt.HasText("Static checks passed.") {
		t.Fatal("switching back lost the expanded tool’s output")
	}
}

func TestUnphasedTimelineKeepsFinalReplies(t *testing.T) {
	const turn = "checks"
	note := &chat.AgentRenderItem{Kind: "assistant", TurnID: turn, Text: "Checking the package.", Completed: true}
	cmd := &chat.AgentRenderItem{Kind: "command", TurnID: turn, Command: "go vet .", Completed: true}
	answer := &chat.AgentRenderItem{Kind: "assistant", TurnID: turn, Text: "All checks passed.", Completed: true}
	// Even without a final-answer marker, the terminal reply owns its footer.
	// A later tool result does not turn it into a hidden progress update.
	segs := chat.GroupAgentTurnSegments([]*chat.AgentRenderItem{note, cmd, answer, cmd}, "")
	if len(segs) != 2 || segs[0].AnswerItem != answer || len(segs[0].TraceItems) != 2 || segs[0].TraceItems[0] != note || !segs[1].IsPostAnswerTail {
		t.Fatalf("lost the final reply or its preceding work: %+v", segs)
	}
	// An explicit milestone answer stays a reply even while more tools run.
	answer.Phase = "final_answer"
	segs = chat.GroupAgentTurnSegments([]*chat.AgentRenderItem{answer, cmd}, turn)
	if len(segs) != 2 || segs[0].AnswerItem != answer || !segs[1].IsActive {
		t.Fatalf("folded an explicit answer into continued work: %+v", segs)
	}
}
