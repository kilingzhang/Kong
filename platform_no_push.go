//go:build !ios

package main

import (
	"context"
	"errors"
)

// phoneAlertsSupported says that bots can alert this phone while Kong is
// closed. Android has no push service of Kong's.
const phoneAlertsSupported = false

func phoneAlertToken(context.Context) (string, error) { return "", errors.ErrUnsupported }

func listenPhoneAlerts(_, _ func(string)) {}
