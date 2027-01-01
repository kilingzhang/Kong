package kongrpc

import (
	"reflect"
	"testing"

	"kong/internal/kongproto"
)

// Rows of keys changed on two devices at once both stay, and a row set back to
// Kong's own goes away.
func TestRemoteKeyRowsOfTwoDevicesBothStay(t *testing.T) {
	reload := kongproto.RemoteKey{ID: "reload"}
	own := kongproto.RemoteKey{Name: "Side Bar", Key: "s", Mods: []string{"alt", "cmd"}}
	profile := func(revision uint64, rows map[string][]kongproto.RemoteKey) kongproto.MeshProfile {
		p := kongproto.DefaultMeshProfile()
		p.Revision, p.RemoteKeys = revision, rows
		return p
	}
	base := profile(1, map[string][]kongproto.RemoteKey{"com.apple.finder": {own}})
	server := profile(2, map[string][]kongproto.RemoteKey{"com.apple.finder": {own}, "chrome.exe": {reload}})
	phone := profile(1, map[string][]kongproto.RemoteKey{"com.apple.safari": {own, reload}})

	got := ReconcileClientMeshProfileSet(server, &base, phone).RemoteKeys
	want := map[string][]kongproto.RemoteKey{"chrome.exe": {reload}, "com.apple.safari": {own, reload}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %+v, want %+v", got, want)
	}
}

func TestCleanRemoteKeyRows(t *testing.T) {
	got := kongproto.CleanRemoteKeyRows(map[string][]kongproto.RemoteKey{
		" Com.Apple.Safari ": {
			{ID: " reload "},
			{ID: "reload"},
			{Name: "  Side   Bar ", Key: "S", Mods: []string{"cmd", "hyper", "alt"}},
			{Name: "Nothing"},
			{Name: "Again", Key: "s", Mods: []string{"alt", "cmd"}},
		},
		"emptied": {},
		"":        {{ID: "back"}},
	})
	want := map[string][]kongproto.RemoteKey{
		"com.apple.safari": {{ID: "reload"}, {Name: "Side Bar", Key: "s", Mods: []string{"alt", "cmd"}}},
		"emptied":          {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %+v, want %+v", got, want)
	}
}
