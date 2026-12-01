package kongproto

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestDeviceLabelsNormalization(t *testing.T) {
	input := []string{"  GPU ", "gpu", "", "\t构建\n", "Straße", "STRASSE", "Σ", "ς"}
	want := []string{"gpu", "strasse", "σ", "构建"}
	if got := NormalizeDeviceLabels(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("labels = %q, want %q", got, want)
	}
	if input[0] != "  GPU " || NormalizeDeviceLabels([]string{" "}) != nil {
		t.Fatal("normalization mutated input or retained empty labels")
	}
}

func TestDeviceInventorySchemaAndDigest(t *testing.T) {
	legacy := NodeCard{HostID: "device"}
	legacyJSON, err := json.Marshal(legacy)
	if err != nil || strings.Contains(string(legacyJSON), `"hardware"`) || strings.Contains(string(legacyJSON), `"labels"`) {
		t.Fatalf("legacy card = %s, %v", legacyJSON, err)
	}
	card := legacy
	card.Hardware = &DeviceHardware{Model: "Model", Chip: "Chip", GPU: "GPU", CPUCores: 12, MemoryBytes: 32 << 30}
	card.Labels = []string{" GPU ", "构建", "gpu"}
	raw, err := json.Marshal(card.Normalized())
	if err != nil {
		t.Fatal(err)
	}
	var decoded NodeCard
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Hardware, card.Hardware) || card.ContentDigest() != decoded.ContentDigest() || legacy.ContentDigest() == card.ContentDigest() {
		t.Fatalf("schema/digest roundtrip: %s", raw)
	}
	changed := decoded
	changed.Labels = []string{"cpu"}
	if changed.ContentDigest() == decoded.ContentDigest() {
		t.Fatal("label change did not affect digest")
	}
	changed = decoded
	hardware := *decoded.Hardware
	hardware.MemoryBytes++
	changed.Hardware = &hardware
	if changed.ContentDigest() == decoded.ContentDigest() {
		t.Fatal("hardware change did not affect digest")
	}
	var fields map[string]any
	resourceJSON, _ := json.Marshal(DeviceResources{})
	if err := json.Unmarshal(resourceJSON, &fields); err != nil || len(fields) != 4 || fields["available_memory_bytes"] != float64(0) || fields["workspace_available"] != false {
		t.Fatalf("unknown resources must remain explicit zeros: %s", resourceJSON)
	}
	if !strings.Contains(string(raw), `"cpu_cores":12`) || !strings.Contains(string(raw), `"memory_bytes":34359738368`) {
		t.Fatalf("hardware field names: %s", raw)
	}
}
