//go:build !ios && !android

package codehost

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"

	"kong/internal/daemonctl"
)

// sshHost returns the real name of a host that the user's SSH settings call by
// another one, as in git@work:owner/name. It asks ssh, which only reads its
// settings for this.
func sshHost(ctx context.Context, alias string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-G", "--", alias)
	daemonctl.HideCmdWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return alias
	}
	for line := range strings.Lines(string(out)) {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "hostname "); ok {
			return strings.ToLower(name)
		}
	}
	return alias
}

type remote struct {
	name string
	repo Repo
}

// fetched reads what `git remote -v` prints: where a clone fetches from.
func fetched(ctx context.Context, listed string) []remote {
	var all []remote
	for line := range strings.Lines(listed) {
		f := strings.Fields(line)
		if len(f) < 3 || f[2] != "(fetch)" {
			continue
		}
		repo, ok := ParseRepo(f[1])
		if !ok {
			continue
		}
		if !strings.Contains(repo.Host, ".") && !strings.Contains(repo.Host, ":") {
			repo.Host = sshHost(ctx, repo.Host)
		}
		all = append(all, remote{f[0], repo})
	}
	return all
}

// Remotes reads what `git remote -v` prints: the repositories a clone fetches
// from, each once, origin first and then upstream.
func Remotes(ctx context.Context, listed string) []Repo {
	all := fetched(ctx, listed)
	var out []Repo
	add := func(keep func(name string) bool) {
		for _, r := range all {
			if keep(r.name) && !slices.Contains(out, r.repo) {
				out = append(out, r.repo)
			}
		}
	}
	add(func(name string) bool { return name == "origin" })
	add(func(name string) bool { return name == "upstream" })
	add(func(string) bool { return true })
	return out
}

// RequestsAt reads what `git remote -v` prints, and returns the repository that
// takes the requests of a clone: upstream for a fork, and else origin.
func RequestsAt(ctx context.Context, listed string) (Repo, bool) {
	for _, r := range fetched(ctx, listed) {
		if r.name == "upstream" {
			return r.repo, true
		}
	}
	if all := Remotes(ctx, listed); len(all) > 0 {
		return all[0], true
	}
	return Repo{}, false
}
