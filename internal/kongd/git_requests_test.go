//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/codehost"
	"kong/internal/kongrpc"
)

// asCodeHost has a repository on a code host that answers with run.
func asCodeHost(t *testing.T, address string, run func(tool string, args []string) (string, error)) (repo string) {
	t.Helper()
	before := codeHosts
	t.Cleanup(func() { codeHosts = before })
	codeHosts = codehost.Reader{
		Run: func(_ context.Context, _, tool string, args ...string) ([]byte, error) {
			out, err := run(tool, args)
			return []byte(out), err
		},
		Hosts: func() map[string]codehost.Site {
			return map[string]codehost.Site{"github.com": codehost.GitHub, "git.acme.example": codehost.GitLab}
		},
	}
	repo = t.TempDir()
	runGitTest(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, repo, "add", ".")
	runGitTest(t, repo, "commit", "-q", "-m", "first")
	hub := t.TempDir()
	runGitTest(t, hub, "init", "-q", "--bare")
	runGitTest(t, repo, "remote", "add", "origin", address)
	// Kong reads the address, and Git goes to the folder.
	runGitTest(t, repo, "remote", "set-url", "--push", "origin", hub)
	runGitTest(t, repo, "checkout", "-q", "-b", "fix")
	return repo
}

// TestRequestsOfGitLab: GitLab's merge requests are listed and opened as
// GitHub's pull requests are.
func TestRequestsOfGitLab(t *testing.T) {
	var opened []string
	repo := asCodeHost(t, "git@git.acme.example:team/sub/app.git", func(tool string, args []string) (string, error) {
		said := strings.Join(args, " ")
		switch {
		case tool != "glab":
			return "", exec.ErrNotFound
		case strings.HasPrefix(said, "mr create"):
			opened = args
			return "Creating merge request for fix into main\n\n!8 Fix it (fix)\n https://git.acme.example/team/sub/app/-/merge_requests/8\n", nil
		case strings.Contains(said, "merge_requests?"):
			if !strings.Contains(said, "projects/team%2Fsub%2Fapp/") {
				t.Errorf("Kong asks for %s", said)
			}
			return `[{"iid":7,"title":"Fix the page","state":"opened","draft":true,"source_branch":"fix","target_branch":"main","author":{"username":"ada"}},
				{"iid":5,"title":"Old","state":"merged","source_branch":"fix","target_branch":"main"}]`, nil
		}
		return "", errors.New("unexpected: " + said)
	})
	out, err := GitPullRequests(t.Context(), repo)
	if err != nil || !out.Available || out.CodeHost != "gitlab" || len(out.PullRequests) != 2 || out.CurrentPR == nil {
		t.Fatalf("the requests are %+v, %v", out, err)
	}
	if pr := *out.CurrentPR; pr.Number != 7 || pr.State != "OPEN" || !pr.IsDraft || pr.URL != "https://git.acme.example/team/sub/app/-/merge_requests/7" || pr.Author != "ada" {
		t.Errorf("the request of the branch is %+v", pr)
	}
	if out.PullRequests[1].State != "MERGED" {
		t.Errorf("the older one is %+v", out.PullRequests[1])
	}
	done, err := GitAction(t.Context(), kongrpc.FSGitActionInput{Path: repo, Action: "create_pr", PRTitle: "Fix it", PRBase: "main", PRDraft: true}, nil)
	if err != nil || done.PRURL != "https://git.acme.example/team/sub/app/-/merge_requests/8" || done.CodeHost != "gitlab" {
		t.Fatalf("opening one gives %+v, %v", done, err)
	}
	if want := "mr create --yes --title Fix it --description  --target-branch main --draft"; strings.Join(opened, " ") != want {
		t.Errorf("glab got %q, want %q", opened, want)
	}
}

// TestRequestThatExists: opening a second request for a branch shows the first.
func TestRequestThatExists(t *testing.T) {
	repo := asCodeHost(t, "https://github.com/acme/app.git", func(tool string, args []string) (string, error) {
		if args[1] == "create" {
			return "", errors.New(`a pull request for branch "fix" into branch "main" already exists:`)
		}
		return `[{"number":3,"title":"Fix","state":"OPEN","headRefName":"fix"}]`, nil
	})
	done, err := GitAction(t.Context(), kongrpc.FSGitActionInput{Path: repo, Action: "create_pr"}, nil)
	if err != nil || done.PRURL != "https://github.com/acme/app/pull/3" || done.CodeHost != "github" {
		t.Fatalf("opening it again gives %+v, %v", done, err)
	}
	// Another address of the repository counts at once.
	runGitTest(t, repo, "remote", "set-url", "origin", "https://git.unknown.example/acme/app.git")
	sum, err := GitSummary(t.Context(), repo, "HEAD")
	if err != nil || sum.CodeHost != "" || sum.HasHostTool {
		t.Errorf("a host nobody is signed in to is %q, %v, %v", sum.CodeHost, sum.HasHostTool, err)
	}
	if _, err := GitAction(t.Context(), kongrpc.FSGitActionInput{Path: repo, Action: "create_pr"}, nil); err == nil || !strings.Contains(err.Error(), "git.unknown.example") {
		t.Errorf("without a sign-in, opening one fails with %v", err)
	}
}
