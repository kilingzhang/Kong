package live

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
)

type session struct {
	title string
	busy  bool
	turns []int
}

// What shows state follows it once it is announced, as every handler does.
func TestFollowsWhatIsAnnounced(t *testing.T) {
	s := &session{title: "First"}
	tt := ui.NewTester(func() {
		title := Of(func() string { return s.title })
		ui.Text(title).Style(Style(func() style.Attr {
			if s.busy {
				return style.Width(150)
			}
			return style.Width(100)
		}))
		Show(func() bool { return s.busy }, func() { ui.Text("Working") }, func() { ui.Text("Ready") })
		ui.Button("Start").OnClick(func() { s.title, s.busy = "Second", true })
	}, 300, 100)
	if !tt.HasText("First") || !tt.HasText("Ready") {
		t.Fatalf("shows %q at first", tt.Texts())
	}
	if err := tt.Click("Start"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Second") || !tt.HasText("Working") || tt.HasText("Ready") {
		t.Fatalf("shows %q after the click", tt.Texts())
	}
	if r, _ := tt.Find("Second"); r.W != 150 {
		t.Errorf("the style did not follow: %v wide", r.W)
	}
	s.title = "Third"
	Changed()
	if !tt.FrameRequested() {
		t.Error("an announced change asks for no frame")
	}
	tt.Frame()
	if !tt.HasText("Third") {
		t.Errorf("shows %q after an announcement", tt.Texts())
	}
	Changed()
	if tt.FrameRequested() {
		t.Error("an announcement that changed nothing asks for a frame")
	}
}

// What is typed is in the state as OnChange runs, and what the app writes shows.
func TestField(t *testing.T) {
	type draft struct{ text string }
	d := &draft{text: "a"}
	seen := ""
	tt := ui.NewTester(func() {
		ui.TextInput(Field(func() *string { return &d.text })).Label("Name").
			OnChange(func() { seen = d.text })
	}, 300, 100)
	if err := tt.Click("Name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("b")
	if d.text != "ab" || seen != "ab" {
		t.Fatalf("typed: state %q, OnChange saw %q", d.text, seen)
	}
	d.text = "sent"
	tt.Frame()
	if !tt.HasText("sent") {
		t.Fatalf("shows %q for what the app wrote", tt.Texts())
	}
	first := d
	d = &draft{text: "other"}
	tt.Frame()
	tt.Type("!")
	if first.text != "sent" || !tt.HasText(d.text) || len(d.text) != len("other!") {
		t.Fatalf("another draft: %q and %q, shows %q", first.text, d.text, tt.Texts())
	}
}

// A switch asks for a change, and shows the state until there is one.
func TestCopy(t *testing.T) {
	enabled, asked, accept := false, 0, false
	tt := ui.NewTester(func() {
		on := Copy(func() bool { return enabled })
		ui.Checkbox(on, "Enabled").OnChange(func() {
			asked++
			if accept {
				enabled = on.Peek()
			}
		})
	}, 300, 100)
	if err := tt.Click("Enabled"); err != nil {
		t.Fatal(err)
	}
	if asked != 1 || tt.Checked("Enabled") {
		t.Fatalf("refused: asked %d times, checked %v", asked, tt.Checked("Enabled"))
	}
	accept = true
	if err := tt.Click("Enabled"); err != nil {
		t.Fatal(err)
	}
	if asked != 2 || !enabled || !tt.Checked("Enabled") {
		t.Fatalf("accepted: asked %d times, state %v, checked %v", asked, enabled, tt.Checked("Enabled"))
	}
}

// A choice of several that has no place of its own: whether it is this one.
func TestVia(t *testing.T) {
	shown, asked, refuse := "a", 0, false
	tt := ui.NewTester(func() {
		for _, id := range []string{"a", "b"} {
			on := Via(func() bool { return shown == id }, func(on bool) {
				asked++
				switch {
				case refuse:
				case on:
					shown = id
				case shown == id:
					shown = ""
				}
			})
			ui.SwitchBase(on).Label(id).Style(style.Width(40), style.Height(20))
			ui.Text(func() string {
				if on.Get() {
					return id + " is on"
				}
				return id + " is off"
			})
		}
	}, 300, 200)
	shows := func(a, b string) {
		t.Helper()
		tt.Frame()
		if !tt.HasText("a is "+a) || !tt.HasText("b is "+b) {
			t.Fatalf("shows %q, want a %s and b %s", tt.Texts(), a, b)
		}
	}
	click := func(id string) {
		t.Helper()
		if err := tt.Click(id); err != nil {
			t.Fatal(err)
		}
	}
	shows("on", "off")
	if asked != 0 {
		t.Fatal("asked for a change that nobody made")
	}
	click("b")
	shows("off", "on") // the other one goes off with it
	if shown != "b" || asked != 1 {
		t.Fatalf("shown = %q after %d changes, want b after one", shown, asked)
	}
	click("b")
	shows("off", "off")
	refuse = true
	click("a")
	shows("off", "off") // it goes back
	refuse, shown = false, "a"
	Changed()
	shows("on", "off")
}

// A part is made anew when an input changed, and only then: a handler made
// again, or a pointer to the same session, is no change.
func TestPartIsMadeAnewByItsInputs(t *testing.T) {
	s := &session{title: "First", turns: []int{1, 2}}
	made := 0
	type args struct {
		title string
		of    *session
		turns []int
		open  func()
	}
	tt := ui.NewTester(func() {
		Part(func() []any {
			return []any{args{s.title, s, append([]int(nil), s.turns...), func() {}}}
		}, func() {
			made++
			ui.Text(s.title)
		})
	}, 300, 100)
	tt.Frame()
	for range 3 {
		Changed()
		tt.Frame()
	}
	if made != 1 {
		t.Fatalf("made %d times though nothing changed", made)
	}
	s.busy = true // read live inside, no input
	Changed()
	tt.Frame()
	if made != 1 {
		t.Error("made anew for what its inputs do not say")
	}
	s.turns[1] = 3
	Changed()
	tt.Frame()
	s.title = "Second"
	Changed()
	tt.Frame()
	if made != 3 || !tt.HasText("Second") {
		t.Errorf("made %d times, shows %q", made, tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("reads nothing follows: %v", u)
	}
}

func TestSync(t *testing.T) {
	rows, at := 5, 4
	shown := true
	var tt *ui.Tester
	tt = ui.NewTester(func() {
		Show(func() bool { return shown }, func() {
			Sync(func() { at = min(at, rows-1) })
			ui.Text(Of(func() string { return fmt.Sprint("at ", at) }))
		})
	}, 200, 100)
	tt.Frame()
	rows = 2
	Changed()
	tt.Frame()
	if at != 1 || !tt.HasText("at 1") {
		t.Errorf("at %d, shows %q", at, tt.Texts())
	}
	shown = false
	Changed()
	tt.Frame()
	rows, at = 1, 7
	Changed()
	if at != 7 {
		t.Error("goes on after its view is gone")
	}
	if len(syncs) != 0 {
		t.Errorf("%d left", len(syncs))
	}
}

// A Sync that goes by a memo sees what the change made of it, also what the Sync
// before it made.
func TestSyncReadsAMemo(t *testing.T) {
	rows, limit, first := 5, 9, ""
	var told int
	tt := ui.NewTester(func() {
		names := Memo(func() []string {
			told++
			out := make([]string, min(rows, limit))
			for i := range out {
				out[i] = fmt.Sprint("row ", rows, ".", i)
			}
			return out
		})
		Sync(func() { limit = min(limit, rows-1) })
		Sync(func() { first = fmt.Sprint(names()[0], " of ", len(names())) })
		ui.Text(Of(func() string { return fmt.Sprint(first, ", shows ", len(names())) }))
	}, 200, 100)
	rows, told = 3, 0
	Changed()
	tt.Frame()
	if want := "row 3.0 of 2, shows 2"; !tt.HasExactText(want) {
		t.Errorf("shows %q, want %q", tt.Texts(), want)
	}
	if told > 4 { // Frame announces a change of its own.
		t.Errorf("worked it out %d times", told)
	}
}

// What a view shows is asked for once, and not without an end where the answer is
// an error, which is a change as well.
func TestAsk(t *testing.T) {
	of, asked := "", []string{}
	tt := ui.NewTester(func() {
		Ask(func() string { return of }, func(id string) { asked = append(asked, id) })
	}, 200, 100)
	change := func(id string, want ...string) {
		t.Helper()
		of = id
		for range 5 {
			Changed()
			tt.Frame()
		}
		if !slices.Equal(asked, want) {
			t.Errorf("asked for %q, want %q", asked, want)
		}
	}
	change("")
	change("mac", "mac")
	change("pc", "mac", "pc")
	change("", "mac", "pc")
	change("pc", "mac", "pc", "pc")
	tt.Advance(askAgain)
	change("pc", "mac", "pc", "pc", "pc")
}

func TestTwoThree(t *testing.T) {
	name, n := "Ada", 1
	tt := ui.NewTester(func() {
		a, b := Two(func() (string, int) { return name, n })
		x, y, z := Three(func() (int, int, int) { return n, n * 2, n * 3 })
		ui.Text(Of(func() string { return fmt.Sprint(a(), b(), x(), y(), z(), Just(9)()) }))
	}, 200, 100)
	tt.Frame()
	name, n = "Grace", 2
	Changed()
	tt.Frame()
	if want := fmt.Sprint("Grace", 2, 2, 4, 6, 9); !tt.HasText(want) {
		t.Errorf("shows %q, not %q", tt.Texts(), want)
	}
}

func BenchmarkChangedThroughTenThousand(b *testing.B) {
	s := &session{title: "a title"}
	tt := ui.NewTester(func() {
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			for range 10000 {
				ui.Text(Of(func() string { return s.title }))
			}
		})
	}, 300, 300)
	tt.Frame()
	for b.Loop() {
		Changed()
		tt.Frame()
	}
}

// A part made from a value is made anew when the value changed, and only then.
func TestFrom(t *testing.T) {
	type round struct {
		phase string
		steps []int
	}
	now, made := round{"plan", []int{1}}, 0
	tt := ui.NewTester(func() {
		From(func() round { return round{now.phase, append([]int(nil), now.steps...)} }, func(r round) {
			made++
			ui.Textf("%s, %d steps", r.phase, len(r.steps))
		})
	}, 300, 100)
	tt.Frame()
	Changed()
	tt.Frame()
	if made != 1 || !tt.HasText("plan, 1 steps") {
		t.Fatalf("made %d times though nothing changed, shows %q", made, tt.Texts())
	}
	now = round{"execute", []int{1, 2}}
	Changed()
	tt.Frame()
	if made != 2 || !tt.HasText("execute, 2 steps") {
		t.Errorf("made %d times, shows %q", made, tt.Texts())
	}
}

// A clock wakes what shows it and nothing else, and stands still while it is off.
func TestEvery(t *testing.T) {
	on, read, told := true, 0, 0
	var start time.Time
	tt := ui.NewTester(func() {
		start = ui.Untrack(ui.Current().Now)
		now := Every(time.Second, func() bool { return on })
		ui.Text(func() string { told++; return now().Sub(start).String() })
		ui.Text(Of(func() string { read++; return "other" }))
		ui.Button("Stop").OnClick(func() { on = false })
	}, 200, 100)
	tt.Frame()
	// A Tester has state read again itself, as often with the clock as without.
	pass := func() (ticks, reads int) {
		ticks, reads = told, read
		tt.Advance(5 * time.Second)
		return told - ticks, read - reads
	}
	ticks, reads := pass()
	if !tt.HasText("5s") || ticks < 5 {
		t.Fatalf("after five seconds it shows %q, told %d times", tt.Texts(), ticks)
	}
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	stopped, idle := pass()
	if stopped != 0 {
		t.Errorf("switched off it ticked %d times", stopped)
	}
	if reads != idle {
		t.Errorf("state was read %d times while the clock went, %d while it stood still", reads, idle)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("reads nothing follows: %v", u)
	}
}

// A View goes by plain values and is made anew once one of them changed, itself
// and nothing around it or beside it.
func TestViewReads(t *testing.T) {
	type row struct{ name string }
	rows := []*row{{"a"}, {"b"}, {"c"}}
	busy, clicked := false, ""
	var outer, inner, beside int
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			View(func() {
				outer++
				for i, r := range Read(func() []*row { return rows }) {
					// Read again though the rows it stands for may be gone.
					ui.Button(Of(func() string { return rows[i].name })).OnClick(func() { clicked = r.name })
				}
				View(func() {
					inner++
					if Read(func() bool { return busy }) {
						ui.Text("busy")
						return
					}
					ui.Text("idle")
				})
			})
			View(func() { beside++; ui.Text("beside") })
		})
	}, 200, 300)
	tt.Frame()
	counts := func() [3]int { return [3]int{outer, inner, beside} }
	if want := [3]int{1, 1, 1}; counts() != want || !tt.HasText("idle") {
		t.Fatalf("made %v times: %q", counts(), tt.Texts())
	}
	Changed()
	tt.Frame()
	if want := [3]int{1, 1, 1}; counts() != want {
		t.Fatalf("a change it does not show made it anew: %v", counts())
	}
	busy = true
	Changed()
	tt.Frame()
	if want := [3]int{1, 2, 1}; counts() != want || !tt.HasText("busy") || tt.HasText("idle") {
		t.Fatalf("made %v times: %q", counts(), tt.Texts())
	}
	rows[1].name = "B"
	Changed()
	tt.Frame()
	if want := [3]int{1, 2, 1}; counts() != want || !tt.HasText("B") {
		t.Fatalf("a name changed, made %v times: %q", counts(), tt.Texts())
	}
	rows = rows[:1]
	Changed()
	tt.Frame()
	if want := [3]int{2, 3, 1}; counts() != want || tt.HasText("B") {
		t.Fatalf("rows went, made %v times: %q", counts(), tt.Texts())
	}
	if err := tt.Click("a"); err != nil || clicked != "a" {
		t.Fatalf("clicked %q, %v", clicked, err)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("reads nothing follows: %v", u)
	}
}

// A list changed in place is a change too.
func TestReadOfAListChangedInPlace(t *testing.T) {
	names := []string{"a", "b"}
	tt := ui.NewTester(func() {
		View(func() {
			for _, n := range Read(func() []string { return names }) {
				ui.Text(n)
			}
		})
	}, 200, 100)
	tt.Frame()
	names[1] = "c"
	Changed()
	tt.Frame()
	if !tt.HasText("c") || tt.HasText("b") {
		t.Fatalf("it shows %q", tt.Texts())
	}
}

// A list makes the rows in view, keeps them by their keys, and makes one anew
// as its item changes.
func TestList(t *testing.T) {
	type item struct {
		id    int
		title string
	}
	items := make([]item, 1000)
	for i := range items {
		items[i] = item{i, fmt.Sprint("row ", i)}
	}
	made := map[int]int{}
	tt := ui.NewTester(func() {
		List(func() []item { return items }, func(it item) int { return it.id }, func(it item, r ui.ListRow) {
			made[it.id]++
			ui.Text(fmt.Sprint(Read(r.Index), ": ", it.title)).Style(style.Height(20))
		}).Style(style.Height(100))
	}, 300, 100)
	if !tt.HasText("4: row 4") || len(made) > 20 {
		t.Fatalf("made %d rows, shows %q", len(made), tt.Texts())
	}
	items[1].title = "changed"
	Changed()
	tt.Frame()
	if !tt.HasText("1: changed") || made[1] != 2 || made[2] != 1 {
		t.Fatalf("made row 1 %d times and row 2 %d times, shows %q", made[1], made[2], tt.Texts())
	}
	items = items[1:]
	Changed()
	tt.Frame()
	if !tt.HasText("0: changed") || tt.HasText("0: row 0") {
		t.Fatalf("shows %q after a row went", tt.Texts())
	}
	items = nil
	Changed()
	tt.Frame()
	if texts := tt.Texts(); len(texts) != 0 {
		t.Fatalf("shows %q with no items", texts)
	}
}

// A Sync in a row runs before the rows hear of a change, and still sees what
// its item is now.
func TestSyncInARow(t *testing.T) {
	titles := map[int]string{1: "old"}
	var seen string
	tt := ui.NewTester(func() {
		Each(func() []string { return []string{titles[1]} }, func(string) int { return 1 }, func(_ int, item func() string) {
			Sync(func() { seen = item() })
			ui.Text(Of(item))
		})
	}, 100, 100)
	titles[1] = "new"
	Changed()
	if seen != "new" {
		t.Errorf("the Sync saw %q", seen)
	}
	tt.Frame()
	if !tt.HasText("new") {
		t.Errorf("shows %q", tt.Texts())
	}
}

// A View made anew may announce a change before the one it replaces is gone, as
// one that takes the focus does: what that left looks at nothing any more.
func TestSyncOfAViewMadeAnew(t *testing.T) {
	chat, ran := "one", []string(nil)
	tt := ui.NewTester(func() {
		From(func() string { return chat }, func(shown string) {
			Show(Just(true), func() {
				Sync(func() { ran = append(ran, shown) })
			})
			Changed()
		})
	}, 100, 100)
	ran, chat = nil, "two"
	Changed()
	tt.Frame()
	if len(ran) == 0 || slices.Contains(ran, "one") {
		t.Errorf("looked for %q", ran)
	}
}

// What goes by the time asks for the moment it changes, once however often
// state is announced meanwhile.
func TestAgain(t *testing.T) {
	var until time.Time
	looks := 0
	tt := ui.NewTester(func() {
		c := ui.Current()
		copied := Of(func() bool { return c.Now().Before(until) })
		Sync(func() {
			looks++
			if copied() {
				Again(until.Sub(c.Now()))
			}
		})
		Show(copied, func() { ui.Text("Copied") }, func() { ui.Text("Copy") })
		ui.Button("Press").OnClick(func() { until = c.Now().Add(time.Second) })
	}, 300, 100)
	if err := tt.Click("Press"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		tt.Advance(100 * time.Millisecond)
		Changed()
	}
	tt.Frame()
	if !tt.HasText("Copied") {
		t.Fatalf("shows %q", tt.Texts())
	}
	// The tester has state looked at twice for each wait.
	wait := func(d time.Duration) int { before := looks; tt.Advance(d); return looks - before - 2 }
	if n := wait(300 * time.Millisecond); !tt.HasText("Copied") || n != 0 {
		t.Fatalf("shows %q, looked %d times with nothing to see", tt.Texts(), n)
	}
	if n := wait(400 * time.Millisecond); tt.HasText("Copied") || n != 1 {
		t.Fatalf("shows %q once the time is up, looked %d times", tt.Texts(), n)
	}
	if n := wait(5 * time.Second); n != 0 {
		t.Fatalf("goes on looking: %d times", n)
	}
}

// What shows a page works on it, and must not once the page is gone.
func TestSyncRunsOnlyForWhatStays(t *testing.T) {
	type page struct{ n, seen int }
	first, second := &page{n: 1}, &page{n: 2}
	open, ran := first, 0
	tt := ui.NewTester(func() {
		Show(func() bool { return open != nil }, func() {
			Sync(func() { open.seen = open.n })
			From(func() *page { return open }, func(p *page) {
				Sync(func() {
					ran++
					if p != open {
						t.Error("ran for a page that is gone")
					}
				})
				ui.Text("page").Label("page")
			})
		})
	}, 100, 100)
	change := func(p *page) {
		open = p
		Changed()
		tt.Frame()
	}
	for _, p := range []*page{second, nil, first, nil} {
		change(p)
	}
	change(second)
	if first.seen != 1 || second.seen != 2 || ran == 0 {
		t.Errorf("seen %d and %d, ran %d times", first.seen, second.seen, ran)
	}
}

func TestKeep(t *testing.T) {
	n, shown, begun := 0, true, 0
	var at *int
	tt := ui.NewTester(func() {
		Show(func() bool { return shown }, func() {
			View(func() {
				Read(func() int { return n })
				View(func() {
					at = Keep("clicks", func() int { begun++; return 10 })
					ui.ButtonBase().Label("more").Style(style.Width(40), style.Height(20)).OnClick(func() { *at++ })
				})
				if n == 1 {
					ui.Text(Of(func() string { return strconv.Itoa(*Keep[int]("clicks")) }))
				}
			})
		})
	}, 100, 100)
	change := func(fn func()) {
		fn()
		Changed()
		tt.Frame()
	}
	tt.Click("more")
	first := at
	change(func() { n = 1 })
	tt.Click("more")
	if at != first || *at != 12 || begun != 1 {
		t.Errorf("a view made anew has %d, begun %d times", *at, begun)
	}
	change(func() { shown = false })
	change(func() { shown = true })
	if at == first || *at != 10 || begun != 2 {
		t.Errorf("a view that came back has %d, begun %d times", *at, begun)
	}
	change(func() { shown = false })
	Changed()
	for k := range kept {
		if k.key == "clicks" {
			t.Error("the state stays without a view")
		}
	}
}

type closes struct{ closed *int }

func (c *closes) Close() error { *c.closed++; return nil }

func TestKeepCloses(t *testing.T) {
	n, shown, closed := 0, true, 0
	tt := ui.NewTester(func() {
		Show(func() bool { return shown }, func() {
			Read(func() int { return n })
			Keep("page", func() closes { return closes{&closed} })
		})
	}, 100, 100)
	for range 3 {
		n++
		Changed()
		tt.Frame()
	}
	if closed != 0 {
		t.Errorf("closed %d times while it shows", closed)
	}
	shown = false
	Changed()
	tt.Advance(200 * time.Millisecond)
	if closed != 1 {
		t.Errorf("closed %d times once it is gone", closed)
	}
}

func TestPointersToRecords(t *testing.T) {
	a, b := &kongproto.HostRecord{ID: "a"}, &kongproto.HostRecord{ID: "a"}
	if !unchanged(a, b) {
		t.Error("a copy of a record is another")
	}
	if b.ID = "b"; unchanged(a, b) || unchanged(a, nil) {
		t.Error("another record is the same")
	}
	if unchanged(&part{}, &part{}) {
		t.Error("state of the interface is told by what it says")
	}
}

// The state changes its records in place, which a View of one follows, alone, in
// a struct and in a list. One that only asked which it is stays.
func TestRecordsChangedInPlace(t *testing.T) {
	type both struct {
		n    int
		host *kongproto.HostRecord
	}
	host := &kongproto.HostRecord{ID: "a"}
	var made [4]int
	var ids [4]string
	tt := ui.NewTester(func() {
		View(func() { made[0]++; ids[0] = Read(func() *kongproto.HostRecord { return host }).ID })
		View(func() { made[1]++; ids[1] = Read(func() both { return both{1, host} }).host.ID })
		View(func() {
			made[2]++
			ids[2] = Read(func() []*kongproto.HostRecord { return []*kongproto.HostRecord{host} })[0].ID
		})
		View(func() { made[3]++; ids[3] = Which(func() *kongproto.HostRecord { return host }).ID })
	}, 100, 100)
	tt.Frame()
	Changed()
	tt.Frame()
	if made != [4]int{1, 1, 1, 1} {
		t.Fatalf("made %v times with nothing changed", made)
	}
	host.ID = "b"
	Changed()
	tt.Frame()
	if made != [4]int{2, 2, 2, 1} || ids != [4]string{"b", "b", "b", "a"} {
		t.Errorf("made %v times, telling %q", made, ids)
	}
	host = &kongproto.HostRecord{ID: "c"}
	Changed()
	tt.Frame()
	if made != [4]int{3, 3, 3, 2} || ids[3] != "c" {
		t.Errorf("made %v times once it is another, telling %q", made, ids)
	}
}

// A change is announced from anywhere: another window's handler, or none. Each
// window looks at itself then.
func TestEachPartLooksAtItsOwnWindow(t *testing.T) {
	n := 0
	var synced, shown [2]float32
	var windows [2]*ui.Context
	view := func(i int) func() {
		width := func() float32 { return ui.Current().Size().Peek().Width }
		return func() {
			windows[i] = ui.Current()
			Sync(func() { synced[i] = width() + float32(n) })
			Show(func() bool { return width() > 0 }, func() {
				Sync(func() { shown[i] = width() + float32(n) })
				ui.Text(Read(func() string { return fmt.Sprint(width(), n > 5) }))
			})
		}
	}
	a, b := ui.NewTester(view(0), 100, 50), ui.NewTester(view(1), 300, 50)
	for _, tt := range []*ui.Tester{a, b} {
		tt.Frame()
	}
	for step, announce := range []func(){Changed, func() { windows[0].Do(Changed) }, func() { windows[1].Do(Changed) }} {
		n = step + 1
		announce()
		if want := [2]float32{100 + float32(n), 300 + float32(n)}; synced != want || shown != want {
			t.Errorf("step %d: the windows saw %v and %v, want %v", step, synced, shown, want)
		}
	}
}

// An item is the same to those who show it as what tells the items of, a signal
// too.
func TestItemsFollowSignals(t *testing.T) {
	wide := ui.NewSignal(float32(10))
	made := 0
	tt := ui.NewTester(func() {
		Each(func() []float32 { return []float32{wide.Get(), 2 * wide.Get()} }, func(w float32) bool { return w == wide.Get() }, func(first bool, now func() float32) {
			made++
			ui.Box().Label(fmt.Sprint("first ", first)).Style(style.Width(now), style.Height(5))
		})
	}, 200, 50)
	defer tt.Close()
	tt.Frame()
	wide.Set(30)
	tt.Frame()
	for first, want := range map[bool]float32{true: 30, false: 60} {
		if at, ok := tt.AccessNamed(fmt.Sprint("first ", first)); !ok || at.Bounds.W != want {
			t.Errorf("first %v is %v wide, want %v", first, at.Bounds.W, want)
		}
	}
	if made != 2 {
		t.Errorf("made %d parts", made)
	}
}

// A list makes its rows as it is laid out, which is later than the view around
// it: made anew, they still have the state they had.
func TestKeepInRowsMadeAnew(t *testing.T) {
	look, begun := 0, 0
	tt := ui.NewTester(func() {
		ui.InPlaceOn(Of(func() int { return look }), func(int) {
			ui.List([]int{1, 2}, func(n int) int { return n }, func(n int, _ ui.ListRow) {
				Keep("row-"+strconv.Itoa(n), func() int { begun++; return 0 })
				ui.Box().Style(style.Height(20))
			}).Style(style.Height(100))
		})
	}, 100, 100)
	defer tt.Close()
	look = 1
	Changed()
	Changed()
	tt.Frame()
	if begun != 2 {
		t.Errorf("the state of two rows began %d times", begun)
	}
}

// What settles may change while a view is made, as by work beside the window: the
// view is made anew with the announcement of that. What tells something else each
// time it is asked is a mistake.
func TestReadThatNeverSettles(t *testing.T) {
	works, shown := 0, ""
	tt := ui.NewTester(func() {
		View(func() {
			n := Read(func() int { return works })
			if n == 0 {
				works++ // as something else would
			}
			shown = strconv.Itoa(n)
			ui.Text(shown)
		})
	}, 100, 100)
	defer tt.Close()
	tt.Frame()
	Changed()
	tt.Frame()
	if shown != "1" {
		t.Errorf("it shows %q", shown)
	}
	defer func() {
		if recover() == nil {
			t.Error("a read that never settles goes unnoticed")
		}
	}()
	ui.NewTester(func() {
		View(func() { Read(func() *strings.Builder { return new(strings.Builder) }) })
	}, 100, 100).Frame()
}
