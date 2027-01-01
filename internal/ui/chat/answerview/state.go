package answerview

import (
	"errors"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type tableSort struct {
	col int
	dir int // 0 = none, 1 = asc, 2 = desc
}

// next is the sort after a press on the header of col: up, down, none.
func (s tableSort) next(col int) tableSort {
	switch {
	case s.col != col || s.dir == 0:
		return tableSort{col: col, dir: 1}
	case s.dir == 1:
		return tableSort{col: col, dir: 2}
	}
	return tableSort{}
}

// State is what a block's components keep that the block's program does not:
// the tab, sort, checks and chart point a person picked, what they typed
// before the program saw it, and loaded picture files. The card in the
// conversation and the full screen viewer share it, so both show the same.
// Keys are the components' names in the tree.
type State struct {
	sorts map[string]*ui.Signal[tableSort]
	// points are the chart points a person inspects, -1 for none.
	points map[string]*ui.Signal[int]
	// controls hold a *control of the values of inputs, toggles, sliders,
	// pickers and checklist items.
	controls map[string]any

	files map[string]*pictureFile
	// tries counts how often a picture was asked for again.
	tries map[string]*ui.Signal[int]
}

// kept is the signal m has for key, made with first the first time.
func kept[T comparable](m *map[string]*ui.Signal[T], key string, first T) *ui.Signal[T] {
	if *m == nil {
		*m = make(map[string]*ui.Signal[T])
	}
	if (*m)[key] == nil {
		(*m)[key] = ui.NewSignal(first)
	}
	return (*m)[key]
}

// control is the value one control shows: what the person set, or what the
// program last gave, whichever came later.
type control[T comparable] struct {
	shown *ui.Signal[T]
	// given is the value the program last gave, seen tells it gave one.
	given T
	seen  bool
}

func (ctl *control[T]) adopt(v T, gives bool) {
	if gives && !(ctl.seen && ctl.given == v) {
		ctl.given, ctl.seen = v, true
		ctl.shown.Set(v)
	}
}

// valueOf is the value of control key, first until something sets it. It takes
// the program's, told by given, when that gives a new one; a control the
// program leaves alone keeps what the person set.
func valueOf[T comparable](st *State, key string, first T, given func() (T, bool)) *ui.Signal[T] {
	ctl, _ := st.controls[key].(*control[T])
	if ctl == nil {
		ctl = &control[T]{}
		if v, ok := given(); ok {
			first, ctl.given, ctl.seen = v, v, true
		}
		ctl.shown = ui.NewSignal(first).OwnedWrite()
		if st.controls == nil {
			st.controls = make(map[string]any)
		}
		st.controls[key] = ctl
	}
	live.Sync(func() { ctl.adopt(given()) })
	return ctl.shown
}

// pictureFile is a picture file loading or loaded.
type pictureFile struct {
	mu  sync.Mutex
	pic netimage.Picture
}

func (f *pictureFile) now() netimage.Picture {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pic
}

// file returns the picture file at src, which load brings from the first time
// it is asked for; came runs when it arrived.
func (st *State) file(src string, load func(string) (ui.ImageSource, error), came func()) *pictureFile {
	if f := st.files[src]; f != nil {
		return f
	}
	f := &pictureFile{}
	if st.files == nil {
		st.files = make(map[string]*pictureFile)
	}
	st.files[src] = f
	go func() {
		img, err := load(src)
		if err == nil && img == nil {
			err = errors.New("no picture")
		}
		f.mu.Lock()
		f.pic = netimage.Picture{Source: img, Err: err}
		f.mu.Unlock()
		came()
	}()
	return f
}

// retry forgets how loading the picture at src went, and has what shows it ask
// again.
func (st *State) retry(src string) {
	if kit.IsWebAddress(src) {
		netimage.Forget(src)
	} else {
		delete(st.files, src)
	}
	kept(&st.tries, src, 0).Update(func(n int) int { return n + 1 })
}
