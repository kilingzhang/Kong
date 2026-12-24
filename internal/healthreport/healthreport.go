// Package healthreport makes a phone report its own data to the user's own
// server while its app runs, so a bot can read the last report when the
// phone is not in front. It began with Health, which gives it its name; one
// scheduler now serves every kind in agentproto.PhoneReportKinds: each has
// its own interval and its own last-success time, kept on disk, so a relaunch
// can tell what is overdue and report it at once. It reads only where the
// user allowed it, and never asks for a permission itself.
//
// This file has the scheduler's state and life; scheduler.go has what is due
// on a trigger and how one report is made.
package healthreport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/deviceapps"
)

const (
	// backgroundLeast is how soon after an attempt another follows when the
	// user leaves the app. That window is short, and an overdue kind should
	// get its report out before iOS suspends the app.
	backgroundLeast = time.Minute
	// backgroundWait is how long the reports may take after the user leaves.
	backgroundWait = 20 * time.Second
	// sendWait is how long delivering one report may take.
	sendWait = 10 * time.Second
	// tickEvery is how often the scheduler looks what is due while the app
	// runs. Every kind's interval and spacing is a multiple of it.
	tickEvery = time.Minute
	// prevKey is the state of Health's report of the day before, which the
	// phone sends once when the day changes because that day is whole now.
	prevKey = agentproto.ReportHealth + "-prev"
)

// Service is the part of the device's apps the reporter uses.
type Service interface {
	Access() map[string]string
	Run(ctx context.Context, app, action, args string) (deviceapps.Answer, error)
	WatchHealth(woke func()) io.Closer
}

// Sender delivers a report to the user's own server.
type Sender func(ctx context.Context, report agentproto.BotPhoneReport) error

// State is what the scheduler keeps between launches: one entry per kind,
// and one for Health's report of the day before.
type State struct {
	Kinds map[string]KindState `json:"kinds"`
}

// KindState is what the scheduler knows of one kind. A time is in
// milliseconds since the epoch, 0 when there was none.
type KindState struct {
	LastSuccessMs int64  `json:"last_success_ms,omitempty"`
	LastAttemptMs int64  `json:"last_attempt_ms,omitempty"`
	Failure       string `json:"failure,omitempty"`
	// Day is the day the last success covered, and PrevDone the day before
	// that was reported at the last day change: Health only.
	Day      string `json:"day,omitempty"`
	PrevDone string `json:"prev_done,omitempty"`
}

// Store keeps the state on disk. Save writes it whole, so a relaunch never
// reads half of it.
type Store interface {
	Load() (State, error)
	Save(State) error
}

// FileStore keeps the state in one file, written whole each time.
type FileStore struct{ path string }

// NewFileStore keeps the scheduler's state at path, which must be in the
// app's own container.
func NewFileStore(path string) *FileStore { return &FileStore{path: path} }

func (s *FileStore) Load() (State, error) {
	var st State
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, fmt.Errorf("the phone report state at %s is not readable: %w", s.path, err)
	}
	return st, nil
}

func (s *FileStore) Save(st State) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := dirOf(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".phone-reports-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, s.path)
}

func dirOf(path string) string {
	if i := strings.LastIndexByte(path, os.PathSeparator); i > 0 {
		return path[:i]
	}
	return "."
}

// memoryStore keeps the state in memory only, for a device that has no place
// of its own.
type memoryStore struct {
	mu  sync.Mutex
	st  State
	err error
}

func (m *memoryStore) Load() (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st, m.err
}

func (m *memoryStore) Save(st State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.st = st
	return m.err
}

// Reporter reports the phone's data on its own.
type Reporter struct {
	service Service
	send    Sender
	store   Store
	device  func() string
	client  func() string
	now     func() time.Time
	logf    func(format string, args ...any)

	mu         sync.Mutex
	started    bool
	state      State
	running    map[string]bool
	statusSent map[string]string
	statusAt   map[string]int64
	watching   io.Closer
}

// New makes a reporter and reads the state it kept before. device and client
// say the phone's name and this launch's client ID; store may be nil, and now
// and logf may be nil.
func New(service Service, send Sender, store Store, device, client func() string, now func() time.Time, logf func(format string, args ...any)) *Reporter {
	if now == nil {
		now = time.Now
	}
	if logf == nil {
		logf = log.Printf
	}
	if store == nil {
		store = &memoryStore{}
	}
	st, err := store.Load()
	if err != nil {
		logf("phone report: the state it kept was not readable, so everything counts as overdue: %v", err)
	}
	if st.Kinds == nil {
		st.Kinds = map[string]KindState{}
	}
	return &Reporter{
		service:    service,
		send:       send,
		store:      store,
		device:     device,
		client:     client,
		now:        now,
		logf:       logf,
		state:      st,
		running:    map[string]bool{},
		statusSent: map[string]string{},
		statusAt:   map[string]int64{},
	}
}

// Start reports every kind that is overdue, and asks iOS to wake the app for
// new Health data. It does nothing twice.
func (r *Reporter) Start() {
	if r == nil || r.service == nil {
		return
	}
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return
	}
	r.started = true
	r.mu.Unlock()
	go r.watch()
	go r.loop()
	go r.reportDue("start")
}

// AppActive reports when the user comes back to the app.
func (r *Reporter) AppActive() {
	if r == nil {
		return
	}
	go r.reportDue("active")
}

// LinkUp reports when the connection to the user's computer is back, which is
// when a report that could not be delivered goes out.
func (r *Reporter) LinkUp() {
	if r == nil {
		return
	}
	go r.reportDue("link")
}

// AppBackground reports what is overdue in the short window iOS gives after
// the user leaves the app, and says how long that took.
func (r *Reporter) AppBackground() {
	if r == nil {
		return
	}
	start := r.now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), backgroundWait)
		defer cancel()
		select {
		case <-r.reportDue("background"):
		case <-ctx.Done():
		}
		r.logf("phone report: the app has been in the background for %s", r.now().Sub(start).Round(time.Millisecond))
	}()
}

// Close stops the watch for new Health data.
func (r *Reporter) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	closer := r.watching
	r.watching = nil
	r.mu.Unlock()
	if closer != nil {
		_ = closer.Close()
	}
}

func (r *Reporter) loop() {
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	for range ticker.C {
		r.reportDue("timer")
	}
}

func (r *Reporter) watch() {
	closer := r.service.WatchHealth(func() { r.woke() })
	r.mu.Lock()
	r.watching = closer
	r.mu.Unlock()
	r.logf("phone report: watching for new Health data")
}

func (r *Reporter) woke() {
	r.logf("phone report: iOS woke the app for new Health data")
	go r.reportDue("wake")
}
