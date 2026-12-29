//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestRemoveWaitingNotice(t *testing.T) {
	t.Run("is_never_read", func(t *testing.T) {
		w := newAskWorld(t)
		lead, other := w.root("Lead"), w.root("Other")
		w.send(lead.ID, other.ID, map[string]any{"prompt": "First"})
		w.send(lead.ID, other.ID, map[string]any{"prompt": "Second"})
		waiting := w.svc.PendingSystemEvents(other.ID)
		if len(waiting) != 2 || !waiting[0].CanRemove || !waiting[1].CanRemove {
			t.Fatalf("expected two notices that can be deleted, got %+v", waiting)
		}
		if _, _, found, err := w.svc.RemoveQueuedTurn(other.ID, waiting[0].ID); err != nil || !found {
			t.Fatalf("RemoveQueuedTurn: %v %v", found, err)
		}
		if left := w.svc.PendingSystemEvents(other.ID); len(left) != 1 || left[0].ID != waiting[1].ID {
			t.Fatalf("expected only the second notice, got %+v", left)
		}
		// Its turn may have come between the click and the call.
		if _, _, found, err := w.svc.RemoveQueuedTurn(other.ID, waiting[0].ID); err != nil || found {
			t.Fatalf("a notice that is gone: %v %v", found, err)
		}
		w.end(other.ID, "Done.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(other.ID)) == 2 }, "the second notice was never read")
		if p := w.prompt(other.ID, 1); strings.Contains(p, "First") || !strings.Contains(p, "Second") {
			t.Fatalf("a deleted notice was read:\n%s", p)
		}
	})

	t.Run("tells_the_chat_that_waits_for_its_answer", func(t *testing.T) {
		w := newAskWorld(t)
		lead, other := w.root("Lead"), w.root("Other")
		w.send(lead.ID, other.ID, map[string]any{"prompt": "Which port?", "wake_when_done": true})
		waiting := w.svc.PendingSystemEvents(other.ID)
		if len(waiting) != 1 {
			t.Fatalf("waiting: %+v", waiting)
		}
		if _, _, _, err := w.svc.RemoveQueuedTurn(other.ID, waiting[0].ID); err != nil {
			t.Fatal(err)
		}
		w.end(lead.ID, "Asked.", "completed")
		waitUntilWake(t, 3*time.Second, func() bool { return len(w.prompts(lead.ID)) == 2 }, "the asker went on waiting")
		if p := w.prompt(lead.ID, 1); !strings.Contains(p, "the user deleted the message") {
			t.Fatalf("the asker was told:\n%s", p)
		}
	})

	t.Run("keeps_what_kong_needs", func(t *testing.T) {
		w := newAskWorld(t)
		other := w.root("Other")
		id, _, err := w.svc.enqueuePendingSystemEvent(other.ID, "Go on with the goal", agentproto.TurnOptions{}, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := w.svc.RemoveQueuedTurn(other.ID, id); err == nil || len(w.svc.PendingSystemEvents(other.ID)) != 1 {
			t.Fatalf("a relay was deleted: %v", err)
		}
	})
}
