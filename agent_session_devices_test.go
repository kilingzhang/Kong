package main

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

const (
	devicesLaptopHostID = "hostid:57e1c0aa41963293253f83f9bd99d3a4"
	devicesLaptopNodeID = "host:peer-57e1c0aa41963293253f83f9bd99d3a4"
)

func sentSession(id, projectID, title, serverID string) agentproto.Session {
	now := time.Now().UnixMilli()
	return agentproto.Session{
		ID: id, ProjectID: projectID, Title: title, Status: "idle", MessageCount: 2, CreatedAt: now, UpdatedAt: now,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverCodex, ServerID: serverID},
	}
}

// newDeviceTrio adds a laptop with a project of its own to a devicePair. Its
// sessions run on the laptop, on build-box and on this Mac.
func newDeviceTrio(t *testing.T) *devicePair {
	t.Helper()
	ownCopy := sentSession("sess-own-copy", deviceTestProj, "Build with its own copy", deviceTestHostID)
	ownCopy.UserSelection.WorkspaceAttachMode = kongproto.WorkspaceAttachModeRemoteNative
	card := kongproto.NodeCard{HostID: devicesLaptopHostID, Label: "laptop", Platform: "darwin"}
	d := newDevicePairWith(t,
		[]kongrpc.MeshNodeSummary{{
			ID: devicesLaptopNodeID, HostID: devicesLaptopHostID, Label: "laptop", Online: true, NodeCard: &card,
		}},
		sentSession("sess-out", deviceTestProj, "Sent to the build box", deviceTestHostID),
		sentSession("sess-here", deviceTestProj, "All on this Mac", ""),
		ownCopy,
	)
	d.a.gwMgr().RecordServerAgentIndex(devicesLaptopNodeID, agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-site", Name: "Site", RootPath: "/Users/someone/Site"}},
		Sessions: []agentproto.Session{
			sentSession("sess-laptop", "proj-site", "All on the laptop", ""),
			sentSession("sess-both", "proj-site", "Laptop files, build box agent", deviceTestHostID),
			sentSession("sess-in", "proj-site", "Laptop files, agent on this Mac", "hostid:d578e8aac6faba342630ced4719f92d8"),
		},
	})
	d.tt.SetSize(1280, 800)
	d.tt.Frame()
	return d
}

func TestSessionsSayWhichComputerRunsTheAgentAndWhichHasTheFiles(t *testing.T) {
	d := newDeviceTrio(t)
	tx, here := d.a.msg(), d.a.gwMgr().ServerLabelOrEmpty(localServerID)
	if here == "" {
		here = tx.DevicePlacementThisDevice()
	}
	sent := func(agent, files string) kit.SessionDevices {
		return kit.SessionDevices{Files: files, Agent: agent, Engine: agentproto.EngineCodex, EngineLabel: "Codex", FilesHere: files == here}
	}
	want := map[string]struct {
		devices kit.SessionDevices
		tooltip string
	}{
		"sess-here":     {},
		"sess-out":      {sent("build-box", here), tx.SessionDevicesTooltip("Codex", "build-box", here)},
		"sess-own-copy": {sent("build-box", "build-box"), tx.SessionDevicesOwnCopy("Codex", "build-box")},
		"@" + devicesLaptopNodeID + "/sess-laptop": {kit.SessionDevices{Files: "laptop"}, tx.SessionDevicesOn("laptop")},
		"@" + devicesLaptopNodeID + "/sess-both":   {sent("build-box", "laptop"), tx.SessionDevicesTooltip("Codex", "build-box", "laptop")},
		"@" + devicesLaptopNodeID + "/sess-in":     {sent(here, "laptop"), tx.SessionDevicesTooltip("Codex", here, "laptop")},
	}
	seen := 0
	for _, sess := range d.a.chatCtrl().State.Index.Sessions {
		expected, ok := want[sess.ID]
		if !ok {
			t.Errorf("unexpected session %s", sess.ID)
			continue
		}
		seen++
		devices := d.a.chatCtrl().SessionDevices(tx, sess)
		if devices != expected.devices || expected.tooltip != "" && devices.Tooltip(tx) != expected.tooltip {
			t.Errorf("%s: %+v, %q, want %+v", sess.ID, devices, devices.Tooltip(tx), expected)
		}
	}
	if seen != len(want) {
		t.Errorf("checked %d sessions, want %d", seen, len(want))
	}
}

// An open chat names its devices only in the chip under the message box
// (docs/specs/devices.md 3.8): {device} › {project}, the device left out when
// it is this one, and "· on {device}" when another device runs the agent. The
// title bar names no device.
func TestOpenSessionNamesItsComputers(t *testing.T) {
	d := newDeviceTrio(t)
	tx := d.a.msg()
	both, laptop := tx.SessionDevicesTooltip("Codex", "build-box", "laptop"), tx.SessionDevicesOn("laptop")
	// The sidebar with the other sessions takes the first 288 points.
	shows := func(name string, top, bottom float32) bool {
		return slices.ContainsFunc(d.tt.AccessAll(), func(el ui.AccessInfo) bool {
			return el.Name == name && el.Bounds.X > 288 && el.Bounds.Y >= top && el.Bounds.Y < bottom
		})
	}
	for _, view := range []struct{ name, session, chip string }{
		{"devices-sent", "@" + devicesLaptopNodeID + "/sess-both", "laptop › Site · " + tx.ChatChipOn("build-box")},
		{"devices-remote", "@" + devicesLaptopNodeID + "/sess-laptop", "laptop › Site"},
		{"devices-local", "sess-here", "Kong"},
	} {
		d.a.chatCtrl().SwitchBlockSession(d.blk, view.session)
		for _, dark := range []bool{false, true} {
			d.tt.SetDark(dark)
			name := view.name
			if dark {
				name += "-dark"
			}
			d.snapshot(name)
		}
		if !shows(view.chip, 400, 800) {
			t.Errorf("%s: no chip %q under the message box, texts=%v", view.name, view.chip, d.tt.Texts())
		}
		for _, named := range []string{both, laptop, view.chip} {
			if shows(named, 0, 60) {
				t.Errorf("%s: the title bar says %q", view.name, named)
			}
		}
	}
}

// Stopping this Mac's server ends the turns it runs for other computers too.
func TestServerStopCountsAgentsThatRunHereForOthers(t *testing.T) {
	d := newDeviceTrio(t)
	count := func(running ...string) int {
		for i := range d.a.chatCtrl().State.Index.Sessions {
			sess := &d.a.chatCtrl().State.Index.Sessions[i]
			sess.Status = "idle"
			if slices.Contains(running, sess.ID) {
				sess.Status = "running"
			}
		}
		return d.a.gwMgr().RunningSessionCount()
	}
	laptop := "@" + devicesLaptopNodeID
	if got := count(laptop+"/sess-in", "sess-out", "sess-here"); got != 3 {
		t.Errorf("counted %d sessions, want the one that runs here for the laptop and both of this Mac", got)
	}
	if got := count(laptop+"/sess-both", laptop+"/sess-laptop"); got != 0 {
		t.Errorf("counted %d sessions that have nothing to do with this Mac", got)
	}
}
