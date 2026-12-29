//go:build !ios && !android

package main

import (
	"fmt"
	"image"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

const (
	bgJumpLauncherID     = "toolu_bg_jump_launcher"
	bgJumpLauncherOutput = "Command running in background with ID: b7. Output is being written to: /tmp/kong/tasks/b7.output."
	bgJumpSilentFor      = 20 * time.Minute
	// The highlight's first pulse ramps in over 325ms; sampling past the ramp
	// keeps the tint measurable whether or not the jump needed to scroll.
	bgJumpHighlightRamp = 300 * time.Millisecond
)

func bgJumpTurnID(turn int) string { return fmt.Sprintf("bg-jump-turn-%02d", turn) }

// bgJumpSeedSession replaces the session with a long settled conversation. The
// turn at launcherTurn moved one command to the background, the way Claude
// reports it, and hides it in a collapsed group of three commands.
func bgJumpSeedSession(t *testing.T, a *app, sessID string, turns, launcherTurn int) {
	t.Helper()
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	var items []*chat.AgentRenderItem
	for i := range turns {
		tid := bgJumpTurnID(i)
		items = append(items,
			&chat.AgentRenderItem{ID: fmt.Sprintf("bg-jump-u-%02d", i), TurnID: tid, Kind: "user", Completed: true, Status: "completed",
				Text: fmt.Sprintf("Prompt %02d: check the build and summarize the result.", i)},
			&chat.AgentRenderItem{ID: fmt.Sprintf("bg-jump-th-%02d", i), TurnID: tid, Kind: "thought", Completed: true, Status: "completed",
				DurationMs: 800, ThoughtText: fmt.Sprintf("Planned step %02d.", i)},
		)
		if i == launcherTurn {
			items = append(items,
				&chat.AgentRenderItem{ID: fmt.Sprintf("bg-jump-cmd-%02d-a", i), TurnID: tid, Kind: "command", Completed: true, Status: "completed",
					DurationMs: 900, Command: "go vet ./...", Output: strings.Repeat("vet output line\n", 6)},
				&chat.AgentRenderItem{ID: bgJumpLauncherID, TurnID: tid, Kind: "command", Completed: true, Status: "completed",
					Command: "sleep 900", Output: bgJumpLauncherOutput},
				&chat.AgentRenderItem{ID: fmt.Sprintf("bg-jump-cmd-%02d-c", i), TurnID: tid, Kind: "command", Completed: true, Status: "completed",
					DurationMs: 1500, Command: "go test ./...", Output: strings.Repeat("test output line\n", 6)},
			)
		} else {
			items = append(items, &chat.AgentRenderItem{ID: fmt.Sprintf("bg-jump-cmd-%02d", i), TurnID: tid, Kind: "command", Completed: true,
				Status: "completed", DurationMs: 1200, Command: "go test ./...", Output: strings.Repeat("trace output line\n", 10)})
		}
		items = append(items, &chat.AgentRenderItem{ID: fmt.Sprintf("bg-jump-a-%02d", i), TurnID: tid, Kind: "assistant", Completed: true,
			Status: "completed", Text: fmt.Sprintf("Answer %02d: all checks passed and the notes are ready.", i)})
	}
	sv.Items = items
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.LatestTurnID = items[len(items)-1].TurnID
	sv.ContentSeq++
}

// bgJumpPublishStall publishes the session the server projects while one
// background command has been silent for a while: still running, with the
// stalled step named so the banner can reveal it.
func bgJumpPublishStall(tt *ui.Tester, a *app, sessID, itemID string) {
	snap := a.chatCtrl().State.Index
	for i := range snap.Sessions {
		if snap.Sessions[i].ID != sessID {
			continue
		}
		s := &snap.Sessions[i]
		s.Status = "running"
		s.BackgroundTaskCount = 1
		s.BackgroundTaskStalledSinceMs = tt.Now().Add(-bgJumpSilentFor).UnixMilli()
		s.BackgroundTaskItemID = itemID
		s.TurnStall = nil
	}
	a.chatCtrl().ApplyAgentIndex(snap)
}

func bgJumpButton(tt *ui.Tester, name string) (ui.AccessInfo, bool) {
	for _, node := range tt.AccessAll() {
		if node.Role == ui.RoleButton && node.Name == name && node.Bounds.W > 0 && node.Bounds.H > 0 {
			return node, true
		}
	}
	return ui.AccessInfo{}, false
}

func bgJumpStepButton(tt *ui.Tester) (ui.AccessInfo, bool) {
	for _, node := range tt.AccessAll() {
		if node.Role == ui.RoleButton && strings.Contains(node.Name, "sleep 900") && node.Bounds.W > 0 && node.Bounds.H > 0 {
			return node, true
		}
	}
	return ui.AccessInfo{}, false
}

func bgJumpClickCenter(tt *ui.Tester, node ui.AccessInfo) {
	tt.ClickAt(node.Bounds.X+node.Bounds.W/2, node.Bounds.Y+node.Bounds.H/2)
}

// bgJumpSettle runs animated frames until the reveal reached its step.
func bgJumpSettle(tt *ui.Tester, pv *chat.PaneView) {
	for range 240 {
		if !pv.ItemReveal.Pending && !pv.Scroll.Scrolling() {
			return
		}
		tt.Advance(16 * time.Millisecond)
	}
}

// bgJumpChangedPixels counts the pixels of a step's highlight band that differ
// between two frames.
func bgJumpChangedPixels(before, after *image.RGBA, step ui.Rect) int {
	x0, y0 := max(0, int(step.X)-6), max(0, int(step.Y)-2)
	x1 := min(before.Bounds().Max.X, int(step.X+step.W)+6)
	y1 := min(before.Bounds().Max.Y, int(step.Y+step.H)+4)
	changed := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if before.RGBAAt(x, y) != after.RGBAAt(x, y) {
				changed++
			}
		}
	}
	return changed
}

// bgJumpSnapshot copies the last frame, which the tester repaints in place.
func bgJumpSnapshot(img *image.RGBA) *image.RGBA {
	out := image.NewRGBA(img.Rect)
	copy(out.Pix, img.Pix)
	return out
}

func bgJumpAssertStepInView(t *testing.T, tt *ui.Tester, pv *chat.PaneView) ui.AccessInfo {
	t.Helper()
	step, ok := bgJumpStepButton(tt)
	if !ok {
		t.Fatal("the stalled command step should be rendered")
	}
	viewport := pv.MdLayout.ChatViewportBounds
	if step.Bounds.Y < viewport.Y+8 || step.Bounds.Y+step.Bounds.H > viewport.Y+viewport.H {
		t.Fatalf("the stalled step should sit inside the chat viewport: step=%+v viewport=%+v", step.Bounds, viewport)
	}
	return step
}

func TestAgentBackgroundBannerJumpRevealsStalledTask(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, true)
	a.material = 0
	a.prefs.Interface.Language = "en"
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	a.prefs.Themes.LightID = "warm-clay-light"
	a.invalidateThemeCache()
	tx := a.msg()
	ctrl := a.chatCtrl()

	// Twelve turns keep the early turns virtualized, three screens above the bottom.
	const launcherTurn = 3
	bgJumpSeedSession(t, a, sess.ID, 12, launcherTurn)
	sv := ctrl.State.EnsureSessionView(sess.ID)
	pv := ctrl.State.EnsurePaneView(blk.ID)
	tt := ui.NewTesterWith(a.view, 1360, 840, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}, Dark: false,
	})
	tt.Frame()
	tt.Frame()

	bgJumpPublishStall(tt, a, sess.ID, bgJumpLauncherID)
	tt.Frame()
	tt.Frame()

	stalledText := tx.AgentBackgroundTasksNoOutput(1, kit.FormatSidebarDuration(tx, bgJumpSilentFor))
	jump, ok := bgJumpButton(tt, stalledText)
	if !ok {
		t.Fatalf("the stalled background banner should offer its message as a button, text %q", stalledText)
	}
	for _, name := range []string{tx.AgentTurnStallContinueButton("30m"), tx.AgentStop(), tx.AgentDismissNotice()} {
		if _, ok := bgJumpButton(tt, name); !ok {
			t.Fatalf("banner action %q should stay available beside the jump", name)
		}
	}
	if gap := pv.Scroll.MaxY - pv.Scroll.Y; gap > 1 {
		t.Fatalf("the session should start at the bottom, %.1f above it", gap)
	}
	if _, shown := bgJumpStepButton(tt); shown {
		t.Fatal("the stalled step starts hidden in a collapsed group")
	}
	saveMobileRenderPNG(t, dir, "bg-jump-desktop-before", tt)

	bgJumpClickCenter(tt, jump)
	tt.Frame()
	bgJumpSettle(tt, pv)

	if !sv.Disclosures.WorkedFor[bgJumpTurnID(launcherTurn)] {
		t.Fatal("the jump should open the settled turn that hides the stalled step")
	}
	if !sv.Disclosures.ExpandedTools[bgJumpLauncherID] {
		t.Fatal("the jump should expand the stalled command step")
	}
	if pv.ItemReveal.Pending || pv.ItemReveal.ItemID != bgJumpLauncherID {
		t.Fatalf("the reveal should have reached its step and highlight it: %+v", pv.ItemReveal)
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("jumping away from the bottom should release the pinned composer")
	}
	step := bgJumpAssertStepInView(t, tt, pv)
	viewport := pv.MdLayout.ChatViewportBounds
	if above := pv.Scroll.MaxY - pv.Scroll.Y; above < viewport.H {
		t.Fatalf("the stalled step sits eight turns above the bottom, so the view should leave the bottom by at least a screen, got %.1f", above)
	}
	if !tt.HasText("background with ID: b7") {
		t.Fatal("the expanded step should show the command output that names the background task")
	}
	saveMobileRenderPNG(t, dir, "bg-jump-desktop-highlight", tt)
	tinted := bgJumpSnapshot(tt.Image())
	tintedAt := step.Bounds

	// The highlight fades by itself and the view stays on the step.
	tt.Advance(4 * time.Second)
	tt.Frame()
	if pv.ItemReveal.ItemID != "" {
		t.Fatalf("the highlight should end by itself: %+v", pv.ItemReveal)
	}
	plain := tt.Image()
	if changed := bgJumpChangedPixels(tinted, plain, tintedAt); changed < 200 {
		t.Fatalf("the step should be tinted while highlighted and plain afterwards, %d pixels changed", changed)
	}
	step = bgJumpAssertStepInView(t, tt, pv)
	if d := step.Bounds.Y - tintedAt.Y; d > 1 || d < -1 {
		t.Fatalf("the view should stay on the step after the highlight, it moved %.1f", d)
	}
	saveMobileRenderPNG(t, dir, "bg-jump-desktop-after", tt)

	// The banner keeps its own actions once the jump is done.
	keep, _ := bgJumpButton(tt, tx.AgentTurnStallContinueButton("30m"))
	bgJumpClickCenter(tt, keep)
	tt.Frame()
	if _, ok := bgJumpButton(tt, stalledText); !ok {
		t.Fatal("Keep waiting should leave the banner in place")
	}
	closeBtn, _ := bgJumpButton(tt, tx.AgentDismissNotice())
	bgJumpClickCenter(tt, closeBtn)
	tt.Frame()
	if _, ok := bgJumpButton(tt, stalledText); ok {
		t.Fatal("the banner close button should still dismiss it")
	}
	if _, shown := bgJumpStepButton(tt); !shown {
		t.Fatal("dismissing the banner should not navigate away from the revealed step")
	}
}

func TestAgentBackgroundBannerJumpOnPhoneAnimatesToStep(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.material = 0
	a.prefs.Interface.Language = "en"
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	a.prefs.Themes.LightID = "warm-clay-light"
	a.invalidateThemeCache()
	tx := a.msg()
	ctrl := a.chatCtrl()

	// The launcher sits in the latest turn, which is still collapsed at the bottom.
	const turns = 6
	bgJumpSeedSession(t, a, sess.ID, turns, turns-1)
	sv := ctrl.State.EnsureSessionView(sess.ID)
	pv := ctrl.State.EnsurePaneView(blk.ID)
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}, Dark: false,
	})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	bgJumpPublishStall(tt, a, sess.ID, bgJumpLauncherID)
	tt.Frame()
	tt.Frame()

	stalledText := tx.AgentBackgroundTasksNoOutput(1, kit.FormatSidebarDuration(tx, bgJumpSilentFor))
	jump, ok := bgJumpButton(tt, stalledText)
	if !ok {
		t.Fatalf("the stacked phone banner should offer its message as a button, text %q", stalledText)
	}
	closeBtn, _ := bgJumpButton(tt, tx.AgentDismissNotice())
	keep, _ := bgJumpButton(tt, tx.AgentTurnStallContinueButton("30m"))
	stop, _ := bgJumpButton(tt, tx.AgentStop())
	if jump.Bounds.Y < closeBtn.Bounds.Y || jump.Bounds.Y >= closeBtn.Bounds.Y+closeBtn.Bounds.H {
		t.Fatalf("the jump message should share the close button's row: jump=%+v close=%+v", jump.Bounds, closeBtn.Bounds)
	}
	if keep.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 || stop.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 {
		t.Fatalf("Keep waiting and Stop should stay on the row below: close=%+v keep=%+v stop=%+v", closeBtn.Bounds, keep.Bounds, stop.Bounds)
	}
	saveMobileRenderPNG(t, dir, "bg-jump-phone-before", tt)
	if gap := pv.Scroll.MaxY - pv.Scroll.Y; gap > 1 {
		t.Fatalf("the phone session should start at the bottom, %.1f above it", gap)
	}

	bgJumpClickCenter(tt, jump)
	tt.Frame()
	// The disclosures open over several frames; meanwhile the pane keeps showing the bottom.
	tt.Advance(48 * time.Millisecond)
	if pv.ItemReveal.Pending && pv.Scroll.MaxY-pv.Scroll.Y > 1 {
		t.Fatalf("the pane should keep following the bottom while the step opens, %.1f above it", pv.Scroll.MaxY-pv.Scroll.Y)
	}
	saveMobileRenderPNG(t, dir, "bg-jump-phone-opening", tt)
	bgJumpSettle(tt, pv)

	if !sv.Disclosures.WorkedFor[bgJumpTurnID(turns-1)] || !sv.Disclosures.ExpandedTools[bgJumpLauncherID] {
		t.Fatal("the jump should open the latest turn and expand the stalled command step")
	}
	if pv.ItemReveal.Pending || pv.ItemReveal.ItemID != bgJumpLauncherID {
		t.Fatalf("the animated reveal should end on its highlighted step: %+v", pv.ItemReveal)
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("the glide up to the step should release the pinned composer")
	}
	step := bgJumpAssertStepInView(t, tt, pv)
	// The step already sat inside the viewport, so the jump had no distance to
	// cover and settled on the frame it was issued. Paint into the highlight's
	// ramp before sampling it.
	tt.Advance(bgJumpHighlightRamp)
	tt.Frame()
	saveMobileRenderPNG(t, dir, "bg-jump-phone-highlight", tt)
	tinted, tintedAt := bgJumpSnapshot(tt.Image()), step.Bounds

	tt.Advance(4 * time.Second)
	tt.Frame()
	if pv.ItemReveal.ItemID != "" {
		t.Fatalf("the highlight should end by itself: %+v", pv.ItemReveal)
	}
	if changed := bgJumpChangedPixels(tinted, tt.Image(), tintedAt); changed < 200 {
		t.Fatalf("the phone step should be tinted while highlighted and plain afterwards, %d pixels changed", changed)
	}
	bgJumpAssertStepInView(t, tt, pv)
	saveMobileRenderPNG(t, dir, "bg-jump-phone-after", tt)
}

func TestAgentBackgroundBannerWithoutKnownStepStaysPlain(t *testing.T) {
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, true)
	a.material = 0
	a.prefs.Interface.Language = "en"
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	a.prefs.Themes.LightID = "warm-clay-light"
	a.invalidateThemeCache()
	tx := a.msg()
	ctrl := a.chatCtrl()

	const launcherTurn = 2
	bgJumpSeedSession(t, a, sess.ID, 4, launcherTurn)
	sv := ctrl.State.EnsureSessionView(sess.ID)
	pv := ctrl.State.EnsurePaneView(blk.ID)
	tt := ui.NewTesterWith(a.view, 1360, 840, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}, Dark: false,
	})
	tt.Frame()
	tt.Frame()

	stalledText := tx.AgentBackgroundTasksNoOutput(1, kit.FormatSidebarDuration(tx, bgJumpSilentFor))

	// A server ID that names nothing is never replaced by a guess.
	bgJumpPublishStall(tt, a, sess.ID, "toolu_missing")
	tt.Frame()
	tt.Frame()
	if !tt.HasText(stalledText) {
		t.Fatalf("the banner should still show %q", stalledText)
	}
	if _, ok := bgJumpButton(tt, stalledText); ok {
		t.Fatal("a banner that cannot name its step should stay plain text")
	}
	textRect, ok := tt.Find(stalledText)
	if !ok {
		t.Fatalf("the plain banner text should be on screen")
	}
	startY := pv.Scroll.Y
	tt.ClickAt(textRect.X+textRect.W/2, textRect.Y+textRect.H/2)
	tt.Frame()
	if sv.Disclosures.WorkedFor[bgJumpTurnID(launcherTurn)] || pv.Scroll.Y != startY || pv.ItemReveal.ItemID != "" {
		t.Fatal("clicking a plain banner should do nothing")
	}

	// Without a server ID, the newest step that looks like background work is used.
	bgJumpPublishStall(tt, a, sess.ID, "")
	tt.Frame()
	tt.Frame()
	jump, ok := bgJumpButton(tt, stalledText)
	if !ok {
		t.Fatal("the launcher line alone is enough to offer the jump")
	}
	bgJumpClickCenter(tt, jump)
	tt.Frame()
	bgJumpSettle(tt, pv)
	if pv.ItemReveal.ItemID != bgJumpLauncherID || !sv.Disclosures.ExpandedTools[bgJumpLauncherID] {
		t.Fatalf("the fallback should reveal the launcher step: %+v", pv.ItemReveal)
	}
	bgJumpAssertStepInView(t, tt, pv)
}
