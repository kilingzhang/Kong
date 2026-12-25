//go:build !ios && !android

package screenwatch

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

const (
	lookEvery   = 2 * time.Second
	restEvery   = 5 * time.Second // while the user is away, or macOS keeps the screen
	callTimeout = 10 * time.Second
	readTimeout = 2 * time.Minute // the first one loads what macOS reads with
	tidyEvery   = 30 * time.Minute
	// giveUpMost is the longest rest after pictures that failed.
	giveUpMost = 5 * time.Minute

	// What a span keeps. Longer ones end and another begins, so that none gets
	// too big to send.
	maxEvents    = 400
	maxLines     = 400
	maxWords     = 200
	maxWordBytes = 300 << 10
	MaxSpan      = 3 * time.Hour
	maxApps      = 60

	spanFile = "span.json"
)

// Languages are the ones read on the screen.
var Languages = []string{"en-US", "zh-Hans", "zh-Hant", "ja-JP"}

// SecretApps keep passwords. They are hidden unless the user says otherwise.
var SecretApps = []string{
	"com.apple.keychainaccess", "com.apple.Passwords", "com.1password.1password", "com.agilebits.onepassword7",
	"com.bitwarden.desktop", "com.lastpass.LastPass", "com.dashlane.dashlanephonefinal",
}

// DefaultMaxGB is how much room the pictures may take unless the user says
// otherwise.
const DefaultMaxGB = 10

// Watcher follows the screen of this Mac while it is on.
type Watcher struct {
	Dir string // for the pictures and the span under way
	// Open makes the native part. It is replaced in tests.
	Open func() (Service, error)
	// Allowed says whether macOS lets Kong see the screen.
	Allowed func() bool
	// OnSpan is called with each span that ended.
	OnSpan func(agentproto.ActivitySpan)
	// OnChange is called when the status or the apps changed.
	OnChange func()

	mu     sync.Mutex
	set    agentproto.ActivitySettings
	hide   hider
	status string
	apps   []agentproto.ActivityApp
	wake   chan struct{}
	eyes   Service
	forget bool             // drop the span under way
	now    func() time.Time // replaced in tests

	// The rest belongs to the goroutine of Run.
	span      *agentproto.ActivitySpan
	saved     bool // span is on the disk as it is
	front     Front
	frontAt   time.Time
	typing    bool
	small     []byte
	pictured  time.Time // the last try
	wordsAt   time.Time
	unread    int    // pictures since one was read
	due       string // the reason for a picture that had to wait
	failures  int
	failUntil time.Time
	tidied    time.Time
}

// Set changes what the watcher does.
func (w *Watcher) Set(set agentproto.ActivitySettings) {
	w.mu.Lock()
	w.set, w.hide = set, newHider(set.HideWords)
	if w.wake == nil {
		w.wake = make(chan struct{}, 1)
	}
	wake := w.wake
	w.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// SetApps tells it which apps were in front before Kong started.
func (w *Watcher) SetApps(apps []agentproto.ActivityApp) {
	w.mu.Lock()
	w.apps = slices.Clone(apps)
	w.mu.Unlock()
}

// State is how the watching goes, and which apps were in front lately.
func (w *Watcher) State() (string, []agentproto.ActivityApp) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return cmp.Or(w.status, agentproto.ActivityOff), slices.Clone(w.apps)
}

// Now is the span under way.
func (w *Watcher) Now() (agentproto.ActivitySpan, bool) {
	raw, err := os.ReadFile(filepath.Join(w.Dir, spanFile))
	var span agentproto.ActivitySpan
	if err != nil || json.Unmarshal(raw, &span) != nil {
		return span, false
	}
	return span, true
}

func (w *Watcher) open() (Service, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.eyes == nil {
		open := w.Open
		if open == nil {
			open = NewService
		}
		eyes, err := open()
		if err != nil {
			return nil, err
		}
		w.eyes = eyes
	}
	return w.eyes, nil
}

func (w *Watcher) setStatus(status string) {
	w.mu.Lock()
	changed := cmp.Or(w.status, agentproto.ActivityOff) != status
	w.status = status
	w.mu.Unlock()
	if changed && w.OnChange != nil {
		w.OnChange()
	}
}

func (w *Watcher) time() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

// Run watches until ctx ends. A span that Kong could not finish before it
// stopped is finished first.
func (w *Watcher) Run(ctx context.Context) {
	w.Set(w.Settings())
	if span, ok := w.Now(); ok {
		w.span = &span
		w.end()
	}
	for {
		next := w.step(ctx)
		var timer <-chan time.Time
		if next > 0 {
			timer = time.After(next)
		}
		select {
		case <-ctx.Done():
			w.save()
			return
		case <-w.wake:
		case <-timer:
		}
	}
}

// Settings is what it was last told to do.
func (w *Watcher) Settings() agentproto.ActivitySettings {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.set
}

// step looks once and returns when to look again, 0 for not before something
// changes.
func (w *Watcher) step(ctx context.Context) time.Duration {
	set := w.Settings()
	w.mu.Lock()
	if w.forget {
		w.forget, w.span = false, nil
	}
	w.mu.Unlock()
	if w.Open == nil && runtime.GOOS != "darwin" {
		w.setStatus(agentproto.ActivityUnsupported)
		return 0
	}
	if !set.On {
		w.end()
		w.setStatus(agentproto.ActivityOff)
		return 0
	}
	eyes, err := w.open()
	if err != nil {
		w.setStatus(agentproto.ActivityUnsupported)
		return 0
	}
	if !w.Allowed() {
		w.end()
		w.setStatus(agentproto.ActivityNeedsAccess)
		return restEvery
	}
	w.setStatus(agentproto.ActivityOK)
	if now := w.time(); now.Sub(w.tidied) >= tidyEvery {
		w.tidied = now
		tidyPictures(w.Dir, now, int64(cmp.Or(set.MaxGB, DefaultMaxGB))<<30)
	}
	return w.look(ctx, eyes, set)
}

// look takes in what is in front, and saves a picture when there is a reason.
func (w *Watcher) look(ctx context.Context, eyes Service, set agentproto.ActivitySettings) time.Duration {
	now := w.time()
	short, cancel := context.WithTimeout(ctx, callTimeout)
	front, err := eyes.Front(short, false)
	cancel()
	if err != nil {
		return restEvery
	}
	before := w.front
	w.front = front
	since := now.Sub(w.frontAt)
	w.frontAt = now
	if front.Locked || time.Duration(front.Idle*float64(time.Second)) >= idleAfter {
		w.end()
		return restEvery
	}
	if w.span != nil && (now.UnixMilli()-w.span.StartMs > MaxSpan.Milliseconds() || since > 2*idleAfter) {
		w.end() // it got long, or the Mac slept
	}
	fresh := w.span == nil
	if fresh {
		w.span = &agentproto.ActivitySpan{ID: newSpanID(), StartMs: now.UnixMilli()}
		w.typing, w.small, w.wordsAt, w.unread, w.due = false, nil, time.Time{}, wordsEvery*wordsRest, ""
	}
	w.span.EndMs, w.saved = now.UnixMilli(), false
	came := fresh || front.BundleID != before.BundleID
	name := cmp.Or(front.App, front.BundleID)
	if slices.ContainsFunc(set.HiddenApps, func(id string) bool { return strings.EqualFold(id, front.BundleID) }) {
		if came {
			w.event(now, name, "hidden")
		}
		w.typing, w.small, w.due = false, nil, ""
		return lookEvery
	}
	reason := w.follow(now, before, front, came)
	if !came {
		w.countApp(front, since)
	} else {
		w.countApp(front, 0)
		w.meetApp(front)
		w.small = nil
	}
	if came || now.Sub(w.wordsAt) >= wordsGap {
		w.readFront(ctx, eyes, now)
	}
	w.picture(ctx, eyes, now, reason)
	return lookEvery
}

// Why a picture is due. The empty reason is none of these: the clock's.
const (
	becauseFocus = "focus"
	becauseClick = "click"
	becausePause = "pause" // the user stopped typing
)

// follow notes what the user did since the last look and says whether it is a
// reason for a picture.
func (w *Watcher) follow(now time.Time, before, front Front, came bool) (reason string) {
	name := cmp.Or(front.App, front.BundleID)
	if came {
		w.event(now, name, "focus")
		reason = becauseFocus
	}
	if before.BundleID == "" {
		return reason // what was counted before this look is not from here
	}
	clicks, keys := max(front.Clicks-before.Clicks, 0), max(front.Keys-before.Keys, 0)
	w.span.Clicks += clicks
	w.span.Keys += keys
	if clicks > 0 {
		w.event(now, name, "click")
		reason = cmp.Or(reason, becauseClick)
	}
	if keys > 0 {
		w.event(now, name, "key")
		w.typing = true
	} else if w.typing {
		w.typing = false
		reason = cmp.Or(reason, becausePause)
	}
	return reason
}

func (w *Watcher) event(now time.Time, app, kind string) {
	if len(w.span.Events) < maxEvents {
		w.span.Events = append(w.span.Events, agentproto.ActivityLine{AtMs: now.UnixMilli(), App: app, Text: kind})
	}
}

func (w *Watcher) countApp(front Front, since time.Duration) {
	i := slices.IndexFunc(w.span.Apps, func(a agentproto.ActivityApp) bool { return a.ID == front.BundleID })
	if i < 0 {
		i = len(w.span.Apps)
		w.span.Apps = append(w.span.Apps, agentproto.ActivityApp{ID: front.BundleID, Name: cmp.Or(front.App, front.BundleID)})
	}
	w.span.Apps[i].Ms += since.Milliseconds()
}

// meetApp puts an app first among those Settings lists.
func (w *Watcher) meetApp(front Front) {
	if front.BundleID == "" {
		return
	}
	w.mu.Lock()
	i := slices.IndexFunc(w.apps, func(a agentproto.ActivityApp) bool { return a.ID == front.BundleID })
	if i >= 0 {
		w.apps = slices.Delete(w.apps, i, i+1)
	}
	w.apps = slices.Insert(w.apps, 0, agentproto.ActivityApp{ID: front.BundleID, Name: cmp.Or(front.App, front.BundleID)})
	w.apps = w.apps[:min(len(w.apps), maxApps)]
	w.mu.Unlock()
	if i < 0 && w.OnChange != nil {
		w.OnChange()
	}
}

// readFront notes the title of the window and the address of the page.
func (w *Watcher) readFront(ctx context.Context, eyes Service, now time.Time) {
	w.wordsAt = now
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	front, err := eyes.Front(ctx, true)
	if err != nil || front.BundleID != w.front.BundleID {
		return
	}
	w.mu.Lock()
	hide := w.hide
	w.mu.Unlock()
	app := cmp.Or(front.App, front.BundleID)
	title := hide.hide(strings.TrimSpace(front.Title))
	if n := len(w.span.Titles); title != "" && n < maxLines && (n == 0 || w.span.Titles[n-1].Text != title || w.span.Titles[n-1].App != app) {
		w.span.Titles = append(w.span.Titles, agentproto.ActivityLine{AtMs: now.UnixMilli(), App: app, Text: title})
	}
	url := hide.hide(front.URL)
	if n := len(w.span.Visits); url != "" && n < maxLines && (n == 0 || w.span.Visits[n-1].URL != url) {
		w.span.Visits = append(w.span.Visits, agentproto.ActivityLine{AtMs: now.UnixMilli(), App: app, Text: title, URL: url})
	}
}

// picture saves the screen when there is a reason and it changed, and reads
// every third one.
func (w *Watcher) picture(ctx context.Context, eyes Service, now time.Time, reason string) {
	w.due = cmp.Or(w.due, reason)
	since := now.Sub(w.pictured)
	if now.Before(w.failUntil) || since < pictureGap {
		return // the reason stays until then
	}
	p := paceFor(w.front.Battery, w.front.Slow)
	if w.due == "" && (!p.timed || since < visualCheck*time.Duration(p.visual)) {
		return
	}
	w.pictured, w.due = now, ""
	short, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	small, err := eyes.Small(short)
	if err != nil {
		w.failed(now)
		return
	}
	if samePicture(w.small, small) {
		return
	}
	path := picturePath(w.Dir, now)
	err = os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = eyes.Picture(short, path, pictureEdge, jpegQuality)
	}
	if err != nil {
		w.failed(now)
		return
	}
	_ = os.Chmod(path, 0o600)
	w.small, w.failures = small, 0
	w.span.Pictures++
	if w.unread++; w.unread < wordsEvery*p.words {
		return
	}
	w.unread = 0
	w.readPicture(ctx, eyes, now, path)
}

func (w *Watcher) failed(now time.Time) {
	w.failures++
	w.failUntil = now.Add(min(pictureGap<<min(w.failures-1, 10), giveUpMost))
}

func (w *Watcher) readPicture(ctx context.Context, eyes Service, now time.Time, path string) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	text, err := eyes.Read(ctx, path, Languages)
	w.frontAt = w.time() // it was no sleep, however long it took
	if err != nil {
		return
	}
	w.mu.Lock()
	text = strings.TrimSpace(w.hide.hide(text))
	w.mu.Unlock()
	size := len(text)
	for _, line := range w.span.Words {
		size += len(line.Text)
	}
	if text == "" || len(w.span.Words) >= maxWords || size > maxWordBytes {
		return
	}
	w.span.Words = append(w.span.Words, agentproto.ActivityLine{AtMs: now.UnixMilli(), App: cmp.Or(w.front.App, w.front.BundleID), Text: text})
	w.save()
}

// save keeps the span under way on the disk, in case Kong stops.
func (w *Watcher) save() {
	if w.span == nil || w.saved {
		return
	}
	raw, err := json.Marshal(w.span)
	if err == nil {
		err = errors.Join(os.MkdirAll(w.Dir, 0o700), os.WriteFile(filepath.Join(w.Dir, spanFile), raw, 0o600))
	}
	w.saved = err == nil
}

// end hands the span over.
func (w *Watcher) end() {
	span := w.span
	if span == nil {
		return
	}
	w.span, w.small = nil, nil
	if w.OnSpan != nil {
		w.OnSpan(*span)
	}
	_ = os.Remove(filepath.Join(w.Dir, spanFile))
}

func newSpanID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "act_" + hex.EncodeToString(b[:])
}
