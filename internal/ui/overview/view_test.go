package overview

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

var macBar = ui.TitleBar{Height: 36, Left: 74, Bottom: 32}

type wallBench struct {
	*ui.Tester
	t        *testing.T
	ctrl     *Controller
	cards    []SessionCard
	selected []string
	sent     []string
	answered []string
	closed   int
}

func testCards(count int) []SessionCard {
	projects := []string{"Atlas", "Garden", "Kong", "Radio"}
	cards := make([]SessionCard, count)
	for i := range cards {
		cards[i] = SessionCard{
			ID: fmt.Sprintf("sess-%d", i), Title: fmt.Sprintf("Session %c", rune('A'+i)), Project: projects[i%len(projects)],
			StatusKind: StatusRunning, StatusLabel: "Working", Elapsed: fmt.Sprintf("%dm", i+1), CanQuickSend: true, Active: i == 0,
		}
	}
	return cards
}

func newWallBench(t *testing.T, cards []SessionCard, w, h float32, bar ui.TitleBar) *wallBench {
	t.Helper()
	b := &wallBench{t: t, ctrl: New(), cards: cards}
	b.ctrl.Start(time.Unix(0, 0))
	theme := &ui.Theme{}
	palette := kit.Colors(false)
	b.Tester = ui.NewTesterWith(func() {
		c := ui.Current()
		b.ctrl.Render(RenderArgs{
			Theme: theme, Palette: palette, Tones: kit.AgentChatTones(1, theme, palette), Messages: locales.In("en"),
			Sessions: func() []SessionCard { return b.cards },
			WindowW:  func() float32 { return c.Size().Get().Width }, WindowH: func() float32 { return c.Size().Get().Height },
			TitleBar: c.TitleBar().Get, MotionDisabled: live.Just(true),
			OnClose:        func() { b.closed++ },
			OnSelect:       func(id string) { b.selected = append(b.selected, id) },
			OnFilterChange: func(StatusFilter) {},
			OnQuickSend:    func(id, prompt string) { b.sent = append(b.sent, id+": "+prompt) },
			OnAnswer: func(id, req string, allow bool) {
				b.answered = append(b.answered, fmt.Sprint(id, " ", req, " ", allow))
			},
			RenderTranscript: func(id string, _, _ func() float32) {
				ui.Text("Transcript of " + id).Style(s.SingleLine(true))
			},
		})
	}, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Now: time.Unix(0, 0)})
	b.SetTitleBar(bar)
	b.Frame()
	return b
}

func (b *wallBench) rect(role ui.AccessRole, name string) ui.Rect {
	b.t.Helper()
	info, ok := b.AccessByRole(role, name)
	if !ok {
		b.t.Fatalf("%q is missing", name)
	}
	return info.Bounds
}

func (b *wallBench) card(i int) ui.Rect { return b.rect(ui.RoleButton, b.cards[i].Title) }

func (b *wallBench) press(role ui.AccessRole, name string) {
	b.t.Helper()
	r := b.rect(role, name)
	b.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	b.Frame()
}

// drag holds the pointer at one place and lets it go at another.
func (b *wallBench) drag(x, y, tox, toy float32) {
	b.Press(ui.Point{X: x, Y: y}, 0)
	b.Frame()
	for i := 1; i <= 8; i++ {
		k := float32(i) / 8
		b.MoveTo(ui.Point{X: x + (tox-x)*k, Y: y + (toy-y)*k})
		b.Frame()
	}
	b.Release(ui.Point{X: tox, Y: toy})
	b.Frame()
}

func (b *wallBench) title(i int) (x, y float32) {
	r := b.card(i)
	return r.X + r.W/2 - 40, r.Y - wallHeaderH/2
}

// The complaint this wall answers: the second row was cut off, and a bar with
// title and filters took the room above the first.
func TestEveryTileIsWholeAtEverySize(t *testing.T) {
	tx := locales.In("en")
	for _, win := range wallWindows {
		for _, bar := range []ui.TitleBar{{}, macBar, {Height: 32, Right: 138}, {Height: 32}} {
			w, h := win[0], win[1]
			b := newWallBench(t, testCards(7), w, h, bar)
			_, _, top := overviewHeaderInsets(bar)
			_, page := wallShape(w, h-top, 7)
			for i := range min(7, page) {
				box := b.rect(ui.RoleButton, tx.OverviewQuickSend()+": "+b.cards[i].Title)
				if box.Y+box.H > h || box.X < 0 || box.X+box.W > w {
					t.Fatalf("%vx%v: the message box of tile %d is cut off: %+v", w, h, i, box)
				}
				if r := b.card(i); r.Y-wallHeaderH < top-0.5 || r.H < 100 {
					t.Fatalf("%vx%v: tile %d has no room for its chat: %+v", w, h, i, r)
				}
			}
			if first := b.card(0); first.X > 0.5 || first.Y > top+wallHeaderH+0.5 {
				t.Fatalf("%vx%v: something takes room before the first tile: %+v", w, h, first)
			}
		}
	}
}

func TestTitleAndPillKeepClearOfWindowControls(t *testing.T) {
	tx := locales.In("en")
	b := newWallBench(t, testCards(7), 1440, 900, macBar)
	if r, ok := b.Find("Session A"); !ok || r.X < macBar.Left {
		t.Fatalf("the first title is under the traffic lights: %+v", r)
	}
	title, _ := b.Find("Session D")
	if menu := b.rect(ui.RoleButton, tx.OverviewFilter()); title.X+title.W > menu.X {
		t.Fatalf("the title in the corner runs into the pill: %+v %+v", title, menu)
	}

	// With window buttons at the right, the pill lies in the other corner.
	b = newWallBench(t, testCards(7), 1440, 900, ui.TitleBar{Height: 32, Right: 138})
	if r, ok := b.Find("Session A"); !ok || r.X < b.rect(ui.RoleButton, tx.OverviewClose()+" · Esc").X+26 {
		t.Fatalf("the first title is under the pill: %+v", r)
	}
	if r, ok := b.Find("Session D"); !ok || r.X+r.W > 1440-138-wallWindowGrip {
		t.Fatalf("the title in the corner leaves no place to move the window by: %+v", r)
	}
}

func TestDraggingATileChangesPlaces(t *testing.T) {
	b := newWallBench(t, testCards(7), 1920, 1080, macBar)
	first, sixth := b.card(1), b.card(5)
	x, y := b.title(1)
	b.drag(x, y, sixth.X+sixth.W/2, sixth.Y+sixth.H/2)
	if got := b.card(1); got != sixth {
		t.Fatalf("the tile is at %+v, want %+v", got, sixth)
	}
	if got := b.card(5); got != first {
		t.Fatalf("the other tile is at %+v, want %+v", got, first)
	}
	if len(b.selected) > 0 {
		t.Fatalf("dragging opened %v", b.selected)
	}

	// At the end of the wall it gets the full height.
	x, y = b.title(2)
	b.drag(x, y, 6, 500)
	if r := b.card(2); r.X > 0.5 || r.H < 1080-wallHeaderH-wallReplyH-1 {
		t.Fatalf("the tile does not stand at full height: %+v", r)
	}

	// The user's own arrangement is there the next time, too.
	b.ctrl.Stop(time.Unix(0, 0))
	b.ctrl.Start(time.Unix(0, 0))
	b.Frame()
	if r := b.card(2); r.X > 0.5 || r.H < 1080-wallHeaderH-wallReplyH-1 {
		t.Fatalf("the arrangement was lost: %+v", r)
	}
}

func TestEveryViewKeepsItsOwnArrangement(t *testing.T) {
	tx := locales.In("en")
	b := newWallBench(t, testCards(20), 1440, 900, macBar)
	second := b.card(1)
	x, y := b.title(0)
	b.drag(x, y, second.X+second.W/2, second.Y+second.H/2)
	moved := func(when string) {
		t.Helper()
		if got := b.card(0); got != second {
			t.Fatalf("%s: the tile is at %+v, want %+v", when, got, second)
		}
	}
	moved("after the drag")

	b.press(ui.RoleButton, tx.OverviewNextPage())
	if b.HasText("Session A") {
		t.Fatal("still on the first page")
	}
	b.ctrl.Page = 0
	b.Frame()
	moved("back from the next page")

	b.ctrl.SetFilter(FilterNeedsYou)
	b.Frame()
	b.ctrl.SetFilter(FilterAll)
	b.Frame()
	moved("back from another filter")

	b.Resize(500, 400)
	b.Frame()
	b.Resize(1440, 900)
	b.Frame()
	moved("back from a small window")

	b.ctrl.SetArrange(ArrangeEven)
	b.Frame()
	if got := b.card(1); got != second {
		t.Fatalf("Even did not lay the tiles out again: %+v", got)
	}
}

func TestSeamsMove(t *testing.T) {
	b := newWallBench(t, testCards(7), 1920, 1080, macBar)
	before := b.card(0)
	x := before.X + before.W + 0.5
	b.drag(x, 300, x+150, 300)
	if got := b.card(0).W - before.W; got < 145 || got > 155 {
		t.Fatalf("the column grew by %v, want 150", got)
	}
	y := before.Y + before.H + wallReplyH + 0.5
	b.drag(100, y, 100, y+120)
	if got := b.card(0).H - before.H; got < 115 || got > 125 {
		t.Fatalf("the row grew by %v, want 120", got)
	}
}

func TestATileCanFillTheWall(t *testing.T) {
	b := newWallBench(t, testCards(7), 1920, 1080, macBar)
	x, y := b.title(4)
	b.ClickAt(ui.Point{X: x, Y: y})
	b.ClickCount(ui.Point{X: x, Y: y}, 2)
	b.Frame()
	b.Frame()
	if r := b.card(4); r.W < 1919 {
		t.Fatalf("a double click did not enlarge the tile: %+v", r)
	}
	if b.HasText("Session B") {
		t.Fatal("the tiles behind it are still drawn")
	}
	b.Key(0, ui.KeyEscape)
	b.Frame()
	if b.closed > 0 || !b.HasText("Session B") {
		t.Fatalf("Escape did not go back to all tiles (closed %d times)", b.closed)
	}
	b.Key(0, ui.KeyEscape)
	if b.closed != 1 {
		t.Fatal("Escape did not close the overview")
	}
}

func TestASessionStaysOnTheWallWhenItNeedsTheUser(t *testing.T) {
	b := newWallBench(t, testCards(5), 1920, 1080, macBar)
	b.ctrl.SetFilter(FilterWorking)
	b.Frame()
	place := b.card(3)
	b.cards[3].StatusKind, b.cards[3].StatusLabel = StatusWaiting, "Needs you"
	b.cards[3].Ask, b.cards[3].AskID = "$ git push origin main", "req-1"
	SortSessions(b.cards)
	b.Frame()
	if got := b.card(0); b.cards[0].Title != "Session D" || got != place {
		t.Fatalf("%s moved from %+v to %+v", b.cards[0].Title, place, got)
	}
	tx := locales.In("en")
	b.press(ui.RoleButton, tx.AgentReqAllowOnce()+": Session D")
	b.press(ui.RoleButton, tx.AgentReqDecline()+": Session D")
	if want := "[sess-3 req-1 true sess-3 req-1 false]"; fmt.Sprint(b.answered) != want {
		t.Fatalf("answered %v, want %v", b.answered, want)
	}
	// What needs more than a yes opens the chat.
	b.cards[0].AskID = ""
	b.Frame()
	b.press(ui.RoleButton, tx.OverviewOpenAction()+": Session D")
	if fmt.Sprint(b.selected) != "[sess-3]" {
		t.Fatalf("opened %v", b.selected)
	}
}

func TestFinishedSessionsLeaveOnceRoomIsShort(t *testing.T) {
	b := newWallBench(t, testCards(8), 1280, 720, macBar)
	b.ctrl.SetFilter(FilterWorking)
	b.Frame()
	b.cards[2].StatusKind = StatusIdle
	b.Frame()
	if !b.HasText("Session C") {
		t.Fatal("a finished session left although there was room")
	}
	fresh := testCards(9)[8]
	b.cards = append(b.cards, fresh)
	b.Frame()
	if b.HasText("Session C") || !b.HasText("Session I") {
		t.Fatal("the finished session did not make room for the new one")
	}
}

func TestWaitingSessionsOutOfViewAreCounted(t *testing.T) {
	tx := locales.In("en")
	b := newWallBench(t, testCards(5), 1920, 1080, macBar)
	b.ctrl.SetFilter(FilterWorking)
	b.Frame()
	late := testCards(6)[5]
	late.StatusKind = StatusWaiting
	b.cards = append(b.cards, late)
	b.Frame()
	b.press(ui.RoleButton, tx.OverviewWaiting()+": 1")
	if b.ctrl.Filter != FilterNeedsYou || !b.HasText("Session F") {
		t.Fatalf("the badge did not lead to the waiting session: %v", b.ctrl.Filter)
	}
}

func TestMessageBoxSendsAndKeepsWhatWasWritten(t *testing.T) {
	tx := locales.In("en")
	b := newWallBench(t, testCards(4), 1440, 900, macBar)
	open := tx.OverviewQuickSend() + ": Session B"
	b.press(ui.RoleButton, open)
	b.Type("check the tests")
	b.Frame()
	b.Key(0, ui.KeyEscape)
	b.Frame()
	if b.closed > 0 || b.ctrl.ComposingID != "" || !b.HasText("check the tests") {
		t.Fatal("Escape should only leave the message box and keep the text")
	}
	b.press(ui.RoleButton, open)
	b.Key(0, ui.KeyEnter)
	b.Frame()
	if fmt.Sprint(b.sent) != "[sess-1: check the tests]" {
		t.Fatalf("sent %q", b.sent)
	}
	if b.HasText("check the tests") {
		t.Fatal("the message is still in the box")
	}
}

func TestPanelChoosesSessionsAndLayout(t *testing.T) {
	tx := locales.In("en")
	b := newWallBench(t, testCards(7), 1920, 1080, macBar)
	b.cards[6].StatusKind = StatusIdle
	b.ctrl.SetFilter(FilterWorking)
	b.Frame()
	b.press(ui.RoleButton, tx.OverviewFilter())
	if _, ok := b.AccessByRole(ui.RoleTab, tx.OverviewFilter()+": "+tx.OverviewFailed()); ok {
		t.Fatal("the panel lists a state no session is in")
	}
	b.press(ui.RoleButton, tx.OverviewPutUp()+": Session G")
	b.Key(0, ui.KeyEscape)
	b.Frame()
	if b.ctrl.Panel || !b.HasText("Transcript of sess-6") {
		t.Fatal("the session was not put on the wall")
	}

	b.press(ui.RoleButton, tx.OverviewFilter())
	b.press(ui.RoleButton, tx.OverviewLayoutFocus())
	if r := b.card(0); r.H < 1080-wallHeaderH-wallReplyH-1 {
		t.Fatalf("Focus did not give the first tile the full height: %+v", r)
	}

	b.press(ui.RoleButton, tx.OverviewFilter())
	b.press(ui.RoleTab, tx.OverviewFilter()+": "+tx.OverviewIdle())
	if b.ctrl.Panel || b.HasText("Transcript of sess-0") || !b.HasText("Transcript of sess-6") {
		t.Fatal("the panel did not filter by state")
	}
}

func TestTileTakenOffLeavesItsRoomToTheNeighbors(t *testing.T) {
	tx := locales.In("en")
	b := newWallBench(t, testCards(7), 1920, 1080, macBar)
	before := b.card(5)
	x, y := b.title(4)
	b.MoveTo(ui.Point{X: x, Y: y})
	b.Frame()
	b.press(ui.RoleButton, tx.OverviewCardDismiss())
	if b.HasText("Session E") || b.card(5).W < before.W+100 {
		t.Fatalf("the neighbor did not grow: %+v to %+v", before, b.card(5))
	}
	if len(b.selected) > 0 || b.ctrl.tile.id != "" {
		t.Fatal("taking a tile off also opened or held it")
	}
}

func TestPagesShowEveryTileWhole(t *testing.T) {
	tx := locales.In("en")
	b := newWallBench(t, testCards(11), 1280, 720, macBar)
	seen := map[string]bool{}
	for range b.ctrl.pagesFor(11, 1280, 720) {
		for _, card := range b.cards {
			if b.HasText("Transcript of " + card.ID) {
				seen[card.ID] = true
			}
		}
		b.press(ui.RoleButton, tx.OverviewNextPage())
	}
	if len(seen) != 11 {
		t.Fatalf("the pages show %d of 11 sessions", len(seen))
	}
}

func (ctrl *Controller) pagesFor(n int, w, h float32) int {
	_, size := wallShape(w, h, n)
	return (n + size - 1) / size
}
