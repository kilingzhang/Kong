package main

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// A nearby device asks to join: the question reaches the app from this
// device's server, shows over the main window with the number the asking
// device shows, and the person's click adds the devices to each other. Two
// real servers and the app, end to end (docs/specs/devices.md 2.3).
func TestAskQuestionShowsInTheAppAndJoinAddsTheDevices(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	events := make(chan kongrpc.SequencedEvent, 256)
	_, cliA, bootA, _ := startIsolatedTestKongdWithShell(t, func(ev kongrpc.SequencedEvent) {
		select {
		case events <- ev:
		default:
		}
	})
	_, cliB, _, _ := startIsolatedTestKongdWithShell(t, nil)
	a.server.Client, a.server.Connected, a.server.Status = cliA, true, bootA.ServerStatus
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(cliA), localServerID, "Local", "local", 0)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stA, stB := linkedTestStatus(t, ctx, cliA), linkedTestStatus(t, ctx, cliB)
	cardA, keyB := *stA.NodeCard, stB.NodeCard.DeviceKey()

	type started struct {
		ask kongproto.DevicesAskOutgoing
		err error
	}
	asked := make(chan started, 1)
	go func() {
		ask, err := cliB.DevicesAskStart(ctx, cardA)
		asked <- started{ask, err}
	}()

	tt := testpreview.NewTester(t, a.view, 1280, 800)
	tx := a.msg()
	dev := a.subsystems.devices
	pump := func() {
		for {
			select {
			case ev := <-events:
				a.gwMgr().HandleGatewayClientEvent(cliA, ev)
			default:
				tt.Frame()
				return
			}
		}
	}
	waitUntil(t, 30*time.Second, func() bool {
		pump()
		return len(dev.Ask.Asks.Questions) == 1
	})
	var ask kongproto.DevicesAskOutgoing
	select {
	case s := <-asked:
		if s.err != nil {
			t.Fatalf("B asks A: %v", s.err)
		}
		ask = s.ask
	case <-ctx.Done():
		t.Fatal("B's ask never got its number")
	}
	q := dev.Ask.Asks.Questions[0]
	if q.Device != keyB || !q.Joining || q.Number != ask.Number || !ask.Joining {
		t.Fatalf("question %+v, ask %+v", q, ask)
	}
	tt.Advance(400 * time.Millisecond)
	pump()
	number := kongproto.FormatAskNumber(q.Number)
	title := tx.DevicesQuestionJoinTitle(q.Name)
	if !tt.HasText(title) || !tt.HasText(number) {
		t.Fatalf("the main window does not show the question %q with %s: %v", title, number, tt.Texts())
	}
	click(t, tt, tx.DevicesQuestionJoin())

	for !ask.Done() {
		next, err := cliB.DevicesAskWait(ctx, ask.ID)
		if err != nil {
			t.Fatal(err)
		}
		ask = next
	}
	if ask.State != kongproto.AskAdded {
		t.Fatalf("B's ask ended %+v", ask)
	}
	var list kongproto.DevicesListOutput
	if err := cliA.Call(ctx, kongproto.DevicesListMethod, struct{}{}, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range list.Devices {
		if e.Key == keyB && !e.Removed && e.AddedVia == kongproto.DeviceAddedNearby {
			found = true
		}
	}
	if !found {
		t.Fatalf("A's list after Join: %+v", list.Devices)
	}
	waitUntil(t, 10*time.Second, func() bool {
		pump()
		return len(dev.Ask.Asks.Questions) == 0 && !tt.HasText(number)
	})
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.DevicesQuestionJoin()); ok {
		t.Fatal("the question stays open after Join")
	}
}
