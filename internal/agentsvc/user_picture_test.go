//go:build !ios && !android

package agentsvc

import "testing"

func TestParseAccountPhoto(t *testing.T) {
	for name, c := range map[string]struct{ out, want string }{
		"picture":        {"JPEGPhoto:\n ffd8ffe0 00104a46\n 4946\n", "\xff\xd8\xff\xe0\x00\x10JFIF"},
		"no picture":     {"No such key: JPEGPhoto\n", ""},
		"empty":          {"JPEGPhoto:\n", ""},
		"not hex":        {"JPEGPhoto:\n zz\n", ""},
		"nothing at all": {"", ""},
	} {
		if got := string(parseAccountPhoto(c.out)); got != c.want {
			t.Errorf("%s: got %d bytes, want %d", name, len(got), len(c.want))
		}
	}
}
