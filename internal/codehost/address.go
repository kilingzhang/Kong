// Package codehost reads GitHub and GitLab, also on a company's own address,
// through the gh and glab the user is signed in with (docs/specs/tasks.md 6).
package codehost

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Site is the software of a code host.
type Site string

const (
	GitHub Site = "github"
	GitLab Site = "gitlab"
)

// Repo is a repository on a code host.
type Repo struct {
	Host string // with a port when it is not the usual one
	Path string // owner/name, or group/subgroup/name on GitLab
}

// Address names the repository, the same for every way its remote is written.
func (r Repo) Address() string { return "https://" + r.Host + "/" + r.Path }

// What an address on a code host is of.
const (
	Request = "request" // a pull or merge request
	Issue   = "issue"
	Commit  = "commit"
	Branch  = "branch"
	Code    = "code" // a file, or lines of it
)

// Ref is one thing in a repository on a code host.
type Ref struct {
	Site   Site
	Repo   Repo
	Kind   string
	Number int64 // of a request or an issue
	// Name is the hash of a commit, the name of a branch, or a place in code
	// as "commit:path#L3-L9".
	Name string
}

var scpRemote = regexp.MustCompile(`^(?:[^@/\s]+@)?([^:/\s]+):([^/\s].*)$`)

// ParseRepo reads the address of a remote, over SSH or HTTPS. What it returns
// holds no credentials. A remote that is a folder is none.
func ParseRepo(remote string) (Repo, bool) {
	remote = strings.TrimSpace(remote)
	host, path := "", ""
	if u, err := url.Parse(remote); err == nil && u.Host != "" && slices.Contains([]string{"https", "http", "ssh", "git"}, u.Scheme) {
		host, path = u.Host, u.Path
		if u.Scheme == "ssh" {
			host = u.Hostname() // the port is the SSH server's
		}
	} else if m := scpRemote.FindStringSubmatch(remote); m != nil && !strings.Contains(remote, "://") && len(m[1]) > 1 {
		host, path = m[1], m[2]
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || !strings.Contains(path, "/") {
		return Repo{}, false
	}
	return Repo{Host: strings.ToLower(host), Path: strings.ToLower(path)}, true
}

var (
	hash      = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	lineRange = regexp.MustCompile(`^L(\d+)(?:-L?(\d+))?$`)
)

// ParseAddress reads a web address of something in a repository. The form of
// the address tells GitHub from GitLab, whatever the host is.
func ParseAddress(address string) (Ref, bool) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return Ref{}, false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	ref := Ref{Repo: Repo{Host: strings.ToLower(u.Host)}}
	var what string
	var rest []string
	if i := slices.Index(segs, "-"); i >= 2 && i+2 < len(segs) {
		ref.Site, ref.Repo.Path, what, rest = GitLab, strings.Join(segs[:i], "/"), segs[i+1], segs[i+2:]
	} else if len(segs) >= 4 {
		ref.Site, ref.Repo.Path, what, rest = GitHub, strings.Join(segs[:2], "/"), segs[2], segs[3:]
		if strings.HasPrefix(ref.Repo.Host, "gitlab.") {
			ref.Site = GitLab // an address from before GitLab had its "-"
		}
	} else {
		return Ref{}, false
	}
	ref.Repo.Path = strings.ToLower(ref.Repo.Path)
	number := func(kind string) (Ref, bool) {
		n, err := strconv.ParseInt(rest[0], 10, 64)
		ref.Kind, ref.Number = kind, n
		return ref, err == nil && n > 0
	}
	switch what {
	case "pull":
		if ref.Site == GitHub {
			return number(Request)
		}
	case "merge_requests":
		if ref.Site == GitLab {
			return number(Request)
		}
	case "issues", "work_items":
		return number(Issue)
	case "commit":
		ref.Kind, ref.Name = Commit, strings.ToLower(rest[0])
		return ref, hash.MatchString(ref.Name)
	case "tree":
		ref.Kind, ref.Name = Branch, strings.Join(rest, "/")
		return ref, true
	case "blob":
		if len(rest) < 2 {
			return Ref{}, false
		}
		ref.Kind, ref.Name = Code, rest[0]+":"+strings.Join(rest[1:], "/")
		if m := lineRange.FindStringSubmatch(u.Fragment); m != nil {
			ref.Name += "#L" + m[1]
			if m[2] != "" {
				ref.Name += "-L" + m[2]
			}
		}
		return ref, true
	}
	return Ref{}, false
}

// Address is the page of a request, an issue, or a commit, always written the
// same way.
func (r Ref) Address() string {
	sep := "/"
	if r.Site == GitLab {
		sep = "/-/"
	}
	at := func(what, name string) string { return r.Repo.Address() + sep + what + "/" + name }
	switch r.Kind {
	case Request:
		if r.Site == GitLab {
			return at("merge_requests", strconv.FormatInt(r.Number, 10))
		}
		return at("pull", strconv.FormatInt(r.Number, 10))
	case Issue:
		return at("issues", strconv.FormatInt(r.Number, 10))
	case Commit:
		return at("commit", r.Name)
	case Branch:
		return at("tree", r.Name)
	case Code:
		rev, path, _ := strings.Cut(r.Name, ":")
		return at("blob", rev+"/"+path)
	}
	return r.Repo.Address()
}

// Short is how people write a request or an issue in its repository: #412, or
// !87 for a merge request.
func (r Ref) Short() string {
	switch {
	case r.Kind == Commit:
		return r.Name[:min(len(r.Name), 8)]
	case r.Number == 0:
		return r.Name
	case r.Kind == Request && r.Site == GitLab:
		return fmt.Sprintf("!%d", r.Number)
	}
	return fmt.Sprintf("#%d", r.Number)
}

var shortRef = regexp.MustCompile(`^([#!])([1-9]\d{0,8})$`)

// ParseShort reads #123 or !45 in a repository. On GitHub #123 can be an issue
// or a pull request, which only reading it tells.
func ParseShort(text string, repo Repo, site Site) (Ref, bool) {
	m := shortRef.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil || repo.Host == "" || m[1] == "!" && site != GitLab {
		return Ref{}, false
	}
	n, _ := strconv.ParseInt(m[2], 10, 64)
	ref := Ref{Site: site, Repo: repo, Kind: Issue, Number: n}
	if m[1] == "!" {
		ref.Kind = Request
	}
	return ref, true
}
