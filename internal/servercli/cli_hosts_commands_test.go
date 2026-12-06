package servercli

import (
	"testing"

	"kong/internal/kongproto"
)

func TestCLIHostDisplayLabelStripsKongPrefixAndFallsBackWhenGeneric(t *testing.T) {
	cases := []struct {
		name string
		host kongproto.HostRecord
		want string
	}{
		{
			name: "strip repeated prefix",
			host: kongproto.HostRecord{Label: "Kong-Kong-dev"},
			want: "dev",
		},
		{
			name: "preserve -remote hostname while stripping kong prefix",
			host: kongproto.HostRecord{
				Label: "Kong-dev-remote",
				Card: &kongproto.NodeCard{
					Label:        "Kong-dev-remote",
					Capabilities: kongproto.NodeCapabilities{Hostname: "other-host"},
				},
			},
			want: "dev-remote",
		},
		{
			name: "fall back to card hostname when label is generic",
			host: kongproto.HostRecord{
				Label: "Kong",
				Card: &kongproto.NodeCard{
					Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
				},
			},
			want: "studio-pc",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cliHostDisplayLabel(tc.host); got != tc.want {
				t.Fatalf("cliHostDisplayLabel() = %q, want %q", got, tc.want)
			}
		})
	}
}
