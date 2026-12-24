package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/deviceapps"
)

// testDevice is a device whose user allows what they are asked for.
type testDevice struct {
	access map[string]string
	ran    []string
	opened []string
	answer deviceapps.Answer
	err    error
}

func (d *testDevice) Access() map[string]string { return d.access }
func (d *testDevice) Ask(_ context.Context, app string) (string, error) {
	d.access = map[string]string{app: agentproto.DeviceAllowed}
	return agentproto.DeviceAllowed, nil
}
func (d *testDevice) OpenSettings(app string) error { d.opened = append(d.opened, app); return nil }
func (d *testDevice) Run(_ context.Context, app, action, args string) (deviceapps.Answer, error) {
	d.ran = append(d.ran, app+" "+action+" "+args)
	return d.answer, d.err
}
func (d *testDevice) WatchHealth(func()) io.Closer { return io.NopCloser(nil) }

func (d *testDevice) ReportsData() bool { return true }

func TestBotsUseThisDevicesApps(t *testing.T) {
	h := &botsTestHost{t: t, hosts: []string{"game"}, lists: map[string]agentproto.BotListResult{"game": {Bots: []agentproto.BotView{testBot("g", 2, nil)}}}}
	c := NewBotsController(h)
	d := &testDevice{access: map[string]string{"calendar": "ask", "contacts": "denied"}, answer: deviceapps.Answer{Result: `[1]`}}
	c.UseDevice(func() string { return "Studio" }, d)
	changed := 0
	c.OnDeviceApps = func() { changed++ }

	// Computers with bots hear of the apps, and again once the user allowed one.
	c.ReadDeviceApps()
	c.ReadDeviceApps()
	now := time.Unix(1000, 0)
	c.ReportPresence(now, BotPresence{Focused: true})
	if err := c.AllowDeviceApp("contacts"); err != nil || !slices.Equal(d.opened, []string{"contacts"}) {
		t.Fatalf("settings opened for %q, %v", d.opened, err)
	}
	_ = c.AllowDeviceApp("calendar")
	c.ReportPresence(now.Add(time.Second), BotPresence{Focused: true})
	var told []agentproto.BotPresenceInput
	for _, call := range h.calls {
		if raw, ok := strings.CutPrefix(call, "game presence "); ok {
			var in agentproto.BotPresenceInput
			_ = json.Unmarshal([]byte(raw), &in)
			told = append(told, in)
		}
	}
	if changed != 2 || len(told) != 2 || told[0].Device != "Studio" || told[0].Apps.Calendar != "ask" || told[1].Apps.Calendar != "allowed" {
		t.Fatalf("changed %d times, told %+v", changed, told)
	}
	for _, ask := range []struct {
		in   agentproto.BotDeviceAsk
		here bool
	}{
		{agentproto.BotDeviceAsk{ClientID: told[0].ClientID}, true},
		{agentproto.BotDeviceAsk{ClientID: "before", Device: "Studio", Platform: runtime.GOOS}, true},
		{agentproto.BotDeviceAsk{ClientID: "phone", Device: "Studio", Platform: "other"}, false},
		{agentproto.BotDeviceAsk{ClientID: "phone", Device: "Ann's iPhone", Platform: "ios"}, false},
	} {
		if c.AsksHere(ask.in) != ask.here {
			t.Errorf("%+v here = %v", ask.in, !ask.here)
		}
	}

	// A call runs once, here only, and the bot's computer hears what came of it.
	call := func(id, client string) string {
		h.calls = nil
		raw, _ := json.Marshal(agentproto.BotDeviceCall{ID: id, ClientID: client, App: "calendar", Action: "list"})
		if c.HandleServerEvent("game", "agent_bot_device_call", raw) {
			t.Fatal("a call does not change the bot list")
		}
		return strings.Join(h.calls, "\n")
	}
	if got := call("1", told[0].ClientID); got != `game device.answer {"id":"1","result":[1]}` {
		t.Fatalf("answer = %s", got)
	}
	if call("1", told[0].ClientID) != "" || call("2", "other") != "" || !slices.Equal(d.ran, []string{"calendar list {}"}) {
		t.Fatalf("ran %q", d.ran)
	}
	d.answer = deviceapps.Answer{Problem: "no such day"}
	if got := call("3", told[0].ClientID); !strings.Contains(got, `"problem":"no such day"`) {
		t.Fatalf("problem = %s", got)
	}
	d.answer, d.err = deviceapps.Answer{}, errors.New("gone")
	if got := call("4", told[0].ClientID); !strings.Contains(got, "could not do it: gone") {
		t.Fatalf("error = %s", got)
	}
}
