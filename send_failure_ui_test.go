package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func buildBoxCard(status string) kongproto.NodeCard {
	card := kongproto.NodeCard{HostID: deviceTestHostID, Label: "build-box", Platform: "darwin", UpdatedAtMs: time.Now().UnixMilli()}
	card.Capabilities.OS = "darwin"
	card.Capabilities.AttachedWorkspaceStatus = status
	card.Capabilities.SupportsAttachedWorkspace = status == kongproto.AttachedWorkspaceStatusReady
	return card
}

func refusal(code, message string) FakeGatewayHandler {
	return func(context.Context, string, json.RawMessage) (any, error) {
		return nil, kongproto.NewAPIError(code, 409, message)
	}
}

func (d *devicePair) shows(text string) {
	d.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if d.tt.Frame(); d.tt.HasText(text) {
			return
		}
		if time.Now().After(deadline) {
			d.Fatalf("missing %q, texts=%v", text, d.tt.Texts())
		}
	}
}

// holds checks that the message came back into the message box.
func (d *devicePair) holds(want string) {
	d.Helper()
	if got, ok := d.box(d.a.tx().AgentComposerPlaceholder()); !ok || got != want {
		d.Fatalf("the message box holds %q, want %q", got, want)
	}
}

func (d *devicePair) showsNot(text string) {
	d.Helper()
	if d.tt.Frame(); d.tt.HasText(text) {
		d.Fatalf("still shows %q", text)
	}
}

// TestAChatThatCannotStartSaysWhy: the message comes back with the reason
// beside it, whatever the agent, and with Set Up when that is file access.
func TestAChatThatCannotStartSaysWhy(t *testing.T) {
	d := newDevicePair(t)
	tx := d.a.tx()
	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusFSKitDisabled))
	d.gw.Handle("agent.session.create", refusal(kongproto.ErrCodeMountUnavailable, "mount_unavailable: fskit_disabled"))
	asked := make(chan string, 1)
	d.gw.Handle("wsfs.open_settings", func(_ context.Context, node string, _ json.RawMessage) (any, error) {
		asked <- node
		return kongproto.WSFSOpenSettingsOutput{Opened: true}, nil
	})
	d.runOn(tx.DevicePlacementThisDevice(), "build-box")
	d.showsModel("Default Model · Medium")
	d.pick(agentproto.EngineClaude, "opus-remote")
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
	why := tx.ChatSendNeedsFileAccessFmt("build-box")
	d.shows(why)
	d.holds("Build the ledger")
	d.snapshot("send-failure-new-chat")

	// What another agent reports does not take it away.
	d.a.chatCtrl().ApplyCodexStatus(localServerID, agentproto.DaemonStatus{Running: true})
	d.shows(why)

	// Closed, it stays closed, and the next failure shows again.
	click(t, d.tt, tx.AgentDismissNotice())
	d.showsNot(why)
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
	d.shows(why)

	click(t, d.tt, tx.RunElsewhereSetUp())
	select {
	case node := <-asked:
		if node != deviceTestNodeID {
			t.Fatalf("Set Up went to %s", node)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Set Up asked nobody")
	}
	d.shows(why)
	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusReady))
	d.showsNot(why)
	d.holds("Build the ledger")
}

// TestAFailureBelongsToThePickedDevice: it is gone once the chat is meant for
// another device, and a device whose access is on is not asked to set it up.
func TestAFailureBelongsToThePickedDevice(t *testing.T) {
	d := newDevicePair(t)
	tx := d.a.tx()
	d.gw.Handle("agent.session.create", refusal(kongproto.ErrCodeMountUnavailable, "mount_unavailable: fskit_disabled"))
	d.runOn(tx.DevicePlacementThisDevice(), "build-box")
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
	d.shows(tx.ChatSendFilesDidNotOpenFmt("build-box"))
	if _, ok := d.tt.AccessByRole(ui.RoleButton, tx.RunElsewhereSetUp()); ok {
		t.Fatal("a device with file access offers Set Up")
	}
	// It had not said yet that its access was turned off.
	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusFSKitDisabled))
	d.shows(tx.ChatSendNeedsFileAccessFmt("build-box"))
	d.runOn("build-box", tx.DevicePlacementThisDevice())
	d.showsNot(tx.ChatSendNeedsFileAccessFmt("build-box"))
	d.holds("Build the ledger")

	d.gw.Handle("agent.session.create", refusal(kongproto.ErrCodeBadRequest, "The folder is gone."))
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
	d.shows(tx.ChatSendFailedFmt("The folder is gone."))
	d.snapshot("send-failure-other-reason")
}

// TestAMessageThatDidNotGoOutSaysWhy: the reason outlasts what the server
// says of the chat, which never got the message.
func TestAMessageThatDidNotGoOutSaysWhy(t *testing.T) {
	for _, tc := range []struct{ name, method, status string }{
		{"idle", "agent.turn.start", "idle"},
		{"working", "agent.turn.steer", "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevicePair(t)
			tx := d.a.tx()
			d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusFSKitDisabled))
			d.gw.Handle(tc.method, refusal(kongproto.ErrCodeMountUnavailable, "mount_unavailable: fskit_disabled"))
			sess := sentSession("sess-remote", deviceTestProj, "Remote work", deviceTestThisHostID)
			sess.Status = tc.status
			d.gw.Handle("agent.session.attach", func(context.Context, string, json.RawMessage) (any, error) {
				return agentproto.HydrateResult{Session: sess}, nil
			})
			d.openRemoteWork()
			d.livesOnBuildBox(sess)
			d.tt.Frame()
			d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
			why := tx.ChatSendNeedsFileAccessFmt("build-box")
			d.shows(why)
			sess.Title = "Renamed work"
			d.a.gwMgr().RecordServerAgentIndex(deviceTestNodeID, agentproto.IndexSnapshot{Revision: 9, Sessions: []agentproto.Session{sess}})
			d.shows(why)
			d.holds("Build the ledger")
			d.snapshot("send-failure-chat-" + tc.name)
			d.gw.Handle(tc.method, func(context.Context, string, json.RawMessage) (any, error) {
				return map[string]any{"turn_id": "turn-1", "session": sess, "dispatched": true}, nil
			})
			d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
			d.showsNot(why)
		})
	}
}

// TestAFailureInAHiddenChatIsTold: nobody looks at the chat, so a toast says
// which one it was.
func TestAFailureInAHiddenChatIsTold(t *testing.T) {
	d := newDevicePair(t)
	tx := d.a.tx()
	d.openRemoteWork()
	d.gw.Handle("agent.turn.start", func(context.Context, string, json.RawMessage) (any, error) {
		d.a.chatCtrl().SwitchChatBlockToDraft(d.blk, deviceTestProj)
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "The folder is gone.")
	})
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
	want := tx.ChatSendFailedFmt("The folder is gone.")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		d.tt.Frame()
		if texts := strings.Join(d.tt.Texts(), "\n"); strings.Contains(texts, want) && strings.Contains(texts, "Remote work") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("nothing said so, texts=%v", d.tt.Texts())
		}
	}
	d.a.chatCtrl().SwitchBlockSession(d.blk, "@"+deviceTestNodeID+"/sess-remote")
	d.shows(want)
	d.holds("Build the ledger")
}

// TestSendFailureOnAPhone: the reason wraps, and Set Up stays within reach.
func TestSendFailureOnAPhone(t *testing.T) {
	d := newDevicePair(t)
	d.a.prefs.Interface.Language = "zh-Hans"
	d.a.setLanguage("zh-Hans")
	tx := d.a.tx()
	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusFSKitDisabled))
	d.gw.Handle("agent.session.create", refusal(kongproto.ErrCodeMountUnavailable, "mount_unavailable: fskit_disabled"))
	d.runOn(tx.DevicePlacementThisDevice(), "build-box")
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
	d.a.win = nil
	tt := ui.NewTesterWith(d.a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	t.Cleanup(tt.Close)
	tt.Frame()
	tt.Frame()
	saveUITesterRenderSnapshot(t, tt, "send-failure-phone")
	setUp, ok := tt.AccessByRole(ui.RoleButton, tx.RunElsewhereSetUp())
	if !ok || !tt.HasText(tx.ChatSendNeedsFileAccessFmt("build-box")) {
		t.Fatalf("the phone does not say why, texts=%v", tt.Texts())
	}
	if setUp.Bounds.X < 0 || setUp.Bounds.X+setUp.Bounds.W > 393 || setUp.Bounds.H < 28 {
		t.Fatalf("Set Up is out of reach: %+v", setUp.Bounds)
	}
}

// TestAChatSaysThatItsComputerCannotOpenTheFiles: macOS turned file access
// off on the computer of a chat whose project is on another one
// (docs/incidents/2026-12-26-an-update-emptied-the-project-folders.md). The
// chat says so with Set Up while nothing was sent yet, a refused message says
// it in its place, and it is gone once file access is on again.
func TestAChatSaysThatItsComputerCannotOpenTheFiles(t *testing.T) {
	d := newDevicePair(t)
	tx := d.a.tx()
	asked := make(chan string, 1)
	d.gw.Handle("wsfs.open_settings", func(_ context.Context, node string, _ json.RawMessage) (any, error) {
		asked <- node
		return kongproto.WSFSOpenSettingsOutput{Opened: true}, nil
	})
	d.openRemoteWork()
	why := tx.ChatFilesOffFmt("build-box")
	d.showsNot(why)
	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusFSKitDisabled))
	d.shows(why)
	d.snapshot("files-off-chat")

	click(t, d.tt, tx.RunElsewhereSetUp())
	select {
	case node := <-asked:
		if node != deviceTestNodeID {
			t.Fatalf("Set Up went to %s", node)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Set Up asked nobody")
	}
	d.shows(why)

	d.gw.Handle("agent.turn.start", refusal(kongproto.ErrCodeMountUnavailable, "mount_unavailable: fskit_disabled"))
	d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Build the ledger")
	d.shows(tx.ChatSendNeedsFileAccessFmt("build-box"))
	d.showsNot(why)

	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusReady))
	d.showsNot(tx.ChatSendNeedsFileAccessFmt("build-box"))
	d.showsNot(why)
}

// TestThisComputerSaysAtOnceThatItCannotOpenTheFiles: the server of this app
// says that its file access is off, and a chat here in a project of another
// computer shows it without waiting for the next status.
func TestThisComputerSaysAtOnceThatItCannotOpenTheFiles(t *testing.T) {
	here := sentSession("sess-here", deviceTestProj, "Work here", deviceTestHostID)
	d := newDevicePair(t, here)
	tx := d.a.tx()
	card := buildBoxCard(kongproto.AttachedWorkspaceStatusFSKitDisabled)
	card.HostID = deviceTestThisHostID
	// The test's own computer goes by the name of the machine it runs on.
	why := tx.ChatFilesOffFmt(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), d.a.gwMgr().ServerLabelOrEmpty(localServerID)))
	d.tt.Frame()
	d.showsNot(tx.RunElsewhereSetUp())
	raw, _ := json.Marshal(card)
	d.a.gwMgr().HandleGatewaySequencedEvent(d.a.server.Gen, kongrpc.SequencedEvent{Type: "node_card_changed", Data: raw})
	d.shows(why)
	if _, ok := d.tt.AccessByRole(ui.RoleButton, tx.RunElsewhereSetUp()); !ok {
		t.Fatalf("no Set Up, texts=%v", d.tt.Texts())
	}

	// A chat in a project of this computer needs no folder of another one.
	own := sentSession("sess-own", deviceTestProj, "Own work", "")
	d.a.gwMgr().RecordServerAgentIndex(localServerID, agentproto.IndexSnapshot{Revision: 5, Sessions: []agentproto.Session{here, own}})
	d.a.chatCtrl().SwitchBlockSession(d.blk, own.ID)
	d.showsNot(why)
}

// TestAChatSaysThatItsComputerRunsOutOfOpenFiles
// (docs/incidents/2026-12-28-shared-folders-used-every-file-handle.md): while
// there is still time, with the way to that computer's page.
func TestAChatSaysThatItsComputerRunsOutOfOpenFiles(t *testing.T) {
	d := newDevicePair(t)
	tx := d.a.tx()
	d.openRemoteWork()
	why := tx.ChatOpenFilesLowFmt("build-box")
	d.showsNot(why)
	card := buildBoxCard(kongproto.AttachedWorkspaceStatusReady)
	card.Capabilities.OpenFilesLow = true
	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, card)
	d.shows(why)
	d.snapshot("open-files-low-chat")
	if _, ok := d.tt.AccessByRole(ui.RoleButton, tx.ChatDevicePage()); !ok {
		t.Fatalf("no way to the computer's page, texts=%v", d.tt.Texts())
	}
	d.a.gwMgr().ApplyDeviceNodeCard(deviceTestNodeID, buildBoxCard(kongproto.AttachedWorkspaceStatusReady))
	d.showsNot(why)
}
