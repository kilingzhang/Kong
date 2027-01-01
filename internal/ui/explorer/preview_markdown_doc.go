package explorer

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/workbench"
)

const (
	// A document larger than this shows in parts, of which only those near the
	// reader are made. A smaller one is one text, as quick and simpler to read
	// and select.
	mdWholeBytes = 48 * 1024
	mdWholeParts = 64
	// mdListItems is how many items of a list go into a part.
	mdListItems = 4
	// Small paragraphs share a part up to these sizes.
	mdSharedBytes = 320
	mdSharedLines = 6
)

// markdownDoc is a Markdown file as the rendered view shows it.
type markdownDoc struct {
	source string
	// text is source ready for the view.
	text  string
	parts []*mdPart
}

// mdPart is a part of a document that has a row of its own.
type mdPart struct {
	text string
	// whole says that the document is one part.
	whole bool
	// slug is of the heading that the part starts with, "" for none.
	slug string
	// first and last are its outer blocks, which say how far the parts beside it
	// are. next is a later part of a list, which is as far as the items are,
	// tight or not.
	first, last parser.Block
	next, tight bool
}

func newMarkdownDoc(source string) *markdownDoc {
	md := &markdownDoc{source: source, text: withoutMarkdownComments(workbench.NormalizeMarkdownText(source))}
	if strings.TrimSpace(md.text) == "" {
		return md
	}
	md.parts = []*mdPart{{text: md.text, whole: true}}
	doc := parser.New(parser.Default)
	doc.Set(md.text)
	var top []int
	for i := range doc.Children(0) {
		switch b := doc.Block(i); {
		case b.Kind == parser.FootnoteDefinition:
			return md // it is numbered by, and leads back to, the text of all parts
		case b.Kind == parser.Paragraph && doc.LineCount(i) == 0:
		default:
			top = append(top, i)
		}
	}
	parts := splitMarkdown(md.text, doc, top)
	if len(md.text) >= mdWholeBytes || len(parts) > mdWholeParts {
		md.parts = parts
	}
	return md
}

// copied is the whole document as a view of it is copied.
func (md *markdownDoc) copied() transfer.Data {
	doc := parser.New(parser.Default)
	doc.Set(md.text)
	return transfer.New(transfer.NewItem(
		transfer.Bytes(transfer.Text, []byte(plainMarkdown(md.text))),
		transfer.Bytes(transfer.HTML, []byte(`<meta charset="utf-8">`+doc.HTML())),
		transfer.Bytes(transfer.Markdown, []byte(md.text)),
	))
}

// plainMarkdown is what src says without its marks: blocks a line apart, items
// of a tight list below each other and the cells of a table with tabs between.
func plainMarkdown(src string) string {
	doc := parser.New(parser.Default)
	doc.Set(src)
	var out strings.Builder
	apart := ""
	say := func(text, after string) {
		if text = strings.Trim(text, "\n"); text != "" {
			out.WriteString(apart + text)
			apart = after
		}
	}
	var blocks func(at int, after string)
	blocks = func(at int, after string) {
		for i := range doc.Children(at) {
			switch b := doc.Block(i); b.Kind {
			case parser.Paragraph, parser.Heading:
				say(parser.PlainText(doc.Inlines(i)), after)
			case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock, parser.Frontmatter:
				var lines []string
				for k := range doc.LineCount(i) {
					line, _ := doc.Line(i, k)
					lines = append(lines, line)
				}
				say(strings.Join(lines, "\n"), after)
			case parser.Table:
				for row := range doc.Children(i) {
					var cells []string
					for cell := range doc.Children(row) {
						cells = append(cells, parser.PlainText(doc.Inlines(cell)))
					}
					say(strings.Join(cells, "\t"), "\n")
				}
				apart = after
			case parser.List:
				blocks(i, pick(b.Tight, "\n", "\n\n"))
				apart = after
			default:
				blocks(i, after)
			}
		}
	}
	blocks(0, "\n\n")
	return out.String()
}

// part finds the part that a link to a heading leads to.
func (md *markdownDoc) part(slug string) int {
	slug = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(slug), "#"))
	for i, part := range md.parts {
		if part.whole || slug != "" && part.slug == slug {
			return i
		}
	}
	return -1
}

// gap is the room above part i as th has it between their blocks.
func (md *markdownDoc) gap(i int, th *markdown.Theme) float32 {
	if i == 0 {
		return 0
	}
	switch part := md.parts[i]; {
	case !part.next:
		return th.Gap(&md.parts[i-1].last, &part.first) * th.FontSize
	case part.tight:
		return th.ItemSpacing * th.FontSize
	}
	return th.BlockSpacing * th.FontSize
}

var markdownCommentBlock = regexp.MustCompile(`(?s)\A\s*(?:<!--.*?-->\s*)+\z`)

// withoutMarkdownComments drops blocks of HTML comments alone, which the
// Markdown view shows as text wherever Options.Block is set.
func withoutMarkdownComments(src string) string {
	if !strings.Contains(src, "<!--") {
		return src
	}
	doc := parser.New(parser.Default)
	doc.Set(src)
	var b strings.Builder
	kept := 0
	for i := range doc.Children(0) {
		blk := doc.Block(i)
		if blk.Kind == parser.HTMLBlock && blk.Start >= kept && blk.End <= len(src) && markdownCommentBlock.MatchString(src[blk.Start:blk.End]) {
			b.WriteString(src[kept:blk.Start])
			kept = blk.End
		}
	}
	return b.String() + src[kept:]
}

// markdownLinkDefs are the lines of src that say where its [links] go, which
// stand between the blocks top.
func markdownLinkDefs(src string, doc *parser.Document, top []int) string {
	if !strings.Contains(src, "]:") {
		return ""
	}
	var defs []string
	between := func(start, end int) {
		if start < 0 || start >= end || end > len(src) {
			return
		}
		for line := range strings.SplitSeq(src[start:end], "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "[") && strings.Contains(line, "]:") {
				defs = append(defs, line)
			}
		}
	}
	at := 0
	for _, i := range top {
		b := doc.Block(i)
		between(at, b.Start)
		at = max(at, b.End)
	}
	between(at, len(src))
	return strings.Join(defs, "\n")
}

// startListAt has a part of a numbered list go on from the one before.
func startListAt(items string, number int) string {
	digits := strings.TrimLeft(items, " ")
	indent := len(items) - len(digits)
	rest := strings.TrimLeft(digits, "0123456789")
	if indent > 3 || len(rest) == len(digits) || rest == "" || rest[0] != '.' && rest[0] != ')' {
		return items
	}
	return items[:indent] + strconv.Itoa(number) + rest
}

// splitMarkdown makes parts of the blocks top of doc, the document of src.
func splitMarkdown(src string, doc *parser.Document, top []int) []*mdPart {
	var parts []*mdPart
	defs := markdownLinkDefs(src, doc, top)
	add := func(text string, part mdPart) {
		if part.text = strings.TrimRight(text, "\r\n"); defs != "" && strings.Contains(part.text, "[") {
			part.text += "\n\n" + defs
		}
		parts = append(parts, &part)
	}
	var open *mdPart // paragraphs, and the heading above them
	var from, to int
	shut := func() {
		if open != nil {
			add(src[from:to], *open)
			open = nil
		}
	}
	for _, i := range top {
		b := doc.Block(i)
		if b.Start < 0 || b.End <= b.Start || b.End > len(src) {
			continue
		}
		switch b.Kind {
		case parser.List:
			shut()
			var items []*parser.Block
			for k := range doc.Children(i) {
				if item := doc.Block(k); item.Kind == parser.Item {
					items = append(items, item)
				}
			}
			for k := 0; k < len(items); k += mdListItems {
				last := items[min(k+mdListItems, len(items))-1]
				text := src[items[k].Start:min(last.End, len(src))]
				if b.Ordered && k > 0 {
					text = startListAt(text, b.Number+k)
				}
				add(text, mdPart{first: *b, last: *b, next: k > 0, tight: b.Tight})
			}
		case parser.CodeBlock, parser.Table, parser.MathBlock:
			shut()
			add(src[b.Start:b.End], mdPart{first: *b, last: *b})
		case parser.Heading:
			// A link to a heading leads to the top of its part.
			shut()
			open, from, to = &mdPart{first: *b, last: *b, slug: markdown.Slug(parser.PlainText(doc.Inlines(i)))}, b.Start, b.End
		default:
			if open != nil && (b.End-from > mdSharedBytes || strings.Count(src[from:b.End], "\n")+1 > mdSharedLines) {
				shut()
			}
			if open == nil {
				open, from = &mdPart{first: *b}, b.Start
			}
			open.last, to = *b, b.End
		}
	}
	shut()
	return parts
}
