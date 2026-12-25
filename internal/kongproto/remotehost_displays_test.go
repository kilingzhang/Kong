package kongproto

import "testing"

func TestMainRemoteHostDisplay(t *testing.T) {
	made := RemoteHostDisplay{ID: 1, Name: " kong virtual display", IsMain: true}
	side := RemoteHostDisplay{ID: 2, Name: "Side"}
	main := RemoteHostDisplay{ID: 3, Name: "Built-in", IsMain: true}
	for _, tc := range []struct {
		name     string
		displays []RemoteHostDisplay
		without  uint32
		want     uint32
	}{
		{"the main one", []RemoteHostDisplay{made, side, main}, 0, 3},
		{"no main one", []RemoteHostDisplay{made, side, {ID: 4, Name: "Other"}}, 0, 2},
		{"only one that Kong made", []RemoteHostDisplay{made}, 0, 1},
		{"the main one goes away", []RemoteHostDisplay{main, side}, 3, 2},
		{"the only one goes away", []RemoteHostDisplay{made}, 1, 0},
		{"none", nil, 0, 0},
	} {
		got, ok := MainRemoteHostDisplay(tc.displays, tc.without)
		if got.ID != tc.want || ok != (tc.want != 0) {
			t.Errorf("%s: picked %d (%v), want %d", tc.name, got.ID, ok, tc.want)
		}
	}
}
