package outbox

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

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
func (h *fakeOutboxHost) HasControlBackendFor(string) bool          { return !h.offline }
func (h *fakeOutboxHost) BumpSessionContentSeq(string)              {}
func (h *fakeOutboxHost) InvalidateAllWindows()                     { h.invalidations++ }
func (h *fakeOutboxHost) DispatchEntry(Entry, func(error))          {}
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

func TestOutboxGatewayHostIsolation(t *testing.T) {
	dir := t.TempDir()
	host := &fakeOutboxHost{stateDir: dir, activeGatewayID: "gw-a"}
	ctrl := NewController(host)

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
