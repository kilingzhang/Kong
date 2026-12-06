package devices

import (
	"testing"

	"kong/internal/kongproto"
)

type cloudLabelTestHost struct {
	*fakeHost
	registry     []CloudRegistryHost
	serverLabels map[string]string
}

func (h *cloudLabelTestHost) CloudRegistrySnapshot() []CloudRegistryHost {
	return h.registry
}

func (h *cloudLabelTestHost) ServerLabel(serverID string) string {
	if lbl, ok := h.serverLabels[serverID]; ok {
		return lbl
	}
	return h.fakeHost.ServerLabel(serverID)
}

func TestOpenCloudMethodEditorUsesCloudRegistryCardHostname(t *testing.T) {
	host := &cloudLabelTestHost{
		fakeHost: newFakeHost(),
		registry: []CloudRegistryHost{
			{
				HostID: "hostid:studio",
				Label:  "Kong",
				Card: kongproto.NodeCard{
					Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
				},
			},
			{
				HostID: "hostid:kong-remote",
				Label:  "Kong-dev-remote",
				Card: kongproto.NodeCard{
					Label:        "Kong-dev-remote",
					Capabilities: kongproto.NodeCapabilities{Hostname: "other-host"},
				},
			},
		},
	}
	controller := New(host)
	controller.OpenCloudMethodEditor(kongproto.HostRecord{
		ID:     "host:studio",
		HostID: "hostid:studio",
		Label:  "",
	})
	if got := controller.RemoteHosts.PinCloud.CloudImportTarget.Label; got != "studio-pc" {
		t.Fatalf("CloudImportTarget.Label = %q, want studio-pc", got)
	}

	controller.OpenCloudMethodEditor(kongproto.HostRecord{
		ID:     "host:kong-remote",
		HostID: "hostid:kong-remote",
		Label:  "Kong-dev-remote",
	})
	if got := controller.RemoteHosts.PinCloud.CloudImportTarget.Label; got != "dev-remote" {
		t.Fatalf("CloudImportTarget.Label(Kong-dev-remote) = %q, want dev-remote", got)
	}

	unnamedHost := &cloudLabelTestHost{
		fakeHost: newFakeHost(),
		serverLabels: map[string]string{
			"host:dev-remote":   "Unnamed device",
			"hostid:dev-remote": "Unnamed device",
		},
	}
	unnamedCtrl := New(unnamedHost)
	unnamedCtrl.OpenCloudMethodEditor(kongproto.HostRecord{
		ID:     "host:dev-remote",
		HostID: "hostid:dev-remote",
		Label:  "dev-remote",
	})
	if got := unnamedCtrl.RemoteHosts.PinCloud.CloudImportTarget.Label; got != "dev-remote" {
		t.Fatalf("CloudImportTarget.Label(dev-remote) = %q, want dev-remote", got)
	}
}
