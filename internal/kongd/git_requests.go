//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
	"kong/internal/codehost"
	"kong/internal/kongrpc"
)

// Pull requests of GitHub and merge requests of GitLab, for a project's folder
// (docs/specs/tasks.md 6).

const (
	gitRequestsListed  = 20
	gitRequestsTimeout = 8 * time.Second
	gitRequestBodyMax  = 4096
)

// codeHosts asks the hosts the user is signed in to.
var codeHosts codehost.Reader

// requestRepos remembers where the requests of a repository are, as long as its
// Git settings stay the same: finding out runs Git.
var requestRepos struct {
	sync.Mutex
	byStore map[string]requestRepo
}

type requestRepo struct {
	asOf time.Time
	repo codehost.Repo
	ok   bool
}

func requestsRepo(ctx context.Context, top string) (codehost.Repo, bool) {
	store, ok := gitfacts.StoreOf(top)
	if !ok {
		return codehost.Repo{}, false
	}
	info, err := os.Stat(filepath.Join(store, "config"))
	if err != nil {
		return codehost.Repo{}, false
	}
	requestRepos.Lock()
	known, seen := requestRepos.byStore[store]
	requestRepos.Unlock()
	if seen && known.asOf.Equal(info.ModTime()) {
		return known.repo, known.ok
	}
	listed, err := gitfacts.RemotesOf(ctx, top)
	if err != nil {
		return codehost.Repo{}, false
	}
	now := requestRepo{asOf: info.ModTime()}
	now.repo, now.ok = codehost.RequestsAt(ctx, listed)
	requestRepos.Lock()
	if requestRepos.byStore == nil {
		requestRepos.byStore = map[string]requestRepo{}
	}
	requestRepos.byStore[store] = now
	requestRepos.Unlock()
	return now.repo, now.ok
}

// gitCodeHost tells what a repository's code host runs, "" when Kong does not
// know the address, and whether the program that talks to it is installed.
func gitCodeHost(ctx context.Context, top string) (site string, tool bool) {
	repo, ok := requestsRepo(ctx, top)
	if !ok {
		return "", false
	}
	known, ok := codeHosts.Site(repo.Host)
	if !ok {
		return "", false
	}
	_, err := exec.LookPath(known.Tool())
	return string(known), err == nil
}

// GitPullRequests lists the latest requests of a repository and the one of the
// branch that is checked out.
func GitPullRequests(ctx context.Context, workspacePath string) (kongrpc.FSGitPullRequestsOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return kongrpc.FSGitPullRequestsOutput{}, nil
	}
	out := kongrpc.FSGitPullRequestsOutput{IsRepo: true}
	repo, ok := requestsRepo(ctx, root)
	if !ok {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, gitRequestsTimeout)
	defer cancel()
	current, _ := readGit(ctx, root, "branch", "--show-current")
	current = strings.TrimSpace(current)
	all, err := codeHosts.RequestsOf(ctx, repo, "", gitRequestsListed)
	if err != nil {
		return out, nil // not signed in, or out of reach
	}
	out.Available = true
	if site, ok := codeHosts.Site(repo.Host); ok {
		out.CodeHost = string(site)
	}
	for _, r := range all {
		item := kongrpc.FSGitPullRequestItem{
			Number: int(r.Number), Title: r.Title, State: "OPEN", IsDraft: r.State == agentproto.SeenDraft, URL: r.Ref.Address(),
			HeadRefName: r.Branch, BaseRefName: r.Base, Author: r.Author, UpdatedAt: r.UpdatedAt,
			Additions: r.Additions, Deletions: r.Deletions, Body: agentproto.TruncateRunes(r.Body, gitRequestBodyMax),
		}
		switch r.State {
		case agentproto.SeenMerged:
			item.State = "MERGED"
		case agentproto.SeenClosed:
			item.State = "CLOSED"
		}
		out.PullRequests = append(out.PullRequests, item)
		if current != "" && item.HeadRefName == current && (out.CurrentPR == nil || out.CurrentPR.State != "OPEN" && item.State == "OPEN") {
			out.CurrentPR = &item
		}
	}
	return out, nil
}

func gitActionCreatePR(ctx context.Context, action, root string, in kongrpc.FSGitActionInput, summary kongrpc.FSGitSummaryOutput) (kongrpc.FSGitActionOutput, error) {
	repo, ok := requestsRepo(ctx, root)
	if !ok {
		return kongrpc.FSGitActionOutput{}, errors.New("this repository has no remote on a code host")
	}
	site, ok := codeHosts.Site(repo.Host)
	if !ok {
		return kongrpc.FSGitActionOutput{}, &codehost.ErrSignIn{Host: repo.Host, Site: codehost.GitHub}
	}
	var sha string
	if len(summary.Files) > 0 && strings.TrimSpace(in.Message) != "" {
		var err error
		sha, err = executeGitCommit(ctx, root, summary, in.Message, in.StageAll || !summary.HasStaged)
		if err != nil {
			return kongrpc.FSGitActionOutput{}, err
		}
		if updated, sErr := GitSummary(ctx, root, "HEAD"); sErr == nil {
			summary = updated
		}
	}
	if _, err := executeGitPush(ctx, root, summary); err != nil {
		return kongrpc.FSGitActionOutput{}, err
	}
	title := strings.TrimSpace(in.PRTitle)
	if title == "" {
		if msgLine, _, _ := strings.Cut(strings.TrimSpace(in.Message), "\n"); msgLine != "" {
			title = strings.TrimSpace(msgLine)
		} else if subj, _, sErr := runGitWithTimeout(ctx, 2*time.Second, root, "", "log", "-1", "--format=%s"); sErr == nil {
			title = strings.TrimSpace(subj)
		}
	}
	if title == "" {
		title = summary.Branch
	}
	out := kongrpc.FSGitActionOutput{
		Action: action, Branch: summary.Branch, CommitSHA: sha, CodeHost: string(site), Summary: "Created pull request",
	}
	ctx, cancel := context.WithTimeout(ctx, gitActionTimeout)
	defer cancel()
	address, err := codeHosts.Open(ctx, codehost.NewRequest{
		Dir: root, Repo: repo, Title: title, Body: strings.TrimSpace(in.PRBody), Base: strings.TrimSpace(in.PRBase), Draft: in.PRDraft,
	})
	if err != nil || address == "" {
		// The branch may have an open one already.
		all, listErr := codeHosts.RequestsOf(ctx, repo, summary.Branch, 5)
		for _, r := range all {
			if r.State == agentproto.SeenOpen || r.State == agentproto.SeenDraft {
				out.PRURL = r.Ref.Address()
				if err != nil {
					out.Summary = "Opened existing pull request"
				}
				return out, nil
			}
		}
		if err == nil {
			err = listErr
		}
	}
	out.PRURL = address
	return out, err
}
