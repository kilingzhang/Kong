//go:build !ios && !android

package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/testpreview"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// Whole-app scaling benchmarks. Each flow runs at three sizes so the growth
// rate is visible: a flow whose time or allocations rise in step with the size
// is doing per-frame or per-event work proportional to everything on screen
// and off it.
//
//	./script/test.sh -run '^$' -bench 'BenchmarkScale' -benchmem
var scaleBenchSizes = []int{100, 1000, 10000}

// scaleBenchIndex builds n sessions over n/50 projects with the mix a long-lived
// workspace has: most sessions idle and old, a few pinned, running, unread,
// settled, or grouped under a parent.
func scaleBenchIndex(n int) agentproto.IndexSnapshot {
	nowMs := time.Now().UnixMilli()
	projects := max(4, n/50)
	snap := agentproto.IndexSnapshot{Revision: 1}
	for p := range projects {
		snap.Projects = append(snap.Projects, agentproto.Project{
			ID:        fmt.Sprintf("proj-%04d", p),
			Name:      fmt.Sprintf("workspace-%04d", p),
			RootPath:  fmt.Sprintf("/tmp/kong-scale/workspace-%04d", p),
			CreatedAt: nowMs - int64(p)*3_600_000,
			UpdatedAt: nowMs - int64(p)*60_000,
		})
	}
	topics := []string{"Refactor sidebar triage", "Fix flaky gateway reconnect", "Profile markdown layout", "Review terminal scrollback", "Plan release notes", "Investigate memory growth", "Port settings search"}
	for i := range n {
		updated := nowMs - int64(i)*7*60_000
		sess := agentproto.Session{
			ID:           fmt.Sprintf("sess-%05d", i),
			ProjectID:    snap.Projects[i%projects].ID,
			Title:        fmt.Sprintf("%s #%05d", topics[i%len(topics)], i),
			Branch:       fmt.Sprintf("feature/topic-%03d", i%97),
			Lineage:      agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
			RuntimeMode:  agentproto.RuntimeModeFullAccess,
			Status:       "idle",
			MessageCount: 4 + i%30,
			CreatedAt:    updated - 3_600_000,
			UpdatedAt:    updated,
		}
		switch {
		case i%50 == 7:
			pinned := updated
			sess.PinnedAt = &pinned
		case i%100 == 13:
			sess.Status = "running"
			started := nowMs - 30_000
			sess.TurnStartedAt = &started
		case i%20 == 5:
			sess.HasUnread = true
		case i%5 == 4:
			settled := updated
			sess.SettledAt = &settled
		case i%10 == 3 && i > 0:
			sess.Lineage.ForkedFromID = fmt.Sprintf("sess-%05d", i-1)
		}
		snap.Sessions = append(snap.Sessions, sess)
	}
	return snap
}

func cloneScaleBenchIndex(snap agentproto.IndexSnapshot) agentproto.IndexSnapshot {
	out := snap
	out.Projects = append([]agentproto.Project(nil), snap.Projects...)
	out.Sessions = append([]agentproto.Session(nil), snap.Sessions...)
	return out
}

type scaleBenchApp struct {
	a      *app
	tt     *testpreview.Tester
	frames int
}

func newScaleBenchApp(b *testing.B, snap agentproto.IndexSnapshot) *scaleBenchApp {
	b.Helper()
	b.Setenv("KONG_PREFERENCES_PATH", filepath.Join(b.TempDir(), "preferences.json"))
	sb := &scaleBenchApp{a: newApp()}
	sb.a.prefs.Interface.Language = "en"
	sb.a.motion = int(kit.MotionOff)
	sb.a.setTestGateway(newFakeGateway(localServerID))
	sb.a.chatCtrl().ApplyAgentIndex(cloneScaleBenchIndex(snap))
	sb.tt = testpreview.NewTester(b, func(c *ui.Context) {
		sb.frames++
		sb.a.view(c)
	}, 1360, 840)
	sb.tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	sb.tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	sb.tt.Frame()
	sb.tt.Frame()
	return sb
}

// reportFrames records how many view builds one iteration needed, because one
// Tester.Frame settles until the view stops asking for another frame.
func (sb *scaleBenchApp) reportFrames(b *testing.B, start int) {
	b.ReportMetric(float64(sb.frames-start)/float64(b.N), "frames/op")
}

func forEachScaleSize(b *testing.B, label string, run func(b *testing.B, n int)) {
	for _, n := range scaleBenchSizes {
		b.Run(fmt.Sprintf("%s=%d", label, n), func(b *testing.B) { run(b, n) })
	}
}

// BenchmarkScaleBootFirstFrame is launch to the first settled frame: building
// the app, applying the session index, and drawing the sidebar and empty pane.
func BenchmarkScaleBootFirstFrame(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		b.Setenv("KONG_PREFERENCES_PATH", filepath.Join(b.TempDir(), "preferences.json"))
		snap := scaleBenchIndex(n)
		frames := 0
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			own := cloneScaleBenchIndex(snap)
			b.StartTimer()
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.motion = int(kit.MotionOff)
			a.setTestGateway(newFakeGateway(localServerID))
			a.chatCtrl().ApplyAgentIndex(own)
			tt := testpreview.NewTester(b, func(c *ui.Context) {
				frames++
				a.view(c)
			}, 1360, 840)
			tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
			tt.Frame()
		}
		b.ReportMetric(float64(frames)/float64(b.N), "frames/op")
	})
}

// BenchmarkScaleSidebarFrame is one steady frame of the main window with the
// sidebar showing n sessions and nothing changing.
func BenchmarkScaleSidebarFrame(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		sb := newScaleBenchApp(b, scaleBenchIndex(n))
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScaleSidebarScrollFrame scrolls the session list by a few rows per frame.
func BenchmarkScaleSidebarScrollFrame(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		sb := newScaleBenchApp(b, scaleBenchIndex(n))
		scroll := &sb.a.chatCtrl().State.SidebarShelves.SidebarListScroll
		maxY := max(scroll.MaxY, 1)
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			scroll.Y = float32((i * 37) % int(maxY))
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScaleSidebarSearchKeystroke is one typed character in the sidebar
// filter box: the query changes and the result list is drawn.
func BenchmarkScaleSidebarSearchKeystroke(b *testing.B) {
	queries := []string{"r", "re", "ref", "refa", "refac", "refact", "gateway", "gateway 0", "memory", "#0001"}
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		sb := newScaleBenchApp(b, scaleBenchIndex(n))
		query := &sb.a.chatCtrl().State.SearchQuery
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			*query = queries[i%len(queries)]
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScaleSidebarSearchSteadyFrame is a frame with an unchanged filter
// query, as while the pointer moves over the results.
func BenchmarkScaleSidebarSearchSteadyFrame(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		sb := newScaleBenchApp(b, scaleBenchIndex(n))
		sb.a.chatCtrl().State.SearchQuery = "refactor"
		sb.tt.Frame()
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScalePaletteOpen opens the command palette and draws its first frame.
func BenchmarkScalePaletteOpen(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		sb := newScaleBenchApp(b, scaleBenchIndex(n))
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sb.a.sidebarUI().OpenQuickPalette(false)
			sb.tt.Frame()
			b.StopTimer()
			sb.a.sidebarUI().CloseQuickPalette()
			sb.tt.Frame()
			b.StartTimer()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScalePaletteKeystroke is one typed character in the open palette.
func BenchmarkScalePaletteKeystroke(b *testing.B) {
	queries := []string{"r", "re", "ref", "refa", "refac", "refact", "gateway", "gateway 0", "memory", "#0001"}
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		sb := newScaleBenchApp(b, scaleBenchIndex(n))
		sb.a.sidebarUI().OpenQuickPalette(false)
		sb.tt.Frame()
		query := &sb.a.chatCtrl().State.PaletteNav.PaletteState.PaletteQuery
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			*query = queries[i%len(queries)]
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScalePaletteSteadyFrame is a frame of the open palette with an unchanged query.
func BenchmarkScalePaletteSteadyFrame(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		sb := newScaleBenchApp(b, scaleBenchIndex(n))
		sb.a.sidebarUI().OpenQuickPalette(false)
		sb.tt.Frame()
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScaleIndexChangeFrame is the server reporting one changed session
// (a title here) and the frame that follows it.
func BenchmarkScaleIndexChangeFrame(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		snap := scaleBenchIndex(n)
		sb := newScaleBenchApp(b, snap)
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			b.StopTimer()
			next := cloneScaleBenchIndex(snap)
			next.Revision = uint64(i + 2)
			next.Sessions[n/2].Title = fmt.Sprintf("Renamed thread %d", i)
			next.Sessions[n/2].UpdatedAt++
			b.StartTimer()
			sb.a.chatCtrl().ApplyAgentIndex(next)
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// scaleBenchThread builds the attach response for a thread of about n timeline
// items. perTurn is how many tool steps one turn holds: 3 gives many short
// exchanges, a large value gives the few long agentic turns of an unattended run.
func scaleBenchThread(sess agentproto.Session, n, perTurn int) agentproto.HydrateResult {
	baseMs := time.Now().Add(-24 * time.Hour).UnixMilli()
	turns := max(1, n/(perTurn+3))
	res := agentproto.HydrateResult{Session: sess, LastSeq: 1}
	for i := range turns {
		tid := fmt.Sprintf("turn-%05d", i)
		startMs := baseMs + int64(i)*15_000
		answer := fmt.Sprintf("Turn %05d result. The change touches `internal/ui/chat/pane_%d.go` and keeps the public API.\n\n- Measured the hot path before editing.\n- Kept the cache invalidation in one place.\n\n", i, i%40)
		if i%3 == 0 {
			answer += "```go\nfunc layoutTurn(width float32, items []Item) float32 {\n\treturn measure(width, items)\n}\n```\n"
		}
		done := func(id, kind string) agentproto.TurnItem {
			return agentproto.TurnItem{ID: fmt.Sprintf("%s-%05d", id, i), Kind: kind, Status: "completed", StartedAtMs: startMs + 200, CompletedAtMs: startMs + 900, DurationMs: 700}
		}
		user := done("u", "user")
		user.Text = fmt.Sprintf("Prompt %05d: please look at the timeline layout and report what is slow.", i)
		thought := done("th", "thought")
		thought.ThoughtText = fmt.Sprintf("Checking the layout pass for turn %05d and its cached heights.", i)
		items := []agentproto.TurnItem{user, thought}
		for step := range perTurn {
			switch step % 3 {
			case 0:
				cmd := done(fmt.Sprintf("cmd-a%d", step), "command")
				cmd.Command, cmd.Output = "go test ./internal/ui/chat/...", "ok  kong/internal/ui/chat 0.41s\n"+strings.Repeat("trace line output\n", 12)
				items = append(items, cmd)
			case 1:
				cmd := done(fmt.Sprintf("cmd-b%d", step), "command")
				cmd.Command, cmd.Output = fmt.Sprintf("rg -n layoutTurn internal/ui/chat/pane_%d.go", step%40), "12:func layoutTurn(width float32, items []Item) float32 {\n"
				items = append(items, cmd)
			default:
				change := done(fmt.Sprintf("fc%d", step), "file_change")
				change.Changes = []agentproto.FileChangeMeta{{Path: fmt.Sprintf("internal/ui/chat/pane_%d.go", step%40), Kind: "update", Additions: 1, Deletions: 1, Diff: "@@ -1,3 +1,3 @@\n package chat\n-var slow = true\n+var slow = false\n"}}
				items = append(items, change)
			}
		}
		reply := done("a", "assistant")
		reply.Phase, reply.Text = "final_answer", answer
		res.Turns = append(res.Turns, agentproto.HydrateTurn{
			TurnID: tid, Status: "completed", StartedAtMs: startMs, CompletedAtMs: startMs + 9_000, DurationMs: 9_000,
			Items: append(items, reply),
		})
	}
	return res
}

// newScaleBenchThread returns an app with one session and the attach response
// that holds its n timeline items. Nothing is applied yet, so the caller
// decides when the thread opens.
func newScaleBenchThread(b *testing.B, n, perTurn int) (*scaleBenchApp, agentproto.HydrateResult) {
	b.Helper()
	snap := scaleBenchIndex(8)
	return newScaleBenchApp(b, snap), scaleBenchThread(snap.Sessions[0], n, perTurn)
}

// openScaleBenchThread applies the attach response, shows the thread in the
// focused pane and settles it.
func openScaleBenchThread(b *testing.B, n, perTurn int) (*scaleBenchApp, *chat.SessionView, string) {
	b.Helper()
	sb, res := newScaleBenchThread(b, n, perTurn)
	sb.a.chatCtrl().ApplyAgentHydrateResult(res)
	sb.a.chatCtrl().BindActivePaneToSession(res.Session.ID)
	sb.tt.Frame()
	sb.tt.Frame()
	sv := sb.a.chatCtrl().State.EnsureSessionView(res.Session.ID)
	if len(sv.Items) < n/2 {
		b.Fatalf("thread holds %d items, want about %d", len(sv.Items), n)
	}
	return sb, sv, res.Session.ID
}

func (sb *scaleBenchApp) focusedPane() *chat.PaneView {
	blkID := sb.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	return sb.a.chatCtrl().State.EnsurePaneView(blkID)
}

// scaleBenchThreadShapes are the two ways a thread reaches a given size.
var scaleBenchThreadShapes = []struct {
	name    string
	perTurn int
}{
	{"short-turns", 3},
	{"long-turns", 240},
}

func forEachThreadShape(b *testing.B, run func(b *testing.B, n, perTurn int)) {
	for _, shape := range scaleBenchThreadShapes {
		b.Run(shape.name, func(b *testing.B) {
			forEachScaleSize(b, "items", func(b *testing.B, n int) { run(b, n, shape.perTurn) })
		})
	}
}

// BenchmarkScaleThreadOpen is the attach response for a thread of n items
// arriving, the thread being shown, and its first settled frame.
func BenchmarkScaleThreadOpen(b *testing.B) {
	forEachThreadShape(b, func(b *testing.B, n, perTurn int) {
		frames := 0
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			sb, res := newScaleBenchThread(b, n, perTurn)
			start := sb.frames
			b.StartTimer()
			sb.a.chatCtrl().ApplyAgentHydrateResult(res)
			sb.a.chatCtrl().BindActivePaneToSession(res.Session.ID)
			sb.tt.Frame()
			frames += sb.frames - start
		}
		b.ReportMetric(float64(frames)/float64(b.N), "frames/op")
	})
}

// BenchmarkScaleThreadScrollFrame is one scroll frame in the middle of an open thread.
func BenchmarkScaleThreadScrollFrame(b *testing.B) {
	forEachThreadShape(b, func(b *testing.B, n, perTurn int) {
		sb, _, _ := openScaleBenchThread(b, n, perTurn)
		pv := sb.focusedPane()
		pv.Creating.PinnedBottom = false
		maxY := max(pv.Scroll.MaxY, 400)
		pv.Scroll.Y = maxY / 2
		sb.tt.Frame()
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			pv.Scroll.Y = maxY/2 + float32((i*23)%300)
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScaleThreadSteadyFrame is a frame of an open thread at the bottom with nothing changing.
func BenchmarkScaleThreadSteadyFrame(b *testing.B) {
	forEachThreadShape(b, func(b *testing.B, n, perTurn int) {
		sb, _, _ := openScaleBenchThread(b, n, perTurn)
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// startScaleBenchStream starts a running turn at the end of the thread, with
// toolSteps finished tool calls before the reply, and returns the assistant
// item its deltas extend. Everything arrives as the events the server sends.
func startScaleBenchStream(sb *scaleBenchApp, sessID string, toolSteps int) *chat.AgentRenderItem {
	const turnID = "turn-live"
	ctrl := sb.a.chatCtrl()
	ctrl.SetAgentSessionStatus(sessID, "running", "")
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessID, TurnID: turnID, Type: "turn_started"})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessID, TurnID: turnID, ItemID: "u-live", Type: "item_completed",
		Item: &agentproto.TurnItem{ID: "u-live", Kind: "user", Text: "Explain what the profile shows.", Status: "completed"}})
	for step := range toolSteps {
		id := fmt.Sprintf("cmd-live-%05d", step)
		item := &agentproto.TurnItem{ID: id, Kind: "command", Command: fmt.Sprintf("rg -n layoutTurn pane_%d.go", step), Output: "12:func layoutTurn() {}\n", Status: "completed", DurationMs: 40}
		ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessID, TurnID: turnID, ItemID: id, Type: "item_started", Item: item})
		ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessID, TurnID: turnID, ItemID: id, Type: "item_completed", Item: item})
	}
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessID, TurnID: turnID, ItemID: "a-live", Type: "item_started",
		Item: &agentproto.TurnItem{ID: "a-live", Kind: "assistant", Phase: "final_answer"}})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessID, TurnID: turnID, ItemID: "a-live", Type: "agent_delta", Phase: "final_answer", Delta: "Streaming the answer:\n\n"})
	sb.tt.Frame()
	sb.tt.Frame()
	return ctrl.State.EnsureSessionView(sessID).LookupRenderItem(turnID, "a-live")
}

func runScaleBenchStreamDeltas(b *testing.B, sb *scaleBenchApp, sessID string, reply *chat.AgentRenderItem) {
	b.Helper()
	if reply == nil || reply.Completed {
		b.Fatal("the streamed reply is not running")
	}
	base := reply.Text
	start := sb.frames
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if i%256 == 255 {
			reply.Text = base
		}
		sb.a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
			SessionID: sessID, TurnID: reply.TurnID, ItemID: reply.ID, Type: "agent_delta", Phase: "final_answer", Delta: "more words ",
		})
		sb.tt.Frame()
	}
	sb.reportFrames(b, start)
}

// BenchmarkScaleThreadStreamDelta is one streamed text delta arriving at the
// end of a thread of n finished items, and the frame that draws it.
func BenchmarkScaleThreadStreamDelta(b *testing.B) {
	forEachThreadShape(b, func(b *testing.B, n, perTurn int) {
		sb, _, sessID := openScaleBenchThread(b, n, perTurn)
		runScaleBenchStreamDeltas(b, sb, sessID, startScaleBenchStream(sb, sessID, 2))
	})
}

// BenchmarkScaleLiveTurnStreamDelta is one streamed text delta in a running
// turn that has already made n tool calls, and the frame that draws it.
func BenchmarkScaleLiveTurnStreamDelta(b *testing.B) {
	forEachScaleSize(b, "steps", func(b *testing.B, n int) {
		sb, _, sessID := openScaleBenchThread(b, 60, 3)
		runScaleBenchStreamDeltas(b, sb, sessID, startScaleBenchStream(sb, sessID, n))
	})
}

// BenchmarkScaleStreamDeltaWithSessions is one streamed text delta in a short
// thread while the sidebar holds n sessions, and the frame that draws it.
func BenchmarkScaleStreamDeltaWithSessions(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		snap := scaleBenchIndex(n)
		sb := newScaleBenchApp(b, snap)
		sessID := snap.Sessions[0].ID
		sb.a.chatCtrl().ApplyAgentHydrateResult(scaleBenchThread(snap.Sessions[0], 60, 3))
		sb.a.chatCtrl().BindActivePaneToSession(sessID)
		sb.tt.Frame()
		runScaleBenchStreamDeltas(b, sb, sessID, startScaleBenchStream(sb, sessID, 2))
	})
}

// BenchmarkScaleSessionStatusFlipFrame is one session starting or finishing a
// turn while the sidebar holds n sessions, and the frame that follows.
func BenchmarkScaleSessionStatusFlipFrame(b *testing.B) {
	forEachScaleSize(b, "sessions", func(b *testing.B, n int) {
		snap := scaleBenchIndex(n)
		sb := newScaleBenchApp(b, snap)
		sessID := snap.Sessions[n/2].ID
		start := sb.frames
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			status := "running"
			if i%2 == 1 {
				status = "idle"
			}
			sb.a.chatCtrl().SetAgentSessionStatus(sessID, status, "")
			sb.tt.Frame()
		}
		sb.reportFrames(b, start)
	})
}

// BenchmarkScaleReasoningDeltaApply is applying one reasoning delta to a thought
// that already holds n bytes, without drawing.
func BenchmarkScaleReasoningDeltaApply(b *testing.B) {
	for _, n := range []int{1 << 10, 16 << 10, 256 << 10} {
		b.Run(fmt.Sprintf("bytes=%d", n), func(b *testing.B) {
			sb, sv, sessID := openScaleBenchThread(b, 60, 3)
			sb.a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{SessionID: sessID, TurnID: "turn-live", ItemID: "th-live", Type: "item_started",
				Item: &agentproto.TurnItem{ID: "th-live", Kind: "thought"}})
			thought := sv.LookupRenderItem("turn-live", "th-live")
			base := strings.Repeat("x", n)
			thought.ThoughtText = base
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				if i%64 == 63 {
					thought.ThoughtText = base
				}
				sb.a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
					SessionID: sessID, TurnID: thought.TurnID, ItemID: thought.ID, Type: "reasoning_text_delta", Delta: "more words ",
				})
			}
		})
	}
}

// BenchmarkScaleSettingsOpen builds the settings window and draws its first frame.
func BenchmarkScaleSettingsOpen(b *testing.B) {
	b.Setenv("KONG_PREFERENCES_PATH", filepath.Join(b.TempDir(), "preferences.json"))
	b.ReportAllocs()
	for range b.N {
		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(kit.MotionOff)
		tt := testpreview.NewTester(b, a.settingsView, 900, 556)
		tt.Frame()
	}
}

// BenchmarkScaleSettingsFrame is a steady frame of the open settings window.
func BenchmarkScaleSettingsFrame(b *testing.B) {
	b.Setenv("KONG_PREFERENCES_PATH", filepath.Join(b.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	tt := testpreview.NewTester(b, a.settingsView, 900, 556)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		tt.Frame()
	}
}
