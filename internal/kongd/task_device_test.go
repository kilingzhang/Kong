//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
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

// A computer with nothing to do is taken as soon as it says so: the choice
// used to wait for the slowest one, up to 3 s.
func TestFirstIdleComputerIsTaken(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	local, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	slow, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	quick, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	slow.RegisterMethod("mesh.device.resources", func(ctx context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		<-ctx.Done()
		return nil, kongproto.ErrDeadlineExceeded("no answer")
	})
	makeTestDevices(t, local, slow, quick)
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: local.cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(context.Background())
	for id, worker := range map[string]*Server{"host:slow": slow, "host:quick": quick} {
		// Only the two workers have the label, so this computer is not taken.
		if _, err := worker.setDeviceLabels([]string{"worker"}); err != nil {
			t.Fatal(err)
		}
		card := waitLinkedCard(t, worker)
		if _, err := cli.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
			ID: id, Label: id, Endpoints: []string{deviceEndpoint(card)}, Card: &card,
		}}); err != nil {
			t.Fatal(err)
		}
		waitForMeshNodeOnline(t, ctx, cli, id)
	}
	setPeerMounts(local, kongproto.AttachedWorkspaceStatusReady)
	labeled := kongproto.DeviceRequirements{Labels: []string{"worker"}}
	if n := len(local.transports.peerHub.taskDevicePeers(labeled, local.hostID)); n != 2 {
		t.Fatalf("%d computers to choose from, want 2", n)
	}
	begin := time.Now()
	got, err := local.selectTaskDevice(ctx, labeled, "")
	if err != nil || got != quick.hostID {
		t.Fatalf("picked %q, %v; want the one that answered, %q", got, err, quick.hostID)
	}
	if took := time.Since(begin); took > 1500*time.Millisecond {
		t.Fatalf("the choice took %v", took)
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
