//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestResponsiveRenderArtifact(t *testing.T) {
	dir := os.Getenv("KONG_RESPONSIVE_RENDER_DIR")
	if dir == "" {
		t.Skip()
	}
	for _, size := range []struct {
		name          string
		width, height int
		coarse        bool
		top, bottom   float32
	}{
		{"kong-touch-390x844", 390, 844, true, 39, 25},
		{"kong-ipad-portrait-820x1180", 820, 1180, true, 24, 20},
		{"kong-ipad-landscape-1180x820", 1180, 820, true, 24, 20},
		{"kong-desktop-1024x768", 1024, 768, false, 0, 0},
	} {
		a := newApp()
		a.prefs.Interface.Language = "en"
		a.prefs.Interface.Scheme = 2
		proj := agentproto.Project{ID: "orbitkit", Name: "OrbitKit", RootPath: t.TempDir()}
		sess := agentproto.Session{ID: "orbit-thread", ProjectID: proj.ID, Title: "Scheduler retries", Status: "idle"}
		sess.SetActiveNativeThreadID("preview-thread")
		a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}, Sessions: []agentproto.Session{
			sess,
			{ID: "orbit-followup", ProjectID: proj.ID, Title: "Worker health checks", Status: "idle"},
			{ID: "orbit-docs", ProjectID: proj.ID, Title: "Document the event stream", Status: "idle"},
		}})
		workspace := a.wsCtrl().EnsureLayout()
		block := workspace.Blocks[workspace.ActiveWindow().FocusedBlockID]
		a.chatCtrl().SwitchBlockSession(block, sess.ID)
		sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
		sv.Hydration.Hydrated = true
		now := time.Now()
		sv.Items = []*chat.AgentRenderItem{
			{ID: "user-1", TurnID: "turn-1", Kind: "user", Text: "Can you make scheduler retries easier to debug?", Completed: true, SentAtMs: now.Add(-time.Minute).UnixMilli()},
			{ID: "thought-1", TurnID: "turn-1", Kind: "thought", ThoughtSummary: "Inspecting the retry workflow", ThoughtText: "Check the retry deadline, worker status and log context.", Completed: true},
			{ID: "command-1", TurnID: "turn-1", Kind: "command", Command: "go test ./scheduler -run TestRetryDeadline", Output: "ok   orbitkit/scheduler", DurationMs: 915, Status: "completed", Completed: true},
			{ID: "reply-1", TurnID: "turn-1", Kind: "assistant", Status: "completed", Completed: true, Text: "Retries now report their attempt number and the next scheduled time. The worker keeps the original job ID in every log entry.\n\n- Transient failures include the retry delay.\n- Permanent failures record the final attempt.\n\nThe scheduler tests passed."},
		}
		sv.ContentSeq++
		a.chatCtrl().State.EnsurePaneView(block.ID).Draft = "Add a test for the last retry attempt."
		prefs := ui.Preferences{ReduceMotion: true}
		if size.coarse {
			prefs.Pointer, prefs.NoHover = ui.PointerCoarse, true
		}
		tt := ui.NewTesterWith(a.view, size.width, size.height, ui.TesterOptions{Preferences: prefs, Dark: true})
		if size.coarse {
			tt.SetInsets(size.top, 0, size.bottom, 0)
		} else {
			tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
		}
		tt.Frame()
		write := func(name string) {
			t.Helper()
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
		write(size.name)
		if size.coarse && a.wsCtrl().NavA.CompactWorkspace {
			if err := tt.Click(a.msg().ShowSidebar()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			write(size.name + "-drawer")
		}
	}
}
