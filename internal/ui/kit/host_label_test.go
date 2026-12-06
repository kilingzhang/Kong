package kit

import (
	"testing"

	"kong/internal/kongproto"
)

func TestHostRecordDisplayLabelStripsPrefixAndFallsBackWhenGeneric(t *testing.T) {
	rec := kongproto.HostRecord{
		Label: "Kong-Kong-dev-remote",
		Card: &kongproto.NodeCard{
			Label:        "Kong-dev-remote",
			Capabilities: kongproto.NodeCapabilities{Hostname: "other-host"},
		},
	}
	if got := HostRecordDisplayLabel(rec); got != "dev-remote" {
		t.Fatalf("HostRecordDisplayLabel = %q, want dev-remote", got)
	}

	genericRec := kongproto.HostRecord{
		Label: "Kong",
		Card: &kongproto.NodeCard{
			Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
		},
	}
	if got := HostRecordDisplayLabel(genericRec); got != "studio-pc" {
		t.Fatalf("HostRecordDisplayLabel fallback = %q, want studio-pc", got)
	}
}

func TestFirstDisplayHostLabelOrPreservesRemoteHostname(t *testing.T) {
	if got := FirstDisplayHostLabelOr("未命名设备", "dev-remote"); got != "dev-remote" {
		t.Fatalf("FirstDisplayHostLabelOr(dev-remote) = %q, want dev-remote", got)
	}
	if got := FirstDisplayHostLabelOr("未命名设备", "Kong-dev-remote", "other-host"); got != "dev-remote" {
		t.Fatalf("FirstDisplayHostLabelOr(Kong-dev-remote) = %q, want dev-remote", got)
	}
	if got := FirstDisplayHostLabelOr("未命名设备", "Kong", "", "hostid:abc"); got != "未命名设备" {
		t.Fatalf("FirstDisplayHostLabelOr fallback = %q, want 未命名设备", got)
	}
}
