package outbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeOutboxHost struct {
	stateDir        string
	offline         bool
	activeGatewayID string
	restoredPrompt  string
	invalidations   int
	dispatchCalls   int
	delivered       map[string]bool
}

func (h *fakeOutboxHost) IsDesktopPlatform() bool     { return false }
func (h *fakeOutboxHost) RuntimeReady() bool          { return false }
func (h *fakeOutboxHost) AgentStateDir() string       { return h.stateDir }
func (h *fakeOutboxHost) ActiveGatewayHostID() string { return h.activeGatewayID }
func (h *fakeOutboxHost) MatchesGatewayHostID(saved string) bool {
	saved = strings.TrimSpace(saved)
	if saved == "" || strings.TrimSpace(h.activeGatewayID) == "" {
		return true
	}
	return strings.EqualFold(saved, h.activeGatewayID)
}
func (h *fakeOutboxHost) HasControlBackendFor(string) bool { return !h.offline }
func (h *fakeOutboxHost) BumpSessionContentSeq(string)     {}
func (h *fakeOutboxHost) InvalidateAllWindows()            { h.invalidations++ }
func (h *fakeOutboxHost) DispatchEntry(_ Entry, onResult func(error)) {
	h.dispatchCalls++
	if onResult != nil {
		onResult(nil)
	}
}
func (h *fakeOutboxHost) DeliveredClientMessage(_ string, clientMessageID string) bool {
	return h.delivered[clientMessageID]
}
func (h *fakeOutboxHost) TranslationEnabledFor(string, string) bool { return false }
func (h *fakeOutboxHost) IsTranslationError(error) bool             { return false }
func (h *fakeOutboxHost) FormatError(err error) string              { return err.Error() }
func (h *fakeOutboxHost) ContentFontSize() float32                  { return 14 }
func (h *fakeOutboxHost) ProseLineHeight() float32                  { return 1.4 }
func (h *fakeOutboxHost) MotionDisabled(*ui.Context) bool           { return true }
func (h *fakeOutboxHost) TouchControlSize(_ *ui.Context, m float32) float32 {
	return m
}
func (h *fakeOutboxHost) TouchHapticLight(*ui.Context)     {}
func (h *fakeOutboxHost) TouchHapticSelection(*ui.Context) {}
func (h *fakeOutboxHost) IsAudioPath(string) bool          { return false }
func (h *fakeOutboxHost) FileIcon(string) kit.IconRef      { return kit.FileDocIcon }
func (h *fakeOutboxHost) OptimisticMediaLabel(trimmed string, _ []agentproto.MediaInput, _ []string) string {
	return trimmed
}
func (h *fakeOutboxHost) RestoreDraftToBlock(_ string, prompt string, _ []string, _ []agentproto.MediaInput, _ []agentproto.SkillInput, _ []agentproto.MentionInput) {
	h.restoredPrompt = prompt
}

func TestOutboxPersistenceEditAndRetryDrain(t *testing.T) {
	dir := t.TempDir()
	host := &fakeOutboxHost{stateDir: dir, offline: true}
	ctrl := NewController(host)

	e1 := ctrl.Enqueue(EnqueueRequest{SessionID: "sess-1", BlockID: "b-1", Prompt: "hello"})
	e2 := ctrl.Enqueue(EnqueueRequest{SessionID: "sess-1", BlockID: "b-1", Prompt: "edit me"})
	if e1.State != StateQueued || len(ctrl.EntriesForSession("sess-1")) != 2 {
		t.Fatalf("expected 2 queued entries, got %+v", ctrl.EntriesForSession("sess-1"))
	}

	if !ctrl.EditEntry(e2.ID, "b-1") || host.restoredPrompt != "edit me" {
		t.Fatalf("expected EditEntry to restore draft, got %q", host.restoredPrompt)
	}

	// Reload into a fresh Controller to verify persistence on disk.
	reloaded := NewController(&fakeOutboxHost{stateDir: dir})
	reloaded.TestRetryDelay = time.Hour
	entries := reloaded.EntriesForSession("sess-1")
	if len(entries) != 1 || entries[0].ID != e1.ID {
		t.Fatalf("expected persisted entry %q, got %+v", e1.ID, entries)
	}

	// Transient error keeps queued; second attempt succeeds and empties disk store.
	attempt := 0
	reloaded.TestSendHook = func(Entry) error {
		attempt++
		if attempt == 1 {
			return errors.New("connection reset by peer")
		}
		return nil
	}
	reloaded.DrainForServer(localServerID)
	if got := reloaded.EntriesForSession("sess-1"); len(got) != 1 || got[0].State != StateQueued {
		t.Fatalf("expected retryable error to keep queued, got %+v", got)
	}
	reloaded.DrainForServer(localServerID)
	if got := reloaded.EntriesForSession("sess-1"); len(got) != 0 {
		t.Fatalf("expected outbox drained empty, got %+v", got)
	}

	_ = locales.In("en")
}

func TestOutboxRenderBodyAndAttachmentDeduplication(t *testing.T) {
	dir := t.TempDir()
	host := &fakeOutboxHost{stateDir: dir, offline: true}
	ctrl := NewController(host)
	_ = ctrl.Enqueue(EnqueueRequest{
		SessionID:   "sess-1",
		BlockID:     "b-1",
		Prompt:      "Compare video and doc",
		Media:       []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalVideo, Path: "/tmp/demo.mp4", Name: "demo.mp4"}},
		Attachments: []string{"/tmp/demo.mp4", "/tmp/extra.log"},
	})

	view := func(c *ui.Context) {
		p := kit.Colors(false)
		ctrl.RenderItems(c, c.Theme(), RenderOpts{
			Palette: p, SecondaryColor: p.Text.Alpha(0.6), Tx: locales.In("en"), BlockID: "b-1", SessionID: "sess-1",
		})
	}
	tt := ui.NewTesterWith(view, 520, 180, ui.TesterOptions{})
	tt.Frame()

	demoCount := 0
	for _, txt := range tt.Texts() {
		if txt == "demo.mp4" {
			demoCount++
		}
	}
	if demoCount != 1 {
		t.Fatalf("expected deduplicated demo.mp4 chip once, got %d; texts=%v", demoCount, tt.Texts())
	}
	if !tt.HasText("extra.log") {
		t.Fatalf("expected non-duplicate attachment extra.log, texts=%v", tt.Texts())
	}
}

func TestOutboxGatewayHostIsolation(t *testing.T) {
	dir := t.TempDir()
	host := &fakeOutboxHost{stateDir: dir, activeGatewayID: "gw-a"}
	ctrl := NewController(host)
	ctrl.TestRetryDelay = time.Hour

	e := ctrl.Enqueue(EnqueueRequest{SessionID: "sess-1", BlockID: "b-1", Prompt: "msg-a"})
	if e.GatewayHostID != "gw-a" {
		t.Fatalf("GatewayHostID = %q, want gw-a", e.GatewayHostID)
	}

	var drained []string
	ctrl.TestSendHook = func(entry Entry) error {
		drained = append(drained, entry.Prompt)
		return nil
	}

	host.activeGatewayID = "gw-b"
	if got := ctrl.EntriesForSession("sess-1"); len(got) != 0 {
		t.Fatalf("expected gw-a entry hidden under gw-b, got %+v", got)
	}
	ctrl.DrainForServer(localServerID)
	if len(drained) != 0 {
		t.Fatalf("expected no dispatch under gw-b, got %v", drained)
	}

	host.activeGatewayID = "gw-a"
	if got := ctrl.EntriesForSession("sess-1"); len(got) != 1 || got[0].ID != e.ID {
		t.Fatalf("expected entry restored under gw-a, got %+v", got)
	}
	ctrl.DrainForServer(localServerID)
	if len(drained) != 1 || drained[0] != "msg-a" {
		t.Fatalf("expected msg-a dispatched under gw-a, got %v", drained)
	}
}

func TestOutboxRenderPromptUsesMarkdownCallback(t *testing.T) {
	dir := t.TempDir()
	ctrl := NewController(&fakeOutboxHost{stateDir: dir})
	ctrl.Enqueue(EnqueueRequest{
		SessionID: "sess-1",
		BlockID:   "b-1",
		Prompt:    "**Bold token** and `code token`",
	})

	var source string
	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ctrl.RenderItems(c, c.Theme(), RenderOpts{
			Palette:        p,
			SecondaryColor: p.Muted,
			Tx:             locales.In("en"),
			BlockID:        "b-1",
			SessionID:      "sess-1",
			RenderMarkdown: func(mc *ui.Context, src string, _ ui.Color) ui.Element {
				source = src
				return ui.Text(mc.Key("rendered-outbox"), "Bold token and code token")
			},
		})
	}, 520, 220)
	tester.Frame()

	if source != "**Bold token** and `code token`" {
		t.Fatalf("outbox prompt did not reach the Markdown renderer: %q", source)
	}
	if !tester.HasText("Bold token and code token") {
		t.Fatalf("rendered outbox prompt is missing; texts=%v", tester.Texts())
	}
	if tester.HasText("**Bold token** and `code token`") {
		t.Fatalf("raw outbox prompt still shows; texts=%v", tester.Texts())
	}
}

func TestOutboxRetryKeepsClientMessageIDAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	const clientMessageID = "cmid-outbox-retry"
	ctrl := NewController(&fakeOutboxHost{stateDir: dir, offline: true})
	ctrl.Enqueue(EnqueueRequest{
		SessionID:       "sess-1",
		BlockID:         "b-1",
		Prompt:          "hello",
		ClientMessageID: clientMessageID,
	})

	reloaded := NewController(&fakeOutboxHost{stateDir: dir})
	reloaded.TestRetryDelay = time.Hour
	t.Cleanup(reloaded.cancelRetry)
	var seen []string
	attempt := 0
	reloaded.TestSendHook = func(entry Entry) error {
		seen = append(seen, entry.ClientMessageID)
		attempt++
		if attempt == 1 {
			return errors.New("connection reset by peer")
		}
		return nil
	}
	reloaded.DrainForServer(localServerID)
	reloaded.DrainForServer(localServerID)

	if len(seen) != 2 || seen[0] != clientMessageID || seen[1] != clientMessageID {
		t.Fatalf("client message ids across retry = %v, want [%s %s]", seen, clientMessageID, clientMessageID)
	}
	if got := reloaded.EntriesForSession("sess-1"); len(got) != 0 {
		t.Fatalf("expected retry to drain, got %+v", got)
	}
}

func TestOutboxMigratesLegacyEntriesToClientMessageID(t *testing.T) {
	dir := t.TempDir()
	legacy := Entry{
		ID:          "outbox-legacy",
		SessionID:   "sess-1",
		ServerID:    localServerID,
		BlockID:     "b-1",
		Prompt:      "legacy prompt",
		CreatedAtMs: 1,
		State:       StateQueued,
	}
	writeOutboxDiskSnapshot(filepath.Join(dir, OutboxFileName), []Entry{legacy})

	ctrl := NewController(&fakeOutboxHost{stateDir: dir})
	ctrl.TestRetryDelay = time.Hour
	t.Cleanup(ctrl.cancelRetry)
	entries := ctrl.EntriesForSession("sess-1")
	if len(entries) != 1 || entries[0].ClientMessageID == "" {
		t.Fatalf("legacy entry client message id = %+v, want generated id", entries)
	}
	generated := entries[0].ClientMessageID

	var seen []string
	attempt := 0
	ctrl.TestSendHook = func(entry Entry) error {
		seen = append(seen, entry.ClientMessageID)
		attempt++
		if attempt == 1 {
			return errors.New("connection reset by peer")
		}
		return nil
	}
	ctrl.DrainForServer(localServerID)

	reloaded := NewController(&fakeOutboxHost{stateDir: dir})
	reloaded.TestRetryDelay = time.Hour
	t.Cleanup(reloaded.cancelRetry)
	var retried []string
	reloaded.TestSendHook = func(entry Entry) error {
		retried = append(retried, entry.ClientMessageID)
		return nil
	}
	reloaded.DrainForServer(localServerID)

	if len(seen) != 1 || seen[0] != generated {
		t.Fatalf("first legacy attempt ids = %v, want [%s]", seen, generated)
	}
	if len(retried) != 1 || retried[0] != generated {
		t.Fatalf("legacy retry ids = %v, want [%s]", retried, generated)
	}
}

// A transient send failure can leave the server looking connected (a zombie
// socket). The outbox must retry on its own instead of waiting for a
// connection event that may never come.
func TestOutboxRetriesTransientFailureWithoutReconnectEvent(t *testing.T) {
	host := &fakeOutboxHost{stateDir: t.TempDir()}
	ctrl := NewController(host)
	ctrl.TestRetryDelay = 5 * time.Millisecond
	pending := make(chan func(), 8)
	ctrl.TestRunOnMain = func(fn func()) { pending <- fn }

	var attempts atomic.Int32
	ctrl.TestSendHook = func(Entry) error {
		if attempts.Add(1) == 1 {
			return errors.New("context deadline exceeded")
		}
		return nil
	}

	ctrl.Enqueue(EnqueueRequest{SessionID: "sess-1", BlockID: "b-1", Prompt: "hello"})
	deadline := time.After(2 * time.Second)
	for len(ctrl.EntriesForSession("sess-1")) > 0 {
		select {
		case fn := <-pending:
			fn()
		case <-deadline:
			t.Fatalf("outbox entry stayed queued after transient failure; attempts=%d", attempts.Load())
		}
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected a retry after the transient failure, got %d attempts", got)
	}
}

// While the target server is offline, retries wait for the reconnect flush
// instead of polling in the background.
func TestOutboxDoesNotRetryWhileServerOffline(t *testing.T) {
	host := &fakeOutboxHost{stateDir: t.TempDir(), offline: true}
	ctrl := NewController(host)
	ctrl.TestRetryDelay = 5 * time.Millisecond
	pending := make(chan func(), 8)
	ctrl.TestRunOnMain = func(fn func()) { pending <- fn }

	ctrl.Enqueue(EnqueueRequest{SessionID: "sess-1", BlockID: "b-1", Prompt: "hello"})
	select {
	case <-pending:
		t.Fatal("outbox scheduled a retry while the server was offline")
	case <-time.After(30 * time.Millisecond):
	}
	if host.dispatchCalls != 0 {
		t.Fatalf("expected no send attempts while offline, got %d", host.dispatchCalls)
	}

	host.offline = false
	ctrl.DrainForAllConnected()
	if host.dispatchCalls != 1 {
		t.Fatalf("expected reconnect flush to send once, got %d", host.dispatchCalls)
	}
	if got := ctrl.EntriesForSession("sess-1"); len(got) != 0 {
		t.Fatalf("expected reconnect flush to clear the entry, got %+v", got)
	}
}

func TestOutboxSettlesEntriesTheServerAlreadyDelivered(t *testing.T) {
	dir := t.TempDir()
	host := &fakeOutboxHost{stateDir: dir, delivered: map[string]bool{}}
	ctrl := NewController(host)
	ctrl.TestRetryDelay = time.Hour
	t.Cleanup(ctrl.cancelRetry)
	delivered := ctrl.Enqueue(EnqueueRequest{SessionID: "sess-1", BlockID: "b-1", Prompt: "sent once", ClientMessageID: "cmid-delivered"})
	pending := ctrl.Enqueue(EnqueueRequest{SessionID: "sess-1", BlockID: "b-1", Prompt: "still pending", ClientMessageID: "cmid-pending"})

	// The timed-out send reached the server: its copy is in the timeline.
	host.delivered["cmid-delivered"] = true
	got := ctrl.EntriesForSession("sess-1")
	if len(got) != 1 || got[0].ID != pending.ID {
		t.Fatalf("visible entries = %+v, want only %q", got, pending.ID)
	}

	var sent []string
	ctrl.TestSendHook = func(e Entry) error {
		sent = append(sent, e.ClientMessageID)
		return nil
	}
	ctrl.DrainForServer(localServerID)
	if len(sent) != 1 || sent[0] != "cmid-pending" {
		t.Fatalf("drain sent %v, want only the undelivered message", sent)
	}
	reloaded := NewController(&fakeOutboxHost{stateDir: dir})
	for _, e := range reloaded.EntriesForSession("sess-1") {
		if e.ID == delivered.ID {
			t.Fatalf("delivered entry %q still stored after drain", delivered.ID)
		}
	}
}

func TestLockedOutboxIsReadAgain(t *testing.T) {
	host := &fakeOutboxHost{stateDir: t.TempDir(), offline: true}
	path := filepath.Join(host.stateDir, OutboxFileName)
	writeOutboxDiskSnapshot(path, []Entry{{ID: "e1", SessionID: "s1", Prompt: "hello", State: StateQueued}})
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Skip("this user reads files without permission")
	}
	c := NewController(host)
	c.ensureLoaded()
	if len(c.entries) != 0 || c.loaded {
		t.Fatalf("a locked file is not an empty queue: entries=%d loaded=%v", len(c.entries), c.loaded)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	c.ensureLoaded()
	if len(c.entries) != 1 || c.entries[0].ID != "e1" {
		t.Fatalf("the queued message must be back, got %+v", c.entries)
	}
}
