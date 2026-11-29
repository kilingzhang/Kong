package outbox

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeOutboxHost struct {
	stateDir       string
	offline        bool
	restoredPrompt string
	invalidations  int
}

func (h *fakeOutboxHost) IsDesktopPlatform() bool                  { return false }
func (h *fakeOutboxHost) RuntimeReady() bool                       { return false }
func (h *fakeOutboxHost) AgentStateDir() string                    { return h.stateDir }
func (h *fakeOutboxHost) HasControlBackendFor(string) bool         { return !h.offline }
func (h *fakeOutboxHost) BumpSessionContentSeq(string)             {}
func (h *fakeOutboxHost) InvalidateAllWindows()                    { h.invalidations++ }
func (h *fakeOutboxHost) DispatchEntry(Entry, func(error))         {}
func (h *fakeOutboxHost) TranslationEnabledFor(string, string) bool { return false }
func (h *fakeOutboxHost) IsTranslationError(error) bool            { return false }
func (h *fakeOutboxHost) FormatError(err error) string             { return err.Error() }
func (h *fakeOutboxHost) ContentFontSize() float32                 { return 14 }
func (h *fakeOutboxHost) ProseLineHeight() float32                 { return 1.4 }
func (h *fakeOutboxHost) MotionDisabled(*ui.Context) bool          { return true }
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
