package kit

import (
	"testing"

	"kong/internal/kongproto"
)

func TestHostRecordDisplayLabelStripsPrefixAndSyntheticSuffix(t *testing.T) {
	rec := kongproto.HostRecord{
		Label: "Kong-Kong-Studio-remote",
		Card: &kongproto.NodeCard{
			Label:        "Kong-Studio-remote",
			Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
		},
	}
	if got := HostRecordDisplayLabel(rec); got != "studio-pc" {
		t.Fatalf("HostRecordDisplayLabel = %q, want studio-pc", got)
	}

	rec.Card = nil
	if got := HostRecordDisplayLabel(rec); got != "Studio-remote" {
		t.Fatalf("HostRecordDisplayLabel fallback = %q, want Studio-remote", got)
	}
}
