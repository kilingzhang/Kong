//go:build !ios && !android

package ledger

import (
	"context"
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// A pull or merge request is found by its branch, once that was pushed. It is
// often opened a while later, so Kong asks again, ever more rarely.

const (
	askFirst  = 30 * time.Second
	askLast   = 6 * time.Hour
	askAtMost = 14 * 24 * time.Hour
)

// pushed is a branch whose request is not known yet.
type pushed struct {
	Store    string   `json:"store"`
	Branch   string   `json:"branch"`
	Commits  []string `json:"commits"`
	AtMs     int64    `json:"at_ms"`
	NextAtMs int64    `json:"next_at_ms"`
}

// awaitLocked looks out for the request of a branch when a task's work is on it.
func (l *Ledger) awaitLocked(store, branch string, ids []string) error {
	var held []string
	for _, id := range ids {
		rows, err := l.o.DB.IssueChanges(kongdb.IssueChangeQuery{Repo: store, CommitID: id})
		if err != nil {
			return err
		}
		if slices.ContainsFunc(rows, func(r kongdb.IssueChangeRow) bool { return r.IssueID != "" }) {
			held = append(held, id)
		}
	}
	if len(held) == 0 {
		return nil
	}
	at := slices.IndexFunc(l.state.Pushed, func(p pushed) bool { return p.Store == store && p.Branch == branch })
	if at >= 0 {
		if slices.Equal(l.state.Pushed[at].Commits, held) {
			return nil // seen before
		}
		l.state.Pushed = slices.Delete(l.state.Pushed, at, at+1)
	}
	l.state.Pushed = append(l.state.Pushed, pushed{Store: store, Branch: branch, Commits: held, AtMs: l.nowMs()})
	return nil
}

// Ask looks up the requests of pushed branches: those whose turn it is, or all.
func (l *Ledger) Ask(ctx context.Context, all bool) {
	l.asking.Lock()
	defer l.asking.Unlock()
	l.mu.Lock()
	now := l.nowMs()
	var due []pushed
	for _, p := range l.state.Pushed {
		if all || p.NextAtMs <= now {
			due = append(due, p)
		}
	}
	l.mu.Unlock()
	for _, p := range due {
		if ctx.Err() != nil {
			return
		}
		found := l.ask(ctx, p)
		l.mu.Lock()
		l.answered(p, found)
		l.mu.Unlock()
	}
}

func (l *Ledger) ask(ctx context.Context, p pushed) []agentproto.ResourceLink {
	for _, repo := range l.remotes(ctx, p.Store) {
		all, err := l.o.Requests(ctx, repo, p.Branch)
		if err != nil {
			l.report("requests", err)
			continue
		}
		open := slices.Clone(all)
		open = slices.DeleteFunc(open, func(r agentproto.ResourceLink) bool {
			return r.State != agentproto.SeenOpen && r.State != agentproto.SeenDraft
		})
		if len(open) > 0 {
			return open
		}
		// It can be merged already. An older one of the same branch was closed
		// before this was pushed.
		if len(all) > 0 && all[0].State == agentproto.SeenMerged && all[0].AtMs >= p.AtMs {
			return all[:1]
		}
	}
	return nil
}

// answered links what was found to the tasks of the branch, or says when to ask
// again.
func (l *Ledger) answered(p pushed, found []agentproto.ResourceLink) {
	at := slices.IndexFunc(l.state.Pushed, func(o pushed) bool { return o.Store == p.Store && o.Branch == p.Branch })
	if at < 0 || l.state.Pushed[at].AtMs != p.AtMs {
		return // pushed again meanwhile
	}
	defer l.saveLocked()
	now := l.nowMs()
	if len(found) == 0 {
		age := time.Duration(now-p.AtMs) * time.Millisecond
		if age > askAtMost {
			l.state.Pushed = slices.Delete(l.state.Pushed, at, at+1)
			return
		}
		l.state.Pushed[at].NextAtMs = now + min(max(age/2, askFirst), askLast).Milliseconds()
		return
	}
	l.state.Pushed = slices.Delete(l.state.Pushed, at, at+1)
	type part struct {
		ref   agentproto.IssueRef
		chats []Chat
	}
	var parts []part
	for _, id := range p.Commits {
		rows, err := l.o.DB.IssueChanges(kongdb.IssueChangeQuery{Repo: p.Store, CommitID: id})
		if err != nil {
			l.report("requests", err)
			return
		}
		for _, r := range rows {
			if r.IssueID == "" {
				continue
			}
			i := slices.IndexFunc(parts, func(o part) bool { return o.ref.ID == r.IssueID })
			if i < 0 {
				i = len(parts)
				parts = append(parts, part{ref: issueOf(r)})
			}
			parts[i].chats = withChat(parts[i].chats, r)
		}
	}
	for _, t := range parts {
		for _, link := range found {
			link.Relation, link.From, link.Via, link.AtMs = agentproto.RelationProduced, agentproto.LinkFromFact, vias(t.chats), 0
			link.Why = "commits of this task are on its branch " + p.Branch
			l.o.Tell(t.ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link})
		}
	}
}
