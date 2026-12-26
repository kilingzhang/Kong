//go:build !ios && !android

package codehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/childproc"
)

// readTimeout bounds one question to a code host.
const readTimeout = 20 * time.Second

// ErrNotFound is said by a code host that has no such thing, or does not show
// it to this user.
var ErrNotFound = errors.New("the code host does not have it, or does not show it to you")

// ErrSignIn says which sign-in a code host needs before Kong can read it. Kong
// asks no host the user is not signed in to.
type ErrSignIn struct {
	Host string
	Site Site
	// NoTool says that gh or glab is not installed.
	NoTool bool
}

func (e *ErrSignIn) Error() string {
	if e.NoTool {
		return fmt.Sprintf("%s is not installed. Install it and sign in with `%s auth login` to read %s", e.Tool(), e.Tool(), e.Host)
	}
	return fmt.Sprintf("%s is not signed in to %s. Sign in with `%s auth login --hostname %s`", e.Tool(), e.Host, e.Tool(), e.Host)
}

// Tool is the program that signs in to the host.
func (e *ErrSignIn) Tool() string { return e.Site.Tool() }

// Tool is the program that talks to hosts that run this.
func (s Site) Tool() string {
	if s == GitLab {
		return "glab"
	}
	return "gh"
}

// Seen is how a request, an issue, or a commit looks now.
type Seen struct {
	Ref Ref
	agentproto.ResourceSeen

	// The rest is known of requests only.
	Base      string
	Author    string
	Body      string
	UpdatedAt string
	Additions int
	Deletions int
}

// Reader reads code hosts. Its zero value uses gh and glab.
type Reader struct {
	// Run runs gh or glab and returns what it printed; tests replace it.
	Run func(ctx context.Context, dir, tool string, args ...string) ([]byte, error)
	// Hosts are the hosts to read; tests replace it.
	Hosts func() map[string]Site
	Now   func() time.Time
}

func (r *Reader) hosts() map[string]Site {
	if r.Hosts != nil {
		return r.Hosts()
	}
	return Hosts()
}

func (r *Reader) now() int64 {
	if r.Now != nil {
		return r.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// Site tells which software a host runs, as far as the user is signed in to it.
func (r *Reader) Site(host string) (Site, bool) {
	site, ok := r.hosts()[host]
	return site, ok
}

// FindTool finds gh or glab. An app that was opened from the Dock or the Finder
// gets the short path of the system, without the folders that package managers
// install into, so Kong looks there as well.
func FindTool(tool string) (string, error) {
	bin, err := exec.LookPath(tool)
	if err == nil || runtime.GOOS == "windows" {
		return bin, err
	}
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin", "/opt/local/bin", "/home/linuxbrew/.linuxbrew/bin"}
	if home, homeErr := os.UserHomeDir(); homeErr == nil {
		dirs = append([]string{filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin")}, dirs...)
	}
	for _, dir := range dirs {
		if found, dirErr := exec.LookPath(filepath.Join(dir, tool)); dirErr == nil {
			return found, nil
		}
	}
	return "", err
}

func (r *Reader) run(ctx context.Context, dir, tool string, args ...string) ([]byte, error) {
	if r.Run != nil {
		return r.Run(ctx, dir, tool, args...)
	}
	bin, err := FindTool(tool)
	if err != nil {
		return nil, err
	}
	cmd := childproc.Command(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_TERMINAL_PROMPT=0", "NO_PROMPT=1", "NO_COLOR=1")
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New(firstLineOf(said.String(), out.String(), err.Error()))
	}
	return out.Bytes(), nil
}

func firstLineOf(texts ...string) string {
	for _, t := range texts {
		for line := range strings.Lines(t) {
			if line = strings.TrimSpace(line); line != "" {
				return line
			}
		}
	}
	return ""
}

// ask runs gh or glab for a host the user is signed in to, and reads its JSON.
func (r *Reader) ask(ctx context.Context, repo Repo, site Site, into any, args ...string) error {
	if known, ok := r.hosts()[repo.Host]; !ok || known != site {
		return &ErrSignIn{Host: repo.Host, Site: site}
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	out, err := r.run(ctx, "", site.Tool(), args...)
	if err != nil {
		return hostError(err, repo.Host, site)
	}
	if err := json.Unmarshal(out, into); err != nil {
		return fmt.Errorf("%s answered something Kong cannot read: %w", site.Tool(), err)
	}
	return nil
}

func hostError(err error, host string, site Site) error {
	said := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return &ErrSignIn{Host: host, Site: site, NoTool: true}
	case strings.Contains(said, "auth login"), strings.Contains(said, "http 401"), strings.Contains(said, "401 unauthorized"), strings.Contains(said, "not logged in"):
		return &ErrSignIn{Host: host, Site: site}
	case strings.Contains(said, "http 404"), strings.Contains(said, "404 not found"), strings.Contains(said, "could not resolve to a"), strings.Contains(said, "no pull requests found"):
		return ErrNotFound
	}
	return err
}

// Read reads a request, an issue, or a commit as it is now. On GitHub an issue
// can turn out to be a pull request, and the Ref it returns says so.
func (r *Reader) Read(ctx context.Context, ref Ref) (Seen, error) {
	if ref.Site == GitLab {
		return r.readGitLab(ctx, ref)
	}
	return r.readGitHub(ctx, ref)
}

// RequestsOf lists the requests of a branch, or the latest of all branches when
// it is empty, the newest first. Those of all branches come without their
// review and checks.
func (r *Reader) RequestsOf(ctx context.Context, repo Repo, branch string, limit int) ([]Seen, error) {
	site, ok := r.Site(repo.Host)
	if !ok {
		return nil, &ErrSignIn{Host: repo.Host, Site: GitHub}
	}
	if site == GitLab {
		q := url.Values{"state": {"all"}, "per_page": {strconv.Itoa(limit)}, "order_by": {"created_at"}}
		if branch != "" {
			q.Set("source_branch", branch)
		}
		var all []gitlabRequest
		if err := r.ask(ctx, repo, site, &all, gitlabAPI(repo, "merge_requests?"+q.Encode())...); err != nil {
			return nil, err
		}
		out := make([]Seen, 0, len(all))
		for _, m := range all {
			out = append(out, m.seen(repo, r.now()))
		}
		return out, nil
	}
	args := []string{"pr", "list", "--repo", repo.Host + "/" + repo.Path, "--state", "all", "--limit", strconv.Itoa(limit), "--json"}
	if branch != "" {
		args = append(args, githubFields+githubResults, "--head", branch)
	} else {
		args = append(args, githubFields)
	}
	var all []githubRequest
	if err := r.ask(ctx, repo, site, &all, args...); err != nil {
		return nil, err
	}
	out := make([]Seen, 0, len(all))
	for _, p := range all {
		out = append(out, p.seen(repo, r.now()))
	}
	return out, nil
}

// NewRequest is a request to open for the branch checked out in Dir, which has
// been pushed.
type NewRequest struct {
	Dir   string
	Repo  Repo
	Title string
	Body  string
	Base  string // the repository's usual one when empty
	Draft bool
}

// Open opens a request and returns its address.
func (r *Reader) Open(ctx context.Context, in NewRequest) (string, error) {
	site, ok := r.Site(in.Repo.Host)
	if !ok {
		return "", &ErrSignIn{Host: in.Repo.Host, Site: GitHub}
	}
	args := []string{"pr", "create", "--title", in.Title, "--body", in.Body}
	base := "--base"
	if site == GitLab {
		args = []string{"mr", "create", "--yes", "--title", in.Title, "--description", in.Body}
		base = "--target-branch"
	}
	if in.Base != "" {
		args = append(args, base, in.Base)
	}
	if in.Draft {
		args = append(args, "--draft")
	}
	out, err := r.run(ctx, in.Dir, site.Tool(), args...)
	if err != nil {
		return "", hostError(err, in.Repo.Host, site)
	}
	for _, word := range strings.Fields(string(out)) {
		if ref, ok := ParseAddress(word); ok && ref.Kind == Request {
			return ref.Address(), nil
		}
	}
	return "", nil
}

const (
	githubFields = "number,title,state,isDraft,url,headRefName,baseRefName,author,updatedAt,additions,deletions,body"
	// githubResults takes GitHub much longer, so a list of all branches does
	// without.
	githubResults = ",reviewDecision,statusCheckRollup"
)

type githubRequest struct {
	Number         int64  `json:"number"`
	Title          string `json:"title"`
	State          string `json:"state"`
	IsDraft        bool   `json:"isDraft"`
	HeadRefName    string `json:"headRefName"`
	BaseRefName    string `json:"baseRefName"`
	UpdatedAt      string `json:"updatedAt"`
	Additions      int    `json:"additions"`
	Deletions      int    `json:"deletions"`
	Body           string `json:"body"`
	ReviewDecision string `json:"reviewDecision"`
	Author         struct {
		Login string `json:"login"`
	} `json:"author"`
	StatusCheckRollup []struct {
		Status     string `json:"status"`     // of a check run
		Conclusion string `json:"conclusion"` // of one that ended
		State      string `json:"state"`      // of a status an outside service set
	} `json:"statusCheckRollup"`
}

func (p githubRequest) seen(repo Repo, now int64) Seen {
	out := Seen{
		Ref: Ref{Site: GitHub, Repo: repo, Kind: Request, Number: p.Number},
		ResourceSeen: agentproto.ResourceSeen{
			Title: strings.TrimSpace(p.Title), Number: p.Number, Branch: p.HeadRefName, SeenAtMs: now,
			State: requestState(p.State, p.IsDraft),
		},
		Base: p.BaseRefName, Author: p.Author.Login, Body: p.Body, UpdatedAt: p.UpdatedAt, Additions: p.Additions, Deletions: p.Deletions,
	}
	switch p.ReviewDecision {
	case "APPROVED":
		out.Review = agentproto.SeenApproved
	case "CHANGES_REQUESTED":
		out.Review = agentproto.SeenChanges
	}
	for _, c := range p.StatusCheckRollup {
		one := agentproto.SeenPending
		switch c.Conclusion + c.State {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			one = agentproto.SeenPassed
		case "FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE":
			one = agentproto.SeenBroken
		}
		out.Checks = worse(out.Checks, one)
	}
	return out
}

// worse is the result of two checks together: one that failed decides, then
// one that still runs.
func worse(a, b string) string {
	for _, s := range []string{agentproto.SeenBroken, agentproto.SeenPending, agentproto.SeenPassed} {
		if a == s || b == s {
			return s
		}
	}
	return ""
}

func requestState(state string, draft bool) string {
	switch strings.ToLower(state) {
	case "merged":
		return agentproto.SeenMerged
	case "closed":
		return agentproto.SeenClosed
	}
	if draft {
		return agentproto.SeenDraft
	}
	return agentproto.SeenOpen
}

func (r *Reader) readGitHub(ctx context.Context, ref Ref) (Seen, error) {
	switch ref.Kind {
	case Request:
		var p githubRequest
		if err := r.ask(ctx, ref.Repo, GitHub, &p, "pr", "view", ref.Address(), "--json", githubFields+githubResults); err != nil {
			return Seen{}, err
		}
		return p.seen(ref.Repo, r.now()), nil
	case Issue:
		var is struct {
			Title       string          `json:"title"`
			State       string          `json:"state"`
			PullRequest json.RawMessage `json:"pull_request"`
		}
		if err := r.ask(ctx, ref.Repo, GitHub, &is, githubAPI(ref.Repo, "issues/"+strconv.FormatInt(ref.Number, 10))...); err != nil {
			return Seen{}, err
		}
		if len(is.PullRequest) > 0 {
			ref.Kind = Request
			return r.readGitHub(ctx, ref)
		}
		return issueSeen(ref, is.Title, is.State, r.now()), nil
	case Commit:
		var c struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		}
		if err := r.ask(ctx, ref.Repo, GitHub, &c, githubAPI(ref.Repo, "commits/"+ref.Name)...); err != nil {
			return Seen{}, err
		}
		return commitSeen(ref, c.SHA, c.Commit.Message, r.now()), nil
	}
	return Seen{}, fmt.Errorf("Kong does not read a %s", ref.Kind)
}

func githubAPI(repo Repo, path string) []string {
	return []string{"api", "--hostname", repo.Host, "repos/" + repo.Path + "/" + path}
}

func issueSeen(ref Ref, title, state string, now int64) Seen {
	seen := agentproto.ResourceSeen{Title: strings.TrimSpace(title), Number: ref.Number, State: agentproto.SeenOpen, SeenAtMs: now}
	if strings.EqualFold(state, "closed") {
		seen.State = agentproto.SeenClosed
	}
	return Seen{Ref: ref, ResourceSeen: seen}
}

func commitSeen(ref Ref, sha, message string, now int64) Seen {
	if sha != "" {
		ref.Name = sha
	}
	return Seen{Ref: ref, ResourceSeen: agentproto.ResourceSeen{Title: firstLineOf(message), SeenAtMs: now}}
}

type gitlabRequest struct {
	IID          int64  `json:"iid"`
	Title        string `json:"title"`
	State        string `json:"state"`
	Draft        bool   `json:"draft"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	UpdatedAt    string `json:"updated_at"`
	Description  string `json:"description"`
	MergeStatus  string `json:"detailed_merge_status"`
	Author       struct {
		Username string `json:"username"`
	} `json:"author"`
	// HeadPipeline comes only when one request is read.
	HeadPipeline *struct {
		Status string `json:"status"`
	} `json:"head_pipeline"`
}

func (m gitlabRequest) seen(repo Repo, now int64) Seen {
	out := Seen{
		Ref: Ref{Site: GitLab, Repo: repo, Kind: Request, Number: m.IID},
		ResourceSeen: agentproto.ResourceSeen{
			Title: strings.TrimSpace(m.Title), Number: m.IID, Branch: m.SourceBranch, SeenAtMs: now,
			State: requestState(m.State, m.Draft),
		},
		Base: m.TargetBranch, Author: m.Author.Username, Body: m.Description, UpdatedAt: m.UpdatedAt,
	}
	if m.MergeStatus == "requested_changes" {
		out.Review = agentproto.SeenChanges
	}
	if m.HeadPipeline != nil {
		switch m.HeadPipeline.Status {
		case "success":
			out.Checks = agentproto.SeenPassed
		case "failed", "canceled":
			out.Checks = agentproto.SeenBroken
		case "skipped", "":
		default:
			out.Checks = agentproto.SeenPending
		}
	}
	return out
}

func gitlabAPI(repo Repo, path string) []string {
	return []string{"api", "--hostname", repo.Host, "projects/" + url.PathEscape(repo.Path) + "/" + path}
}

func (r *Reader) readGitLab(ctx context.Context, ref Ref) (Seen, error) {
	number := strconv.FormatInt(ref.Number, 10)
	switch ref.Kind {
	case Request:
		var m gitlabRequest
		if err := r.ask(ctx, ref.Repo, GitLab, &m, gitlabAPI(ref.Repo, "merge_requests/"+number)...); err != nil {
			return Seen{}, err
		}
		out := m.seen(ref.Repo, r.now())
		if out.State != agentproto.SeenOpen && out.State != agentproto.SeenDraft || out.Review != "" {
			return out, nil
		}
		var approvals struct {
			Approved   bool              `json:"approved"`
			ApprovedBy []json.RawMessage `json:"approved_by"`
		}
		// A request nobody has to approve counts as approved there. A host
		// without approvals answers with an error, which changes nothing.
		if err := r.ask(ctx, ref.Repo, GitLab, &approvals, gitlabAPI(ref.Repo, "merge_requests/"+number+"/approvals")...); err == nil && approvals.Approved && len(approvals.ApprovedBy) > 0 {
			out.Review = agentproto.SeenApproved
		}
		return out, nil
	case Issue:
		var is struct {
			Title string `json:"title"`
			State string `json:"state"`
		}
		if err := r.ask(ctx, ref.Repo, GitLab, &is, gitlabAPI(ref.Repo, "issues/"+number)...); err != nil {
			return Seen{}, err
		}
		return issueSeen(ref, is.Title, is.State, r.now()), nil
	case Commit:
		var c struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		}
		if err := r.ask(ctx, ref.Repo, GitLab, &c, gitlabAPI(ref.Repo, "repository/commits/"+ref.Name)...); err != nil {
			return Seen{}, err
		}
		return commitSeen(ref, c.ID, c.Message, r.now()), nil
	}
	return Seen{}, fmt.Errorf("Kong does not read a %s", ref.Kind)
}
