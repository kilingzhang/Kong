//go:build !ios && !android

package main

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestMobileSessionListSwipeActionsAndScrollMomentumGate(t *testing.T) {
	a, svc, proj, sess1, _, _ := newMobileAdaptiveTestApp(t, false)
	a.motion = int(kit.MotionSnappy)
	tx := a.msg()

	sess2, _, err := svc.CreateSession(proj.ID, "Second mobile thread", "", "")
	if err != nil {
		t.Fatalf("create second session: %v", err)
	}
	sessRun, snap, err := svc.CreateSession(proj.ID, "Active running thread", "", "")
	if err != nil {
		t.Fatalf("create running session: %v", err)
	}
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == sessRun.ID {
			snap.Sessions[i].Status = "running"
		}
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.wsCtrl().NavA.PhoneOnSessionList = true

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	row1, ok := tt.AccessByRole(ui.RoleButton, sess1.Title)
	if !ok {
		t.Fatalf("expected session 1 row button %q in phone session list", sess1.Title)
	}
	row2, ok := tt.AccessByRole(ui.RoleButton, sess2.Title)
	if !ok {
		t.Fatalf("expected session 2 row button %q in phone session list", sess2.Title)
	}

	swipeLeft := func(b ui.Rect, dist float32) {
		y := b.Y + b.H/2
		x0 := b.X + b.W - 24
		xEnd := x0 - dist
		tt.FingerDown(x0, y)
		steps := 10
		for i := 1; i <= steps; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(x0-dist*float32(i)/float32(steps), y)
			tt.Frame()
		}
		tt.Advance(16 * time.Millisecond)
		tt.FingerUp(xEnd, y)
		advanceAndFrame(tt, 24*time.Millisecond, 14)
	}

	// 1. Horizontal left-swipe on row1 reveals Archive + Settle actions with
	// Settle anchored on the trailing (rightmost) edge as the primary full-swipe action.
	swipeLeft(row1.Bounds, 130)
	settleBtn1, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession())
	if !ok {
		t.Fatal("expected Settle swipe action button after partial left swipe")
	}
	archiveBtn1, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession())
	if !ok {
		t.Fatal("expected Archive swipe action button after partial left swipe")
	}
	if settleBtn1.Bounds.X <= archiveBtn1.Bounds.X {
		t.Fatalf("expected Settle button (x=%.1f) to the right of Archive button (x=%.1f)", settleBtn1.Bounds.X, archiveBtn1.Bounds.X)
	}

	// 2. Swiping row2 enforces single-open-row exclusivity (closes row1) and
	// tapping Archive collapses row2 and archives sess2.
	swipeLeft(row2.Bounds, 130)
	archiveBtn2, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession())
	if !ok {
		t.Fatal("expected Archive action button visible on row2")
	}
	tt.ClickAt(archiveBtn2.Bounds.X+archiveBtn2.Bounds.W/2, archiveBtn2.Bounds.Y+archiveBtn2.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 18)

	if found2, ok := a.chatCtrl().AgentFindSession(sess2.ID); ok && found2.ArchivedAt == nil {
		t.Fatalf("expected sess2 archived after swipe archive tap, got archivedAt=%v", found2.ArchivedAt)
	}

	// 3. Running session swipe exposes Pin only (never Settle/Archive).
	// Re-mark sessRun as running after svc refreshed the index during step 2,
	// and expand the Working shelf where running threads are grouped.
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sessRun.ID {
			a.chatCtrl().State.Index.Sessions[i].Status = "running"
		}
	}
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	tt.Frame()
	runRow, ok := tt.AccessByRole(ui.RoleButton, sessRun.Title)
	if !ok {
		t.Fatalf("expected running session row %q", sessRun.Title)
	}
	swipeLeft(runRow.Bounds, 260)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession()); ok {
		t.Fatal("running session must never expose destructive Archive swipe action")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentPinSession()); !ok {
		t.Fatal("expected running session swipe to expose non-destructive Pin action")
	}

	// 4. Full-swipe on idle row1 arms Settle (hiding Archive), pulling back
	// right below the detent unarms cleanly without committing, and releasing
	// past the detent commits Settle (NOT Archive) + animated row collapse.
	row1, ok = tt.AccessByRole(ui.RoleButton, sess1.Title)
	if !ok {
		t.Fatalf("expected idle row1 %q still present before full-swipe settle", sess1.Title)
	}
	y1 := row1.Bounds.Y + row1.Bounds.H/2
	x0 := row1.Bounds.X + row1.Bounds.W - 24
	dist := float32(260)
	// First verify pulling right from rest produces smooth rubber-band feedback
	// and springs back cleanly to rest without locking up.
	tt.FingerDown(row1.Bounds.X+40, y1)
	for i := 1; i <= 4; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(row1.Bounds.X+40+float32(i)*14, y1)
		tt.Frame()
	}
	tt.Advance(16 * time.Millisecond)
	tt.FingerUp(row1.Bounds.X+96, y1)
	advanceAndFrame(tt, 24*time.Millisecond, 14)

	// Now swipe left past full-swipe detent, pull back right to cancel, and
	// verify Archive returns and sess1 stays unsettled.
	tt.FingerDown(x0, y1)
	for i := 1; i <= 10; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(x0-dist*float32(i)/10, y1)
		tt.Frame()
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); !ok {
		t.Fatal("expected Settle armed while holding past full-swipe threshold")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession()); ok {
		t.Fatal("expected Archive hidden while Settle is full-swipe armed")
	}
	// Pull back right to partial reveal (below detent minus hysteresis).
	for i := 1; i <= 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(x0-dist+float32(i)*25, y1)
		tt.Frame()
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession()); !ok {
		t.Fatal("expected Archive to reappear after pulling back right below detent")
	}
	// Swipe back left past detent and release to commit Settle.
	for i := 1; i <= 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(x0-110-float32(i)*25, y1)
		tt.Frame()
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentArchiveSession()); ok {
		t.Fatal("expected Archive hidden again after re-crossing full-swipe detent")
	}
	tt.Advance(16 * time.Millisecond)
	tt.FingerUp(x0-dist, y1)
	advanceAndFrame(tt, 24*time.Millisecond, 18)
	s1, ok := a.chatCtrl().AgentFindSession(sess1.ID)
	if !ok {
		t.Fatalf("expected sess1 still present (settled, not archived) after full-swipe commit")
	}
	if s1.SettledAt == nil {
		t.Fatalf("expected sess1 settled after full-swipe commit, got settledAt=nil")
	}
	if s1.ArchivedAt != nil {
		t.Fatalf("expected sess1 NOT archived after full-swipe commit, got archivedAt=%v", s1.ArchivedAt)
	}

	// 5. Scroll-momentum gate: add enough rows to overflow the list, open a
	// visible row's swipe tray, verify vertical scrolling closes the tray, and
	// verify horizontal swipe immediately works again once the brief scroll
	// cooldown finishes (no stuck scroll-gate dead-zone).
	var topExtraTitle string
	for i := 0; i < 14; i++ {
		title := "Extra mobile thread"
		if i == 13 {
			title = "Scroll Gate Top Thread"
			topExtraTitle = title
		}
		_, _, _ = svc.CreateSession(proj.ID, title, "", "")
	}
	a.chatCtrl().ApplyAgentIndex(svc.Index())
	tt.Frame()
	topRow, ok := tt.AccessByRole(ui.RoleButton, topExtraTitle)
	if !ok {
		t.Fatalf("expected top extra row %q visible in scrollable list", topExtraTitle)
	}
	swipeLeft(topRow.Bounds, 130)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); !ok {
		t.Fatal("expected Settle tray open on top row before vertical scroll gate check")
	}
	tt.FingerDown(200, 420)
	for i := 1; i <= 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(200, 420-float32(i)*22)
		tt.Frame()
	}
	tt.Advance(16 * time.Millisecond)
	tt.FingerUp(200, 288)
	advanceAndFrame(tt, 24*time.Millisecond, 14)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); ok {
		t.Fatal("expected vertical list scroll to dismiss any open row swipe tray")
	}
	// Let vertical fling decelerate and the brief scroll cooldown expire, then
	// pick an on-screen row and confirm horizontal swipe re-engages on the very
	// first drag without any extra tap.
	advanceAndFrame(tt, 80*time.Millisecond, 12)
	var afterScrollRow ui.AccessInfo
	foundVisible := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Extra mobile thread" &&
			info.Bounds.Y >= 200 && info.Bounds.Y+info.Bounds.H <= 760 {
			afterScrollRow = info
			foundVisible = true
			break
		}
	}
	if !foundVisible {
		t.Fatal("expected an on-screen row after vertical scroll")
	}
	swipeLeft(afterScrollRow.Bounds, 130)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); !ok {
		t.Fatal("expected horizontal swipe to engage immediately after vertical scroll settles")
	}
	// A gentle rightward nudge (50pt) on an already-open row should snap it
	// shut cleanly rather than stubbornly snapping back open.
	ry := afterScrollRow.Bounds.Y + afterScrollRow.Bounds.H/2
	rx0 := afterScrollRow.Bounds.X + 40
	tt.FingerDown(rx0, ry)
	for i := 1; i <= 6; i++ {
		tt.Advance(20 * time.Millisecond)
		tt.FingerMove(rx0+float32(i)*8.5, ry)
		tt.Frame()
	}
	tt.Advance(20 * time.Millisecond)
	tt.FingerUp(rx0+51, ry)
	advanceAndFrame(tt, 24*time.Millisecond, 16)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); ok {
		t.Fatal("expected gentle rightward nudge on open row to snap tray closed")
	}
}

func TestMobileSessionListSwipePhysicsWeightAndProportionalReveal(t *testing.T) {
	renderDir := os.Getenv("KONG_RENDER_DIR")
	a, svc, proj, sess1, _, _ := newMobileAdaptiveTestApp(t, false)
	a.motion = int(kit.MotionSnappy)
	tx := a.msg()
	if _, snap, err := svc.CreateSession(proj.ID, "Second weighted row", "", ""); err == nil {
		a.chatCtrl().ApplyAgentIndex(snap)
	}
	a.wsCtrl().NavA.PhoneOnSessionList = true

	var probeRowKey string
	var lastShownX float32
	viewWithProbe := func(c *ui.Context) {
		a.view(c)
		listSt := kit.MobileSwipeListStateFor(c)
		if probeRowKey == "" && listSt.OpenKey != "" {
			probeRowKey = listSt.OpenKey
		}
		if probeRowKey == "" {
			for k := range listSt.ActiveRows {
				probeRowKey = k
				break
			}
		}
		if probeRowKey != "" {
			st := ui.Local(c.Root(), kit.MobileSwipeRowStateKey{Key: probeRowKey}, func() kit.MobileSwipeRowState {
				return kit.MobileSwipeRowState{}
			})
			lastShownX = st.LastShownX
		}
	}

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(viewWithProbe, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetScale(2)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	row1, ok := tt.AccessByRole(ui.RoleButton, sess1.Title)
	if !ok {
		t.Fatalf("expected session 1 row button %q", sess1.Title)
	}
	y := row1.Bounds.Y + row1.Bounds.H/2
	xRight := row1.Bounds.X + row1.Bounds.W - 24

	// 1. A tiny casual brush (18pt left) must settle cleanly back closed rather
	// than popping open via over-sensitive velocity projection.
	tt.FingerDown(xRight, y)
	for i := 1; i <= 3; i++ {
		tt.Advance(20 * time.Millisecond)
		tt.FingerMove(xRight-float32(i)*6, y)
		tt.Frame()
	}
	tt.Advance(20 * time.Millisecond)
	tt.FingerUp(xRight-18, y)
	advanceAndFrame(tt, 24*time.Millisecond, 18)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); ok {
		t.Fatal("tiny 18pt brush should snap closed, not fly open")
	}

	// 2. Partial drag (-76pt) tracks finger 1:1 within the open tray range
	// while keeping the original circular action tray layout intact.
	tt.FingerDown(xRight, y)
	for i := 1; i <= 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(xRight-76*float32(i)/6, y)
		tt.Frame()
	}
	if _, hasSettle := tt.AccessByRole(ui.RoleButton, tx.AgentSettleSession()); !hasSettle {
		t.Fatal("expected Settle action button mounted during 76pt partial drag")
	}
	saveMobileRenderPNG(t, renderDir, "swipe-01-partial-76pt-dark", tt)

	// 3. Pulling past actionsW (260pt total finger travel) engages progressive
	// rubber-band resistance so card displacement is strictly less than raw 260pt
	// and crosses full-swipe armed state cleanly.
	for i := 1; i <= 8; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(xRight-76-184*float32(i)/8, y)
		tt.Frame()
	}
	disp := -lastShownX
	if disp >= 225 || disp <= 76*2 {
		t.Fatalf("expected progressive rubber-band displacement between %.1f and 225pt for 260pt drag, got %.1fpt", float32(76*2), disp)
	}
	// Let the full-swipe pill spring settle briefly while held, then snapshot.
	advanceAndFrame(tt, 24*time.Millisecond, 8)
	saveMobileRenderPNG(t, renderDir, "swipe-02-full-armed-dark", tt)

	// Pull back smoothly to open resting position (-148pt), pause briefly to zero
	// release velocity, and lift so the row settles cleanly open.
	for i := 1; i <= 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(xRight-260+112*float32(i)/6, y)
		tt.Frame()
	}
	tt.Advance(120 * time.Millisecond)
	tt.FingerUp(xRight-148, y)
	advanceAndFrame(tt, 24*time.Millisecond, 18)
	if lastShownX > -76*1.8 {
		t.Fatalf("expected row settled open at -actionsW, got lastShownX=%.1f", lastShownX)
	}
	saveMobileRenderPNG(t, renderDir, "swipe-03-open-rest-dark", tt)

	// 4. Fast closing flick from open must NEVER overshoot right past 0.
	tt.FingerDown(row1.Bounds.X+60, y)
	for i := 1; i <= 4; i++ {
		tt.Advance(10 * time.Millisecond)
		tt.FingerMove(row1.Bounds.X+60+float32(i)*40, y)
		tt.Frame()
	}
	tt.Advance(10 * time.Millisecond)
	tt.FingerUp(row1.Bounds.X+220, y)
	for range 16 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		if lastShownX > 0.25 {
			t.Fatalf("closing flick overshot right past 0: lastShownX=%.2f", lastShownX)
		}
	}

	// 5. Rightward drag from rest (100pt) stays tightly cushioned (<= 11pt)
	// instead of flopping loosely across the list.
	tt.FingerDown(row1.Bounds.X+40, y)
	for i := 1; i <= 6; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(row1.Bounds.X+40+100*float32(i)/6, y)
		tt.Frame()
	}
	if lastShownX <= 1 || lastShownX > 11.5 {
		t.Fatalf("expected firm leading-edge cushion in (1, 11.5]pt for 100pt rightward drag, got %.1fpt", lastShownX)
	}
	tt.Advance(16 * time.Millisecond)
	tt.FingerUp(row1.Bounds.X+140, y)
	advanceAndFrame(tt, 24*time.Millisecond, 18)
	if kit.AbsF(lastShownX) > 0.5 {
		t.Fatalf("expected row to settle cleanly back to 0 after rightward cushion, got %.2f", lastShownX)
	}
}
