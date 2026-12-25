//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/codehost"
)

// TestNamedResources: what a text in a project names, without a kind.
func TestNamedResources(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet", "--initial-branch=main")
	git("remote", "add", "origin", "git@code.example.invalid:Acme/App.git")
	if err := os.WriteFile(filepath.Join(dir, "login.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "--quiet", "-m", "Add the sign-in")
	head := git("rev-parse", "HEAD")
	git("branch", "fix/token")

	w := newIssueWorld(t, "mac")
	svc := w.svc["mac"]
	var asked []string
	svc.issues.hosts = codehost.Reader{
		Now: time.Now,
		Hosts: func() map[string]codehost.Site {
			return map[string]codehost.Site{"code.example.invalid": codehost.GitHub}
		},
		Run: func(_ context.Context, _, tool string, args ...string) ([]byte, error) {
			asked = append(asked, tool+" "+strings.Join(args, " "))
			return nil, errors.New("HTTP 404: Not Found")
		},
	}
	project, _, err := svc.AddProject("App", dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Issues().Create("c1", agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}, agentproto.IssueOpen{Title: "Another"})
	if err != nil {
		t.Fatal(err)
	}
	const repo = "https://code.example.invalid/acme/app"
	in := agentproto.IssueResolveInput{Project: &agentproto.IssueProject{Device: "mac", ID: project.ID}}
	for _, c := range []struct {
		text, kind string
		want       agentproto.Resource
		title      string
		noted      bool
	}{
		{text: head[:9], want: agentproto.Resource{Kind: agentproto.ResourceCommit, Device: "mac", ID: head, Repo: repo}, title: "Add the sign-in"},
		{text: "fix/token", want: agentproto.Resource{Kind: agentproto.ResourceBranch, Device: "mac", ID: "fix/token", Repo: repo}, title: "fix/token"},
		{text: "login.go", want: agentproto.Resource{Kind: agentproto.ResourceFile, Device: "mac", ID: filepath.Join(dir, "login.go")}, title: "login.go"},
		{text: "login.go:1", want: agentproto.Resource{Kind: agentproto.ResourceCode, Device: "mac", ID: head + ":login.go#L1", Repo: repo}, title: "login.go#L1"},
		{text: dir, want: agentproto.Resource{Kind: agentproto.ResourceWorktree, Device: "mac", ID: dir}, title: filepath.Base(dir)},
		{text: project.ID, want: agentproto.Resource{Kind: agentproto.ResourceProject, Device: "mac", ID: project.ID, Repo: repo}, title: "App"},
		{text: agentproto.IssueURI(other.Ref()), want: agentproto.Resource{Kind: agentproto.ResourceIssue, Device: "mac", ID: other.ID}, title: "Another"},
		{text: "https://example.com/spec/", want: agentproto.Resource{Kind: agentproto.ResourceWeb, ID: "https://example.com/spec/"}, title: "example.com/spec"},
		{text: "https://git.example.invalid/a/b/-/merge_requests/3", want: agentproto.Resource{Kind: agentproto.ResourceRequest, ID: "https://git.example.invalid/a/b/-/merge_requests/3"}, noted: true},
	} {
		in.Text, in.Kind = c.text, c.kind
		out, err := svc.ResolveForIssue(context.Background(), in)
		if err != nil {
			t.Errorf("%s: %v", c.text, err)
			continue
		}
		if out.Link.Resource != c.want || c.title != "" && out.Link.Title != c.title || (out.Note != "") != c.noted {
			t.Errorf("%s is %+v titled %q, note %q", c.text, out.Link.Resource, out.Link.Title, out.Note)
		}
	}
	if len(asked) != 0 {
		t.Errorf("a code host was asked: %v", asked)
	}
	for _, text := range []string{"nothing-like-this", "deadbeef01", "gone.go:4"} {
		in.Text, in.Kind = text, ""
		if out, err := svc.ResolveForIssue(context.Background(), in); err == nil {
			t.Errorf("%s is %+v", text, out.Link)
		}
	}
	in.Text, in.Kind = "x", "planet"
	if _, err := svc.ResolveForIssue(context.Background(), in); err == nil {
		t.Error("a task links a planet")
	}

	// #12 is looked up on the project's own host.
	in.Text, in.Kind = "#12", ""
	if _, err := svc.ResolveForIssue(context.Background(), in); err != nil || len(asked) == 0 || !strings.Contains(asked[0], "acme/app") {
		t.Errorf("#12: %v, asked %v", err, asked)
	}
}
