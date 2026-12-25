package agentproto

import (
	"slices"
	"testing"
)

func TestBotPats(t *testing.T) {
	pats, ok := AddBotPat(nil, 100_000)
	if !ok || !slices.Equal(pats, []int64{100_000}) {
		t.Fatalf("a first pat gives %v, %v", pats, ok)
	}
	if same, ok := AddBotPat(pats, 101_500); ok || len(same) != 1 {
		t.Error("two taps a moment apart are two pats")
	}
	if pats, ok = AddBotPat(pats, 50_000); !ok || !slices.Equal(pats, []int64{50_000, 100_000}) {
		t.Errorf("an earlier one from another device gives %v", pats)
	}
	for i := range 60 {
		pats, _ = AddBotPat(pats, int64(200_000+i*10_000))
	}
	if len(pats) != maxBotPats || pats[len(pats)-1] != 790_000 {
		t.Errorf("%d are kept, up to %d", len(pats), pats[len(pats)-1])
	}
}
