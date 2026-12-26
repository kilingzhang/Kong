package kongproto

import "testing"

func TestNormalizeMagpieEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "",
		"  ":                                "",
		"4000":                              "http://127.0.0.1:4000",
		"localhost":                         "http://localhost:3425",
		"192.168.1.20":                      "http://192.168.1.20:3425",
		" Studio.local:4000/ ":              "http://studio.local:4000",
		"http://127.0.0.1:3425/v1":          "http://127.0.0.1:3425",
		"http://127.0.0.1:3425/v1/":         "http://127.0.0.1:3425",
		"https://magpie.example.com":        "https://magpie.example.com",
		"https://example.com/magpie/v1?a=1": "https://example.com/magpie",
		"[::1]:4000":                        "http://[::1]:4000",
		"http://[::1]":                      "http://[::1]",
	} {
		got, err := NormalizeMagpieEndpoint(in)
		if err != nil || got != want {
			t.Errorf("%q = %q, %v, want %q", in, got, err, want)
		}
		if again, err := NormalizeMagpieEndpoint(got); err != nil || again != got {
			t.Errorf("%q changes again to %q, %v", got, again, err)
		}
	}
	for _, in := range []string{
		"ftp://studio", "file:///etc/passwd", "http://", "http://me:secret@studio", "studio:99999", "studio:0", "http://a b", "not an address", "studio:port", "70000000",
	} {
		if got, err := NormalizeMagpieEndpoint(in); err == nil {
			t.Errorf("%q was taken as %q", in, got)
		}
	}
}
