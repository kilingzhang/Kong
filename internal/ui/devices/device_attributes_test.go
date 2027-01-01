package devices

import (
	"context"
	"errors"
	"kong/internal/ui/live"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

type deviceAttributesTestHost struct {
	*fakeHost
	apply chan func()
}

func (h *deviceAttributesTestHost) RunHubUIUpdate(apply func()) { h.apply <- apply }

func TestDeviceAttributesUseNodeCardAndMeshUpdates(t *testing.T) {
	host := newFakeHost()
	card := kongproto.NodeCard{HostID: "build-mac", Hardware: &kongproto.DeviceHardware{
		Model: "Mac Studio", Chip: "M4 Max", GPU: "Apple GPU", CPUCores: 16, MemoryBytes: 64 << 30,
	}, Labels: []string{"build", "quiet"}}
	host.meshNodes = []kongrpc.MeshNodeSummary{{ID: "peer", NodeCard: &card}}
	controller := New(host)
	view := deviceNodeView{serverID: "peer", connected: live.Just(true)}
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			controller.renderDeviceAttributes(kit.Colors(false), s.Hex("#ffffff"), host.Tx(), view)
		})
	}, 360, 900)
	if tester.HasText("Mac Studio") {
		t.Fatalf("hardware details must stay collapsed until the summary row is opened: %v", tester.Texts())
	}
	if !tester.HasText("M4 Max · 64 GiB") {
		t.Fatalf("missing collapsed summary: %v", tester.Texts())
	}
	if err := tester.Click(host.Tx().DeviceAttributesTitle()); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"Mac Studio", "M4 Max", "Apple GPU", "16", "64 GiB", "build", "quiet"} {
		if !tester.HasText(value) {
			t.Fatalf("missing actual attribute %q: %v", value, tester.Texts())
		}
	}
	updated := card
	updated.Labels = []string{"studio"}
	host.meshNodes[0].NodeCard = &updated
	tester.Frame()
	if !tester.HasText("studio") || tester.HasText("quiet") {
		t.Fatalf("mesh update did not refresh labels: %v", tester.Texts())
	}
}

func TestDeviceAttributesLabelsSaveOnOwningHost(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[failure], func(t *testing.T) {
			host := &deviceAttributesTestHost{fakeHost: newFakeHost(), apply: make(chan func(), 1)}
			host.callServerNodeFn = func(_ context.Context, serverID, method string, params, out any) error {
				if serverID != "peer" || method != "mesh.device.labels.set" {
					t.Errorf("wrong owning-host RPC: %q %q", serverID, method)
				}
				labels := params.(map[string]any)["labels"].([]string)
				if labels == nil || len(labels) != 0 {
					t.Errorf("clearing labels must send an empty array, got %#v", labels)
				}
				if failure {
					return errors.New("permission denied")
				}
				*out.(*kongproto.NodeCard) = kongproto.NodeCard{HostID: "peer", Labels: []string{}}
				return nil
			}
			host.meshNodes = []kongrpc.MeshNodeSummary{{ID: "peer", NodeCard: &kongproto.NodeCard{Labels: []string{"build"}}}}
			controller := New(host)
			draft := deviceLabelsDraft{Dirty: true}
			controller.saveDeviceLabels("peer", &draft)
			select {
			case apply := <-host.apply:
				apply()
			case <-time.After(3 * time.Second):
				t.Fatal("label RPC did not finish")
			}
			if draft.Saving {
				t.Fatal("save did not settle")
			}
			if failure {
				if !draft.Dirty || draft.Err == "" || !slices.Equal(host.meshNodes[0].NodeCard.Labels, []string{"build"}) {
					t.Fatalf("failed save must preserve edits and node card: %+v", draft)
				}
			} else if draft.Dirty || draft.Err != "" || len(host.meshNodes[0].NodeCard.Labels) != 0 {
				t.Fatalf("successful save must adopt returned card: %+v", draft)
			}
		})
	}
}

func TestDeviceAttributesLabelEditing(t *testing.T) {
	host := newFakeHost()
	controller := New(host)
	card := kongproto.NodeCard{Labels: []string{"build"}}
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			controller.renderDeviceLabels(kit.Colors(false), host.Tx(), deviceNodeView{serverID: "peer", connected: live.Just(true)}, live.Just(&card))
		})
	}, 360, 556)
	if err := tester.Click(host.Tx().DeviceLabelsNew()); err != nil {
		t.Fatal(err)
	}
	tester.Type("quiet")
	if err := tester.Click(host.Tx().DeviceLabelsAdd()); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText("quiet") || !slices.Equal(card.Labels, []string{"build"}) {
		t.Fatal("label edits must remain a draft until saved")
	}
	if err := tester.Click(host.Tx().DeviceLabelsCancel()); err != nil {
		t.Fatal(err)
	}
	if tester.HasText("quiet") || !tester.HasText("build") {
		t.Fatal("discard did not restore node card labels")
	}
}
