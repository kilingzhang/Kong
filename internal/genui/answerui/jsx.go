package answerui

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// errIncomplete reports input that ends inside a construct: a string, an
// expression, a tag. While a block streams in, the construct is dropped and
// what came before it still shows; a finished block reports it as an error.
var errIncomplete = errors.New("answerui: input ends inside a construct")

// SyntaxError is a mistake in a block's markup or script, at a byte offset
// of the block's source.
type SyntaxError struct {
	Offset int
	Msg    string
}

func (e *SyntaxError) Error() string { return fmt.Sprintf("offset %d: %s", e.Offset, e.Msg) }

// compiler turns JavaScript with JSX into plain JavaScript in which every
// element is an h(type, props, ...children) call, as React's classic
// transform does. It reads src from pos; base is src's offset in the block,
// for error positions.
type compiler struct {
	src  string
	pos  int
	base int
	// partial says the source may stop anywhere, as a block still
	// streaming does: an element the input leaves open closes itself.
	partial bool
}

func (c *compiler) errorf(format string, args ...any) error {
	return &SyntaxError{Offset: c.base + c.pos, Msg: fmt.Sprintf(format, args...)}
}

func (c *compiler) eof() bool { return c.pos >= len(c.src) }

func (c *compiler) peek(off int) byte {
	if c.pos+off < len(c.src) {
		return c.src[c.pos+off]
	}
	return 0
}

// regexOrJSXKeywords are the words after which an expression starts, so a
// slash opens a regular expression and a less-than sign an element.
var regexOrJSXKeywords = map[string]bool{
	"return": true, "typeof": true, "case": true, "do": true, "else": true, "in": true,
	"instanceof": true, "new": true, "of": true, "throw": true, "void": true, "yield": true,
	"await": true, "delete": true,
}

// prevKind is what came before the current token, which decides whether a
// slash divides and a less-than sign compares, or a value starts.
type prevKind int

const (
	prevStart prevKind = iota // start of input, or a punctuator after which a value starts
	prevValue                 // an identifier, number, string or closing bracket
)

// compileJS copies JavaScript to out, turning elements into h() calls. With
// stopAtBrace it stops before the '}' that closes the expression it started
// in; otherwise it runs to the end of src.
func (c *compiler) compileJS(out *strings.Builder, stopAtBrace bool) error {
	depth := 0
	prev := prevStart
	for !c.eof() {
		ch := c.src[c.pos]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r':
			out.WriteByte(ch)
			c.pos++
		case ch == '/' && c.peek(1) == '/':
			end := strings.IndexByte(c.src[c.pos:], '\n')
			if end < 0 {
				end = len(c.src) - c.pos
			}
			c.pos += end
		case ch == '/' && c.peek(1) == '*':
			end := strings.Index(c.src[c.pos+2:], "*/")
			if end < 0 {
				return errIncomplete
			}
			c.pos += end + 4
			out.WriteByte(' ')
		case ch == '"' || ch == '\'':
			start := c.pos
			if err := c.skipString(ch); err != nil {
				return err
			}
			out.WriteString(c.src[start:c.pos])
			prev = prevValue
		case ch == '`':
			if err := c.compileTemplate(out); err != nil {
				return err
			}
			prev = prevValue
		case ch == '/' && prev == prevStart:
			start := c.pos
			if err := c.skipRegex(); err != nil {
				return err
			}
			out.WriteString(c.src[start:c.pos])
			prev = prevValue
		case ch == '<' && prev == prevStart && c.startsElement():
			code, err := c.compileElement()
			if err != nil {
				return err
			}
			out.WriteString(code)
			prev = prevValue
		case ch == '(' || ch == '[' || ch == '{':
			depth++
			out.WriteByte(ch)
			c.pos++
			prev = prevStart
		case ch == ')' || ch == ']' || ch == '}':
			if depth == 0 {
				if ch == '}' && stopAtBrace {
					return nil
				}
				return c.errorf("unexpected %q", ch)
			}
			depth--
			out.WriteByte(ch)
			c.pos++
			prev = prevValue
		case isIdentStart(c.src, c.pos):
			start := c.pos
			c.skipIdent()
			word := c.src[start:c.pos]
			out.WriteString(word)
			if regexOrJSXKeywords[word] {
				prev = prevStart
			} else {
				prev = prevValue
			}
		case ch >= '0' && ch <= '9' || ch == '.' && c.peek(1) >= '0' && c.peek(1) <= '9':
			start := c.pos
			for !c.eof() && (isIdentPart(c.src[c.pos]) || c.src[c.pos] == '.') {
				c.pos++
			}
			out.WriteString(c.src[start:c.pos])
			prev = prevValue
		default:
			out.WriteByte(ch)
			c.pos++
			// ++ and -- after a value keep it a value; any other
			// punctuator lets a value start.
			if (ch == '+' || ch == '-') && c.peek(0) == ch && prev == prevValue {
				out.WriteByte(ch)
				c.pos++
				continue
			}
			prev = prevStart
		}
	}
	if stopAtBrace || depth > 0 {
		return errIncomplete
	}
	return nil
}

func (c *compiler) skipString(quote byte) error {
	c.pos++
	for !c.eof() {
		ch := c.src[c.pos]
		switch {
		case ch == '\\':
			c.pos += 2
		case ch == quote:
			c.pos++
			return nil
		case ch == '\n':
			return c.errorf("unterminated string")
		default:
			c.pos++
		}
	}
	return errIncomplete
}

// compileTemplate copies a template literal, compiling the expressions in
// its ${} parts.
func (c *compiler) compileTemplate(out *strings.Builder) error {
	out.WriteByte('`')
	c.pos++
	for !c.eof() {
		ch := c.src[c.pos]
		switch {
		case ch == '\\':
			end := min(c.pos+2, len(c.src))
			out.WriteString(c.src[c.pos:end])
			c.pos = end
		case ch == '`':
			out.WriteByte('`')
			c.pos++
			return nil
		case ch == '$' && c.peek(1) == '{':
			out.WriteString("${")
			c.pos += 2
			if err := c.compileJS(out, true); err != nil {
				return err
			}
			out.WriteByte('}')
			c.pos++
		default:
			out.WriteByte(ch)
			c.pos++
		}
	}
	return errIncomplete
}

func (c *compiler) skipRegex() error {
	c.pos++
	inClass := false
	for !c.eof() {
		ch := c.src[c.pos]
		switch {
		case ch == '\\':
			c.pos += 2
			continue
		case ch == '\n':
			return c.errorf("unterminated regular expression")
		case ch == '[':
			inClass = true
		case ch == ']':
			inClass = false
		case ch == '/' && !inClass:
			c.pos++
			for !c.eof() && isIdentPart(c.src[c.pos]) {
				c.pos++
			}
			return nil
		}
		c.pos++
	}
	return errIncomplete
}

// startsElement reports whether the '<' at pos opens an element or a
// fragment rather than comparing.
func (c *compiler) startsElement() bool {
	next := c.peek(1)
	return next == '>' || isIdentStart(c.src, c.pos+1)
}

func isIdentStart(s string, i int) bool {
	if i >= len(s) {
		return false
	}
	ch := s[i]
	if ch == '_' || ch == '$' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' {
		return true
	}
	if ch < utf8.RuneSelf {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return unicode.IsLetter(r)
}

func isIdentPart(ch byte) bool {
	return ch == '_' || ch == '$' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch >= utf8.RuneSelf
}

func (c *compiler) skipIdent() {
	for !c.eof() && isIdentPart(c.src[c.pos]) {
		c.pos++
	}
}

func (c *compiler) skipSpace() {
	for !c.eof() {
		switch c.src[c.pos] {
		case ' ', '\t', '\n', '\r':
			c.pos++
		default:
			return
		}
	}
}

// elementName reads a tag name: letters, digits, '.', '-' and ':'.
func (c *compiler) elementName() string {
	start := c.pos
	for !c.eof() {
		ch := c.src[c.pos]
		if isIdentPart(ch) || ch == '.' || ch == '-' || ch == ':' {
			c.pos++
			continue
		}
		break
	}
	return c.src[start:c.pos]
}

// typeExpr is how a tag names its component: a capitalized or dotted name
// is a binding in scope (a built-in component or one the block defines),
// anything else a string the renderer reports as unknown.
func typeExpr(name string) string {
	if name == "" {
		return "__Fragment"
	}
	first, _ := utf8.DecodeRuneInString(name)
	if unicode.IsUpper(first) || strings.Contains(name, ".") {
		return name
	}
	return quoteJS(name)
}

func quoteJS(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// compileElement compiles the element or fragment at pos, which starts with
// '<', into an h() call. Input ending inside its opening tag is
// errIncomplete; input ending inside its children closes it with the
// children that came complete.
func (c *compiler) compileElement() (string, error) {
	c.pos++ // '<'
	c.skipSpace()
	name := c.elementName()
	var props []string
	selfClosing := false
	for {
		c.skipSpace()
		if c.eof() {
			return "", errIncomplete
		}
		ch := c.src[c.pos]
		if ch == '/' {
			if c.peek(1) == 0 {
				return "", errIncomplete
			}
			if c.peek(1) != '>' {
				return "", c.errorf("expected '>' after '/' in <%s>", name)
			}
			c.pos += 2
			selfClosing = true
			break
		}
		if ch == '>' {
			c.pos++
			break
		}
		if ch == '{' {
			// {...spread}
			c.pos++
			c.skipSpace()
			if rest := c.src[c.pos:]; !strings.HasPrefix(rest, "...") {
				if len(rest) < 3 && strings.HasPrefix("...", rest) {
					return "", errIncomplete
				}
				return "", c.errorf("expected a spread in <%s>", name)
			}
			c.pos += 3
			var expr strings.Builder
			if err := c.compileJS(&expr, true); err != nil {
				return "", err
			}
			c.pos++ // '}'
			props = append(props, "...("+strings.TrimSpace(expr.String())+")")
			continue
		}
		if name == "" {
			return "", c.errorf("a fragment takes no attributes")
		}
		if !isIdentStart(c.src, c.pos) {
			return "", c.errorf("unexpected %q in <%s>", ch, name)
		}
		attr := c.elementName()
		c.skipSpace()
		if c.eof() {
			return "", errIncomplete
		}
		if c.src[c.pos] != '=' {
			props = append(props, quoteJS(attr)+": true")
			continue
		}
		c.pos++
		c.skipSpace()
		if c.eof() {
			return "", errIncomplete
		}
		var value string
		switch q := c.src[c.pos]; q {
		case '"', '\'':
			start := c.pos + 1
			end := strings.IndexByte(c.src[start:], q)
			if end < 0 {
				return "", errIncomplete
			}
			value = quoteJS(decodeEntities(c.src[start : start+end]))
			c.pos = start + end + 1
		case '{':
			c.pos++
			var expr strings.Builder
			if err := c.compileJS(&expr, true); err != nil {
				return "", err
			}
			c.pos++ // '}'
			value = "(" + strings.TrimSpace(expr.String()) + ")"
		case '<':
			code, err := c.compileElement()
			if err != nil {
				return "", err
			}
			value = code
		default:
			return "", c.errorf("unexpected %q as the value of %s", q, attr)
		}
		props = append(props, quoteJS(attr)+": "+value)
	}
	var b strings.Builder
	b.WriteString("__h(")
	b.WriteString(typeExpr(name))
	if len(props) == 0 {
		b.WriteString(", null")
	} else {
		b.WriteString(", {")
		b.WriteString(strings.Join(props, ", "))
		b.WriteString("}")
	}
	if !selfClosing {
		children, err := c.compileChildren(name)
		if err != nil {
			return "", err
		}
		for _, child := range children {
			b.WriteString(", ")
			b.WriteString(child)
		}
	}
	b.WriteString(")")
	return b.String(), nil
}

// compileChildren compiles an element's children up to and including its
// closing tag. Input ending first returns the children that came complete
// when the source is partial: a streaming block shows the element with
// them.
func (c *compiler) compileChildren(name string) ([]string, error) {
	var children []string
	for {
		if c.eof() {
			if !c.partial {
				return nil, c.errorf("<%s> is never closed", name)
			}
			return children, nil
		}
		ch := c.src[c.pos]
		switch {
		case ch == '<' && c.peek(1) == '/':
			save := c.pos
			c.pos += 2
			c.skipSpace()
			closing := c.elementName()
			c.skipSpace()
			if c.eof() {
				if !c.partial {
					c.pos = save
					return nil, c.errorf("<%s> is never closed", name)
				}
				return children, nil
			}
			if c.src[c.pos] != '>' {
				return nil, c.errorf("expected '>' to close </%s>", closing)
			}
			if closing != name {
				if name == "" {
					return nil, c.errorf("</%s> closes a fragment", closing)
				}
				return nil, c.errorf("</%s> closes <%s>", closing, name)
			}
			c.pos++
			return children, nil
		case ch == '<':
			code, err := c.compileElement()
			if errors.Is(err, errIncomplete) && c.partial {
				c.pos = len(c.src)
				return children, nil
			}
			if err != nil {
				return nil, err
			}
			children = append(children, code)
		case ch == '{':
			c.pos++
			var expr strings.Builder
			err := c.compileJS(&expr, true)
			if errors.Is(err, errIncomplete) && c.partial {
				c.pos = len(c.src)
				return children, nil
			}
			if err != nil {
				return nil, err
			}
			c.pos++ // '}'
			if code := strings.TrimSpace(expr.String()); code != "" {
				children = append(children, "("+code+")")
			}
		default:
			start := c.pos
			for !c.eof() && c.src[c.pos] != '<' && c.src[c.pos] != '{' {
				c.pos++
			}
			if text := jsxText(c.src[start:c.pos]); text != "" {
				children = append(children, quoteJS(text))
			}
		}
	}
}

// jsxText trims and joins a run of element text as JSX does: lines lose
// their leading and trailing white space, blank lines go, and the rest join
// with single spaces.
func jsxText(raw string) string {
	if !strings.ContainsAny(raw, "\n\r") {
		return decodeEntities(raw)
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n")
	var parts []string
	for i, line := range lines {
		if i > 0 {
			line = strings.TrimLeft(line, " \t")
		}
		if i < len(lines)-1 {
			line = strings.TrimRight(line, " \t")
		}
		if line != "" {
			parts = append(parts, line)
		}
	}
	return decodeEntities(strings.Join(parts, " "))
}

var entityReplacer = strings.NewReplacer(
	"&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&apos;", "'",
	"&nbsp;", "\u00a0", "&middot;", "·", "&mdash;", "—", "&ndash;", "–", "&hellip;", "…",
	"&rarr;", "→", "&larr;", "←", "&times;", "×", "&bull;", "•",
	"&#123;", "{", "&#125;", "}",
)

func decodeEntities(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}
	return entityReplacer.Replace(s)
}
