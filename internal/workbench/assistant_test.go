package workbench

import "testing"

func TestNormalizeMarkdownFileDestinations(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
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
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeMarkdownFileDestinations(tc.in); got != tc.want {
				t.Fatalf("NormalizeMarkdownFileDestinations(%q)\ngot:\n%q\nwant:\n%q", tc.in, got, tc.want)
			}
		})
	}
}
