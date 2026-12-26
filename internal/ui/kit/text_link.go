package kit

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/pathfmt"
)

// Text an agent or the user writes names web pages, files and folders. These
// functions find them; only what is a whole web address, or a path that exists
// on the session's computer, becomes a link.

const maxWebAddressLength = 4096

// shellVariableRE marks a template, as "$HOST" or "${PORT}" does; a query
// such as "?$filter=1" is not one.
var shellVariableRE = regexp.MustCompile(`\$\{|\$[A-Z_]{2,}`)

var loopbackAddressRE = regexp.MustCompile(`^(localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]):\d{2,5}(/\S*)?$`)

// WebAddress returns the page text names, when all of it is one address: an
// http(s) URL, or a server on this machine written as "localhost:3000".
// Templates such as "http://<host>:${PORT}" are not addresses.
func WebAddress(text string) (string, bool) {
	s := strings.TrimSpace(text)
	if s == "" || len(s) > maxWebAddressLength || strings.ContainsAny(s, " \t\r\n\"'`<>{}…") || shellVariableRE.MatchString(s) {
		return "", false
	}
	if m := loopbackAddressRE.FindStringSubmatch(s); m != nil {
		if m[1] == "0.0.0.0" {
			s = "127.0.0.1" + strings.TrimPrefix(s, m[1])
		}
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || strings.Contains(u.Host, "*") {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return "", false
	}
	return s, true
}

// PathProbe asks the session's computer what is at path, absolute or from its
// home. pending means the answer is still on its way.
type PathProbe func(path string) (stat pathfmt.PathStat, pending bool)

// TextLinkResolver turns written text into link destinations for one session.
type TextLinkResolver struct {
	Roots  []string // folders relative paths are tried in, the first that has one wins
	Remote bool     // the computer's files are read through its server
	Probe  PathProbe
}

// Resolve returns where text leads: a web address, or a file: URL of a file or
// folder that exists. pending means an answer is still on its way, so a miss
// must not be remembered.
func (r TextLinkResolver) Resolve(text string) (dest string, ok, pending bool) {
	if address, ok := WebAddress(text); ok {
		return address, true, false
	}
	existsFn := FileExistsOnDisk
	if r.Remote {
		existsFn = nil
	}
	var tried []string
	for _, root := range r.Roots {
		// Asking about a network share signs in to whatever machine it
		// names, so a message alone never does that.
		if isWindowsUNCAbs(strings.TrimSpace(text)) && !sameUNCHost(root, text) {
			continue
		}
		target, parsed := parseCodePath(text, root, existsFn, r.Remote)
		if !parsed || slices.Contains(tried, target.Path) {
			continue
		}
		tried = append(tried, target.Path)
		stat, waiting := r.Probe(target.Path)
		if waiting {
			return "", false, true
		}
		if stat.Kind == pathfmt.PathMissing {
			continue
		}
		if stat.Path != "" && isHomePath(target.Path) {
			target.Path = stat.Path
		}
		target.IsDir = stat.Kind == pathfmt.PathDir
		if target.IsDir {
			target.Line, target.EndLine, target.Col = 0, 0, 0
		}
		return EncodeFilePreviewURL(target), true, false
	}
	return "", false, false
}

// sameUNCHost reports whether the share path names is on the machine the
// folder root is already opened from.
func sameUNCHost(root, path string) bool {
	host, _, _ := strings.Cut(strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(path), "\\", "/"), "/"), "/")
	return matchesUNCProjectHost(root, host)
}

// ScanTextPaths finds what may be a path or a local server address in prose.
// Each group reads the same word in order of preference, since a path written
// against Chinese text ("日志在~/a.log里") has no space to end it; the first
// reading that resolves is the link. No reading ever stops short inside a
// path, which would link a parent folder in place of what was written.
func ScanTextPaths(text string) [][]markdown.TextSpan {
	var groups [][]markdown.TextSpan
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		from := start
		start = -1
		if group := pathReadings(text, from, end); len(group) > 0 {
			groups = append(groups, group)
		}
	}
	for i, r := range text {
		if endsTextPath(r) {
			flush(i)
		} else if start < 0 {
			start = i
		}
	}
	flush(len(text))
	return groups
}

var taskNameStartRE = regexp.MustCompile(`\b(?i:T)-[1-9]\d{0,8}[ \x{a0}]?·[ \x{a0}]?`)

// maxTaskDevice is how many letters of what follows a task's number are read
// as its device's name.
const maxTaskDevice = 64

// ScanTextTasks finds what may be the full name of a task in prose, as in
// "T-128 · dev-remote". A device's name can hold spaces, and Chinese is written
// right after it, so each place has a reading for every end the name can have,
// the longest first.
func ScanTextTasks(text string) [][]markdown.TextSpan {
	var groups [][]markdown.TextSpan
	for _, at := range taskNameStartRE.FindAllStringIndex(text, -1) {
		if before, _ := utf8.DecodeLastRuneInString(text[:at[0]]); at[0] > 0 && strings.ContainsRune(`-_/.\#`, before) {
			continue // part of a longer name, a path, or a file
		}
		var group []markdown.TextSpan
		end := at[1]
		for range maxTaskDevice {
			r, size := utf8.DecodeRuneInString(text[end:])
			if size == 0 || r == '\n' || r == '\uFFFC' {
				break
			}
			if end += size; !unicode.IsSpace(r) && endsName(text[:end], text[end:]) {
				group = append(group, markdown.TextSpan{Start: at[0], End: end})
			}
		}
		if slices.Reverse(group); len(group) > 0 {
			groups = append(groups, group)
		}
	}
	return groups
}

// endsName reports whether a name can end between two parts of a text: not
// within a word, nor before a hyphen or a dot that goes on with one.
func endsName(before, after string) bool {
	word := func(s string) bool {
		r, _ := utf8.DecodeRuneInString(s)
		return r < 0x2E80 && (unicode.IsLetter(r) || unicode.IsDigit(r))
	}
	last, _ := utf8.DecodeLastRuneInString(before)
	if after != "" && strings.IndexByte("-_.'@", after[0]) >= 0 {
		return !word(after[1:])
	}
	return !word(string(last)) || !word(after)
}

// endsTextPath reports whether r ends a word of prose. Brackets, "<>" and "*"
// do not: they are part of names such as "app/[id]/page.tsx", and of patterns
// and placeholders that must not be read as the folder before them.
func endsTextPath(r rune) bool {
	if r < utf8.RuneSelf {
		return strings.ContainsRune(" \t\r\n\"'`|", r)
	}
	// Full-width punctuation ends a path; dashes and connectors belong to
	// names, and an ellipsis stands for the part left out.
	return unicode.IsSpace(r) || r != '…' && unicode.IsPunct(r) && !unicode.In(r, unicode.Pd, unicode.Pc)
}

// trimWord drops the sentence punctuation and enclosing brackets around the
// word at text[a:b]. It reports false for a path cut short with "...".
func trimWord(text string, a, b int) (int, int, bool) {
	const openers, closers = "([{<", ")]}>"
	for a < b {
		word := text[a:b]
		first, last := strings.IndexByte(openers, word[0]), strings.IndexByte(closers, word[len(word)-1])
		switch {
		case strings.IndexByte(".,;:!?-", word[len(word)-1]) >= 0:
			if strings.HasSuffix(word, "...") && strings.HasSuffix(strings.TrimRight(word, "."), "/") {
				return a, b, false
			}
			b--
		case first >= 0 && (strings.Count(word, openers[first:first+1]) > strings.Count(word, closers[first:first+1]) || last == first):
			a++
			if last == first {
				b--
			}
		case last >= 0 && strings.Count(word, closers[last:last+1]) > strings.Count(word, openers[last:last+1]):
			b--
		default:
			return a, b, true
		}
	}
	return a, b, false
}

var endsInFileNameRE = regexp.MustCompile(`\.[A-Za-z0-9]{1,10}(:\d+(-\d+|:\d+)?)?$`)

func pathReadings(text string, from, to int) []markdown.TextSpan {
	a, b, ok := trimWord(text, from, to)
	if !ok {
		return nil
	}
	var group []markdown.TextSpan
	add := func(x, y int) {
		if s := (markdown.TextSpan{Start: x, End: y}); x < y && looksLikePath(text[x:y]) && !slices.Contains(group, s) {
			group = append(group, s)
		}
	}
	starts := []int{a}
	// "--config=./a.toml": what follows a key.
	if i := strings.IndexByte(text[a:b], '='); i >= 0 && !strings.Contains(text[a:a+i], "/") {
		starts = append(starts, a+i+1)
	}
	// Chinese written right before the path.
	if i := a + strings.IndexFunc(text[a:b], func(r rune) bool { return r < utf8.RuneSelf }); i > a {
		switch rest := text[i:b]; {
		case strings.HasPrefix(rest, "~/"), strings.HasPrefix(rest, "./"), strings.HasPrefix(rest, "../"):
			starts = []int{i} // no folder's name ends in "~" or "."
		case rest[0] != '/' || strings.ContainsAny(rest[1:], "/."):
			starts = append(starts, i)
		}
	}
	for _, x := range starts {
		add(x, b)
	}
	// Chinese written right after it: the whole rest of the word, or anything
	// that follows a file's extension.
	for _, x := range starts {
		for y := b - 1; y > x; y-- {
			if text[y] < utf8.RuneSelf || !utf8.RuneStart(text[y]) || text[y-1] >= utf8.RuneSelf {
				continue
			}
			kept, tail := text[x:y], text[y:b]
			if strings.HasSuffix(kept, "/") || strings.Contains(tail, "/") {
				continue
			}
			allWords := !strings.ContainsFunc(tail, func(r rune) bool { return r < utf8.RuneSelf })
			if allWords || endsInFileNameRE.MatchString(kept) {
				add(x, y)
			}
		}
	}
	return group
}

var fileNameRE = regexp.MustCompile(`^[^/\\]*\pL[^/\\]*\.[A-Za-z][A-Za-z0-9]{0,9}(:\d+(-\d+|:\d+)?)?$`)

// looksLikePath is a cheap first pass before the computer is asked.
func looksLikePath(s string) bool {
	if len(s) < 2 || len(s) > 512 || strings.IndexByte("@$#-", s[0]) >= 0 {
		return false
	}
	if loopbackAddressRE.MatchString(s) {
		return true
	}
	if strings.Contains(s, "://") || strings.HasPrefix(s, "//") {
		return false // the Markdown reader links addresses itself
	}
	if !strings.ContainsFunc(s, unicode.IsLetter) {
		return false
	}
	return strings.Contains(s, "/") || isWindowsDriveAbs(s) || fileNameRE.MatchString(s) || isKnownExtensionlessFilename(s)
}
