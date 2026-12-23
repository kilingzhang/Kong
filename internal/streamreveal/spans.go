package streamreveal

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// A paragraph shows here while its text comes in and as the Markdown view's
// own after, so its runs are to be those of the view to the pixel: the same
// fonts, colors, icons and links. What the view draws in ways of its own, as
// color swatches, it shows from the start.

const (
	objectRune = "\uFFFC"
	// joiner keeps a link's icon on the line of its first word, as the
	// view does.
	joiner = "\u2060"
)

// flattenBlockInlines returns the runs of a paragraph or a heading, and
// whether they are all the view would show.
func flattenBlockInlines(d *parser.Document, blockIdx int, bs resolvedBlockStyle, opts *markdown.Options) ([]styledInlineRun, bool) {
	inlines := d.Inlines(blockIdx)
	base := styledInlineRun{Font: bs.Font, Size: bs.BaseSize, Weight: bs.Weight, Color: bs.Text}
	var out []styledInlineRun
	same := true
	add := func(r styledInlineRun, text string, start, end int) {
		if text != "" {
			r.Text, r.StartByte, r.EndByte = text, start, end
			out = append(out, r)
		}
	}
	object := func(r styledInlineRun, o markdown.InlineObject, start, end int) {
		r.Object, r.Background, r.Link = &o, ui.Color{}, true
		add(r, objectRune, start, end)
	}
	linkStyle := func(r styledInlineRun, dest string) styledInlineRun {
		r.Color, r.Link = bs.Link, true
		if opts.LinkColor != nil && dest != "" {
			if col, ok := opts.LinkColor(dest); ok && col.A > 0 {
				r.Color = col
			}
		}
		r.Weight = max(r.Weight, bs.LinkWeight)
		return r
	}
	var walk func(idx, end int, cur styledInlineRun)
	walk = func(idx, end int, cur styledInlineRun) {
		for idx < end && same {
			in := inlines[idx]
			next := max(in.Next, idx+1)
			switch in.Kind {
			case parser.Text:
				if !cur.Link && mayHoldToken(in.Text) {
					same = false
				}
				add(cur, in.Text, in.Start, in.End)
			case parser.SoftBreak:
				add(cur, " ", in.Start, in.End)
			case parser.LineBreak:
				add(cur, "\n", in.Start, in.End)
			case parser.Code:
				r := cur
				if !cur.Link {
					if mayBeToken(in.Text) {
						same = false
					}
					if !bs.Colored {
						r.Color = bs.Code
					}
					if opts.CodeLink != nil {
						if dest, ok := opts.CodeLink(in.Text); ok && dest != "" {
							r = linkStyle(cur, dest)
							if bs.Colored && r.Color == bs.Link {
								r.Color = cur.Color
							}
						}
					}
				}
				r.Font = bs.CodeFont
				r.Size *= bs.InlineCodeSize
				r.Background, r.Radius = bs.CodeBg, max(3, r.Size/4)
				r.Whole, r.Link = true, true
				add(r, in.Text, in.Start, in.End)
			case parser.Strong:
				r := cur
				r.Weight = bs.Bold
				if !cur.Link && !bs.Colored {
					r.Color = bs.Strong
				}
				walk(idx+1, next, r)
			case parser.Emphasis:
				r := cur
				r.Italic = true
				walk(idx+1, next, r)
			case parser.Strikethrough:
				r := cur
				r.Strikethrough = true
				walk(idx+1, next, r)
			case parser.Link:
				if cur.Link {
					walk(idx+1, next, cur)
					break
				}
				if in.Pending {
					in.Dest = ""
				}
				r := linkStyle(cur, in.Dest)
				if opts.LinkIcon != nil && !in.Pending {
					if o, ok := opts.LinkIcon(in.Dest, cur.Size); ok && o.Width > 0 {
						object(r, o, in.Start, in.Start)
						add(r, joiner, in.Start, in.Start)
					}
				}
				walk(idx+1, next, r)
			case parser.Math:
				if opts.InlineMath != nil {
					if o, ok := opts.InlineMath(in.Text, cur.Size); ok && o.Width > 0 {
						object(cur, o, in.Start, in.End)
						break
					}
				}
				r := cur
				r.Color, r.Link = bs.Muted, true
				r.Font = bs.CodeFont
				if !cur.Italic {
					r.Size = bs.BodySize * bs.CodeSize
				}
				add(r, in.Text, in.Start, in.End)
			default:
				// HTML tags, footnotes, mentions and images within text.
				same = false
			}
			idx = next
		}
	}
	walk(0, len(inlines), base)
	if !same {
		return nil, false
	}
	if opts.FindLinks != nil && opts.TextLink != nil {
		b, src := d.Block(blockIdx), d.Source()
		writing := b.End >= len(src) && !strings.HasSuffix(src, " ") && !strings.HasSuffix(src, "\n")
		out = linkRuns(out, opts, writing, linkStyle)
	}
	return out, true
}

// linkRuns cuts runs at the links Options.FindLinks and TextLink find in
// their text, as the view does.
func linkRuns(runs []styledInlineRun, opts *markdown.Options, writing bool, style func(styledInlineRun, string) styledInlineRun) []styledInlineRun {
	var b strings.Builder
	for _, r := range runs {
		if r.Link {
			b.WriteString(strings.Repeat(objectRune, utf8.RuneCountInString(r.Text)))
		} else {
			b.WriteString(r.Text)
		}
	}
	text := b.String()
	groups := slices.Clone(opts.FindLinks(text))
	if len(groups) == 0 {
		return runs
	}
	first := func(g []markdown.TextSpan) int {
		if len(g) == 0 {
			return 0
		}
		return g[0].Start
	}
	slices.SortStableFunc(groups, func(a, b []markdown.TextSpan) int { return first(a) - first(b) })
	type found struct {
		start, end int
		dest       string
	}
	var links []found
	last := 0
	for _, readings := range groups {
		end := 0
		for _, s := range readings {
			end = max(end, s.End)
		}
		if writing && end <= len(text) && !strings.ContainsFunc(text[end:], func(r rune) bool { return unicode.IsSpace(r) || r >= utf8.RuneSelf }) {
			continue // it may go on
		}
		for _, s := range readings {
			if s.Start < last || s.Start >= s.End || s.End > len(text) || strings.Contains(text[s.Start:s.End], objectRune) ||
				strings.HasSuffix(text[:s.Start], objectRune) || strings.HasPrefix(text[s.End:], objectRune) {
				continue
			}
			if dest, ok := opts.TextLink(text[s.Start:s.End]); ok && dest != "" {
				links = append(links, found{s.Start, s.End, dest})
				last = s.End
				break
			}
		}
	}
	if len(links) == 0 {
		return runs
	}
	out := make([]styledInlineRun, 0, len(runs)+2*len(links))
	at := 0
	for _, r := range runs {
		if r.Link {
			at += utf8.RuneCountInString(r.Text) * len(objectRune)
			out = append(out, r)
			continue
		}
		exact := r.EndByte-r.StartByte == len(r.Text)
		for r.Text != "" {
			for len(links) > 0 && links[0].end <= at {
				links = links[1:]
			}
			n, part := len(r.Text), r
			if len(links) > 0 {
				if l := links[0]; at >= l.start {
					n, part = min(n, l.end-at), style(r, l.dest)
				} else {
					n = min(n, l.start-at)
				}
			}
			part.Text = r.Text[:n]
			if exact {
				part.EndByte = r.StartByte + n
				r.StartByte += n
			}
			out = append(out, part)
			r.Text = r.Text[n:]
			at += n
		}
	}
	return out
}

// drawObjects draws the icons and formulas of runs in el.
func drawObjects(el ui.Element, runs []styledInlineRun) {
	var at []int
	var objects []*markdown.InlineObject
	n := 0
	for _, r := range runs {
		if r.Object != nil {
			at, objects = append(at, n), append(objects, r.Object)
		}
		n += utf8.RuneCountInString(r.Text)
	}
	if len(objects) == 0 {
		return
	}
	el.DrawObjects(func(p *ui.Painter, i int, box ui.Rect) {
		if k, ok := slices.BinarySearch(at, i); ok && objects[k].Draw != nil {
			objects[k].Draw(p, box)
		}
	})
}

var (
	tokenInText = regexp.MustCompile(`(?i)#[0-9a-f]{3}|\b(rgb|hsl|hwb|lab|lch|oklab|oklch|color)a?\(|gradient\(|\d{4}-\d\d-\d\dT\d`)
	tokenInCode = regexp.MustCompile(`(?i)^\s*(#[0-9a-f]{3}|\d|(rgb|hsl|hwb|lab|lch|oklab|oklch|color)a?\(|[a-z-]*gradient\(|(?-i:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|HTTP)\b)`)
)

// mayHoldToken and mayBeToken report whether the view may show something of
// text, or of code, in a look of its own: a color, a time, a schedule or an
// HTTP status (Options.ColorLiterals and RichTokens).
func mayHoldToken(text string) bool { return tokenInText.MatchString(text) }

func mayBeToken(code string) bool {
	if tokenInCode.MatchString(code) {
		return true
	}
	_, ok := markdown.ParseCron(code)
	return ok
}
