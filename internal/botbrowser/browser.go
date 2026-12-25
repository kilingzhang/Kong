//go:build !ios && !android

// Package botbrowser works in the browser this computer has. With Keel, the
// user's own browser, bots get Spaces of their own in it and use the sign-ins
// of the user. Without it Kong starts the Chrome, Edge or Brave it finds, or a
// Chrome it downloads, without a window and with a profile all bots share.
// Each chat has a screen of its own, so bots work side by side and never touch
// the user's pointer or tabs.
//
// The package drives pages and shows them. What a bot may do there, and what
// the user is asked, is agentsvc's.
package botbrowser

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// The size of a bot's screen.
const (
	ScreenWidth  = 1280
	ScreenHeight = 800
)

const (
	// idleQuit is how long the browser stays without anyone using it.
	idleQuit = 20 * time.Minute
	// saveEvery is how often the browser saves what it would forget, so a
	// crash does not sign the user out.
	saveEvery = 5 * time.Minute
)

// Options says where the browser lives and how it runs.
type Options struct {
	ToolDir    string        // the Chrome Kong downloaded
	ProfileDir string        // what Kong keeps for the browser, such as sign-ins
	FilesDir   string        // where downloads go
	Client     *http.Client  // for the download
	Language   func() string // the user's language, such as "en" or "zh-Hans"
	// Keel is the user's own browser, when bots may use it.
	Keel *Keel
	// Name is what the user sees a screen called in Keel.
	Name func(screenID string) string
	// Changed runs when what a screen shows or who has it changed.
	Changed func(screenID string)
	// Returned runs when the user gave a screen back in the browser itself.
	Returned func(screenID string)
	// Ended runs when the user ended a screen's work in the browser itself.
	Ended func(screenID string)
	// Exe is the browser to start instead of an installed one, with Args, for tests.
	Exe  string
	Args []string
}

// Browser is the one browser of this computer. It starts when a bot needs it
// and ends when nobody has used it for a while.
type Browser struct {
	opts    Options
	install Installer

	mu       sync.Mutex
	starting sync.Mutex
	run      *process
	window   *window // open instead of run
	screens  map[string]*Screen
	closed   bool
	used     time.Time
	glances  int // pages being read by Glance
}

// process is one run of the browser.
type process struct {
	b         *Browser
	link      link
	downloads string // where files arrive before they get their name
	glance    bool   // runs only for Glance; guarded by Browser.starting

	mu   sync.Mutex
	tabs map[string]*tab // by session
	// waiting are the screens that opened a tab whose session is not here yet, by target.
	waiting map[string]*Screen
	loose   map[string]*tab // tabs nobody claimed yet, by target
}

// New prepares the browser without starting it.
func New(opts Options) *Browser {
	if opts.Client == nil {
		opts.Client = http.DefaultClient
	}
	return &Browser{opts: opts, install: Installer{Dir: opts.ToolDir, Client: opts.Client}, screens: map[string]*Screen{}}
}

// Status is what the settings show.
type Status struct {
	Name    string // of the browser, empty without one
	Shared  bool   // bots use the user's own sign-ins
	Running bool
	Bytes   int64 // of the profile for bots
}

// downloaded is the name of the Chrome Kong gets itself.
const downloaded = "Chrome for Testing"

// choose picks the browser of this computer: Keel, or one to start. The one
// Kong downloaded stays once it is there, because it has the bots' sign-ins.
func (b *Browser) choose() (with installed, shared, ok bool) {
	switch {
	case b.opts.Exe != "":
		return installed{name: "Google Chrome", dir: "chrome", exe: b.opts.Exe}, false, true
	case b.opts.Keel != nil && b.opts.Keel.Installed():
		return installed{name: "Keel"}, true, true
	}
	if _, exe := b.install.Installed(); exe != "" {
		return installed{name: downloaded, dir: "downloaded", exe: exe}, false, true
	}
	with, ok = findInstalled()
	return with, false, ok
}

// Installed reports whether this computer has a browser for bots.
func (b *Browser) Installed() bool {
	_, _, ok := b.choose()
	return ok
}

// Install downloads a Chrome. progress hears of the download.
func (b *Browser) Install(ctx context.Context, progress func(done, total int64)) error {
	_, _, err := b.install.Ensure(ctx, progress)
	return err
}

// Update gets a newer Chrome when bots use the one Kong downloaded. Every
// other browser updates itself.
func (b *Browser) Update(ctx context.Context) error {
	if with, _, _ := b.choose(); with.name != downloaded {
		return nil
	}
	return b.install.Update(ctx)
}

// ScreenIDs lists the chats that have a screen.
func (b *Browser) ScreenIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.screens))
}

// Name is what the browser bots use is called, empty without one.
func (b *Browser) Name() string {
	with, _, _ := b.choose()
	return with.name
}

// Status says which browser bots use and how much it keeps for them.
func (b *Browser) Status() Status {
	with, shared, _ := b.choose()
	st := Status{Name: with.name, Shared: shared}
	b.mu.Lock()
	st.Running = b.run != nil || b.window != nil
	b.mu.Unlock()
	if shared {
		return st
	}
	_ = filepath.WalkDir(b.opts.ProfileDir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				st.Bytes += info.Size()
			}
		}
		return nil
	})
	return st
}

// Screen returns the screen of a chat. It makes one that has no page yet.
func (b *Browser) Screen(id string) *Screen {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.screens[id]
	if s == nil {
		s = &Screen{b: b, id: id, refs: map[string]nodeRef{}, names: map[nodeRef]string{}}
		b.screens[id] = s
	}
	return s
}

// Find returns the screen of a chat when it has one.
func (b *Browser) Find(id string) (*Screen, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.screens[id]
	return s, s != nil
}

func (b *Browser) changed(id string) {
	if b.opts.Changed != nil && id != "" {
		b.opts.Changed(id)
	}
}

func (b *Browser) touch() {
	b.mu.Lock()
	b.used = time.Now()
	b.mu.Unlock()
}

// running returns the browser, starting it when it does not run. glance says
// that it is needed for a moment only.
func (b *Browser) running(ctx context.Context, glance bool) (*process, error) {
	b.starting.Lock()
	defer b.starting.Unlock()
	b.mu.Lock()
	p, w, closed := b.run, b.window, b.closed
	if !glance {
		b.used = time.Now()
	}
	b.mu.Unlock()
	switch {
	case closed:
		return nil, errGone
	case w != nil:
		return nil, errWindow
	case p != nil:
		p.glance = p.glance && glance
		return p, nil
	}
	with, shared, ok := b.choose()
	if !ok {
		if err := b.Install(ctx, nil); err != nil {
			return nil, fmt.Errorf("the browser could not be installed: %w", err)
		}
		with, shared, _ = b.choose()
	}
	p = &process{b: b, glance: glance, tabs: map[string]*tab{}, waiting: map[string]*Screen{}, loose: map[string]*tab{}}
	var err error
	if shared {
		err = b.startKeel(ctx, p, !glance)
	} else {
		err = b.startChrome(ctx, p, with)
	}
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		p.link.kill()
		return nil, errGone
	}
	b.run = p
	b.mu.Unlock()
	go b.look(p)
	return p, nil
}

// ended forgets a run of the browser. Screens keep their address and open it
// again when a bot comes back.
func (b *Browser) ended(p *process) {
	b.mu.Lock()
	if b.run == p {
		b.run = nil
	}
	screens := slices.Collect(maps.Values(b.screens))
	b.mu.Unlock()
	for _, s := range screens {
		if s.drop(p) {
			b.changed(s.id)
		}
	}
}

// look saves the browser's state now and then, and ends one nobody uses.
func (b *Browser) look(p *process) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	saved := time.Now()
	for {
		select {
		case <-p.link.closed():
			return
		case <-tick.C:
		}
		b.mu.Lock()
		idle := b.glances == 0 && time.Since(b.used) > idleQuit
		for _, s := range b.screens {
			idle = idle && !s.watched() && !s.isAway()
		}
		b.mu.Unlock()
		if idle {
			b.quit(p)
			return
		}
		if time.Since(saved) > saveEvery {
			saved = time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			p.link.save(ctx)
			cancel()
		}
	}
}

// quit ends what Kong has in the browser.
func (b *Browser) quit(p *process) {
	b.starting.Lock()
	defer b.starting.Unlock()
	b.quitLocked(p)
}

// quitLocked is quit for a caller that holds starting.
func (b *Browser) quitLocked(p *process) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.link.save(ctx)
	// First, so that screens keep their address rather than see their tabs close.
	b.ended(p)
	p.link.finish(ctx)
	p.link.kill()
}

// Stop closes the browser for now. A bot that needs it starts it again.
func (b *Browser) Stop() {
	b.closeWindow(nil)
	b.mu.Lock()
	p := b.run
	b.mu.Unlock()
	if p != nil {
		b.quit(p)
	}
}

// Close ends the browser for good.
func (b *Browser) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.Stop()
}

// Reset signs the bots' browser out of everything and forgets its history. It
// never touches the user's own browser.
func (b *Browser) Reset() error {
	if _, shared, _ := b.choose(); shared {
		return errors.New("bots use the user's own browser here, which Kong does not sign out")
	}
	b.Stop()
	b.starting.Lock()
	defer b.starting.Unlock()
	b.mu.Lock()
	ids := slices.Collect(maps.Keys(b.screens))
	b.screens = map[string]*Screen{}
	b.mu.Unlock()
	err := os.RemoveAll(b.opts.ProfileDir)
	for _, id := range ids {
		b.changed(id)
	}
	return err
}
