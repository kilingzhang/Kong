// Package mountpath translates file paths between the computer that holds a
// project (the host) and the one a chat lives on, which mounts the project
// somewhere else. It finds paths inside any text: a reply, a command line,
// tool arguments.
package mountpath

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"kong/internal/kongproto"
)

// extraDir is where a mount shows the outside folders a lease shares.
const extraDir = ".kong-extra"

// Rewriter replaces the paths of one computer with those of the other. A nil
// Rewriter changes nothing.
type Rewriter struct {
	mu    sync.RWMutex
	rules []rule // longest source path first
}

type rule struct {
	from    string
	to      string // with forward slashes
	pattern *regexp.Regexp
	// hint is a piece of from that every spelling of it holds.
	hint    string
	windows bool // from is a Windows path
	// root marks the project folder itself.
	root bool
	// drive marks the folder whose entries are the drives of a Windows host.
	drive bool
}

// ToHost reads in the host's folders what the runner wrote about its mount of
// them. An unknown mount gives nil.
func ToHost(mountRoot, hostRoot string, extras []kongproto.ExtraRoot) *Rewriter {
	mount := trimSlashes(mountRoot)
	if mount == "" || strings.TrimSpace(hostRoot) == "" {
		return nil
	}
	r := &Rewriter{}
	r.add(rule{from: mount, to: hostRoot, root: true})
	for _, er := range extras {
		if er.Scope == kongproto.ExtraRootScopeAll {
			// The folder is named after the alias, "*".
			all := rule{from: mount + "/" + extraDir + "/*", drive: isWindows(hostRoot)}
			r.add(all)
			continue
		}
		if er.Alias != "" && er.HostPath != "" {
			r.add(rule{from: mount + "/" + extraDir + "/" + er.Alias, to: er.HostPath})
		}
	}
	return r
}

// ToMount writes the host's folders as the runner sees them. A folder that is
// reached through a link is known by both names.
func ToMount(mountRoot, hostRoot string, extras []kongproto.ExtraRoot) *Rewriter {
	mount := trimSlashes(mountRoot)
	if mount == "" || strings.TrimSpace(hostRoot) == "" {
		return nil
	}
	r := &Rewriter{}
	add := func(host, to string, root bool) {
		r.add(rule{from: host, to: to, root: root})
		if real, err := filepath.EvalSymlinks(host); err == nil && real != host {
			r.add(rule{from: real, to: to, root: root})
		}
	}
	add(hostRoot, mount, true)
	for _, er := range extras {
		if er.Scope != kongproto.ExtraRootScopeAll && er.Alias != "" && er.HostPath != "" {
			add(er.HostPath, mount+"/"+extraDir+"/"+er.Alias, false)
		}
	}
	return r
}

func (r *Rewriter) add(n rule) {
	n.from = trimSlashes(n.from)
	n.to = trimSlashes(n.to)
	if n.from == "" {
		return
	}
	n.windows = isWindows(n.from)
	pattern, hint := spellings(n.from, n.windows)
	n.pattern, n.hint = regexp.MustCompile(pattern), hint
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules = slices.DeleteFunc(r.rules, func(o rule) bool { return o.from == n.from })
	r.rules = append(r.rules, n)
	slices.SortStableFunc(r.rules, func(a, b rule) int { return len(b.from) - len(a.from) })
}

func isWindows(p string) bool {
	return len(p) >= 2 && p[1] == ':' || strings.HasPrefix(p, `\\`)
}

// trimSlashes writes p with forward slashes and none at its end.
func trimSlashes(p string) string {
	p = strings.TrimSpace(p)
	if isWindows(p) {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	return strings.TrimRight(p, "/")
}

// separator is one path separator as texts write it: doubled inside JSON.
const separator = `(?:\\\\|\\|/)`

// spellings is a pattern of the ways a text writes the absolute path from:
// with either separator, with its spaces escaped for a shell or a link, from
// the home folder, and on Windows also as Git Bash has it.
func spellings(from string, windows bool) (pattern, hint string) {
	segments := strings.Split(from, "/")
	for _, s := range segments {
		if len(s) > len(hint) && !strings.ContainsFunc(s, func(c rune) bool { return c == ' ' || c > unicode.MaxASCII }) {
			hint = s
		}
	}
	if windows {
		hint = strings.ToLower(hint)
	}
	join := func(segments []string) string {
		var b strings.Builder
		for _, s := range segments {
			b.WriteString(separator)
			for _, c := range s {
				switch {
				case c == ' ':
					b.WriteString(`(?: |\\ |%20)`)
				case c > unicode.MaxASCII:
					var escaped strings.Builder
					for _, x := range []byte(string(c)) {
						fmt.Fprintf(&escaped, "%%%02X", x)
					}
					b.WriteString("(?:" + string(c) + "|(?i:" + escaped.String() + "))")
				default:
					b.WriteString(regexp.QuoteMeta(string(c)))
				}
			}
		}
		return b.String()
	}
	first, rest := segments[0], segments[1:]
	head := ""
	if len(first) == 2 && first[1] == ':' {
		head = "(?:" + first + "|" + separator + first[:1] + ")"
	} else {
		head = regexp.QuoteMeta(first)
	}
	pattern = head + join(rest)
	if len(rest) >= 2 && (rest[0] == "Users" || rest[0] == "home") {
		pattern = "(?:" + head + join(rest[:2]) + "|~)" + join(rest[2:])
	}
	if windows {
		pattern = "(?i)" + pattern
	}
	return pattern, hint
}

// Text is s with every path r knows rewritten.
func (r *Rewriter) Text(s string) string {
	if r == nil || s == "" {
		return s
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var lower string
	type found struct {
		rule       *rule
		start, end int
	}
	var all []found
	for i := range r.rules {
		n := &r.rules[i]
		in := s
		if n.windows {
			if lower == "" {
				lower = strings.ToLower(s)
			}
			in = lower
		}
		if !strings.Contains(in, n.hint) {
			continue
		}
		for _, m := range n.pattern.FindAllStringIndex(s, -1) {
			// The mount of a project that holds Kong's own folder, such as
			// the home folder, lies inside it and is translated already.
			translated := strings.HasPrefix(n.to, n.from+"/") && strings.HasPrefix(s[m[0]:], n.to)
			if !translated && startsName(s, m[0]) && endsName(s, m[1]) {
				all = append(all, found{n, m[0], m[1]})
			}
		}
	}
	if len(all) == 0 {
		return s
	}
	// Where two rules match at one place, the longer source path stands.
	slices.SortStableFunc(all, func(a, b found) int { return a.start - b.start })
	var out strings.Builder
	done := 0
	for _, f := range all {
		if f.start < done {
			continue
		}
		to, end := f.rule.replacement(s, f.start, f.end)
		out.WriteString(s[done:f.start])
		out.WriteString(to)
		done = end
	}
	out.WriteString(s[done:])
	return out.String()
}

func isNameRune(c rune) bool {
	return c == '-' || c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c)
}

// startsName reports whether a path can begin at s[at]: not in the middle of a
// longer one. A diff writes "a/" and "b/" before a path.
func startsName(s string, at int) bool {
	before, size := utf8.DecodeLastRuneInString(s[:at])
	if size == 0 || !isNameRune(before) || before > unicode.MaxASCII {
		return true
	}
	return diffSide(s, at)
}

func diffSide(s string, at int) bool {
	return at >= 1 && (s[at-1] == 'a' || s[at-1] == 'b') && (at == 1 || strings.IndexByte(" \t\n\"", s[at-2]) >= 0)
}

// endsName reports whether the last folder of a match ends at s[at], so that
// "shop" is not found in "shop-old".
func endsName(s string, at int) bool {
	next, size := utf8.DecodeRuneInString(s[at:])
	if size == 0 {
		return true
	}
	if next == '.' {
		after, n := utf8.DecodeRuneInString(s[at+size:])
		return n == 0 || !isNameRune(after)
	}
	return !isNameRune(next) || next > unicode.MaxASCII
}

// tails are what follows a match in a Windows path, up to its last separator,
// by how the separators are written. The last name has none to change, so
// whatever text follows it is left alone.
var tails = map[string]*regexp.Regexp{
	`\`:  tailPattern(`\\`),
	`\\`: tailPattern(`\\\\`),
}

func tailPattern(sep string) *regexp.Regexp {
	word := "[^\\\\/ \"'<>|*?:`\r\n\t]+"
	return regexp.MustCompile(`^(?:` + sep + `(?:` + word + `(?: ` + word + `)*` + sep + `)*)?`)
}

var driveEntry = regexp.MustCompile(`^` + separator + `([A-Za-z])\b`)

// replacement is what stands for the match s[start:end] and whatever of the
// path after it has to change with it, and where that ends.
func (n *rule) replacement(s string, start, end int) (string, int) {
	match := s[start:end]
	to := n.to
	if n.drive {
		if m := driveEntry.FindStringSubmatchIndex(s[end:]); m != nil {
			to, end = strings.ToUpper(s[end+m[2]:end+m[3]])+":", end+m[1]
		}
	}
	if diffSide(s, start) && n.root {
		to = ""
	}
	switch {
	case strings.Contains(match, "%20"):
		to = strings.ReplaceAll(to, " ", "%20")
	case strings.Contains(match, `\ `):
		to = strings.ReplaceAll(to, " ", `\ `)
	case strings.HasSuffix(s[:start], "]("):
		// A bare link destination ends at a space.
		to = strings.ReplaceAll(to, " ", "%20")
	}
	if strings.HasSuffix(s[:start], "file://") && to != "" && !strings.HasPrefix(to, "/") {
		to = "/" + to
	}
	// The rest of a Windows path follows with forward slashes too.
	style := ""
	if n.windows {
		unspaced := strings.ReplaceAll(match, `\ `, " ")
		if strings.Contains(unspaced, `\\`) {
			style = `\\`
		} else if strings.Contains(unspaced, `\`) {
			style = `\`
		}
	}
	if style != "" {
		tail := tails[style].FindString(s[end:])
		to += strings.ReplaceAll(tail, style, "/")
		end += len(tail)
	}
	return to, end
}

// mentions reports whether raw may name a path r knows.
func (r *Rewriter) mentions(raw []byte) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var lower []byte
	for _, n := range r.rules {
		in := raw
		if n.windows {
			if lower == nil {
				lower = bytes.ToLower(raw)
			}
			in = lower
		}
		if bytes.Contains(in, []byte(n.hint)) {
			return true
		}
	}
	return false
}

// Value is v with every string it holds as JSON rewritten.
func Value[T any](r *Rewriter, v T) T {
	if r == nil {
		return v
	}
	encode := func(x any) ([]byte, error) {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		err := e.Encode(x)
		return bytes.TrimSuffix(b.Bytes(), []byte("\n")), err
	}
	raw, err := encode(v)
	if err != nil || !r.mentions(raw) {
		return v
	}
	var tree any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&tree) != nil {
		return v
	}
	var walk func(any) any
	walk = func(x any) any {
		switch x := x.(type) {
		case string:
			return r.Text(x)
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			for k := range x {
				x[k] = walk(x[k])
			}
		}
		return x
	}
	if raw, err = encode(walk(tree)); err != nil {
		return v
	}
	var out T
	if json.Unmarshal(raw, &out) != nil {
		return v
	}
	return out
}

// Hold splits s, the text so far of a reply that is still being written, where
// a path that r knows may have begun and not ended. The caller keeps held and
// puts it before what comes next.
func (r *Rewriter) Hold(s string) (ready, held string) {
	if r == nil || s == "" {
		return s, ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, n := range r.rules {
		tail := s[max(0, len(s)-len(n.from)):]
		for i := range tail {
			end := tail[i:]
			if n.windows {
				end = strings.ToLower(strings.ReplaceAll(end, `\`, "/"))
			}
			from := n.from
			if n.windows {
				from = strings.ToLower(from)
			}
			if len(end) > len(held) && strings.HasPrefix(from, end) && startsName(s, len(s)-len(end)) {
				held = s[len(s)-len(end):]
				break
			}
		}
	}
	return s[:len(s)-len(held)], held
}
