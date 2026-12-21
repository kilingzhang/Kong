// Package answerui reads the kong-ui blocks an agent writes inside its
// answer: it compiles a block's markup and scripts into one JavaScript
// program, runs that program in a sandbox, and hands the tree of components
// it renders to whoever draws it. See docs/specs/answer-ui.md.
package answerui

import (
	_ "embed"
	"errors"
	"strings"
)

// Language is the info string of the fenced blocks this package reads.
const Language = "kong-ui"

const (
	// MaxSourceBytes is the largest block Kong runs; a larger one shows as
	// code.
	MaxSourceBytes = 64 << 10
	// MaxNodes and MaxDepth bound the tree a block renders.
	MaxNodes = 2000
	MaxDepth = 24
	// MaxBlocksPerAnswer is how many blocks of one answer run; later ones
	// show as code.
	MaxBlocksPerAnswer = 32
)

// ErrTooLarge reports a block over MaxSourceBytes.
var ErrTooLarge = errors.New("answerui: block exceeds the size limit")

//go:embed prelude.js
var preludeJS string

var prelude = strings.Replace(preludeJS, "/*COMPONENTS*/", componentDecls(), 1)

// Program is a block compiled into one JavaScript module.
type Program struct {
	// Source is the module: the runtime, then the block as __body.
	Source string
	// Dropped tells that the block's source ended inside something (a
	// script, a tag, an expression) that was left out until it completes.
	Dropped bool
}

// Compile turns a block's source into a program. With open, the block is
// still streaming in: an unfinished script, tag or expression at its end is
// left out and elements still open close themselves. A finished block
// (open false) must be complete.
func Compile(src string, open bool) (*Program, error) {
	if len(src) > MaxSourceBytes {
		return nil, ErrTooLarge
	}
	var body strings.Builder
	dropped := false
	pos := 0
	for pos < len(src) {
		// Top-level white space separates blocks; it is not content.
		for pos < len(src) && strings.IndexByte(" \t\r\n", src[pos]) >= 0 {
			pos++
		}
		if pos >= len(src) {
			break
		}
		rest := src[pos:]
		switch {
		case hasScriptOpen(rest):
			tagEnd := strings.IndexByte(rest, '>')
			if tagEnd < 0 {
				if open {
					dropped = true
					pos = len(src)
					continue
				}
				return nil, &SyntaxError{Offset: pos, Msg: "<script> is never closed"}
			}
			closeAt := indexFold(rest[tagEnd+1:], "</script>")
			if closeAt < 0 {
				if open {
					dropped = true
					pos = len(src)
					continue
				}
				return nil, &SyntaxError{Offset: pos, Msg: "<script> is never closed"}
			}
			code := rest[tagEnd+1 : tagEnd+1+closeAt]
			c := &compiler{src: code, base: pos + tagEnd + 1}
			var out strings.Builder
			if err := c.compileJS(&out, false); err != nil {
				if errors.Is(err, errIncomplete) {
					return nil, &SyntaxError{Offset: c.base + len(code), Msg: "the script ends inside a string, comment or bracket"}
				}
				return nil, err
			}
			body.WriteString(out.String())
			body.WriteString("\n;\n")
			pos += tagEnd + 1 + closeAt + len("</script>")
		case rest[0] == '<':
			c := &compiler{src: src, pos: pos, partial: open}
			code, err := c.compileElement()
			if errors.Is(err, errIncomplete) && open {
				dropped = true
				pos = len(src)
				continue
			}
			if errors.Is(err, errIncomplete) {
				return nil, &SyntaxError{Offset: pos, Msg: "an element is never finished"}
			}
			if err != nil {
				return nil, err
			}
			body.WriteString("__out.push(")
			body.WriteString(code)
			body.WriteString(");\n")
			pos = c.pos
		case rest[0] == '{':
			c := &compiler{src: src, pos: pos + 1, partial: open}
			var expr strings.Builder
			err := c.compileJS(&expr, true)
			if errors.Is(err, errIncomplete) && open {
				dropped = true
				pos = len(src)
				continue
			}
			if errors.Is(err, errIncomplete) {
				return nil, &SyntaxError{Offset: pos, Msg: "an expression is never closed"}
			}
			if err != nil {
				return nil, err
			}
			if code := strings.TrimSpace(expr.String()); code != "" {
				body.WriteString("__out.push((")
				body.WriteString(code)
				body.WriteString("));\n")
			}
			pos = c.pos + 1
		default:
			end := strings.IndexAny(rest, "<{")
			if end < 0 {
				end = len(rest)
			}
			if text := jsxText(strings.TrimSpace(rest[:end])); text != "" {
				body.WriteString("__out.push(__h(Text, null, ")
				body.WriteString(quoteJS(text))
				body.WriteString("));\n")
			}
			pos += end
		}
	}
	var b strings.Builder
	b.Grow(len(prelude) + body.Len() + 64)
	b.WriteString(prelude)
	b.WriteString("\nfunction __body(__out) {\n")
	b.WriteString(body.String())
	b.WriteString("}\n")
	return &Program{Source: b.String(), Dropped: dropped}, nil
}

// hasScriptOpen reports whether s starts with a <script> tag, in any case.
func hasScriptOpen(s string) bool {
	if len(s) < len("<script") || !strings.EqualFold(s[:len("<script")], "<script") {
		return false
	}
	if len(s) == len("<script") {
		return true
	}
	switch s[len("<script")] {
	case '>', ' ', '\t', '\n', '\r':
		return true
	}
	return false
}

// indexFold finds the ASCII lower-case sub in s ignoring ASCII case, at
// byte offsets of s.
func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		match := true
		for j := 0; j < len(sub); j++ {
			ch := s[i+j]
			if ch >= 'A' && ch <= 'Z' {
				ch += 'a' - 'A'
			}
			if ch != sub[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}
