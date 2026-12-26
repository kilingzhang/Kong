//go:build !ios && !android

package codehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestParseRepo(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:acme/App.git":                      "https://github.com/acme/app",
		"https://user:secret@github.com/acme/app.git":      "https://github.com/acme/app",
		"https://github.com/acme/app/":                     "https://github.com/acme/app",
		"ssh://git@git.acme.dev:2222/group/sub/mobile.git": "https://git.acme.dev/group/sub/mobile",
		"https://git.acme.dev:8443/group/mobile.git":       "https://git.acme.dev:8443/group/mobile",
		"/srv/git/app.git":                                 "",
		"../app":                                           "",
		`C:\work\app`:                                      "",
		"file:///srv/git/app.git":                          "",
	} {
		repo, ok := ParseRepo(remote)
		if got := repo.Address(); ok && got != want || ok != (want != "") {
			t.Errorf("%s = %q, %v; want %q", remote, got, ok, want)
		}
	}
}

func TestParseAddress(t *testing.T) {
	for address, want := range map[string]Ref{
		"https://github.com/Acme/App/pull/412/files#diff-1":             {GitHub, Repo{"github.com", "acme/app"}, Request, 412, ""},
		"https://github.com/acme/app/issues/9?x=1":                      {GitHub, Repo{"github.com", "acme/app"}, Issue, 9, ""},
		"https://github.com/acme/app/commit/ABCDEF1234":                 {GitHub, Repo{"github.com", "acme/app"}, Commit, 0, "abcdef1234"},
		"https://github.com/acme/app/tree/fix/token":                    {GitHub, Repo{"github.com", "acme/app"}, Branch, 0, "fix/token"},
		"https://github.com/acme/app/blob/main/cmd/a.go#L3-L9":          {GitHub, Repo{"github.com", "acme/app"}, Code, 0, "main:cmd/a.go#L3-L9"},
		"https://git.acme.dev/mobile/ios/app/-/merge_requests/87/diffs": {GitLab, Repo{"git.acme.dev", "mobile/ios/app"}, Request, 87, ""},
		"https://git.acme.dev/mobile/app/-/work_items/3":                {GitLab, Repo{"git.acme.dev", "mobile/app"}, Issue, 3, ""},
		"https://gitlab.com/acme/app/-/blob/main/a.go#L3-9":             {GitLab, Repo{"gitlab.com", "acme/app"}, Code, 0, "main:a.go#L3-L9"},
		"https://gitlab.com/acme/app/merge_requests/5":                  {GitLab, Repo{"gitlab.com", "acme/app"}, Request, 5, ""},
	} {
		got, ok := ParseAddress(address)
		if !ok || got != want {
			t.Errorf("%s = %+v, %v; want %+v", address, got, ok, want)
		}
		again, ok := ParseAddress(got.Address())
		if !ok || again != want {
			t.Errorf("%s, written as %s, reads as %+v, %v", address, got.Address(), again, ok)
		}
	}
	for _, address := range []string{
		"https://github.com/acme/app", "https://example.com/a/b/pull/x", "https://github.com/acme/app/pull/0", "pull/3", "ftp://github.com/a/b/pull/3",
		"https://codeberg.org/acme/app/pulls/4",
	} {
		if got, ok := ParseAddress(address); ok {
			t.Errorf("%s = %+v, want nothing", address, got)
		}
	}
}

func TestParseShort(t *testing.T) {
	repo := Repo{"gitlab.com", "acme/app"}
	if ref, ok := ParseShort("!45", repo, GitLab); !ok || ref.Kind != Request || ref.Short() != "!45" {
		t.Errorf("!45 = %+v, %v", ref, ok)
	}
	if ref, ok := ParseShort("#12", repo, GitLab); !ok || ref.Kind != Issue || ref.Short() != "#12" {
		t.Errorf("#12 = %+v, %v", ref, ok)
	}
	if ref, ok := ParseShort("!45", Repo{"github.com", "acme/app"}, GitHub); ok {
		t.Errorf("!45 on GitHub = %+v", ref)
	}
}

// host is a stand-in for gh and glab with recorded answers.
type host struct {
	t       *testing.T
	answers map[string]string // part of the command -> what it prints
	asked   []string
	err     error
}

func (h *host) reader() *Reader {
	return &Reader{
		Now: func() time.Time { return time.UnixMilli(5000) },
		Hosts: func() map[string]Site {
			return map[string]Site{"github.com": GitHub, "gitlab.com": GitLab, "git.acme.dev": GitLab, "code.acme.dev": GitHub}
		},
		Run: func(_ context.Context, _, tool string, args ...string) ([]byte, error) {
			cmd := tool + " " + strings.Join(args, " ")
			h.asked = append(h.asked, cmd)
			if h.err != nil {
				return nil, h.err
			}
			best := ""
			for part := range h.answers {
				if strings.Contains(cmd, part) && len(part) > len(best) {
					best = part
				}
			}
			if best == "" {
				h.t.Errorf("nothing recorded for %s", cmd)
				return nil, errors.New("HTTP 404: Not Found")
			}
			return []byte(h.answers[best]), nil
		},
	}
}

func read(t *testing.T, h *host, address string) Seen {
	t.Helper()
	ref, ok := ParseAddress(address)
	if !ok {
		t.Fatalf("%s is not read", address)
	}
	seen, err := h.reader().Read(t.Context(), ref)
	if err != nil {
		t.Fatalf("%s: %v", address, err)
	}
	return seen
}

func TestReadGitHub(t *testing.T) {
	h := &host{t: t, answers: map[string]string{
		"pr view https://github.com/acme/app/pull/412": `{"number":412,"title":"Fix the token","state":"OPEN","isDraft":false,"headRefName":"fix/token","baseRefName":"main","author":{"login":"ann"},"reviewDecision":"APPROVED","statusCheckRollup":[{"__typename":"CheckRun","status":"COMPLETED","conclusion":"SUCCESS"},{"__typename":"CheckRun","status":"IN_PROGRESS","conclusion":""},{"__typename":"StatusContext","state":"SUCCESS"}]}`,
		"repos/acme/app/issues/412":                    `{"title":"Fix the token","state":"open","pull_request":{"url":"x"}}`,
		"repos/acme/app/issues/9":                      `{"title":"It crashes","state":"closed"}`,
		"repos/acme/app/commits/abcdef1":               `{"sha":"abcdef1234567890","commit":{"message":"fix: the token\n\nLong text"}}`,
	}}
	pr := read(t, h, "https://github.com/acme/app/pull/412")
	if pr.State != agentproto.SeenOpen || pr.Checks != agentproto.SeenPending || pr.Review != agentproto.SeenApproved || pr.Branch != "fix/token" || pr.SeenAtMs != 5000 {
		t.Errorf("the request looks like %+v", pr)
	}
	// #412 may be written of a pull request.
	if as := read(t, h, "https://github.com/acme/app/issues/412"); as.Ref.Kind != Request || as.Ref.Address() != "https://github.com/acme/app/pull/412" {
		t.Errorf("#412 is %+v", as.Ref)
	}
	if is := read(t, h, "https://github.com/acme/app/issues/9"); is.State != agentproto.SeenClosed || is.Title != "It crashes" {
		t.Errorf("the issue looks like %+v", is)
	}
	if c := read(t, h, "https://github.com/acme/app/commit/abcdef1"); c.Title != "fix: the token" || c.Ref.Name != "abcdef1234567890" {
		t.Errorf("the commit looks like %+v", c)
	}
}

func TestReadGitLab(t *testing.T) {
	h := &host{t: t, answers: map[string]string{
		"--hostname git.acme.dev projects/mobile%2Fapp/merge_requests/87":           `{"iid":87,"title":"fix: refresh","state":"opened","draft":false,"source_branch":"fix/token","detailed_merge_status":"ci_must_pass","head_pipeline":{"status":"failed"},"author":{"username":"bo"}}`,
		"--hostname git.acme.dev projects/mobile%2Fapp/merge_requests/87/approvals": `{"approved":true,"approved_by":[{"user":{"id":1}}]}`,
		"--hostname git.acme.dev projects/mobile%2Fapp/merge_requests/88":           `{"iid":88,"title":"Draft: more","state":"opened","draft":true}`,
		"--hostname git.acme.dev projects/mobile%2Fapp/merge_requests/88/approvals": `{"approved":true,"approved_by":[]}`,
		"projects/mobile%2Fapp/merge_requests/89":                                   `{"iid":89,"title":"done","state":"merged"}`,
		"projects/mobile%2Fapp/issues/3":                                            `{"title":"It crashes","state":"opened"}`,
	}}
	mr := read(t, h, "https://git.acme.dev/mobile/app/-/merge_requests/87")
	if mr.State != agentproto.SeenOpen || mr.Checks != agentproto.SeenBroken || mr.Review != agentproto.SeenApproved {
		t.Errorf("the request looks like %+v", mr)
	}
	if draft := read(t, h, "https://git.acme.dev/mobile/app/-/merge_requests/88"); draft.State != agentproto.SeenDraft || draft.Review != "" {
		t.Errorf("a draft nobody approved looks like %+v", draft)
	}
	if merged := read(t, h, "https://git.acme.dev/mobile/app/-/merge_requests/89"); merged.State != agentproto.SeenMerged {
		t.Errorf("a merged request looks like %+v", merged)
	}
	if is := read(t, h, "https://git.acme.dev/mobile/app/-/issues/3"); is.State != agentproto.SeenOpen {
		t.Errorf("the issue looks like %+v", is)
	}
}

// Kong asks no host the user is not signed in to, and says what is missing.
func TestReadUnknownHost(t *testing.T) {
	h := &host{t: t}
	ref, _ := ParseAddress("https://git.other.dev/a/b/-/merge_requests/1")
	_, err := h.reader().Read(t.Context(), ref)
	var signIn *ErrSignIn
	if !errors.As(err, &signIn) || signIn.Tool() != "glab" || len(h.asked) != 0 {
		t.Errorf("an unknown host: %v, asked %v", err, h.asked)
	}
	for said, want := range map[string]error{
		"HTTP 404: Not Found (https://api.github.com/x)":                                    ErrNotFound,
		"GraphQL: Could not resolve to a PullRequest with the number of 1. (repository.pr)": ErrNotFound,
	} {
		h := &host{t: t, err: errors.New(said)}
		ref, _ := ParseAddress("https://github.com/a/b/pull/1")
		if _, err := h.reader().Read(t.Context(), ref); !errors.Is(err, want) {
			t.Errorf("%q is taken as %v", said, err)
		}
	}
	out := &host{t: t, err: errors.New("To get started with GitHub CLI, please run:  gh auth login")}
	ref, _ = ParseAddress("https://github.com/a/b/pull/1")
	if _, err := out.reader().Read(t.Context(), ref); !errors.As(err, &signIn) {
		t.Errorf("signed out: %v", err)
	}
}

func TestRequestsOf(t *testing.T) {
	h := &host{t: t, answers: map[string]string{
		"pr list --repo code.acme.dev/acme/app --state all --limit 5": `[{"number":2,"title":"b","state":"MERGED"},{"number":1,"title":"a","state":"CLOSED"}]`,
		"merge_requests?": `[{"iid":4,"title":"c","state":"opened"}]`,
	}}
	got, err := h.reader().RequestsOf(t.Context(), Repo{"code.acme.dev", "acme/app"}, "fix/token", 5)
	if err != nil || len(got) != 2 || got[0].State != agentproto.SeenMerged || got[0].Ref.Address() != "https://code.acme.dev/acme/app/pull/2" {
		t.Errorf("requests on a company's GitHub: %+v, %v", got, err)
	}
	got, err = h.reader().RequestsOf(t.Context(), Repo{"git.acme.dev", "acme/app"}, "fix/token", 5)
	if err != nil || len(got) != 1 || got[0].Ref.Short() != "!4" || !strings.Contains(h.asked[1], "source_branch=fix%2Ftoken") {
		t.Errorf("requests on GitLab: %+v, %v, asked %v", got, err, h.asked)
	}
}

func TestOpen(t *testing.T) {
	h := &host{t: t, answers: map[string]string{
		"gh pr create":   "Creating pull request\nhttps://github.com/acme/app/pull/7\n",
		"glab mr create": "Creating merge request for fix\n!8 Fix (fix)\n https://git.acme.dev/acme/app/-/merge_requests/8\n",
	}}
	for repo, want := range map[Repo]string{
		{"github.com", "acme/app"}:   "https://github.com/acme/app/pull/7",
		{"git.acme.dev", "acme/app"}: "https://git.acme.dev/acme/app/-/merge_requests/8",
	} {
		got, err := h.reader().Open(t.Context(), NewRequest{Repo: repo, Title: "Fix", Base: "main", Draft: true})
		if err != nil || got != want {
			t.Errorf("open on %s = %q, %v", repo.Host, got, err)
		}
	}
}

func TestHosts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GH_CONFIG_DIR", dir)
	t.Setenv("GLAB_CONFIG_DIR", dir)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("hosts.yml", "github.com:\n    user: ann\ncode.acme.dev:\n    user: ann\n    git_protocol: ssh\n")
	write("config.yml", "git_protocol: ssh\nhosts:\n    gitlab.com:\n        api_protocol: https\n    git.acme.dev:\n        token: x\n")
	got := Hosts()
	if got["code.acme.dev"] != GitHub || got["git.acme.dev"] != GitLab || got["github.com"] != GitHub || got["gitlab.com"] != GitLab || len(got) != 4 {
		t.Errorf("hosts = %v", got)
	}
}

func TestRemotes(t *testing.T) {
	got := Remotes(t.Context(), "fork\tgit@github.com:ann/app.git (fetch)\nfork\tgit@github.com:ann/app.git (push)\nupstream\thttps://github.com/acme/app (fetch)\norigin\tgit@github.com:bo/app.git (fetch)\nold\t/srv/app (fetch)\nsame\thttps://github.com/ACME/app.git (fetch)\n")
	want := []Repo{{"github.com", "bo/app"}, {"github.com", "acme/app"}, {"github.com", "ann/app"}}
	if !slices.Equal(got, want) {
		t.Errorf("remotes = %v", got)
	}
}

// An app that was opened from the Dock has a path without the folders that
// package managers install into.
func TestToolOutsideTheSystemPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an app has the whole path of its user there")
	}
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	answer := "#!/bin/sh\necho '{\"iid\":7,\"title\":\"Fix it\",\"state\":\"opened\"}'\n"
	if err := os.WriteFile(filepath.Join(bin, "glab"), []byte(answer), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	r := &Reader{Hosts: func() map[string]Site { return map[string]Site{"git.acme.dev": GitLab} }}
	ref, ok := ParseAddress("https://git.acme.dev/team/app/-/merge_requests/7")
	if !ok {
		t.Fatal("the address is not read")
	}
	seen, err := r.Read(t.Context(), ref)
	if err != nil || seen.Title != "Fix it" {
		t.Fatalf("read %+v, %v", seen, err)
	}
	if found, err := FindTool("no-such-tool-of-kong"); err == nil {
		t.Fatalf("found %s", found)
	}
}
