package translation

import (
	"math"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/translate"
)

// replyPairs tells what of a translation belongs to which text of a reply.
type replyPairs struct {
	// under is the Markdown of the translation that goes with a block of the
	// reply, a paragraph, a heading or a table, by the block's index.
	under map[int]string
	// with has the blocks whose translation is part of a later one's.
	with map[int]bool
	// exact reports that each translation can stand in the place of its
	// original: the translation has the lists and quotes the reply has.
	exact bool
}

const (
	// widthRatio is about how wide a Chinese translation is to its original.
	widthRatio = 0.8
	mergeCost  = 1.5
	skipCost   = 3
	kindCost   = 2
	// plausibleCost is the most a pair may cost to be told right before what
	// follows it came: half a paragraph costs more.
	plausibleCost = 0.45
)

// pairReply pairs the blocks of a translation with those of source. While the
// translation is being written, only what it has finished is paired, and only
// where what is still to come will not change it: a translation shown under a
// paragraph is not to move to another one.
//
// A translation being written is to end with a whole line, as part of one can
// read as something else.
func pairReply(source, translation *parser.Document, done bool) replyPairs {
	pr := pairer{en: source, zh: translation, done: done, out: replyPairs{under: map[int]string{}, with: map[int]bool{}, exact: done}}
	pr.pair(0, 0)
	return pr.out
}

type pairer struct {
	en, zh *parser.Document
	done   bool
	out    replyPairs
}

// units are the blocks of parent that a translation says in its own words.
func units(d *parser.Document, parent int) []int {
	var out []int
	for i := range d.Children(parent) {
		switch d.Block(i).Kind {
		case parser.Paragraph, parser.Heading:
			if textWidth(d, i) > 0 {
				out = append(out, i)
			}
		case parser.List, parser.Item, parser.Quote, parser.Table:
			out = append(out, i)
		}
	}
	return out
}

// textWidth is about how much room the words of block i and those in it take.
func textWidth(d *parser.Document, i int) float64 {
	width := 0.0
	for j := i; j < d.Block(i).Next; j++ {
		switch d.Block(j).Kind {
		case parser.Paragraph, parser.Heading, parser.TableCell:
		default:
			continue
		}
		for _, in := range d.Inlines(j) {
			if in.Kind != parser.Text {
				continue
			}
			for _, r := range in.Text {
				switch {
				case unicode.Is(unicode.Han, r):
					width += 2
				case unicode.IsLetter(r) || unicode.IsDigit(r):
					width++
				}
			}
		}
	}
	return width
}

func isLeaf(k parser.Kind) bool {
	return k == parser.Paragraph || k == parser.Heading || k == parser.Table
}

// alike reports whether a block of one kind may be the translation of another.
func alike(a, b *parser.Block) bool {
	return a.Kind == b.Kind && a.Level == b.Level && a.Ordered == b.Ordered
}

// finished reports whether the translation will not add to block i: something
// follows it, or an empty line does.
func (pr *pairer) finished(i int) bool {
	b := pr.zh.Block(i)
	return pr.done || b.Next < pr.zh.Len() || isLeaf(b.Kind) && strings.Contains(pr.zh.Source()[max(b.End-1, 0):], "\n\n")
}

func (pr *pairer) pair(enParent, zhParent int) {
	en, zh := units(pr.en, enParent), units(pr.zh, zhParent)
	if pr.done && len(en) == len(zh) {
		for k := range en {
			pr.join(en[k:k+1], zh[k:k+1])
		}
		return
	}
	ready := zh
	var open []int
	if n := len(zh); n > 0 && !pr.finished(zh[n-1]) {
		ready, open = zh[:n-1], zh[n-1:]
	}
	runs := pr.align(en, ready)
	if !pr.done {
		runs = pr.settled(en, ready, runs)
	}
	enAt, zhAt := 0, 0
	for _, run := range runs {
		pr.join(en[enAt:enAt+run.en], zh[zhAt:zhAt+run.zh])
		enAt, zhAt = enAt+run.en, zhAt+run.zh
	}
	// A list or a quote being translated has parts that are finished.
	if len(open) == 1 && zhAt == len(ready) && enAt < len(en) {
		a, b := pr.en.Block(en[enAt]), pr.zh.Block(open[0])
		if alike(a, b) && !isLeaf(a.Kind) {
			pr.pair(en[enAt], open[0])
		}
	}
}

// run is a few blocks of the reply and the ones that say the same.
type run struct {
	en, zh int
	cost   float64
}

// settled returns the runs that what is still to come cannot change: up to the
// last, and that one as well when it is a pair that looks right by itself.
func (pr *pairer) settled(en, zh []int, runs []run) []run {
	if len(runs) == 0 {
		return nil
	}
	last := runs[len(runs)-1]
	if last.en == 1 && last.zh == 1 && last.cost <= plausibleCost {
		return runs
	}
	return runs[:len(runs)-1]
}

// align finds the runs that cost the least, by the kind and the length of the
// blocks. Without the end of the translation, the reply goes on after them.
func (pr *pairer) align(en, zh []int) []run {
	if len(en) == 0 || len(zh) == 0 {
		return nil
	}
	enW, zhW := make([]float64, len(en)), make([]float64, len(zh))
	for k, i := range en {
		enW[k] = textWidth(pr.en, i) * widthRatio
	}
	for k, i := range zh {
		zhW[k] = textWidth(pr.zh, i)
	}
	steps := []run{{1, 1, 0}, {1, 2, mergeCost}, {2, 1, mergeCost}, {1, 3, 2 * mergeCost}, {3, 1, 2 * mergeCost}, {1, 0, skipCost}, {0, 1, skipCost}}
	cols := len(zh) + 1
	best := make([]run, (len(en)+1)*cols)
	for k := range best {
		best[k].cost = math.Inf(1)
	}
	best[0].cost = 0
	for i := 0; i <= len(en); i++ {
		for j := 0; j <= len(zh); j++ {
			at := &best[i*cols+j]
			for _, s := range steps {
				if i < s.en || j < s.zh {
					continue
				}
				cost := best[(i-s.en)*cols+j-s.zh].cost + s.cost
				if s.en > 0 && s.zh > 0 {
					cost += pr.cost(en[i-s.en:i], zh[j-s.zh:j], sum(enW[i-s.en:i]), sum(zhW[j-s.zh:j]))
				}
				if cost < at.cost {
					*at = run{s.en, s.zh, cost}
				}
			}
		}
	}
	i, j := len(en), len(zh)
	if !pr.done {
		for k := range en {
			if best[k*cols+j].cost < best[i*cols+j].cost {
				i = k
			}
		}
	}
	var runs []run
	for i > 0 || j > 0 {
		s := best[i*cols+j]
		s.cost -= best[(i-s.en)*cols+j-s.zh].cost
		runs = append(runs, s)
		i, j = i-s.en, j-s.zh
	}
	for a, b := 0, len(runs)-1; a < b; a, b = a+1, b-1 {
		runs[a], runs[b] = runs[b], runs[a]
	}
	return runs
}

func (pr *pairer) cost(en, zh []int, enW, zhW float64) float64 {
	cost := math.Abs(math.Log((zhW + 6) / (enW + 6)))
	for _, i := range en {
		for _, j := range zh {
			if !alike(pr.en.Block(i), pr.zh.Block(j)) {
				cost += kindCost
			}
		}
	}
	return cost
}

func sum(v []float64) float64 {
	total := 0.0
	for _, x := range v {
		total += x
	}
	return total
}

// join puts the blocks zh of the translation with the blocks en, under the
// last text of them when they do not go one by one.
func (pr *pairer) join(en, zh []int) {
	if len(zh) == 0 {
		return
	}
	if len(en) == 1 && len(zh) == 1 {
		if a := pr.en.Block(en[0]); !isLeaf(a.Kind) && a.Kind == pr.zh.Block(zh[0]).Kind {
			pr.pair(en[0], zh[0])
			return
		}
	}
	for _, i := range en {
		if !isLeaf(pr.en.Block(i).Kind) {
			pr.out.exact = false
		}
	}
	parts := make([]string, 0, len(zh))
	for _, j := range zh {
		parts = append(parts, blockSource(pr.zh, j))
	}
	at := -1
	if len(en) > 0 {
		at = lastText(pr.en, en[len(en)-1])
	} else {
		// Words of its own go with what came before them.
		for i := range pr.out.under {
			at = max(at, i)
		}
	}
	if at < 0 {
		return
	}
	text := strings.Join(parts, "\n\n")
	if len(en) == 0 {
		pr.out.under[at] += "\n\n" + text
	} else if translate.DocumentToChinese.Shows(blockSource(pr.en, at), text) {
		pr.out.under[at] = text
		for _, i := range en[:len(en)-1] {
			pr.out.with[i] = true
		}
	}
}

// lastText is the last block in i that a translation can go under, or -1.
func lastText(d *parser.Document, i int) int {
	at := -1
	for j := i; j < d.Block(i).Next; j++ {
		if isLeaf(d.Block(j).Kind) {
			at = j
		}
	}
	return at
}

// blockSource is the Markdown of block i alone.
func blockSource(d *parser.Document, i int) string {
	b := d.Block(i)
	switch b.Kind {
	case parser.Paragraph:
		return paragraphSource(strings.TrimRight(d.Lines(i), "\n"))
	case parser.Heading:
		return strings.Repeat("#", b.Level) + " " + strings.Join(strings.Fields(d.Lines(i)), " ")
	}
	src := d.Source()[b.Start:b.End]
	indent := b.Start - 1 - strings.LastIndexByte(d.Source()[:b.Start], '\n')
	if indent == 0 {
		return strings.TrimRight(src, "\n")
	}
	lines := strings.Split(strings.TrimRight(src, "\n"), "\n")
	for k, line := range lines[1:] {
		cut := 0
		for cut < indent && cut < len(line) && (line[cut] == ' ' || line[cut] == '>') {
			cut++
		}
		lines[k+1] = line[cut:]
	}
	return strings.Join(lines, "\n")
}

// paragraphSource escapes text that would start another kind of block by
// itself, such as a translation that begins with "1.".
func paragraphSource(text string) string {
	d := parser.Parse(text)
	if d.Len() == 2 && d.Block(1).Kind == parser.Paragraph {
		return text
	}
	digits := len(text) - len(strings.TrimLeft(text, "0123456789"))
	return text[:digits] + `\` + text[digits:]
}
