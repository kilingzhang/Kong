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
	devicesLaptopHostID = "hostid:c5c5c5c5d6d6d6d6e7e7e7e7f8f8f8f8"
	devicesLaptopNodeID = "host:peer-c5c5c5c5d6d6d6d6e7e7e7e7f8f8f8f8"
)

// sentSession is a chat with messages. projectHost names the computer of its
// project when the chat lives on another one.
func sentSession(id, projectID, title, projectHost string) agentproto.Session {
	now := time.Now().UnixMilli()
	return agentproto.Session{
		ID: id, ProjectID: projectID, ProjectHost: projectHost, Title: title, Status: "idle", MessageCount: 2, CreatedAt: now, UpdatedAt: now,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverCodex},
	}
}

// newDeviceTrio adds a laptop with a project of its own to a devicePair. The
// chats of its project live on the laptop, on build-box and on this Mac.
func newDeviceTrio(t *testing.T) *devicePair {
	t.Helper()
	card := kongproto.NodeCard{HostID: devicesLaptopHostID, Label: "laptop", Platform: "darwin"}
	d := newDevicePairWith(t,
		[]kongrpc.MeshNodeSummary{{
			ID: devicesLaptopNodeID, HostID: devicesLaptopHostID, Label: "laptop", Online: true, NodeCard: &card,
		}},
		sentSession("sess-here", deviceTestProj, "All on this Mac", ""),
		sentSession("sess-in", "proj-site", "Laptop files, agent on this Mac", devicesLaptopHostID),
	)
	d.a.gwMgr().RecordServerAgentIndex(devicesLaptopNodeID, agentproto.IndexSnapshot{
		Revision: 1,
		Projects: []agentproto.Project{{ID: "proj-site", Name: "Site", RootPath: "/Users/someone/Site"}},
		Sessions: []agentproto.Session{
			sentSession("sess-laptop", "proj-site", "All on the laptop", ""),
		},
	})
	d.livesOnBuildBox(
		sentSession("sess-out", deviceTestProj, "Sent to the build box", deviceTestThisHostID),
		sentSession("sess-both", "proj-site", "Laptop files, build box agent", devicesLaptopHostID),
	)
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
		"sess-here":                                {},
		"@" + deviceTestNodeID + "/sess-out":       {sent("build-box", here), tx.SessionDevicesTooltip("Codex", "build-box", here)},
		"@" + devicesLaptopNodeID + "/sess-laptop": {kit.SessionDevices{Files: "laptop", Engine: agentproto.EngineCodex, EngineLabel: "Codex"}, tx.SessionDevicesOn("laptop")},
		"@" + deviceTestNodeID + "/sess-both":      {sent("build-box", "laptop"), tx.SessionDevicesTooltip("Codex", "build-box", "laptop")},
		"sess-in":                                  {sent(here, "laptop"), tx.SessionDevicesTooltip("Codex", here, "laptop")},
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
		{"devices-sent", "@" + deviceTestNodeID + "/sess-both", "laptop › Site · " + tx.ChatChipOn("build-box")},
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

// Stopping this Mac's server ends the turns of the chats that live here, and
// takes the folder from those that work in one of this Mac.
func TestServerStopCountsWhatItInterrupts(t *testing.T) {
	d := newDeviceTrio(t)
	chat := func(id, projectID, projectHost string) agentproto.Session {
		return sentSession(id, projectID, id, projectHost)
	}
	laptop := "@" + devicesLaptopNodeID
	here := []agentproto.Session{
		chat("sess-here", deviceTestProj, ""),
		chat("sess-mine", laptop+"/proj-site", devicesLaptopHostID),
		chat(laptop+"/sess-theirs", deviceTestProj, deviceTestThisHostID),
	}
	elsewhere := []agentproto.Session{
		chat(laptop+"/sess-laptop", laptop+"/proj-site", ""),
		chat("@"+deviceTestNodeID+"/sess-far", laptop+"/proj-site", devicesLaptopHostID),
	}
	count := func(running []agentproto.Session) int {
		var sessions []agentproto.Session
		for _, sess := range slices.Concat(here, elsewhere) {
			if slices.ContainsFunc(running, func(r agentproto.Session) bool { return r.ID == sess.ID }) {
				sess.Status = "running"
			}
			sessions = append(sessions, sess)
		}
		d.a.chatCtrl().State.Index.Sessions = sessions
		return d.a.gwMgr().RunningSessionCount()
	}
	if got := count(here); got != 3 {
		t.Errorf("counted %d sessions, want the two that live here and the laptop's in a folder of this Mac", got)
	}
	if got := count(elsewhere); got != 0 {
		t.Errorf("counted %d sessions that have nothing to do with this Mac", got)
	}
}
