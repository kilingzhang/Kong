//go:build ios

package main

import (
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
// link of a tapped alert, also of the tap that started Kong.
func listenPhoneAlerts(onToken, onOpen func(string)) {
	push.OnToken(onToken)
	push.OnOpened(func(data []byte) {
		var alert struct {
			Link string `json:"link"`
		}
		if json.Unmarshal(data, &alert) == nil && alert.Link != "" {
			onOpen(alert.Link)
		}
	})
}
