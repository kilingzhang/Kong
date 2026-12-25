//go:build !ios && !android

package screenwatch

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// mac is a make-believe Mac.
type mac struct {
	front   Front
	shade   byte
	words   string
	refuse  bool
	fails   bool
	looks   int // at the small picture
	saved   int
	read    int
	watcher *Watcher
	at      time.Time
	spans   []agentproto.ActivitySpan
}

func (m *mac) Front(_ context.Context, words bool) (Front, error) {
	f := m.front
	if !words {
		f.Title, f.URL = "", ""
	}
	return f, nil
}

func (m *mac) Small(context.Context) ([]byte, error) {
	m.looks++
	if m.fails {
		return nil, errors.New("no picture")
	}
	return bytes.Repeat([]byte{m.shade}, 160*90), nil
}

func (m *mac) Picture(_ context.Context, path string, _ int, _ float64) error {
	m.saved++
	return os.WriteFile(path, []byte("picture"), 0o600)
}

func (m *mac) Read(context.Context, string, []string) (string, error) {
	m.read++
	return m.words, nil
}

func newMac(t *testing.T, set agentproto.ActivitySettings) *mac {
	m := &mac{at: time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local), front: Front{App: "Notes", BundleID: "com.apple.Notes", Title: "Plan"}, words: "Ship on Friday"}
	set.On = true
	m.watcher = &Watcher{Dir: t.TempDir(), Open: func() (Service, error) { return m, nil }, Allowed: func() bool { return !m.refuse }, now: func() time.Time { return m.at }}
	m.watcher.OnSpan = func(s agentproto.ActivitySpan) { m.spans = append(m.spans, s) }
	m.watcher.Set(set)
	return m
}

// goOn lets time pass as Run does.
func (m *mac) goOn(d time.Duration) {
	for end := m.at.Add(d); m.at.Before(end); {
		m.at = m.at.Add(max(m.watcher.step(context.Background()), time.Second))
	}
}

func TestSpan(t *testing.T) {
	m := newMac(t, agentproto.ActivitySettings{HideWords: []string{"friday"}})
	m.goOn(4 * time.Second)
	if m.saved != 1 || m.read != 1 {
		t.Fatalf("the first look saved %d and read %d pictures", m.saved, m.read)
	}
	m.goOn(time.Minute)
	if m.saved != 1 {
		t.Fatalf("a still screen was saved %d times", m.saved)
	}
	if m.looks > 7 {
		t.Errorf("a still screen was looked at %d times in a minute", m.looks)
	}
	// A click right after a picture waits for its turn instead of being lost.
	m.shade, m.front.Clicks = 200, 3
	m.goOn(12 * time.Second)
	if m.saved != 2 {
		t.Fatalf("%d pictures after a click", m.saved)
	}
	m.front = Front{App: "Safari", BundleID: "com.apple.Safari", Title: "Docs", URL: "https://example.com/docs", Clicks: 3, Keys: 9}
	m.shade = 90
	m.goOn(20 * time.Second)
	m.front.Idle = 40
	m.goOn(6 * time.Second)
	if len(m.spans) != 1 {
		t.Fatalf("%d spans", len(m.spans))
	}
	s := m.spans[0]
	if len(s.Apps) != 2 || s.Apps[0].Ms < 60_000 || s.Apps[1].Ms < 14_000 || s.Clicks != 3 || s.Keys != 9 || s.Pictures != 3 {
		t.Errorf("span %+v", s)
	}
	if len(s.Visits) != 1 || s.Visits[0].URL != "https://example.com/docs" || len(s.Titles) != 2 {
		t.Errorf("titles %+v, visits %+v", s.Titles, s.Visits)
	}
	if len(s.Words) != 1 || s.Words[0].Text != "Ship on [REDACTED:CUSTOM]" {
		t.Errorf("words %+v", s.Words)
	}
	if _, apps := m.watcher.State(); len(apps) != 2 || apps[0].Name != "Safari" {
		t.Errorf("apps %+v", apps)
	}
	if count, size := Usage(m.watcher.Dir); count != 3 || size == 0 {
		t.Errorf("%d pictures, %d bytes", count, size)
	}
	if _, open := m.watcher.Now(); open {
		t.Error("the span is still under way")
	}
}

func TestHiddenAppsLeaveNothing(t *testing.T) {
	m := newMac(t, agentproto.ActivitySettings{HiddenApps: SecretApps})
	m.front = Front{App: "Passwords", BundleID: "com.apple.Passwords", Title: "My bank", URL: "https://bank.example"}
	m.goOn(time.Minute)
	m.front = Front{Locked: true}
	m.goOn(6 * time.Second)
	if m.looks+m.saved+m.read != 0 {
		t.Errorf("a hidden app was looked at: %d, %d, %d", m.looks, m.saved, m.read)
	}
	if len(m.spans) != 1 || len(m.spans[0].Titles)+len(m.spans[0].Visits)+len(m.spans[0].Words)+len(m.spans[0].Apps) != 0 {
		t.Errorf("spans %+v", m.spans)
	}
}

func TestStatus(t *testing.T) {
	m := newMac(t, agentproto.ActivitySettings{})
	status := func() string { s, _ := m.watcher.State(); return s }
	m.refuse = true
	m.goOn(time.Second)
	if status() != agentproto.ActivityNeedsAccess || m.looks != 0 {
		t.Errorf("without access: %s", status())
	}
	m.refuse = false
	m.goOn(time.Second)
	if status() != agentproto.ActivityOK {
		t.Errorf("with access: %s", status())
	}
	m.watcher.Set(agentproto.ActivitySettings{})
	m.watcher.step(context.Background())
	if status() != agentproto.ActivityOff || len(m.spans) != 1 {
		t.Errorf("turned off: %s, %d spans", status(), len(m.spans))
	}
}

func TestFailuresRest(t *testing.T) {
	m := newMac(t, agentproto.ActivitySettings{})
	m.fails = true
	m.goOn(10 * time.Minute)
	if m.looks > 9 {
		t.Errorf("%d tries in ten minutes", m.looks)
	}
	m.front.Slow, m.fails = true, false
	m.goOn(10 * time.Minute)
	saved := m.saved
	m.shade = 200 // changes by itself, which a Mac that saves power ignores
	m.goOn(10 * time.Minute)
	if m.saved != saved {
		t.Error("a Mac that saves power took a picture nobody asked for")
	}
}

func TestUnfinishedSpanIsHandedOver(t *testing.T) {
	m := newMac(t, agentproto.ActivitySettings{})
	m.goOn(4 * time.Second)
	next := &Watcher{Dir: m.watcher.Dir, Open: m.watcher.Open, now: m.watcher.now}
	var got []agentproto.ActivitySpan
	next.OnSpan = func(s agentproto.ActivitySpan) { got = append(got, s) }
	ctx, stop := context.WithCancel(context.Background())
	stop()
	next.Run(ctx)
	if len(got) != 1 || len(got[0].Words) != 1 {
		t.Fatalf("after a restart: %+v", got)
	}
	if err := m.watcher.Forget(); err != nil {
		t.Fatal(err)
	}
	m.watcher.Set(agentproto.ActivitySettings{})
	m.watcher.step(context.Background())
	if len(m.spans) != 0 {
		t.Error("a forgotten span was handed over")
	}
}

func TestHide(t *testing.T) {
	h := newHider([]string{"acme(", `proj-\d+`, " "})
	in := "ACME( and proj-42, card 4111 1111 1111 1111, order 1234 5678 9012 3456, key ghp_abcdefghijklmnopqrstuvwx, meet 2026-12-25"
	out := h.hide(in)
	for _, gone := range []string{"ACME", "proj-42", "4111", "ghp_"} {
		if strings.Contains(out, gone) {
			t.Errorf("%q is still in %q", gone, out)
		}
	}
	for _, stays := range []string{"1234 5678 9012 3456", "2026-12-25"} {
		if !strings.Contains(out, stays) {
			t.Errorf("%q went from %q", stays, out)
		}
	}
}

func TestPicturesShrinkAndGo(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.Local)
	put := func(age time.Duration) string {
		path := picturePath(dir, now.Add(-age))
		img := image.NewRGBA(image.Rect(0, 0, 2560, 1440))
		for i := range img.Pix {
			img.Pix[i] = byte(i * i >> 7)
		}
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, nil); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(path[:strings.LastIndexByte(path, '/')], 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	paths := []string{put(time.Hour), put(2 * day), put(8 * day), put(31 * day)}
	tidyPictures(dir, now, 1<<30)
	var widths []int
	for _, p := range paths {
		raw, _ := os.ReadFile(p)
		size, _ := jpeg.DecodeConfig(bytes.NewReader(raw))
		widths = append(widths, size.Width)
	}
	if !slices.Equal(widths, []int{2560, 1280, 640, 0}) {
		t.Errorf("widths %v", widths)
	}
	tidyPictures(dir, now, 1)
	if n, _ := Usage(dir); n != 0 {
		t.Errorf("%d pictures over the limit", n)
	}
	if days, _ := os.ReadDir(dir + "/" + picturesDir); len(days) != 0 {
		t.Errorf("%d empty days", len(days))
	}
}
