package kit

import (
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
)

func TestWebAddress(t *testing.T) {
	for text, want := range map[string]string{
		"http://127.0.0.1:8080/ui/?token=01234567": "http://127.0.0.1:8080/ui/?token=01234567",
		"https://github.com/o/r":                   "https://github.com/o/r",
		"localhost:3000":                           "http://localhost:3000",
		"0.0.0.0:8080/health":                      "http://127.0.0.1:8080/health",
		"127.0.0.1":                                "",
		"http://<host>:8080":                       "",
		"http://localhost:${PORT}":                 "",
		"https://x.example/$VERSION/a":             "",
		"https://x.example/a?$filter=1":            "https://x.example/a?$filter=1",
		"https://*.example.com":                    "",
		"curl http://localhost:3000":               "",
		"ssh://host/repo":                          "",
		"/usr/bin/true":                            "",
	} {
		got, ok := WebAddress(text)
		if got != want || ok != (want != "") {
			t.Errorf("WebAddress(%q) = (%q, %v), want %q", text, got, ok, want)
		}
	}
}

func TestTextLinkResolver(t *testing.T) {
	disk := map[string]pathfmt.PathStat{
		"/usr/local/bin/ledger":                  {Kind: pathfmt.PathFile},
		"/Users/a/Library/Application Support":   {Kind: pathfmt.PathDir},
		"~/Ledger":                               {Kind: pathfmt.PathDir, Path: "/Users/b/Ledger"},
		"~/Library/Logs/ledger/serve.err.log":    {Kind: pathfmt.PathFile, Path: "/Users/b/Library/Logs/ledger/serve.err.log"},
		"/work/app/src":                          {Kind: pathfmt.PathDir},
		"/work/app/internal/ui/kit/text_link.go": {Kind: pathfmt.PathFile},
	}
	r := TextLinkResolver{Roots: []string{"/work/app"}, Remote: true, Probe: func(p string) (pathfmt.PathStat, bool) {
		return disk[p], false
	}}
	for text, want := range map[string]string{
		"/usr/local/bin/ledger":                "file:///usr/local/bin/ledger",
		"/Users/a/Library/Application Support": "file:///Users/a/Library/Application%20Support/",
		"~/Ledger":                             "file:///Users/b/Ledger/",
		"~/Library/Logs/ledger/serve.err.log":  "file:///Users/b/Library/Logs/ledger/serve.err.log",
		"src/":                                 "file:///work/app/src/",
		"internal/ui/kit/text_link.go:12":      "file:///work/app/internal/ui/kit/text_link.go#L12",
		"/api/chat/sessions":                   "",
		"/usr/local/bin/ledger --help":         "",
		"go test":                              "",
		"/":                                    "",
	} {
		got, ok, _ := r.Resolve(text)
		if got != want || ok != (want != "") {
			t.Errorf("Resolve(%q) = (%q, %v), want %q", text, got, ok, want)
		}
		if !ok {
			continue
		}
		// What the link says must read back as the same place.
		if _, web := WebAddress(got); !web {
			if target, parsed := ParseHostFilePreviewTarget(got, "/work/app", true); !parsed || EncodeFilePreviewURL(target) != got {
				t.Errorf("reading %q back = (%+v, %v)", got, target, parsed)
			}
		}
	}
}

func TestScanTextPaths(t *testing.T) {
	read := func(text string) (all []string) {
		for _, group := range ScanTextPaths(text) {
			for _, s := range group {
				all = append(all, text[s.Start:s.End])
			}
		}
		return all
	}
	for text, want := range map[string][]string{
		"see /usr/local/bin/ledger, then ~/Ledger.": {"/usr/local/bin/ledger", "~/Ledger"},
		"日志在~/Library/a.log里":                       {"~/Library/a.log里", "~/Library/a.log"},
		"（见 docs/specs/bots.md:12）。":                {"docs/specs/bots.md:12"},
		"open README.md or go.mod":                  {"README.md", "go.mod"},
		"listening on localhost:3000.":              {"localhost:3000"},
		"--config=./a/b.toml":                       {"./a/b.toml"},
		"https://example.com/a/b is linked already": nil,
		"@src/a.go $skill/x #12/3 version 1.2.0":    nil,
		"24/7 plain words":                          nil,
		// Never a shorter folder than what was written.
		"日志在/Users/a/项目/x.log里":    {"日志在/Users/a/项目/x.log里", "/Users/a/项目/x.log里", "日志在/Users/a/项目/x.log", "/Users/a/项目/x.log"},
		"看 app/[id]/page.tsx":      {"app/[id]/page.tsx"},
		"看 app/(auth)/page.tsx":    {"app/(auth)/page.tsx"},
		"匹配 src/*.go":              {"src/*.go"},
		"放到 /Users/<name>/bin":     {"/Users/<name>/bin"},
		"在 ~/.config/{app}/c.json": {"~/.config/{app}/c.json"},
		"省略 /Users/a/... 部分":       nil,
		"看 /srv/pkg/__init__.py":   {"/srv/pkg/__init__.py"},
		"/var/log/a.log 里":         {"/var/log/a.log"},
		"省略 /Users/a/… 部分":         {"/Users/a/…"},
		"放在~/Ledger里":              {"~/Ledger里", "~/Ledger"},
	} {
		if got := read(text); !slices.Equal(got, want) {
			t.Errorf("ScanTextPaths(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestScanTextTasks(t *testing.T) {
	// Each place, by the first of its readings that a device has.
	devices := []string{"game", "dev", "dev-remote", "Ann's MacBook Pro", "书房的 Mac", "Mac (2)"}
	read := func(text string) (all []string) {
		for _, group := range ScanTextTasks(text) {
			for _, s := range group {
				if _, device, ok := agentproto.ParseTaskName(text[s.Start:s.End]); ok && slices.Contains(devices, device) {
					all = append(all, text[s.Start:s.End])
					break
				}
			}
		}
		return all
	}
	for text, want := range map[string][]string{
		"结果已记录在任务 T-1 · game。当前改动":                  {"T-1 · game"},
		"任务T-1 · game的评论":                           {"T-1 · game"},
		"T-128 · dev-remote":                        {"T-128 · dev-remote"},
		"(T-128 · dev-remote), then T-2 · dev.":     {"T-128 · dev-remote", "T-2 · dev"},
		"see T-3 · Ann's MacBook Pro for more":      {"T-3 · Ann's MacBook Pro"},
		"在 T-4 · 书房的 Mac 上":                         {"T-4 · 书房的 Mac"},
		"T-5 · Mac (2)":                             {"T-5 · Mac (2)"},
		"T-6·game":                                  {"T-6·game"},
		"T-7 · gamepad, T-8 · dev-other, T-9 · x":   nil,
		"T-1 day, T-1000, plain T-1 and T-0 · game": nil,
		"release/T-1 · game and ABT-1 · game":       nil,
		"#T-1 · game, 做#T-2 · dev":                  {"T-1 · game", "T-2 · dev"},
		"page#T-1 · game and ##T-1 · game":          nil,
		"T-1 · \uFFFC":                              nil,
		"T-1 · \nT-2 · dev":                         {"T-2 · dev"},
		"cut off \xff T-1 · game\xff":               {"T-1 · game"},
	} {
		if got := read(text); !slices.Equal(got, want) {
			t.Errorf("ScanTextTasks(%q) = %q, want %q", text, got, want)
		}
	}
}

// A message alone must not make a computer sign in to the machine a share
// path names.
func TestTextLinkResolverLeavesSharesAlone(t *testing.T) {
	var asked []string
	r := TextLinkResolver{Roots: []string{`C:\work`}, Remote: true, Probe: func(p string) (pathfmt.PathStat, bool) {
		asked = append(asked, p)
		return pathfmt.PathStat{Kind: pathfmt.PathFile}, false
	}}
	if dest, ok, _ := r.Resolve(`\\elsewhere\share\a.txt`); ok || len(asked) != 0 {
		t.Fatalf("share = (%q, %v), asked %q", dest, ok, asked)
	}
	r.Roots = []string{`\\files\team`}
	if _, ok, _ := r.Resolve(`\\files\team\a.txt`); !ok {
		t.Fatal("a file on the share the project is opened from should link")
	}
}
