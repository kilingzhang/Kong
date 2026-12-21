package answerview

import (
	"reflect"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// copiedTTL is how long a copy button says it copied.
const copiedTTL = 1800 * time.Millisecond

type tableSort struct {
	col int
	dir int // 0 = none, 1 = asc, 2 = desc
}

// State is what a block's components keep between frames that the block's
// program does not: the tab, sort, checks and chart point a person picked,
// what they typed before the program saw it, and loaded images. The card in
// the conversation and the full screen viewer share it, so both show the
// same. Keys are the components' identities in the tree.
type State struct {
	mu sync.Mutex

	sortByBlock  map[string]tableSort
	checkedByKey map[string]bool
	hoverIdx     map[string]int
	pickedIdx    map[string]int
	copiedKey    string
	copiedUntil  time.Time

	// controls hold the values of inputs, toggles, sliders and pickers,
	// with the value the program last gave each: when it gives another,
	// that one shows.
	controls map[string]*control

	images sync.Map // url → *imageEntry
	// md holds Markdown options derived from the conversation's, per look.
	md map[mdLook]*markdown.Options
}

// control is the value one control shows: what the person set, or what the
// program last gave, whichever came later. Its fields are what MyGo's
// controls edit in place, so they stay put between frames.
type control struct {
	text string
	num  float64
	on   bool
	idx  int
	// prop is the value the program last gave, seen tells it gave one.
	prop any
	seen bool
}

// adopt takes the program's value when it gives a new one, by apply; a
// control the program leaves alone keeps what the person set.
func (ctl *control) adopt(prop any, has bool, apply func(any)) {
	if !has || ctl.seen && reflect.DeepEqual(ctl.prop, prop) {
		return
	}
	ctl.prop, ctl.seen = prop, true
	apply(prop)
}

type imageEntry struct {
	once   sync.Once
	mu     sync.Mutex
	src    ui.ImageSource
	failed bool
}

func (s *State) tableSort(key string) tableSort {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortByBlock[key]
}

func (s *State) cycleTableSort(key string, col int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sortByBlock == nil {
		s.sortByBlock = make(map[string]tableSort)
	}
	cur := s.sortByBlock[key]
	switch {
	case cur.col != col || cur.dir == 0:
		s.sortByBlock[key] = tableSort{col: col, dir: 1}
	case cur.dir == 1:
		s.sortByBlock[key] = tableSort{col: col, dir: 2}
	default:
		s.sortByBlock[key] = tableSort{}
	}
}

func (s *State) isChecked(key string, defaultVal bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.checkedByKey[key]; ok {
		return v
	}
	return defaultVal
}

func (s *State) toggleChecked(key string, defaultVal bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checkedByKey == nil {
		s.checkedByKey = make(map[string]bool)
	}
	cur := defaultVal
	if v, ok := s.checkedByKey[key]; ok {
		cur = v
	}
	s.checkedByKey[key] = !cur
	return !cur
}

// setHoverIdx records the chart point under the mouse, per drawn chart.
func (s *State) setHoverIdx(key string, idx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hoverIdx == nil {
		s.hoverIdx = make(map[string]int)
	}
	s.hoverIdx[key] = idx
}

func (s *State) getHoverIdx(key string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.hoverIdx[key]
	return v, ok && v >= 0
}

// pickIdx records the chart point a finger tapped, which stays inspected
// until another tap: touch has no hover. Tapping the same point again lets
// it go.
func (s *State) pickIdx(key string, idx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pickedIdx == nil {
		s.pickedIdx = make(map[string]int)
	}
	if cur, ok := s.pickedIdx[key]; ok && cur == idx {
		delete(s.pickedIdx, key)
		return
	}
	s.pickedIdx[key] = idx
}

func (s *State) pickedIndex(key string) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.pickedIdx[key]
	return v, ok
}

func (s *State) markCopied(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.copiedKey = key
	s.copiedUntil = now.Add(copiedTTL)
}

func (s *State) isCopied(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copiedKey == key && now.Before(s.copiedUntil)
}

// control returns control key, made with init the first time.
func (s *State) control(key string, init func(*control)) *control {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.controls == nil {
		s.controls = make(map[string]*control)
	}
	ctl := s.controls[key]
	if ctl == nil {
		ctl = &control{}
		if init != nil {
			init(ctl)
		}
		s.controls[key] = ctl
	}
	return ctl
}

// image returns the image at url once loaded, starting to load it with load
// on first ask; invalidate runs when it arrives.
func (s *State) image(url string, load func(string) (ui.ImageSource, error), invalidate func()) (ui.ImageSource, bool) {
	v, _ := s.images.LoadOrStore(url, &imageEntry{})
	e := v.(*imageEntry)
	e.once.Do(func() {
		go func() {
			src, err := load(url)
			e.mu.Lock()
			e.src, e.failed = src, err != nil || src == nil
			e.mu.Unlock()
			invalidate()
		}()
	})
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.src, e.failed
}
