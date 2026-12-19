//go:build !ios && !android

package devices

import "testing"

func TestMatchProxyApp(t *testing.T) {
	for _, tc := range []struct {
		procs []string
		want  string
	}{
		{[]string{"launchd", "clashx pro"}, "ClashX"},
		{[]string{"verge-mihomo", "clash-verge"}, "Clash Verge"},
		{[]string{"mihomo"}, "Mihomo"},
		{[]string{"surge"}, "Surge"},
		{[]string{"git-stash-helper", "kong"}, ""},
	} {
		if got := matchProxyApp(tc.procs); got != tc.want {
			t.Errorf("matchProxyApp(%v) = %q, want %q", tc.procs, got, tc.want)
		}
	}
}
