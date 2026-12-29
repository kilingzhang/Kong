//go:build !ios && !android

package agentsvc

import (
	"slices"
	"testing"
)

// Where the files of a rule lie is said in few words: a folder it takes whole,
// and else what it takes in it.
func TestWhereTheFilesOfARuleLie(t *testing.T) {
	all := []string{"README.md", "package.json", "docs/a.md", "docs/b.md", "in/net/a.go", "in/net/b.go", "in/rpc/a.go", "in/rpc/net.go", "in/ui/a.go", "in/ui/b/c.go", "in/ui/b/d.css"}
	for _, k := range []struct {
		picked, want []string
		more         bool
	}{
		{},
		{picked: []string{"package.json"}, want: []string{"package.json"}},
		{picked: []string{"in/net/a.go", "in/net/b.go", "in/rpc/net.go"}, want: []string{"in/net/", "in/rpc/net.go"}},
		{picked: all[8:], want: []string{"in/ui/"}},
		{picked: []string{"README.md", "docs/a.md", "docs/b.md", "in/ui/a.go", "in/rpc/a.go"}, want: []string{"docs/", "README.md", "in/rpc/a.go"}, more: true},
	} {
		if got, more := flowPickedAt(k.picked, all); !slices.Equal(got, k.want) || more != k.more {
			t.Errorf("%q lie at %q, %v, want %q, %v", k.picked, got, more, k.want, k.more)
		}
	}
}
