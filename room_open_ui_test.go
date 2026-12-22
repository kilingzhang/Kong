package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// roomSheetPair is a Mac with Codex alone and build-box with Codex and Claude
// Code, beside a Mac whose file access is off and a PC that cannot open
// another computer's files.
func roomSheetPair(t *testing.T, sessions ...agentproto.Session) (*devicePair, chan map[string]any) {
	t.Helper()
	var others []kongrpc.MeshNodeSummary
	for label, status := range map[string]string{
		"studio": kongproto.AttachedWorkspaceStatusFSKitDisabled, "old-pc": kongproto.AttachedWorkspaceStatusUnsupportedOS,
	} {
		card := kongproto.NodeCard{HostID: "hostid:" + label, Label: label}
		card.Capabilities.AttachedWorkspaceStatus = status
		others = append(others, kongrpc.MeshNodeSummary{ID: "host:" + label, HostID: card.HostID, Label: label, Online: true, NodeCard: &card})
	}
	d := newDevicePairWith(t, others, sessions...)
	opens := make(chan map[string]any, 1)
	d.gw.Handle("agent.room.open", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in map[string]any
		_ = json.Unmarshal(raw, &in)
		opens <- in
		return nil, context.Canceled
	})
	return d, opens
}

// until draws until ok holds.
func (d *devicePair) until(what string, ok func() bool) {
	d.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			d.Fatalf("never: %s; texts=%v", what, d.tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
		d.tt.Frame()
	}
}

func (d *devicePair) buttons(part string) (n int) {
	d.tt.Frame()
	for _, info := range d.tt.AccessAll() {
		if strings.Contains(info.Name, part) && info.Bounds.H > 0 && info.Role != ui.RoleText {
			n++
		}
	}
	return n
}

// TestTheSheetPicksAgentsOfAComputer: a member is an agent, a model, and a
// computer; moved to another computer it keeps what that one has, and what
// the sheet shows is what it asks for (docs/specs/hive.md 7.1).
func TestTheSheetPicksAgentsOfAComputer(t *testing.T) {
	d, opens := roomSheetPair(t)
	tx := d.a.msg()
	d.a.roomUI().OpenNew(deviceTestProj, "", "Build the ledger")
	here := tx.RoomOnProjectComputer() + " ▾"
	d.until("two members on the project's computer", func() bool { return d.buttons(here) == 2 })
	d.snapshot("room-sheet-computers")

	click(d.T, d.tt, here)
	menu := d.tt.Menu()
	has := func(part string) bool {
		return slices.ContainsFunc(menu, func(line string) bool { return strings.Contains(line, part) })
	}
	if !has("build-box") || !has("studio · "+tx.RunElsewhereNeedsAccess()) || !has("old-pc · ") {
		t.Fatalf("the computers are %v", menu)
	}
	if err := d.tt.ChooseMenuItem("build-box"); err != nil {
		t.Fatal(err)
	}
	d.until("the member moves to build-box", func() bool { return d.buttons(tx.RoomOnComputerFmt("build-box")) == 1 })
	d.snapshot("room-sheet-moved")

	click(d.T, d.tt, tx.RoomOpenOK())
	select {
	case in := <-opens:
		raw, _ := json.Marshal(in["with"])
		if string(raw) != `[{"agent":"codex","computer":"`+deviceTestHostID+`"},{"agent":"codex"}]` {
			t.Fatalf("the sheet asked for %s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Start asked for nothing")
	}
}

// TestTheSheetSaysWhatKeepsAMemberOff: a computer without file access can be
// picked for its Set Up, and nothing starts until that is done.
func TestTheSheetSaysWhatKeepsAMemberOff(t *testing.T) {
	d, opens := roomSheetPair(t)
	asked := make(chan string, 1)
	d.gw.Handle("wsfs.open_settings", func(_ context.Context, node string, _ json.RawMessage) (any, error) {
		asked <- node
		return kongproto.WSFSOpenSettingsOutput{Opened: true}, nil
	})
	tx := d.a.msg()
	d.a.roomUI().OpenNew(deviceTestProj, "", "Build the ledger")
	here := tx.RoomOnProjectComputer() + " ▾"
	d.until("the members", func() bool { return d.buttons(here) == 2 })
	click(d.T, d.tt, here)
	if err := d.tt.ChooseMenuItem("studio · " + tx.RunElsewhereNeedsAccess()); err != nil {
		t.Fatalf("%v %v", err, d.tt.Menu())
	}
	d.until("Set Up shows", func() bool { return d.buttons(tx.RunElsewhereSetUp()) >= 1 })
	d.snapshot("room-sheet-needs-access")
	if err := d.tt.Click(tx.RoomOpenOK()); err == nil {
		d.tt.Frame()
	}
	select {
	case in := <-opens:
		t.Fatalf("a member that cannot start was asked for: %v", in)
	case <-time.After(100 * time.Millisecond):
	}
	click(d.T, d.tt, tx.RunElsewhereSetUp())
	select {
	case node := <-asked:
		if node != "host:studio" {
			t.Fatalf("Set Up went to %s", node)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Set Up asked nobody")
	}
	// The system there asks now, which the row says until file access is on.
	waiting := tx.DevicePlacementSetupWaitingFmt("studio")
	time.Sleep(100 * time.Millisecond)
	d.until("the row says where to go on", func() bool { return d.tt.HasText(waiting) && d.buttons(tx.RunElsewhereSetUp()) >= 1 })
}

// TestAChatsHiveStartsWithAnotherAgent: beside the chat's agent, the sheet
// offers one on a different engine when the computer has it.
func TestAChatsHiveStartsWithAnotherAgent(t *testing.T) {
	sess := agentproto.Session{ID: "s1", ProjectID: deviceTestProj, Title: "Ledger", Status: "idle", UserSelection: agentproto.NewUserSelectionProfile("claude", "", "", "")}
	d, opens := roomSheetPair(t, sess)
	tx := d.a.msg()
	d.a.roomUI().OpenNew(deviceTestProj, sess.ID, "Build the ledger")
	d.until("one member", func() bool { return d.buttons(tx.RoomOnProjectComputer()) == 1 })
	click(d.T, d.tt, tx.RoomMakeGroupOK())
	select {
	case in := <-opens:
		raw, _ := json.Marshal(in["with"])
		if string(raw) != `[{"agent":"codex"}]` {
			t.Fatalf("beside Claude the sheet asked for %s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("nothing was asked for")
	}
}

// TestARowNeverKeepsAnAgentTheComputerLacks: a member added before the
// computer said what it has starts on Codex, and goes over to what is there
// once that is known.
func TestARowNeverKeepsAnAgentTheComputerLacks(t *testing.T) {
	d, opens := roomSheetPair(t)
	tx := d.a.msg()
	d.a.roomUI().OpenNew(deviceTestProj, "", "Build the ledger")
	here := tx.RoomOnProjectComputer() + " ▾"
	d.until("the first members", func() bool { return d.buttons(here) == 2 })
	click(d.T, d.tt, tx.RoomAddMember())
	d.until("one more member", func() bool { return d.buttons(here) == 3 })

	stat := &d.a.chatCtrl().State.ProviderStat
	stat.Daemon, stat.DaemonLoaded = agentproto.DaemonStatus{}, true
	stat.Antigravity.Installed, stat.AntigravityLoaded = true, true
	d.tt.Frame()
	click(d.T, d.tt, tx.RoomOpenOK())
	select {
	case in := <-opens:
		raw, _ := json.Marshal(in["with"])
		if string(raw) != `[{"agent":"antigravity"},{"agent":"antigravity"},{"agent":"antigravity"}]` {
			t.Fatalf("the sheet asked for %s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Start asked for nothing")
	}
}
