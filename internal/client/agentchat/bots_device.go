package agentchat

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/deviceapps"
)

// deviceRunWait is how long an app of this device may take. The computer that
// asked waits a little longer.
const deviceRunWait = 35 * time.Second

// botDevice is the device this app runs on, whose own apps bots can use.
type botDevice struct {
	service deviceapps.Service
	name    func() string
	apps    agentproto.DeviceApps
	reading bool
	asking  string   // the app the system asks the user about
	done    []string // the last calls, since one can arrive on two connections
}

// UseDevice lets bots use the own apps of this device, which has name.
func (c *BotsController) UseDevice(name func() string, service deviceapps.Service) {
	c.device.name, c.device.service = name, service
}

// DeviceApps says where this device's own apps stand.
func (c *BotsController) DeviceApps() agentproto.DeviceApps { return c.device.apps }

// ClientID is this launch's ID, which a health report carries so the server
// knows which phone sent it.
func (c *BotsController) ClientID() string { return c.notices.clientID }

// AskingDeviceApp returns the app the system asks the user about now.
func (c *BotsController) AskingDeviceApp() string { return c.device.asking }

// ReadDeviceApps looks again what this device's own apps allow, which the user
// changes in the system's settings. OnDeviceApps hears of a change.
func (c *BotsController) ReadDeviceApps() {
	d := &c.device
	if d.service == nil || d.reading {
		return
	}
	d.reading = true
	c.host.RunAgentRPC(func() {
		apps := agentproto.DeviceAppsOf(d.service.Access())
		c.host.PostUIUpdate(func() {
			d.reading = false
			c.setDeviceApps(apps)
		})
	})
}

func (c *BotsController) setDeviceApps(apps agentproto.DeviceApps) {
	if c.device.apps == apps {
		return
	}
	c.device.apps = apps
	if c.OnDeviceApps != nil {
		c.OnDeviceApps()
	}
	c.host.InvalidateAllWindows()
}

// AllowDeviceApp has the system ask the user for an app, or opens its settings
// when they said no before. It runs on the main thread.
func (c *BotsController) AllowDeviceApp(app string) error {
	d := &c.device
	switch {
	case d.service == nil || d.asking != "":
		return nil
	case d.apps.Access(app) == agentproto.DeviceDenied:
		return d.service.OpenSettings(app)
	}
	d.asking = app
	c.host.RunAgentRPC(func() {
		// The user takes as long as they need.
		_, _ = d.service.Ask(context.Background(), app)
		apps := agentproto.DeviceAppsOf(d.service.Access())
		c.host.PostUIUpdate(func() {
			d.asking = ""
			c.setDeviceApps(apps)
			c.host.InvalidateAllWindows()
		})
	})
	return nil
}

// AsksHere reports whether a permission card is about this device. Kong has
// another client ID after a restart, so the device's name counts as well.
func (c *BotsController) AsksHere(ask agentproto.BotDeviceAsk) bool {
	return ask.ClientID == c.notices.clientID || c.device.name != nil && ask.Device == c.device.name() && ask.Platform == runtime.GOOS
}

// handleDeviceCall uses an app of this device for a bot and answers the
// computer the bot works on.
func (c *BotsController) handleDeviceCall(serverID string, raw json.RawMessage) {
	d := &c.device
	var call agentproto.BotDeviceCall
	if json.Unmarshal(raw, &call) != nil || call.ClientID != c.notices.clientID || slices.Contains(d.done, call.ID) {
		return
	}
	d.done = append(d.done[max(0, len(d.done)-31):], call.ID)
	c.host.RunAgentRPC(func() {
		out := agentproto.BotDeviceAnswerInput{ID: call.ID}
		switch answer, err := c.runDeviceApp(call); {
		case err != nil:
			out.Problem = "the device could not do it: " + err.Error()
		case answer.Problem != "":
			out.Problem = answer.Problem
		case !json.Valid([]byte(answer.Result)):
			out.Problem = "the device gave no readable answer"
		default:
			out.Result = json.RawMessage(answer.Result)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Without an answer the bot hears that the device was silent.
		_ = c.host.CallServerNode(ctx, c.host.NormalizeServerID(serverID), "agent.bots.device.answer", out, nil)
	})
}

func (c *BotsController) runDeviceApp(call agentproto.BotDeviceCall) (deviceapps.Answer, error) {
	if c.device.service == nil {
		return deviceapps.Answer{Problem: "this device has no such app"}, nil
	}
	args := strings.TrimSpace(string(call.Args))
	if args == "" || args == "null" {
		args = "{}"
	}
	ctx, cancel := context.WithTimeout(context.Background(), deviceRunWait)
	defer cancel()
	return c.device.service.Run(ctx, call.App, call.Action, args)
}
