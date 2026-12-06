package agentproto

import (
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func genQueuedTurn(t *rapid.T) QueuedTurn {
	word := rapid.StringMatching(`[a-z0-9.-]{0,8}`)
	return QueuedTurn{
		ID:              "q-" + rapid.StringMatching(`[a-z0-9]{4}`).Draw(t, "id"),
		Prompt:          rapid.StringMatching(`[ -~]{0,24}`).Draw(t, "prompt"),
		Engine:          rapid.SampledFrom([]string{"", EngineCodex, EngineAntigravity}).Draw(t, "engine"),
		Model:           word.Draw(t, "model"),
		ReasoningEffort: rapid.SampledFrom([]string{"", "low", "high"}).Draw(t, "effort"),
		RuntimeMode:     rapid.SampledFrom([]string{"", "full-access", "approval-required"}).Draw(t, "runtime"),
		ServiceTier:     rapid.SampledFrom([]string{"", "fast"}).Draw(t, "tier"),
		Attachments:     rapid.SliceOfN(word, 0, 2).Draw(t, "attachments"),
		Priority:        rapid.Bool().Draw(t, "priority"),
		ScheduledTaskID: word.Draw(t, "task"),
		FreshContext:    rapid.Bool().Draw(t, "fresh"),
		ExtraContext:    rapid.StringMatching(`[ \t\n]{0,2}[a-z<>/_ ]{0,20}[ \n]{0,2}`).Draw(t, "extra"),
		SkipTranslation: rapid.Bool().Draw(t, "skipTranslation"),
	}
}

// TestProp_QueuedTurnKeepsExtraContext covers 9e0279af. Extra context attached to
// a turn (the translation of the user's message) must survive queueing: it
// reaches the provider as user-turn context when the queued turn starts, it is
// kept when the queued turn is turned back into start options, and both routes
// to the provider build the same turn options.
func TestProp_QueuedTurnKeepsExtraContext(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		qt := genQueuedTurn(t)
		direct := qt.ToTurnOptions()

		want := strings.TrimSpace(qt.ExtraContext)
		switch {
		case want == "" && len(direct.UserTurnContext) != 0:
			t.Fatalf("blank extra context produced turn context %q", direct.UserTurnContext)
		case want != "" && !reflect.DeepEqual(direct.UserTurnContext, []string{want}):
			t.Fatalf("turn context = %q, want exactly [%q]", direct.UserTurnContext, want)
		}

		start := qt.ToStartTurnOptions("sess-1")
		if start.ExtraContext != qt.ExtraContext || start.Prompt != qt.Prompt || start.SessionID != "sess-1" {
			t.Fatalf("start options lost the queued turn's content: %+v", start)
		}
		if start.Priority != qt.Priority || start.SkipTranslation != qt.SkipTranslation {
			t.Fatalf("start options lost queue flags: %+v", start)
		}
		if viaStart := start.ToTurnOptions(); !reflect.DeepEqual(viaStart, direct) {
			t.Fatalf("queued turn reaches the provider differently through start options:\n direct %+v\n via    %+v", direct, viaStart)
		}
	})
}
