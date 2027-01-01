package chat

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const botDeviceSource = "bot_device_card"

// device asks the user to let Kong use an app of one of their devices. They
// answer there, so on their other devices the card says where.
func (r botRow) device() {
	tx, bots, about := r.Tx, r.Host.Bots(), live.Of(r.about)
	app := about().Device.App
	access := func() string {
		if ask := *about().Device; bots.AsksHere(ask) {
			return bots.DeviceApps().Access(ask.App)
		}
		return ""
	}
	r.botCard(botCard{
		key: r.Item.ID, fresh: r.fresh(),
		lead: func() { kit.RenderDeviceAppTile(app, 36) },
		says: func() botCardSays {
			ask, can := *about().Device, access()
			now := botCardSays{over: tx.BotsDeviceNeeds(), title: tx.BotsDeviceApp(tx.DeviceApp(app), ask.Device)}
			switch {
			case ask.Allowed, can == agentproto.DeviceAllowed:
				now.over, now.ended, now.good = "", tx.DeviceAllowed(), true
			case can == agentproto.DeviceAsk:
				now.text = tx.DeviceAppWhy(app)
			case can == agentproto.DeviceDenied:
				now.text = tx.BotsDeviceWasDenied()
			default:
				now.text = tx.BotsDeviceElsewhere(ask.Device)
			}
			return now
		},
		buttons: func() []cardButton {
			action := ""
			switch access() {
			case agentproto.DeviceAsk:
				action = tx.DeviceAllow()
			case agentproto.DeviceDenied:
				action = tx.DeviceOpenSettings()
			default:
				return nil
			}
			return []cardButton{{r.Item.ID + "-go", action, true, func() bool { return bots.AskingDeviceApp() != "" }, func() { _ = bots.AllowDeviceApp(app) }}}
		},
	})
}
