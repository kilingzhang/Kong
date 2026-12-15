package main

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/deviceapps"
)

// timerCancelID reads kong://alarm/cancel?id=…, the Cancel button of a timer's
// countdown on the Lock Screen.
func timerCancelID(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "kong") || u.Host != "alarm" || u.Path != "/cancel" {
		return "", false
	}
	return u.Query().Get("id"), true
}

// cancelTimer cancels a timer a bot set on this phone. It works from the
// moment the button started Kong, before anything else is ready.
func cancelTimer(id string) {
	go func() {
		service, err := deviceapps.NewService()
		if err != nil || id == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		args, _ := json.Marshal(map[string]string{"id": id})
		// The countdown stays in place when this fails, for another try.
		_, _ = service.Run(ctx, agentproto.DeviceAlarms, "cancel", string(args))
	}()
}
