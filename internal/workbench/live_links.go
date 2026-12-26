package workbench

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// ownAddress begins the address of what Kong itself keeps, as of a task. Whoever
// writes such a link can be wrong about it, and nothing outside Kong opens it.
const ownAddress = "kong://"

// ownLink is a link to something of Kong's own within a text: where it stands,
// and where what it is called does.
type ownLink struct {
	start, end           int
	labelStart, labelEnd int
	dest                 string
}

// LiveLinks takes out of text the links to things of Kong's own that are not
// there, and leaves what they are called. opts.CodeLink knows what is there.
func LiveLinks(text string, opts *markdown.Options) string {
	if opts == nil || opts.CodeLink == nil || !strings.Contains(text, ownAddress) {
		return text
	}
	var b strings.Builder
	at := 0
	for _, l := range ownLinks(text) {
		if Leads(l.dest, opts) {
			continue
		}
		b.WriteString(text[at:l.start])
		b.WriteString(text[l.labelStart:l.labelEnd])
		at = l.end
	}
	if at == 0 {
		return text
	}
	b.WriteString(text[at:])
	return b.String()
}

// Leads reports whether a link to dest has something to open. Only an address
// of Kong's own can be known to have nothing.
func Leads(dest string, opts *markdown.Options) bool {
	if opts == nil || opts.CodeLink == nil || !strings.HasPrefix(dest, ownAddress) {
		return true
	}
	_, ok := opts.CodeLink(dest)
	return ok
}

const ownLinksKept = 64

// ownLinksRead keeps what was read of the texts on screen, which are drawn
// again and again.
var ownLinksRead struct {
	mu    sync.Mutex
	links map[string][]ownLink
}

func ownLinks(text string) []ownLink {
	r := &ownLinksRead
	r.mu.Lock()
	defer r.mu.Unlock()
	if links, ok := r.links[text]; ok {
		return links
	}
	if r.links == nil || len(r.links) >= ownLinksKept {
		r.links = map[string][]ownLink{}
	}
	links := readOwnLinks(text)
	r.links[text] = links
	return links
}

func readOwnLinks(text string) (links []ownLink) {
	d := parser.Parse(text)
	for i := range d.Len() {
		in := d.Inlines(i)
		for k := 0; k < len(in); k++ {
			n := in[k]
			if n.Kind != parser.Link || !strings.HasPrefix(n.Dest, ownAddress) {
				continue
			}
			l := ownLink{start: n.Start, end: n.End, labelStart: n.Start, labelEnd: n.Start, dest: n.Dest}
			for j := k + 1; j < n.Next; j = in[j].Next {
				if j == k+1 {
					l.labelStart = in[j].Start
				}
				l.labelEnd = in[j].End
			}
			links = append(links, l)
			k = n.Next - 1
		}
	}
	return links
}
