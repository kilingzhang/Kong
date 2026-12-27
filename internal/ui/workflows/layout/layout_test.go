package layout

import (
	"testing"
	"time"
)

func TestPlacesGoFromLeftToRightAndSideBySideNodesShareALayer(t *testing.T) {
	nodes := []Node{{ID: "start", W: 80, H: 36}, {ID: "build", W: 212, H: 84}, {ID: "review", W: 212, H: 84}, {ID: "look", W: 212, H: 84}, {ID: "end", W: 80, H: 36}}
	wires := [][2]string{{"start", "build"}, {"build", "review"}, {"build", "look"}, {"review", "end"}, {"look", "end"}}
	at, err := Places(nodes, wires)
	if err != nil {
		t.Fatal(err)
	}
	if len(at) != len(nodes) {
		t.Fatalf("places for %d nodes, want %d: %v", len(at), len(nodes), at)
	}
	for _, w := range wires {
		if at[w[0]][0] >= at[w[1]][0] {
			t.Errorf("%s (%v) does not stand left of %s (%v)", w[0], at[w[0]], w[1], at[w[1]])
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
	var wires [][2]string
	for i := range 40 {
		nodes = append(nodes, Node{ID: string(rune('A' + i)), W: 212, H: 84})
		if i > 0 {
			wires = append(wires, [2]string{string(rune('A' + (i-1)/2)), string(rune('A' + i))})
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
