//go:build !ios && !android

package agentsvc

import "testing"

type providerServiceOwnerStub struct {
	ProviderSession
	owns bool
}

func (s providerServiceOwnerStub) OwnsProviderService() bool { return s.owns }

func TestProviderSessionOwnsService(t *testing.T) {
	cases := []struct {
		name string
		ps   ProviderSession
		want bool
	}{
		{name: "nil", ps: nil, want: false},
		{name: "non owner", ps: struct{ ProviderSession }{}, want: false},
		{name: "owner without service", ps: providerServiceOwnerStub{owns: false}, want: false},
		{name: "owner with service", ps: providerServiceOwnerStub{owns: true}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerSessionOwnsService(tc.ps); got != tc.want {
				t.Fatalf("providerSessionOwnsService = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestServiceProbeStateFromResult(t *testing.T) {
	cases := []struct {
		name  string
		pids  []int
		known bool
		want  ServiceProbeState
	}{
		{name: "found", pids: []int{42}, known: true, want: ServiceProbeFound},
		{name: "known none", pids: nil, known: true, want: ServiceProbeNone},
		{name: "unknown", pids: nil, known: false, want: ServiceProbeUnknown},
		{name: "found despite unknown reporting", pids: []int{42}, known: false, want: ServiceProbeFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := serviceProbeStateFromResult(tc.pids, tc.known); got != tc.want {
				t.Fatalf("state = %v, want %v", got, tc.want)
			}
		})
	}
}
