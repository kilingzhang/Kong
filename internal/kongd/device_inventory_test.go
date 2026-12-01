//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"kong/internal/applecloud"
	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

func openDeviceInventoryTestServer(t *testing.T, root, hostID string) *Server {
	t.Helper()
	db, err := kongdb.OpenStateDir(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	server := &Server{db: db, cfg: daemonctl.Config{StateDir: root}, hostID: hostID, goMethods: make(map[string]goMethodEntry)}
	if err := server.initDeviceInventory(); err != nil {
		t.Fatal(err)
	}
	server.registerDeviceInventoryMethods()
	return server
}

func TestDeviceLabelsPersistRestartNoopAndLegacyConfig(t *testing.T) {
	root := t.TempDir()
	server := openDeviceInventoryTestServer(t, root, "node-a")
	registrar := &meshRegistrar{wake: make(chan struct{}, 1)}
	server.meshSync.meshRegistrar = registrar
	local := newControlConn(nil, 1, kongproto.Principal{}, nil)
	peer := newControlConn(nil, 1, kongproto.Principal{}, nil)
	server.clients = map[string]*clientState{
		"local": {ActiveConn: local},
		"peer":  {ActiveConn: peer, Info: &kongproto.ClientSelfInfo{Kind: "mesh_peer"}},
	}
	server.mu.Lock()
	before := server.currentNodeCardLocked()
	server.mu.Unlock()
	result, apiErr := server.goMethods["mesh.device.labels.set"].handler(context.Background(), kongproto.Principal{Transport: "internal"}, json.RawMessage(`{"labels":[" GPU ","gpu","构建"]}`))
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	card := result.(kongproto.NodeCard)
	if !reflect.DeepEqual(card.Labels, []string{"gpu", "构建"}) || card.UpdatedAtMs <= before.UpdatedAtMs || card.ContentDigest() == before.ContentDigest() {
		t.Fatalf("updated card = %+v", card)
	}
	select {
	case <-registrar.wake:
	default:
		t.Fatal("label change did not wake mesh publisher")
	}
	for _, connection := range []*controlConn{local, peer} {
		select {
		case raw := <-connection.outCh:
			var event kongproto.EventMessage
			var published kongproto.NodeCard
			if json.Unmarshal(raw, &event) != nil || event.Payload.Type != "node_card_changed" || json.Unmarshal(event.Payload.Payload, &published) != nil || !reflect.DeepEqual(published.Labels, card.Labels) {
				t.Fatalf("invalid mesh card event: %s", raw)
			}
		default:
			t.Fatal("label change was not broadcast immediately")
		}
	}
	stored, _, err := server.db.GetConfig(server.deviceLabelsKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := server.saveNodeConfigLocked(kongproto.NodeConfig{}); err != nil {
		t.Fatal(err)
	}
	noop, err := server.setDeviceLabels([]string{"构建", "GPU"})
	if err != nil || noop.UpdatedAtMs != card.UpdatedAtMs {
		t.Fatalf("identical update changed card: %+v, %v", noop, err)
	}
	storedAgain, _, err := server.db.GetConfig(server.deviceLabelsKey())
	if err != nil || !reflect.DeepEqual(stored, storedAgain) || len(registrar.wake) != 0 || len(local.outCh) != 0 || len(peer.outCh) != 0 {
		t.Fatal("identical update wrote storage or woke publisher")
	}
	if err := server.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := openDeviceInventoryTestServer(t, root, "node-a")
	restarted.mu.Lock()
	restoredCard := restarted.currentNodeCardLocked()
	restarted.mu.Unlock()
	if !reflect.DeepEqual(restoredCard.Labels, card.Labels) || !reflect.DeepEqual(restoredCard.Hardware, card.Hardware) {
		t.Fatalf("restart lost inventory: %+v", restoredCard)
	}
	assertDeviceInventoryMeshPublication(t, restarted, restoredCard)
	other := openDeviceInventoryTestServer(t, root, "node-b")
	if len(other.meshSync.device.labels) != 0 {
		t.Fatal("labels leaked across node identities")
	}
	if _, err := restarted.setDeviceLabels(nil); err != nil {
		t.Fatal(err)
	}
	if err := restarted.db.Close(); err != nil {
		t.Fatal(err)
	}
	cleared := openDeviceInventoryTestServer(t, root, "node-a")
	if len(cleared.meshSync.device.labels) != 0 {
		t.Fatal("label clearing did not survive restart")
	}
}

func assertDeviceInventoryMeshPublication(t *testing.T, server *Server, want kongproto.NodeCard) {
	t.Helper()
	zone := newInMemoryMeshZone()
	registrar := newMeshRegistrar(zone.client("inventory-test"), server.hostID, func(context.Context, string) (applecloud.CloudNodeEntry, string, error) {
		server.mu.Lock()
		card := server.currentNodeCardLocked()
		server.mu.Unlock()
		raw, err := json.Marshal(card)
		return applecloud.CloudNodeEntry{HostID: card.HostID, NodeCardJSON: string(raw), UpdatedAtMs: card.UpdatedAtMs}, card.ContentDigest(), err
	}, nil, nil)
	if err, _ := registrar.syncOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	zone.mu.Lock()
	entry := zone.byScope["inventory-test"][server.hostID]
	zone.mu.Unlock()
	var published kongproto.NodeCard
	if err := json.Unmarshal([]byte(entry.NodeCardJSON), &published); err != nil || !reflect.DeepEqual(published.Labels, want.Labels) || !reflect.DeepEqual(published.Hardware, want.Hardware) {
		t.Fatalf("restarted inventory was not published: %+v, %v", published, err)
	}
}

func TestDeviceInventoryRPCPermissionsAndValidation(t *testing.T) {
	server := openDeviceInventoryTestServer(t, t.TempDir(), "node")
	for _, method := range []string{"mesh.device.labels.set", "mesh.device.resources"} {
		if _, apiErr := server.goMethods[method].handler(context.Background(), kongproto.Principal{}, json.RawMessage(`{}`)); apiErr == nil || apiErr.Status != 403 {
			t.Fatalf("%s allowed anonymous caller: %v", method, apiErr)
		}
	}
	owner := kongproto.Principal{Transport: "internal"}
	for _, payload := range []string{`{}`, `null`, `{"labels":null}`, `{"labels":"gpu"}`} {
		if _, apiErr := server.goMethods["mesh.device.labels.set"].handler(context.Background(), owner, json.RawMessage(payload)); apiErr == nil || apiErr.Status != 400 {
			t.Fatalf("accepted invalid labels %s: %v", payload, apiErr)
		}
	}
	paired := kongproto.Principal{Kind: kongproto.PrincipalKindExternal, PairedClientID: "paired-device"}
	if _, apiErr := server.goMethods["mesh.device.labels.set"].handler(context.Background(), paired, json.RawMessage(`{"labels":[]}`)); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := server.goMethods["mesh.device.resources"].handler(context.Background(), paired, json.RawMessage(`{"project_root":3}`)); apiErr == nil || apiErr.Status != 400 {
		t.Fatalf("accepted invalid project root: %v", apiErr)
	}
}

func TestDeviceLabelsStorageFailureDoesNotPublish(t *testing.T) {
	server := openDeviceInventoryTestServer(t, t.TempDir(), "node")
	if _, err := server.setDeviceLabels([]string{"saved"}); err != nil {
		t.Fatal(err)
	}
	registrar := &meshRegistrar{wake: make(chan struct{}, 1)}
	server.meshSync.meshRegistrar = registrar
	if err := server.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := server.setDeviceLabels([]string{"not-saved"}); err == nil {
		t.Fatal("closed storage accepted labels")
	}
	if !reflect.DeepEqual(server.meshSync.device.labels, []string{"saved"}) || len(registrar.wake) != 0 {
		t.Fatal("failed save changed or published labels")
	}
}

func TestDeviceResourcesOnDemand(t *testing.T) {
	root := t.TempDir()
	server := openDeviceInventoryTestServer(t, root, "node")
	server.mu.Lock()
	before := server.currentNodeCardLocked()
	server.mu.Unlock()
	workspace := filepath.Join(root, "workspace")
	if got := server.localDeviceResources(workspace); got.WorkspaceAvailable || got.FreeDiskBytes != 0 {
		t.Fatalf("missing workspace was available: %+v", got)
	}
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	result, apiErr := server.goMethods["mesh.device.resources"].handler(context.Background(), kongproto.Principal{Transport: "internal"}, json.RawMessage(`{"project_root":`+strconv.Quote(workspace)+`}`))
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	got := result.(kongproto.DeviceResources)
	if !got.WorkspaceAvailable || got.FreeDiskBytes == 0 || got.ActiveTurns != 0 {
		t.Fatalf("live resources = %+v", got)
	}
	if err := os.Remove(workspace); err != nil {
		t.Fatal(err)
	}
	if server.localDeviceResources(workspace).WorkspaceAvailable {
		t.Fatal("query reused stale workspace availability")
	}
	file := filepath.Join(root, "not-directory")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if sample := server.localDeviceResources(file); sample.WorkspaceAvailable || sample.FreeDiskBytes != 0 {
		t.Fatalf("regular file accepted as workspace: %+v", sample)
	}
	if !server.localDeviceResources("").WorkspaceAvailable {
		t.Fatal("basic inventory did not use state filesystem")
	}
	server.mu.Lock()
	after := server.currentNodeCardLocked()
	server.mu.Unlock()
	if before.ContentDigest() != after.ContentDigest() || before.UpdatedAtMs != after.UpdatedAtMs {
		t.Fatal("resource queries changed static card")
	}
	t.Logf("hardware=%+v resources=%+v", server.meshSync.device.hardware, got)
}
