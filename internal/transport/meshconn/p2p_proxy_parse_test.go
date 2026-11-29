package meshconn

import (
	"slices"
	"testing"
)

func TestParseWindowsProxyServer(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"empty", "   ", nil},
		{"single_host_port", "127.0.0.1:7890", []string{"http://127.0.0.1:7890"}},
		{"single_http_scheme", "https://proxy.local:8443", []string{"https://proxy.local:8443"}},
		{"socks_only_ignored", "socks=127.0.0.1:1080", nil},
		{"per_scheme_same_dedup", "http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891", []string{"http://127.0.0.1:7890"}},
		{"per_scheme_https_first", "http=127.0.0.1:8080;https=127.0.0.1:8443;ftp=127.0.0.1:2121", []string{"http://127.0.0.1:8443", "http://127.0.0.1:8080"}},
		{"malformed", "http=;https=:::", nil},
	}
	for _, tc := range cases {
		got := parseWindowsProxyServer(tc.raw)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: parseWindowsProxyServer(%q) = %v, want %v", tc.name, tc.raw, got, tc.want)
		}
	}
}
