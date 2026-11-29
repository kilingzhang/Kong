package kongproto

import "testing"

func TestParseArtideckArtifactURL(t *testing.T) {
	for _, tc := range []struct{ raw, kind, slug string }{
		{"http://localhost:27320/document/mobile-proposal?key=private", "document", "mobile-proposal"},
		{"http://127.0.0.1:27319/artboard/canvas_1/", "artboard", "canvas_1"},
		{"http://[::1]:27321/", "library", "library"},
		{"http://localhost:3000/document/mobile-proposal", "", ""},
		{"http://localhost:27320/api/status", "", ""},
		{"http://localhost:27320/document/one%2ftwo", "", ""},
		{"http://localhost:27320/document/..", "", ""},
		{"http://localhost:27320/document/one%3ftwo", "", ""},
		{"http://example.com:27320/document/mobile-proposal", "", ""},
		{"http://user@localhost:27320/document/mobile-proposal", "", ""},
	} {
		kind, slug, ok := ParseArtideckArtifactURL(tc.raw)
		if kind != tc.kind || slug != tc.slug || ok != (tc.kind != "") {
			t.Errorf("ParseArtideckArtifactURL(%q) = %q, %q, %t", tc.raw, kind, slug, ok)
		}
	}
}
