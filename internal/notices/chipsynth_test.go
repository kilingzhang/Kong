package notices

import (
	"math"
	"testing"
)

func TestRenderChipSoundAllCues(t *testing.T) {
	names := []string{"Attention", "Warning", "Error", "Success", "Ready", "Loading", "Tap"}
	for _, name := range names {
		samples, ok := RenderChipSound(name)
		if !ok {
			t.Fatalf("RenderChipSound(%q) returned ok=false", name)
		}
		if len(samples) < chipSampleRate/100 {
			t.Fatalf("RenderChipSound(%q) produced too few samples: %d", name, len(samples))
		}
		var maxAbs float32
		for _, v := range samples {
			if math.IsNaN(float64(v)) || v < -1 || v > 1 {
				t.Fatalf("RenderChipSound(%q) produced out-of-range sample %v", name, v)
			}
			if a := float32(math.Abs(float64(v))); a > maxAbs {
				maxAbs = a
			}
		}
		if maxAbs == 0 {
			t.Fatalf("RenderChipSound(%q) was silent", name)
		}
	}
	if _, ok := RenderChipSound("nonexistent"); ok {
		t.Fatal("expected unknown cue name to return ok=false")
	}
}
