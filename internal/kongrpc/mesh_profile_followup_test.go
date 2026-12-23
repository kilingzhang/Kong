package kongrpc

import (
	"encoding/json"
	"testing"

	"kong/internal/kongproto"
)

// Every profile saved while queueing was the default holds "queue" under the
// old key, so that key is not read. Queue picked since then is kept.
func TestMeshProfileFollowUpStartsFromSteer(t *testing.T) {
	for raw, want := range map[string]string{
		`{"interface":{"follow_up_behavior":"queue"}}`: "steer",
		`{"interface":{"follow_up":"queue"}}`:          "queue",
	} {
		var p kongproto.MeshProfile
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		NormalizeMeshProfile(&p)
		if p.Interface.FollowUpBehavior != want {
			t.Fatalf("%s reads as %q, want %q", raw, p.Interface.FollowUpBehavior, want)
		}
	}
}
