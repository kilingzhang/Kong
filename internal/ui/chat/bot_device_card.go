package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const botDeviceSource = "bot_device_card"

// renderBotDevice asks the user to let Kong use an app of one of their
// devices. They answer there, so on their other devices the card says where.
func (a *Controller) renderBotDevice(c *ui.Context, args botTimelineRowArgs) {
	tx := args.Tx
	ask := *args.Item.SchedulerEvent.Bot.Device
	bots := a.Host.Bots()
	access := ""
	if bots.AsksHere(ask) {
		access = bots.DeviceApps().Access(ask.App)
	}
	card := botCard{
		key:   args.Item.ID,
		lead:  func() { kit.RenderDeviceAppTile(c, ask.App, 36) },
		title: tx.BotsDeviceApp(tx.DeviceApp(ask.App), ask.Device), text: tx.BotsDeviceElsewhere(ask.Device),
	}
	action := ""
	switch {
	case ask.Allowed, access == agentproto.DeviceAllowed:
		card.text, card.ended, card.good = "", tx.DeviceAllowed(), true
	case access == agentproto.DeviceAsk:
		card.text, action = tx.DeviceAppWhy(ask.App), tx.DeviceAllow()
	case access == agentproto.DeviceDenied:
		card.text, action = tx.BotsDeviceWasDenied(), tx.DeviceOpenSettings()
	}
	if card.ended == "" {
		card.over = tx.BotsDeviceNeeds()
	}
	if action != "" {
		card.buttons = func() {
			kit.ChatButton(c, args.Item.ID+"-go", action, true).Disabled(bots.AskingDeviceApp() != "").OnClick(func() {
				a.Host.TouchHapticSelection(c)
				_ = bots.AllowDeviceApp(ask.App)
			})
		}
	}
	a.renderBotCard(c, args, card)
}
