//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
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
	cfg := daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}, IrohDisableDiscovery: true}
	local, _, _ := startPhase1TestServer(t, cfg)
	worker, _, _ := startPhase1TestServer(t, cfg)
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
	if _, err := workerClient.Call(ctx, "mesh.device.labels.set", map[string][]string{"labels": {"iOS", " 构建 "}}, &card); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(card.Labels, "ios") || card.Hardware == nil || card.Hardware.CPUCores < 1 {
		t.Fatalf("worker did not report its normalized labels and hardware: %+v", card)
	}
	const peerID = "host:build-worker"
	credential, _, err := workerClient.MintPairedClient(ctx, "placement test")
	if err != nil {
		t.Fatal(err)
	}
	_, err = localClient.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{Host: kongproto.HostRecord{
		ID: peerID, Label: "Build worker", Endpoints: []string{findTCPListenerEndpoint(t, worker)}, Token: credential,
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitForMeshNodeOnline(t, ctx, localClient, peerID)
	root := t.TempDir()
	project, _, err := local.agent.AddProject("shared checkout", root)
	if err != nil {
		t.Fatal(err)
	}
	create := func(req *kongproto.DeviceRequirements) (string, error) {
		var out struct {
			Session agentproto.Session `json:"session"`
		}
		_, err := localClient.Call(ctx, "agent.session.create", map[string]any{
			"project_id": project.ID, "device_requirements": req,
		}, &out)
		return pathfmt.NormalizeServerID(out.Session.UserSelection.ServerID), err
	}
	for _, test := range []struct {
		name string
		req  *kongproto.DeviceRequirements
		want string
	}{
		{"default", nil, pathfmt.LocalServerID},
		{"both devices idle", &kongproto.DeviceRequirements{}, pathfmt.LocalServerID},
		{"worker labels and disk space", &kongproto.DeviceRequirements{Labels: []string{"IOS", "构建"}, MinFreeDiskBytes: 1}, peerID},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := create(test.req)
			if err != nil || got != test.want {
				t.Fatalf("execution device = %q, want %q; error %v", got, test.want, err)
			}
		})
	}
	count := len(local.agent.Index().Sessions)
	var apiErr *kongproto.APIError
	if _, err := create(&kongproto.DeviceRequirements{Labels: []string{"missing"}}); !errors.As(err, &apiErr) || apiErr.Code != kongproto.ErrCodeNoMatchingDevice || len(local.agent.Index().Sessions) != count {
		t.Fatalf("an unmatched requirement must return the placement error before creating a session: %v", err)
	}
	if _, err := local.selectTaskDevice(ctx, kongproto.DeviceRequirements{Labels: []string{"iOS"}}, filepath.Join(root, "missing")); err == nil {
		t.Fatal("a labeled device without the checkout was selected")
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
