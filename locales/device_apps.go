package locales

// DeviceApp names one of the apps of the user's own device that bots can use,
// by its ID in agentproto.DeviceAppNames.
func (msgs Messages) DeviceApp(app string) string {
	switch app {
	case "calendar":
		return msgs.DeviceAppCalendar()
	case "contacts":
		return msgs.DeviceAppContacts()
	case "reminders":
		return msgs.DeviceAppReminders()
	case "health":
		return msgs.DeviceAppHealth()
	case "location":
		return msgs.DeviceAppLocation()
	case "alarms":
		return msgs.DeviceAppAlarms()
	case "home":
		return msgs.DeviceAppHome()
	}
	return app
}

// DeviceAppWhy says what bots do with it.
func (msgs Messages) DeviceAppWhy(app string) string {
	switch app {
	case "calendar":
		return msgs.DeviceAppCalendarWhy()
	case "contacts":
		return msgs.DeviceAppContactsWhy()
	case "reminders":
		return msgs.DeviceAppRemindersWhy()
	case "health":
		return msgs.DeviceAppHealthWhy()
	case "location":
		return msgs.DeviceAppLocationWhy()
	case "alarms":
		return msgs.DeviceAppAlarmsWhy()
	case "home":
		return msgs.DeviceAppHomeWhy()
	}
	return ""
}
