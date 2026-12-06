package servercli

import (
	"testing"

	"kong/internal/kongproto"
)

func TestCLIHostDisplayLabelStripsKongPrefixAndSyntheticRemoteSuffix(t *testing.T) {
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
			name: "prefer card hostname over synthetic remote label",
			host: kongproto.HostRecord{
				Label: "Kong-Studio-remote",
				Card: &kongproto.NodeCard{
					Label:        "Kong-Studio-remote",
					Capabilities: kongproto.NodeCapabilities{Hostname: "studio-pc"},
				},
			},
			want: "studio-pc",
		},
		{
			name: "keep a synthetic label when no hostname exists",
			host: kongproto.HostRecord{Label: "Kong-Studio-remote"},
			want: "Studio-remote",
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
