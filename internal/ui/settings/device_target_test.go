package settings

import "testing"

func TestSettingsDeviceIdentityMatches(t *testing.T) {
	cases := []struct {
		name   string
		id     string
		hostID string
		raw    string
		want   bool
	}{
		{name: "record id", id: "host:studio", hostID: "hostid:studio", raw: "host:studio", want: true},
		{name: "record id case", id: "host:studio", hostID: "hostid:studio", raw: "HOST:STUDIO", want: true},
		{name: "host id", id: "host:studio", hostID: "hostid:studio", raw: "hostid:studio", want: true},
		{name: "padded host id", id: "host:studio", hostID: "hostid:studio", raw: "  HOSTID:STUDIO  ", want: true},
		{name: "missing", id: "host:studio", hostID: "hostid:studio", raw: "host:other", want: false},
		{name: "empty raw", id: "host:studio", hostID: "hostid:studio", raw: "  ", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := settingsDeviceIdentityMatches(tc.id, tc.hostID, tc.raw); got != tc.want {
				t.Fatalf("settingsDeviceIdentityMatches(%q, %q, %q) = %v, want %v", tc.id, tc.hostID, tc.raw, got, tc.want)
			}
		})
	}
}
