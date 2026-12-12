package overview

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestOverviewColumns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		width int
		want  int
	}{
		{1920, 4},
		{1280, 4},
		{1279, 3},
		{1000, 3},
		{999, 2},
		{720, 2},
		{719, 1},
		{480, 1},
	} {
		if got := overviewColumns(float32(tc.width)); got != tc.want {
			t.Fatalf("overviewColumns(%d) = %d, want %d", tc.width, got, tc.want)
		}
	}
}

// Every card keeps one shape: a fixed portrait ratio, capped by the room
// below the header on a short window.
func TestOverviewCardSizeKeepsAspect(t *testing.T) {
	t.Parallel()
	headerH := overviewHeaderHeight(1440, ui.TitleBar{})
	for _, tc := range []struct {
		name    string
		windowW float32
		windowH float32
		count   int
		wantW   float32
		wantH   float32
	}{
		{name: "four fill a 1440 window", windowW: 1440, windowH: 900, count: 4, wantW: 339.5, wantH: 373.45},
		{name: "more sessions keep the column width", windowW: 1440, windowH: 900, count: 9, wantW: 339.5, wantH: 373.45},
		{name: "one session keeps the column width", windowW: 1440, windowH: 900, count: 1, wantW: 339.5, wantH: 373.45},
		{name: "three sessions keep the column width", windowW: 1440, windowH: 900, count: 3, wantW: 339.5, wantH: 373.45},
		{name: "ultrawide keeps the grid cap", windowW: 2560, windowH: 1200, count: 4, wantW: 409.5, wantH: 450.45},
		{name: "narrow window is one column", windowW: 640, windowH: 760, count: 5, wantW: 480, wantH: 528},
		{name: "short window caps the height", windowW: 1440, windowH: 500, count: 4, wantW: 339.5, wantH: 368},
	} {
		width, height := overviewCardSize(tc.windowW, tc.windowH, headerH)
		if math.Abs(float64(width-tc.wantW)) > 0.01 || math.Abs(float64(height-tc.wantH)) > 0.01 {
			t.Fatalf("%s: overviewCardSize = %v x %v, want %v x %v",
				tc.name, width, height, tc.wantW, tc.wantH)
		}
		room := tc.windowH - headerH - overviewTopPad - overviewBottomPad
		if height < room && math.Abs(float64(height/width-overviewCardAspect)) > 0.001 {
			t.Fatalf("%s: card ratio drifted from %v: %v x %v", tc.name, overviewCardAspect, width, height)
		}
	}
}

func TestOverviewHeaderInsets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		bar     ui.TitleBar
		wantL   float32
		wantR   float32
		wantTop float32
	}{
		{name: "macOS traffic lights", bar: ui.TitleBar{Height: 36, Left: 74, Bottom: 32}, wantL: 82, wantR: 20, wantTop: 0},
		{name: "no window controls", bar: ui.TitleBar{}, wantL: 20, wantR: 20, wantTop: 0},
		{name: "caption buttons on the right", bar: ui.TitleBar{Height: 32, Right: 138}, wantL: 20, wantR: 146, wantTop: 0},
		{name: "controls fill the band", bar: ui.TitleBar{Height: 32}, wantL: 20, wantR: 20, wantTop: 32},
		{name: "narrow controls keep the page inset", bar: ui.TitleBar{Height: 36, Left: 6, Right: 6}, wantL: 20, wantR: 20, wantTop: 0},
	} {
		left, right, top := overviewHeaderInsets(tc.bar)
		if left != tc.wantL || right != tc.wantR || top != tc.wantTop {
			t.Fatalf("%s: overviewHeaderInsets = %v, %v, %v, want %v, %v, %v",
				tc.name, left, right, top, tc.wantL, tc.wantR, tc.wantTop)
		}
	}
}

func overviewTestCards(count int) []SessionCard {
	cards := make([]SessionCard, 0, count)
	kinds := overviewStateKinds()
	for i := 0; i < count; i++ {
		title := string(rune('A'+i)) + " session"
		cards = append(cards, SessionCard{
			ID:          title,
			Title:       title,
			Project:     "Kong",
			Engine:      "Codex",
			StatusKind:  kinds[i%len(kinds)],
			StatusLabel: "Working",
			Elapsed:     "12s",
		})
	}
	return cards
}

func overviewTestArgs(cards []SessionCard, windowW, windowH float32) RenderArgs {
	theme := &ui.Theme{Dark: false}
	palette := kit.Colors(false)
	return RenderArgs{
		Theme:          theme,
		Palette:        palette,
		Tones:          kit.AgentChatTones(1, theme, palette),
		Metrics:        kit.Metrics(false),
		Messages:       locales.In("en"),
		Sessions:       cards,
		WindowW:        windowW,
		WindowH:        windowH,
		MotionDisabled: true,
		OnClose:        func() {},
		OnFilterChange: func(StatusFilter) {},
		RenderTranscript: func(c *ui.Context, _ string, _, _ float32) {
			ui.Column(c).Fill().Padding(10).Children(func() {
				for i := 0; i < 8; i++ {
					ui.Text(c, "Live event line for the overview transcript preview.").
						FontSize(11).TextColor(palette.Text).MaxLines(2)
				}
			})
		},
	}
}

// overviewNamedRect returns the box of the text or control called name. The
// overview region carries the title as its label too, so the smallest box
// with that name is the visible text.
func overviewNamedRect(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	var best ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Name != name || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
			continue
		}
		if best.W == 0 || info.Bounds.W < best.W {
			best = info.Bounds
		}
	}
	if best.W == 0 {
		t.Fatalf("overview element %q is missing", name)
	}
	return best
}

func saveOverviewSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func newOverviewTester(t *testing.T, ctrl *Controller, cards []SessionCard, width, height int, dark bool) *ui.Tester {
	t.Helper()
	ctrl.Start(time.Unix(0, 0))
	return ui.NewTesterWith(func(c *ui.Context) {
		args := overviewTestArgs(cards, float32(width), float32(height))
		args.TitleBar = c.TitleBar()
		args.OnClose = func() { ctrl.Stop(c.Now()) }
		args.OnFilterChange = func(filter StatusFilter) {
			ctrl.Filter = filter
			ctrl.Scroll.Y = 0
		}
		if dark {
			args.Theme = &ui.Theme{Dark: true}
			args.Palette = kit.Colors(true)
			args.Tones = kit.AgentChatTones(1, args.Theme, args.Palette)
		}
		c.Root().Background(args.Palette.Canvas)
		ctrl.Render(c, args)
	}, width, height, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
		Dark:        dark,
		Now:         time.Unix(0, 0),
	})
}

// The heading and the filters start beside the traffic lights, and the close
// button ends inside the page, never under the window controls.
func TestOverviewHeaderClearsWindowControls(t *testing.T) {
	t.Parallel()
	ctrl := New()
	tt := newOverviewTester(t, ctrl, overviewTestCards(4), 1440, 900, false)
	tt.SetTitleBar(ui.TitleBar{Height: 36, Left: 74, Bottom: 32})
	tt.Frame()

	tx := locales.In("en")
	title := overviewNamedRect(t, tt, tx.OverviewTitle())
	if title.X < 82 {
		t.Fatalf("overview title sits under the traffic lights: X=%v", title.X)
	}
	if title.Y < 0 || title.Y+title.H > 36 {
		t.Fatalf("overview title is not inside the title bar band: %+v", title)
	}
	for _, filter := range []StatusFilter{FilterAll, FilterUnread, FilterIdle} {
		tab, ok := tt.AccessByRole(ui.RoleTab, tx.OverviewFilter()+": "+filter.Label(tx))
		if !ok {
			t.Fatalf("overview filter %q is missing", filter.Label(tx))
		}
		if tab.Bounds.X < 82 {
			t.Fatalf("overview filter %q sits under the traffic lights: %+v", filter.Label(tx), tab.Bounds)
		}
	}
	closeBtn, ok := tt.AccessByRole(ui.RoleButton, tx.OverviewClose())
	if !ok {
		t.Fatal("overview close button is missing")
	}
	if right := closeBtn.Bounds.X + closeBtn.Bounds.W; math.Abs(float64(right-(1440-overviewSidePad))) > 1 {
		t.Fatalf("overview close button is not inset from the window edge: %+v", closeBtn.Bounds)
	}
	saveOverviewSnapshot(t, tt, "overview-package-header-light")
}

// Focus stays where the user put it: clicking a filter keeps the keyboard
// there, and Tab walks on to the next filter.
func TestOverviewFilterClickKeepsFocus(t *testing.T) {
	t.Parallel()
	ctrl := New()
	tt := newOverviewTester(t, ctrl, overviewTestCards(4), 1440, 900, false)
	tt.SetTitleBar(ui.TitleBar{Height: 36, Left: 74, Bottom: 32})
	tt.Frame()

	tx := locales.In("en")
	tab := func(filter StatusFilter) ui.AccessInfo {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleTab, tx.OverviewFilter()+": "+filter.Label(tx))
		if !ok {
			t.Fatalf("overview filter %q is missing", filter.Label(tx))
		}
		return info
	}
	working := tab(FilterWorking)
	tt.ClickAt(working.Bounds.X+working.Bounds.W/2, working.Bounds.Y+working.Bounds.H/2)
	tt.Frame()
	if got := tab(FilterWorking); !got.Selected {
		t.Fatal("clicking a filter did not select it")
	}
	if got := tab(FilterWorking); !got.Focused {
		t.Fatalf("clicking a filter did not keep the keyboard focus: %+v", got)
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if got := tab(FilterBackground); !got.Focused {
		t.Fatalf("Tab did not move from Working to Background: %+v", got)
	}
}

// A card that changes with time asks for one more frame when it changes; a
// card that does not asks for none.
func TestOverviewSchedulesRefresh(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		refresh time.Duration
		wait    time.Duration
		want    int
	}{
		{name: "timed card", refresh: time.Second, wait: time.Second, want: 1},
		{name: "static card", refresh: 0, wait: 5 * time.Second, want: 0},
	} {
		ctrl := New()
		calls := 0
		tt := ui.NewTesterWith(func(c *ui.Context) {
			calls++
			args := overviewTestArgs([]SessionCard{{
				ID: "running", Title: "Running", StatusKind: StatusRunning, RefreshAfter: tc.refresh,
			}}, 1200, 800)
			c.Root().Background(args.Palette.Canvas)
			ctrl.Render(c, args)
		}, 1200, 800, ui.TesterOptions{
			Preferences: ui.Preferences{ReduceMotion: true},
			Now:         time.Unix(0, 0),
		})
		ctrl.Start(time.Unix(0, 0))
		tt.Frame()
		before := calls
		tt.Advance(tc.wait)
		if got := calls - before; got != tc.want {
			t.Fatalf("%s: overview rebuilt %d times in %v, want %d", tc.name, got, tc.wait, tc.want)
		}
	}
}

// Cards of different transcripts share one size, start right below the
// header, and wrap into rows that line up.
func TestOverviewCardsShareSizeAndAlignTop(t *testing.T) {
	t.Parallel()
	bar := ui.TitleBar{Height: 36, Left: 74, Bottom: 32}
	for _, dark := range []bool{false, true} {
		ctrl := New()
		cards := overviewTestCards(6)
		tt := newOverviewTester(t, ctrl, cards, 1440, 900, dark)
		tt.SetTitleBar(bar)
		tt.Frame()

		bounds := make([]ui.Rect, 0, len(cards))
		for _, card := range cards {
			info, ok := tt.AccessByRole(ui.RoleButton, card.Title)
			if !ok {
				t.Fatalf("overview card %q is missing", card.Title)
			}
			bounds = append(bounds, info.Bounds)
		}
		for i := 1; i < len(bounds); i++ {
			if bounds[i].W != bounds[0].W || bounds[i].H != bounds[0].H {
				t.Fatalf("overview cards differ in size: %+v", bounds)
			}
		}
		if ratio := bounds[0].H / bounds[0].W; math.Abs(float64(ratio-overviewCardAspect)) > 0.01 {
			t.Fatalf("overview card ratio = %v, want %v", ratio, overviewCardAspect)
		}
		headerH := overviewHeaderHeight(1440, bar)
		if top := bounds[0].Y; math.Abs(float64(top-(headerH+overviewTopPad))) > 1 {
			t.Fatalf("overview cards do not start below the header: Y=%v want %v", top, headerH+overviewTopPad)
		}
		for i := 1; i < 4; i++ {
			if math.Abs(float64(bounds[i].Y-bounds[0].Y)) > 0.5 {
				t.Fatalf("first overview row is not top-aligned: %+v", bounds[:4])
			}
			if bounds[i].X <= bounds[i-1].X {
				t.Fatalf("first overview row is out of order: %+v", bounds[:4])
			}
		}
		wantSecondY := bounds[0].Y + bounds[0].H + overviewGridGap
		for i, second := range bounds[4:] {
			if math.Abs(float64(second.Y-wantSecondY)) > 0.5 || second.X != bounds[i].X {
				t.Fatalf("second overview row does not wrap under the first: %+v", bounds)
			}
		}
		name := "overview-package-grid-light"
		if dark {
			name = "overview-package-grid-dark"
		}
		saveOverviewSnapshot(t, tt, name)
	}
}

// Filtering down to one or two sessions must not inflate the remaining cards
// or leave them pinned to the left edge of a wide window.
func TestOverviewCentersIncompleteRows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		width   int
		height  int
		count   int
		wantW   float32
		wantGap float32
	}{
		{name: "two cards on a wide window", width: 1440, height: 900, count: 2, wantW: 339.5, wantGap: 353.5},
		{name: "one card on a narrow window", width: 680, height: 760, count: 1, wantW: 480, wantGap: 80},
	} {
		ctrl := New()
		cards := overviewTestCards(tc.count)
		tt := newOverviewTester(t, ctrl, cards, tc.width, tc.height, false)
		tt.Frame()

		bounds := make([]ui.Rect, 0, len(cards))
		for _, card := range cards {
			info, ok := tt.AccessByRole(ui.RoleButton, card.Title)
			if !ok {
				t.Fatalf("%s: overview card %q is missing", tc.name, card.Title)
			}
			bounds = append(bounds, info.Bounds)
		}
		if math.Abs(float64(bounds[0].W-tc.wantW)) > 0.5 {
			t.Fatalf("%s: card width = %v, want %v", tc.name, bounds[0].W, tc.wantW)
		}
		leftGap := bounds[0].X - overviewSidePad
		rightGap := float32(tc.width) - overviewSidePad - (bounds[len(bounds)-1].X + bounds[len(bounds)-1].W)
		if math.Abs(float64(leftGap-rightGap)) > 0.5 || math.Abs(float64(leftGap-tc.wantGap)) > 0.5 {
			t.Fatalf("%s: row is not centered: left=%v right=%v want=%v bounds=%+v",
				tc.name, leftGap, rightGap, tc.wantGap, bounds)
		}
		if tc.count > 1 && math.Abs(float64(bounds[0].Y-bounds[len(bounds)-1].Y)) > 0.5 {
			t.Fatalf("%s: cards are not on one row: %+v", tc.name, bounds)
		}
		saveOverviewSnapshot(t, tt, "overview-package-centered-"+tc.name)
	}
}

// A filtered pair keeps the same card size as the full grid. The row also
// offers a quiet show-all tile so it does not read as two orphan cards.
func TestOverviewFilteredPairKeepsGridSize(t *testing.T) {
	t.Parallel()
	ctrl := New()
	ctrl.Filter = FilterUnread
	cards := []SessionCard{
		{
			ID: "failed", Title: "Failed Eta", Project: "Kong", Engine: "Codex",
			StatusLabel: "Failed", StatusKind: StatusFailed, HasUnread: true,
		},
		{
			ID: "unread", Title: "Unread Theta", Project: "Kong", Engine: "Codex",
			StatusLabel: "Idle", StatusKind: StatusIdle, HasUnread: true,
		},
		{
			ID: "running", Title: "Running Alpha", Project: "Kong", Engine: "Codex",
			StatusLabel: "Working", StatusKind: StatusRunning,
		},
	}
	tt := newOverviewTester(t, ctrl, cards, 1440, 1000, false)
	tt.SetTitleBar(ui.TitleBar{Height: 36, Left: 74, Bottom: 32})
	tt.Frame()

	if tt.HasText("Running Alpha") {
		t.Fatal("unread filter leaked a read session")
	}
	bounds := make([]ui.Rect, 0, 2)
	for _, title := range []string{"Failed Eta", "Unread Theta"} {
		info, ok := tt.AccessByRole(ui.RoleButton, title)
		if !ok {
			t.Fatalf("unread filter is missing %q", title)
		}
		bounds = append(bounds, info.Bounds)
	}
	if math.Abs(float64(bounds[0].W-339.5)) > 0.5 || math.Abs(float64(bounds[0].H-373.45)) > 0.5 {
		t.Fatalf("filtered pair changed card size: %+v", bounds)
	}
	tx := locales.In("en")
	tile, ok := tt.AccessByRole(ui.RoleButton, tx.OverviewShowAll())
	if !ok {
		t.Fatal("filtered pair has no show-all tile")
	}
	if math.Abs(float64(tile.Bounds.W-bounds[0].W)) > 0.5 ||
		math.Abs(float64(tile.Bounds.H-bounds[0].H)) > 0.5 {
		t.Fatalf("show-all tile does not match the card size: tile=%+v cards=%+v", tile.Bounds, bounds)
	}
	if tile.Bounds.X <= bounds[1].X || math.Abs(float64(tile.Bounds.Y-bounds[0].Y)) > 0.5 {
		t.Fatalf("show-all tile is not the next slot in the row: tile=%+v cards=%+v", tile.Bounds, bounds)
	}
	leftGap := bounds[0].X - overviewSidePad
	rightGap := 1440 - overviewSidePad - (tile.Bounds.X + tile.Bounds.W)
	if math.Abs(float64(leftGap-rightGap)) > 0.5 {
		t.Fatalf("filtered row is not centered: left=%v right=%v tile=%+v bounds=%+v",
			leftGap, rightGap, tile.Bounds, bounds)
	}
	saveOverviewSnapshot(t, tt, "overview-package-filtered-pair")

	tt.ClickAt(tile.Bounds.X+tile.Bounds.W/2, tile.Bounds.Y+tile.Bounds.H/2)
	tt.Frame()
	if ctrl.Filter != FilterAll {
		t.Fatalf("show-all tile left filter at %v", ctrl.Filter)
	}
	if !tt.HasText("Running Alpha") {
		t.Fatal("show-all tile did not restore the full session list")
	}
}

// A session without transcript content must not render the main chat pane's
// empty-state call to action inside a card.
func TestOverviewQuietCardSkipsTranscript(t *testing.T) {
	t.Parallel()
	ctrl := New()
	ctrl.Start(time.Unix(0, 0))
	called := false
	args := overviewTestArgs([]SessionCard{{
		ID: "quiet", Title: "Quiet session", Project: "Kong", Engine: "Codex",
		StatusLabel: "Idle", StatusKind: StatusIdle, Quiet: true,
	}}, 1440, 900)
	args.RenderTranscript = func(*ui.Context, string, float32, float32) {
		called = true
	}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		c.Root().Background(args.Palette.Canvas)
		ctrl.Render(c, args)
	}, 1440, 900, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
		Now:         time.Unix(0, 0),
	})
	tt.Frame()

	if called {
		t.Fatal("quiet overview card rendered a live transcript")
	}
	if !tt.HasText(locales.In("en").OverviewNoActivity()) {
		t.Fatal("quiet overview card is missing its placeholder label")
	}
}

func TestFocusRestoreWaitsForClose(t *testing.T) {
	ctrl := New()
	now := time.Now()
	ctrl.Start(now)
	ctrl.FocusHeld = true
	if ctrl.TakeFocusRestore() {
		t.Fatal("overview consumed the focus restore while still open")
	}
	ctrl.Stop(now)
	if !ctrl.TakeFocusRestore() {
		t.Fatal("closed overview did not hand the focus back")
	}
	if ctrl.TakeFocusRestore() {
		t.Fatal("focus restore fired more than once")
	}
}
