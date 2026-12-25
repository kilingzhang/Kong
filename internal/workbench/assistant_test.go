package workbench

import (
	"testing"

	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestNormalizeMarkdownFileDestinations(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "sandbox link",
			in:   "[a](sandbox:/tmp/a.txt) and [b](sandbox:/tmp/my b.txt), not [c](sandbox:x) or `[d](sandbox:/d)`",
			want: "[a](/tmp/a.txt) and [b](</tmp/my b.txt>), not [c](sandbox:x) or `[d](sandbox:/d)`",
		},
		{
			name: "plain text unchanged",
			in:   "Hello **world**",
			want: "Hello **world**",
		},
		{
			name: "spaces in macOS application support image path",
			in:   "![浅色合并态](/Users/dev/Library/Application Support/Kong/providers/antigravity/shot.png)",
			want: "![浅色合并态](</Users/dev/Library/Application Support/Kong/providers/antigravity/shot.png>)",
		},
		{
			name: "standalone image immediately after heading/bold line gets blank separator",
			in: "**效果预览**\n" +
				"![浅色合并态（默认折叠摘要）](/Users/dev/Library/Application Support/Kong/04b-goal-complete-zh-light.png)\n\n" +
				"![深色合并态](/Users/dev/Library/Application Support/Kong/04b-goal-complete-zh-dark.png)\n" +
				"**验证**",
			want: "**效果预览**\n\n" +
				"![浅色合并态（默认折叠摘要）](</Users/dev/Library/Application Support/Kong/04b-goal-complete-zh-light.png>)\n\n" +
				"![深色合并态](</Users/dev/Library/Application Support/Kong/04b-goal-complete-zh-dark.png>)\n\n" +
				"**验证**",
		},
		{
			name: "consecutive standalone images stay together",
			in:   "![a](/tmp/my dir/a.png)\n![b](/tmp/my dir/b.png)",
			want: "![a](</tmp/my dir/a.png>)\n![b](</tmp/my dir/b.png>)",
		},
		{
			name: "path with balanced parens and title",
			in:   `![shot](/Users/dev/Application Support/pic (1).png "preview")`,
			want: `![shot](</Users/dev/Application Support/pic (1).png> "preview")`,
		},
		{
			name: "file url with spaces",
			in:   `[doc](file:///Users/dev/Application Support/readme.md)`,
			want: `[doc](<file:///Users/dev/Application Support/readme.md>)`,
		},
		{
			name: "home and relative paths with spaces",
			in:   "![a](~/My Shots/a.png) and [b](./my docs/b.md:10)",
			want: "![a](<~/My Shots/a.png>) and [b](<./my docs/b.md:10>)",
		},
		{
			name: "already angle bracketed unchanged",
			in:   "![a](</Users/dev/Library/Application Support/a.png>)",
			want: "![a](</Users/dev/Library/Application Support/a.png>)",
		},
		{
			name: "inline code and fenced code block untouched",
			in:   "Use `![a](/Users/dev/Application Support/a.png)`:\n```markdown\n**Title**\n![a](/Users/dev/Application Support/a.png)\n```",
			want: "Use `![a](/Users/dev/Application Support/a.png)`:\n```markdown\n**Title**\n![a](/Users/dev/Application Support/a.png)\n```",
		},
		{
			name: "non-path link text with spaces untouched",
			in:   "[foo](bar baz)",
			want: "[foo](bar baz)",
		},
		{
			name: "inline image in prose stays inline",
			in:   "See ![icon](/Users/dev/Application Support/icon.png) for details.",
			want: "See ![icon](</Users/dev/Application Support/icon.png>) for details.",
		},
		{
			name: "blockquote standalone image keeps quote prefix",
			in:   "> Preview:\n> ![a](/Users/dev/Application Support/a.png)",
			want: "> Preview:\n>\n> ![a](</Users/dev/Application Support/a.png>)",
		},
		{
			name: "links inside a blockquoted fence untouched",
			in:   "> ```markdown\n> ![a](/Users/dev/Application Support/a.png)\n> ```\n> ![b](/Users/dev/Application Support/b.png)",
			want: "> ```markdown\n> ![a](/Users/dev/Application Support/a.png)\n> ```\n> ![b](</Users/dev/Application Support/b.png>)",
		},
		{
			name: "nested blockquoted fence untouched",
			in:   "> > ```\n> > [doc](/Users/dev/Application Support/readme.md)\n> > ```",
			want: "> > ```\n> > [doc](/Users/dev/Application Support/readme.md)\n> > ```",
		},
		{
			name: "windows drive paths with spaces normalized to slashes and angle brackets",
			in:   "Open [script](F:\\Game\\g0\\my file.py) and ![shot](F:\\Game\\g0\\my shots\\shot (1).png \"preview\")",
			want: "Open [script](<F:/Game/g0/my file.py>) and ![shot](<F:/Game/g0/my shots/shot (1).png> \"preview\")",
		},
		{
			name: "windows drive path with underscore protected from markdown unescape",
			in:   "Open [script](F:\\Game\\g0\\_assets\\a.py)",
			want: "Open [script](F:/Game/g0/_assets/a.py)",
		},
		{
			name: "windows relative and home paths with spaces",
			in:   "[rel](.\\my dir\\a.py) and ![home](~\\My Shots\\a.png)",
			want: "[rel](<./my dir/a.py>) and ![home](<~/My Shots/a.png>)",
		},
		{
			name: "windows unc path with spaces and escaped backslashes",
			in:   `[unc](\\server\share\my doc.md)`,
			want: `[unc](<\\\server\share\my doc.md>)`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeMarkdownFileDestinations(tc.in); got != tc.want {
				t.Fatalf("NormalizeMarkdownFileDestinations(%q)\ngot:\n%q\nwant:\n%q", tc.in, got, tc.want)
			}
		})
	}

	t.Run("windows unc destination round-trips through markdown parser", func(t *testing.T) {
		norm := NormalizeMarkdownFileDestinations(`[unc](\\server\share\_dir\my doc.md)`)
		d := parser.New(parser.Default)
		d.Set(norm)
		in := d.Inlines(1)
		if len(in) == 0 || in[0].Kind != parser.Link || in[0].Dest != `\\server\share\_dir\my doc.md` {
			t.Fatalf("parsed UNC dest = %+v (norm=%q)", in, norm)
		}
	})
}

func TestNormalizeMarkdownEscapedCodeSpans(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain text unchanged",
			in:   "Hello **world** `code`",
			want: "Hello **world** `code`",
		},
		{
			name: "grok expired message with escaped backticks inside bold code span",
			in:   "- **`Grok session expired. Run \\`grok login\\` to show usage limits.`**：本机 [~/.grok/auth.json](file:///Users/dev/.grok/auth.json) 为空 `{}` 所以跳过，而 `lab-pc-01` 上存在 Grok 凭据，在 [probeGrokLimits](file:///Users/dev/Kong/internal/usagesvc/grok_limits.go#L680-L761) 中 OIDC refresh 被拒或 `/v1/billing` 返回 401，说明该主机上的 Grok 登录态确实已过期。",
			want: "- **``Grok session expired. Run `grok login` to show usage limits.``**：本机 [~/.grok/auth.json](file:///Users/dev/.grok/auth.json) 为空 `{}` 所以跳过，而 `lab-pc-01` 上存在 Grok 凭据，在 [probeGrokLimits](file:///Users/dev/Kong/internal/usagesvc/grok_limits.go#L680-L761) 中 OIDC refresh 被拒或 `/v1/billing` 返回 401，说明该主机上的 Grok 登录态确实已过期。",
		},
		{
			name: "nested escaped backtick at end of code span gets space padding",
			in:   "Run `echo \\`hello\\`` in shell",
			want: "Run `` echo `hello` `` in shell",
		},
		{
			name: "single escaped backtick inside code span",
			in:   "Run `echo \\`hi` in shell",
			want: "Run ``echo `hi`` in shell",
		},
		{
			name: "valid single backslash code span unchanged",
			in:   "Use `\\` to escape and `n` for newline",
			want: "Use `\\` to escape and `n` for newline",
		},
		{
			name: "valid windows trailing backslash code spans unchanged",
			in:   "Copy from `C:\\temp\\` to `D:\\var\\` and `E:\\`",
			want: "Copy from `C:\\temp\\` to `D:\\var\\` and `E:\\`",
		},
		{
			name: "valid double backslash before closing backtick unchanged",
			in:   "Path `C:\\\\` and `echo \\`hi\\``",
			want: "Path `C:\\\\` and `` echo `hi` ``",
		},
		{
			name: "escaped backticks outside code span unchanged",
			in:   "Use \\`grok\\` in markdown",
			want: "Use \\`grok\\` in markdown",
		},
		{
			name: "already multi-backtick code span unchanged",
			in:   "Use `` `grok login` `` here",
			want: "Use `` `grok login` `` here",
		},
		{
			name: "fenced code block unchanged",
			in:   "```markdown\n`Run \\`grok login\\``\n```",
			want: "```markdown\n`Run \\`grok login\\``\n```",
		},
		{
			name: "streaming incomplete span with escaped backtick unchanged",
			in:   "- **`Grok session expired. Run \\`grok login",
			want: "- **`Grok session expired. Run \\`grok login",
		},
		{
			name: "streaming valid windows path followed by unclosed span unchanged",
			in:   "Use `C:\\` and `foo",
			want: "Use `C:\\` and `foo",
		},
		{
			name: "swallowed markup with balanced parity due to outside escaped ticks",
			in:   "- **`Grok \\`login\\` error`**：see [auth](file:///a) and \\`ok\\`",
			want: "- **``Grok `login` error``**：see [auth](file:///a) and \\`ok\\`",
		},
		{
			name: "works together with file destination normalization",
			in:   "Run `echo \\`hi\\`` and open [shot](/Users/dev/Application Support/shot.png)",
			want: "Run `` echo `hi` `` and open [shot](/Users/dev/Application Support/shot.png)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeMarkdownEscapedCodeSpans(tc.in); got != tc.want {
				t.Fatalf("NormalizeMarkdownEscapedCodeSpans(%q)\ngot:\n%q\nwant:\n%q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNormalizeMarkdownEscapedCodeSpansParsesStrongCodeAndLinks(t *testing.T) {
	in := "- **`Grok session expired. Run \\`grok login\\` to show usage limits.`**：本机 [~/.grok/auth.json](file:///Users/dev/.grok/auth.json) 为空 `{}` 所以跳过，而 `lab-pc-01` 上存在 Grok 凭据，在 [probeGrokLimits](file:///Users/dev/Kong/internal/usagesvc/grok_limits.go#L680-L761) 中 OIDC refresh 被拒或 `/v1/billing` 返回 401，说明该主机上的 Grok 登录态确实已过期。"
	norm := NormalizeMarkdownFileDestinations(NormalizeMarkdownEscapedCodeSpans(in))
	doc := parser.Parse(norm)

	var strongs, links int
	var codes []string
	for i := 0; i < doc.Len(); i++ {
		for _, inl := range doc.Inlines(i) {
			switch inl.Kind {
			case parser.Strong:
				strongs++
			case parser.Link:
				links++
			case parser.Code:
				codes = append(codes, inl.Text)
			}
		}
	}
	if strongs != 1 || links != 2 || len(codes) != 4 {
		t.Fatalf("unexpected parsed inlines: strongs=%d links=%d codes=%q", strongs, links, codes)
	}
	if codes[0] != "Grok session expired. Run `grok login` to show usage limits." {
		t.Fatalf("unexpected first code span: %q", codes[0])
	}
}
