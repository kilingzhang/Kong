package main

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"
	"kong/internal/ui/kit"
)

// phoneAlertState is whether the phone lets bots alert it while Kong is closed.
type phoneAlertState struct {
	permission permissionflow.Status
	known      bool
	asking     bool
}

func (a *app) startPhoneAlerts() {
	if !phoneAlertsSupported {
		return
	}
	listenPhoneAlerts(a.setPhoneAlertToken, a.handleOpenURL)
	a.refreshPhoneAlerts()
	mygo.App.OnDidBecomeActive(a.refreshPhoneAlerts)
}

// refreshPhoneAlerts reads what the system allows, and hands the phone's
// token to its computers once alerts are allowed.
func (a *app) refreshPhoneAlerts() {
	if phoneAlertsSupported {
		a.withPhoneAlerts(func(context.Context) (permissionflow.Status, error) {
			return permissionflow.Check(permissionflow.Notifications)
		})
	}
}

// askForPhoneAlerts asks once, the first time the user sees their bots on the phone.
func (a *app) askForPhoneAlerts() {
	st := &a.subsystems.phoneAlerts
	if !st.known || st.asking || st.permission != permissionflow.NotDetermined || a.prefs.Notifications.BotAlertsOff {
		return
	}
	st.asking = true
	a.withPhoneAlerts(func(ctx context.Context) (permissionflow.Status, error) {
		return permissionflow.Request(ctx, permissionflow.Notifications)
	})
}

func (a *app) withPhoneAlerts(permission func(context.Context) (permissionflow.Status, error)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		status, err := permission(ctx)
		token := ""
		if err == nil && status == permissionflow.Granted {
			token, err = phoneAlertToken(ctx)
		}
		mygo.RunOnMain(func() {
			if err != nil {
				a.shell().RecordDiag("mobile", "phone_alerts_error", map[string]any{"error": err.Error()})
			}
			a.subsystems.phoneAlerts = phoneAlertState{permission: status, known: true}
			if token != "" {
				a.setPhoneAlertToken(token)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) setPhoneAlertToken(token string) {
	a.mobileRuntime().SetAlertToken(token, a.prefs.Notifications.BotAlertsOff)
}

// phoneAlertsRefused says that the system keeps bots' alerts from this phone.
func (a *app) phoneAlertsRefused() bool {
	st := a.subsystems.phoneAlerts
	return st.known && st.permission != permissionflow.Granted && st.permission != permissionflow.NotDetermined
}

func (a *app) openPhoneAlertSettings() {
	go func() {
		if err := permissionflow.OpenSettings(permissionflow.Notifications); err != nil {
			mygo.RunOnMain(func() { a.shell().QueueToast("error", a.msg().BotsNotificationsOff(), err.Error()) })
		}
	}()
}

// setPhoneAlertsOff stops or resumes the alerts of every bot on this phone.
func (a *app) setPhoneAlertsOff(off bool) {
	a.prefs.Notifications.BotAlertsOff = off
	a.preferencesChanged()
	a.mobileRuntime().SetAlertsOff(off)
	if !off {
		a.askForPhoneAlerts()
	}
}

// showsPhoneAlerts says that this is a phone bots can alert.
func (a *app) showsPhoneAlerts() bool { return phoneAlertsSupported && !kit.PlatformDesktop }
