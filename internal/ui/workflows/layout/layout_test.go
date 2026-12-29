package layout

import (
	"testing"
	"time"
)

func TestPlacesGoFromLeftToRightAndSideBySideNodesShareALayer(t *testing.T) {
	nodes := []Node{{ID: "start", W: 80, H: 36}, {ID: "build", W: 212, H: 84}, {ID: "review", W: 212, H: 84}, {ID: "look", W: 212, H: 84}, {ID: "end", W: 80, H: 36}}
	wires := []Wire{{From: "start", To: "build"}, {From: "build", To: "review"}, {From: "build", To: "look"}, {From: "review", To: "end"}, {From: "look", To: "end"}}
	at, err := Places(nodes, wires)
	if err != nil {
		t.Fatal(err)
	}
	if len(at) != len(nodes) {
		t.Fatalf("places for %d nodes, want %d: %v", len(at), len(nodes), at)
	}
	for _, w := range wires {
		if at[w.From][0] >= at[w.To][0] {
			t.Errorf("%s (%v) does not stand left of %s (%v)", w.From, at[w.From], w.To, at[w.To])
		}
	}
	if at["review"][0] != at["look"][0] {
		t.Errorf("review and look stand in different layers: %v, %v", at["review"], at["look"])
	}
	if gap := at["look"][1] - at["review"][1]; gap < 84+nodeGap && -gap < 84+nodeGap {
		t.Errorf("review and look lie over each other: %v, %v", at["review"], at["look"])
	}
	// The same drawing gets the same places every time.
	again, err := Places(nodes, wires)
	if err != nil {
		t.Fatal(err)
	}
	for id, p := range at {
		if again[id] != p {
			t.Errorf("%s moved from %v to %v", id, p, again[id])
		}
	}
}

// The word on a way forward shows whole between its nodes, and a wire without
// one, or with a short one, keeps the usual gap.
func TestAWordOnAWireHasRoomBetweenItsNodes(t *testing.T) {
	nodes := []Node{{ID: "ask", W: 212, H: 84}, {ID: "post", W: 212, H: 84}, {ID: "fix", W: 212, H: 84}, {ID: "end", W: 80, H: 36}}
	gap := func(word float32) (first, second float32) {
		at, err := Places(nodes, []Wire{{From: "ask", To: "post", Word: word}, {From: "ask", To: "fix"}, {From: "post", To: "end"}, {From: "fix", To: "end"}})
		if err != nil {
			t.Fatal(err)
		}
		return at["post"][0] - at["ask"][0] - 212, at["end"][0] - at["post"][0] - 146
	}
	for word, want := range map[float32]float32{0: layerGap, 20: layerGap, 120: 120 + 2*wordGap} {
		if first, second := gap(word); first != want || second != layerGap {
			t.Errorf("a word %v wide leaves %v, and %v after it; want %v and %v", word, first, second, want, float32(layerGap))
		}
	}
}

func TestPlacesOfASingleNodeAndOfNone(t *testing.T) {
	at, err := Places([]Node{{ID: "only", W: 100, H: 40}}, nil)
	if err != nil || len(at) != 1 {
		t.Fatalf("one node: %v, %v", at, err)
	}
	at, err = Places(nil, nil)
	if err != nil || len(at) != 0 {
		t.Fatalf("no node: %v, %v", at, err)
	}
}

func TestALayoutTakesMilliseconds(t *testing.T) {
	Warm()
	var nodes []Node
	var wires []Wire
	for i := range 40 {
		nodes = append(nodes, Node{ID: string(rune('A' + i)), W: 212, H: 84})
		if i > 0 {
			wires = append(wires, Wire{From: string(rune('A' + (i-1)/2)), To: string(rune('A' + i))})
		}
	}
	t0 := time.Now()
	if _, err := Places(nodes, wires); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(t0); took > 2*time.Second {
		t.Errorf("40 nodes took %v", took)
	} else {
		t.Logf("40 nodes took %v", took)
	}
}
