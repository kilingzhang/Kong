package prefs

import (
	"reflect"
	"testing"

	"kong/internal/kongproto"
)

// Every Remote Desktop option comes back when the app starts again.
func TestRemoteDesktopOptionsSurviveARestart(t *testing.T) {
	set := RemoteDesktopPreferences{
		QuickInputs:           []RDQuickInput{{ID: "q", Label: "Sign off", Text: "Thanks"}},
		HiddenToolbar:         []string{"zoom"},
		MaxFPS:                120,
		CloseWindowAction:     "pip",
		KeepBackgroundFullFPS: true,
		AutoPiPOnMinimize:     true,
		NoAutoCover:           true,
		PanelHosts:            []string{"mini"},
	}
	for v, i := reflect.ValueOf(set), 0; i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Fatalf("this test leaves %s out", v.Type().Field(i).Name)
		}
	}
	saved := DevicePreferencesFrom(Preferences{RemoteDesktop: set})
	var back Preferences
	ApplyDevicePreferences(&back, saved)
	if !reflect.DeepEqual(back.RemoteDesktop, set) {
		t.Fatalf("came back as %+v, want %+v", back.RemoteDesktop, set)
	}
}

// The rows of keys follow the account, so another device of the user has them
// too.
func TestRemoteKeysFollowTheAccount(t *testing.T) {
	rows := map[string][]kongproto.RemoteKey{"com.apple.safari": {{ID: "reload"}, {Name: "Side Bar", Key: "s", Mods: []string{"cmd"}}}}
	phone := Default()
	phone.RemoteKeys = rows
	tablet := Default()
	ApplyMeshProfileToPrefs(&tablet, PrefsToMeshProfile(phone, kongproto.DefaultMeshProfile()))
	if !reflect.DeepEqual(tablet.RemoteKeys, rows) {
		t.Fatalf("the other device has %+v, want %+v", tablet.RemoteKeys, rows)
	}
}
