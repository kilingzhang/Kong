//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

func TestTaskDeviceSelectionAcrossPairedServers(t *testing.T) {
	// The fixture creates sessions without launching a provider. Keep host CLIs
	// out of discovery as well. Both daemons have their own temporary state.
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	local, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	worker, _, workerCard := startLinkedTestServer(t, daemonctl.Config{})
	connect := func(s *Server) *kongrpc.Client {
		t.Helper()
		c, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: s.cfg})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}
	localClient, workerClient := connect(local), connect(worker)
	var card kongproto.NodeCard
	if err := workerClient.Call(ctx, "mesh.device.labels.set", map[string][]string{"labels": {"iOS", " 构建 "}}, &card); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(card.Labels, "ios") || card.Hardware == nil || card.Hardware.CPUCores < 1 {
		t.Fatalf("worker did not report its normalized labels and hardware: %+v", card)
	}
	const peerID = "host:build-worker"
	makeTestDevices(t, local, worker)
	_, err := localClient.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: peerID, Label: "Build worker", Endpoints: []string{deviceEndpoint(workerCard)}, Card: &workerCard,
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitForMeshNodeOnline(t, ctx, localClient, peerID)
	pick := func(req kongproto.DeviceRequirements) (string, error) {
		var out struct {
			HostID string `json:"host_id"`
		}
		err := localClient.Call(ctx, "mesh.device.pick", map[string]any{"requirements": req}, &out)
		return out.HostID, err
	}
	labeled := kongproto.DeviceRequirements{Labels: []string{"IOS", "构建"}, MinFreeDiskBytes: 1}
	none := func(name string, req kongproto.DeviceRequirements) {
		t.Helper()
		var apiErr *kongproto.APIError
		if got, err := pick(req); !errors.As(err, &apiErr) || apiErr.Code != kongproto.ErrCodeNoMatchingDevice {
			t.Fatalf("%s: picked %q, %v", name, got, err)
		}
	}
	setPeerMounts(local, kongproto.AttachedWorkspaceStatusReady)
	for name, test := range map[string]struct {
		req  kongproto.DeviceRequirements
		want string
	}{
		"both devices idle":            {kongproto.DeviceRequirements{}, local.hostID},
		"worker labels and disk space": {labeled, workerCard.HostID},
	} {
		if got, err := pick(test.req); err != nil || got != test.want {
			t.Fatalf("%s: picked %q, want %q; error %v", name, got, test.want, err)
		}
	}
	none("a label nobody has", kongproto.DeviceRequirements{Labels: []string{"missing"}})

	// Any other computer than the one with the project has to open its files.
	setPeerMounts(local, kongproto.AttachedWorkspaceStatusFSKitDisabled)
	none("a computer that cannot open files", labeled)
	if got, err := local.selectTaskDevice(ctx, labeled, workerCard.HostID); err != nil || got != workerCard.HostID {
		t.Fatalf("a project of the worker itself: picked %q, %v", got, err)
	}
}

// setPeerMounts sets whether the computers s knows can open the files of
// another one. The mounts are made up in tests, whatever the machine running
// them can mount.
func setPeerMounts(s *Server, status string) {
	h := s.transports.peerHub
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, peer := range h.peers {
		peer.mu.Lock()
		if peer.caps.card != nil {
			card := *peer.caps.card
			card.Capabilities.SupportsAttachedWorkspace = status == kongproto.AttachedWorkspaceStatusReady
			card.Capabilities.AttachedWorkspaceStatus = status
			peer.caps.card = &card
		}
		peer.mu.Unlock()
	}
}

func TestTaskDeviceRanking(t *testing.T) {
	local := taskDeviceChoice{id: pathfmt.LocalServerID, activeTurns: 1}
	idle := taskDeviceChoice{id: "host:b"}
	busy := taskDeviceChoice{id: "host:a", activeTurns: 1}
	if !idle.preferredTo(local) || busy.preferredTo(local) || !local.preferredTo(busy) {
		t.Fatal("selection must prefer the least busy device and break a tie locally")
	}
	if !(taskDeviceChoice{id: "host:a"}).preferredTo(idle) || (taskDeviceChoice{}).preferredTo(idle) {
		t.Fatal("peer ties must be stable and failed probes must be excluded")
	}
}
