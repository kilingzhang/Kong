//go:build ios

package main

import (
	"cmp"
	"context"
	"encoding/json"

	"github.com/egoist/mygo/plugins/push"
)

// phoneAlertsSupported says that bots can alert this phone while Kong is closed.
const phoneAlertsSupported = true

// phoneAlertToken returns the token bots' home computers send alerts to. It
// asks for nothing once notifications are allowed.
func phoneAlertToken(ctx context.Context) (string, error) { return push.Register(ctx) }

// listenPhoneAlerts calls onToken as the token changes, and onOpen with the
// link of a tapped alert, also of the tap that started Kong. The alert of a run
// has none and is known by the run's ID.
func listenPhoneAlerts(onToken, onOpen func(string)) {
	push.OnToken(onToken)
	push.OnOpened(func(data []byte) {
		var alert struct {
			Link string `json:"link"`
			APS  struct {
				Thread string `json:"thread-id"`
			} `json:"aps"`
		}
		if json.Unmarshal(data, &alert) != nil {
			return
		}
		if link := cmp.Or(alert.Link, flowAlertLink(alert.APS.Thread)); link != "" {
			onOpen(link)
		}
	})
}
