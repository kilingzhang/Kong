package hostsys

import "testing"

func TestWindowsThemeValuesAreDark(t *testing.T) {
	cases := []struct {
		name   string
		apps   uint64
		appsOK bool
		sys    uint64
		sysOK  bool
		want   bool
	}{
		{"apps_dark", 0, true, 1, true, true},
		{"apps_light", 1, true, 0, true, false},
		{"fallback_sys_dark", 1, false, 0, true, true},
		{"fallback_sys_light", 0, false, 1, true, false},
		{"neither_present", 0, false, 0, false, false},
	}
	for _, tc := range cases {
		if got := windowsThemeValuesAreDark(tc.apps, tc.appsOK, tc.sys, tc.sysOK); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
