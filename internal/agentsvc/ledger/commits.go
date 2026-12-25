//go:build !ios && !android

package ledger

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/gitfacts"
	"kong/internal/codehost"
	"kong/internal/kongdb"
)

// maxNamed is how many commit messages of one look are asked about.
const maxNamed = 20

// making is where and when a commit was made on this computer.
type making struct {
	folder string
	atMs   int64
}

func madeIn(store string, moves []gitfacts.Move) map[string]making {
	out := map[string]making{}
	for _, m := range moves {
		if m.Made() {
			out[m.New] = making{folder: m.Folder(store), atMs: m.AtMs}
		}
	}
	return out
}

// lookLocked reads what happened in a repository since the last look.
func (l *Ledger) lookLocked(ctx context.Context, store string) error {
	begun, since := l.nowMs(), l.state.Looked[store]
	if since == 0 {
		l.state.Looked[store] = begun
		l.saveLocked()
		return nil
	}
	moves, err := gitfacts.Moves(store, since)
	if err != nil || len(moves) == 0 {
		return err
	}
	commits, err := gitfacts.Commits(ctx, store, moves)
	if err != nil {
		return err
	}
	repo := l.repoOf(ctx, store)
	made, named := madeIn(store, moves), 0
	var folders []string
	old, of := replaced{}, map[string][]string{}
	for _, exact := range []bool{true, false} { // what is certain first
		for _, c := range commits {
			m, here := made[c.ID]
			if !exact && !here {
				continue
			}
			tasks, err := l.takeLocked(ctx, store, c, m, exact, old)
			if err != nil {
				return err
			}
			of[c.ID] = append(of[c.ID], tasks...)
		}
	}
	for _, c := range commits {
		m := made[c.ID]
		slices.Sort(of[c.ID])
		tasks := slices.Compact(of[c.ID])
		if named < maxNamed {
			refs, asked := l.o.Named(ctx, c.Message)
			if asked {
				named++
			}
			for _, ref := range refs {
				if slices.Contains(tasks, ref.ID) {
					continue
				}
				row := kongdb.IssueChangeRow{Repo: store, AtMs: begun, IssueDevice: ref.Device, IssueID: ref.ID, CommitID: c.ID}
				if err := l.o.DB.AddIssueChanges([]kongdb.IssueChangeRow{row}); err != nil {
					return err
				}
				tasks = append(tasks, ref.ID)
			}
		}
		for _, id := range tasks {
			if err := l.tellCommit(store, repo, c, id); err != nil {
				return err
			}
		}
		if m.folder != "" {
			folders = append(folders, m.folder)
		}
	}
	for commit, issues := range old {
		for _, ref := range issues {
			l.o.Tell(ref, unlink(agentproto.Resource{Kind: agentproto.ResourceCommit, ID: commit, Repo: repo, Device: l.o.Device()}))
		}
	}
	for _, m := range moves {
		if branch, ok := m.Pushed(); ok {
			l.o.Pushed(branch)
			ids, err := gitfacts.OnlyOn(ctx, store, m.Ref, m.New)
			if err != nil {
				return err
			}
			if err := l.awaitLocked(store, branch, ids); err != nil {
				return err
			}
		}
	}
	l.state.Looked[store] = begun
	l.saveLocked()
	return l.tellOpenLocked(ctx, folders)
}

// repoOf is the address of a repository, or "" for one without a remote.
func (l *Ledger) repoOf(ctx context.Context, store string) string {
	if all := l.remotes(ctx, store); len(all) > 0 {
		return all[0].Address()
	}
	return ""
}

func (l *Ledger) remotes(ctx context.Context, store string) []codehost.Repo {
	listed, err := gitfacts.RemotesOf(ctx, store)
	if err != nil {
		l.report("remotes", err)
		return nil
	}
	return codehost.Remotes(ctx, listed)
}

// replaced are the commits that others took the place of, with their tasks.
type replaced map[string][]agentproto.IssueRef

// takeLocked notes which changes a commit holds, and returns the tasks it is
// new to.
//
// A file of the commit with the content a chat left holds that chat's change
// for certain (exact), wherever the commit was made. For a commit made in the
// chat's own working folder the path is enough, as when the user went over the
// file before. Once a commit was replaced, by an amend or a rebase, its changes
// count as not committed.
func (l *Ledger) takeLocked(ctx context.Context, store string, c gitfacts.Commit, m making, exact bool, old replaced) ([]string, error) {
	type found struct {
		kongdb.IssueChangeRow
		same bool
	}
	var rows []found
	var others []string
	for _, f := range c.Files {
		all, err := l.o.DB.IssueChanges(kongdb.IssueChangeQuery{Repo: store, Path: f.Path})
		if err != nil {
			return nil, err
		}
		for _, r := range all {
			if r.CommitID == c.ID {
				continue
			}
			rows = append(rows, found{r, r.Blob == f.Blob})
			if r.CommitID != "" && !slices.Contains(others, r.CommitID) {
				others = append(others, r.CommitID)
			}
		}
	}
	dropped, err := gitfacts.Dropped(ctx, store, others)
	if err != nil {
		return nil, err
	}
	var take []int64
	var tasks []string
	for _, r := range rows {
		free := r.CommitID == "" || dropped[r.CommitID]
		// Git writes whole seconds. A change of that same second may be a later one.
		if exact && !r.same || !exact && (!free || r.AtMs > m.atMs || !samePath(m.folder, r.Folder)) {
			continue
		}
		if free {
			take = append(take, r.ID)
			if r.CommitID != "" && r.IssueID != "" && !slices.ContainsFunc(old[r.CommitID], issueOf(r.IssueChangeRow).Is) {
				old[r.CommitID] = append(old[r.CommitID], issueOf(r.IssueChangeRow))
			}
		}
		if r.IssueID != "" && !slices.Contains(tasks, r.IssueID) {
			tasks = append(tasks, r.IssueID)
		}
	}
	return tasks, l.o.DB.SetIssueChangesCommit(take, c.ID)
}

// tellCommit links a commit to a task, with what the task's chats changed in it.
func (l *Ledger) tellCommit(store, repo string, c gitfacts.Commit, issueID string) error {
	link := l.commitLink(repo, c)
	var ref agentproto.IssueRef
	var chats []Chat
	for _, f := range c.Files {
		rows, err := l.o.DB.IssueChanges(kongdb.IssueChangeQuery{Repo: store, Path: f.Path, IssueID: issueID})
		if err != nil {
			return err
		}
		has, same := false, false
		for _, r := range rows {
			if r.CommitID == c.ID || r.Blob == f.Blob {
				has, same = true, same || r.Blob == f.Blob || r.Blob == notRead
				ref, chats = issueOf(r), withChat(chats, r)
			}
		}
		if has {
			link.Files = append(link.Files, f.Path)
		}
		if has && !same {
			link.ChangedSince = append(link.ChangedSince, f.Path)
		}
	}
	link.Why = l.changed(chats, len(link.Files))
	if ref.ID == "" {
		rows, err := l.o.DB.IssueChanges(kongdb.IssueChangeQuery{Repo: store, IssueID: issueID, CommitID: c.ID})
		if err != nil || len(rows) == 0 {
			return err
		}
		ref, link.Why = issueOf(rows[0]), "its message names the task"
	}
	link.Via, link.Files, link.ChangedSince = vias(chats), some(link.Files), some(link.ChangedSince)
	l.o.Tell(ref, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link})
	return nil
}

// changed says who changed how many files.
func (l *Ledger) changed(chats []Chat, files int) string {
	var titles []string
	for _, c := range chats {
		titles = append(titles, fmt.Sprintf("%q", agentproto.ShortText(l.o.Title(c), 60)))
	}
	who := "the chat " + strings.Join(titles, ", ")
	if len(titles) > 1 {
		who = "the chats " + strings.Join(titles, ", ")
	}
	if files == 1 {
		return who + " changed a file of it"
	}
	return fmt.Sprintf("%s changed %d of its files", who, files)
}

// Commits are the commits that hold what a chat changed here, with the files it
// changed in each, the oldest first.
func (l *Ledger) Commits(ctx context.Context, chat Chat) ([]agentproto.IssueChatCommit, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rows, err := l.Of(chat)
	if err != nil {
		return nil, err
	}
	var out []agentproto.IssueChatCommit
	at := map[string]int{}
	for _, r := range rows {
		if r.CommitID == "" {
			continue
		}
		i, ok := at[r.CommitID]
		if !ok {
			i = -1
			if c, err := gitfacts.Show(ctx, r.Repo, r.CommitID); err == nil {
				i = len(out)
				out = append(out, agentproto.IssueChatCommit{Link: l.commitLink(l.repoOf(ctx, r.Repo), c)})
			}
			at[r.CommitID] = i
		}
		if i < 0 {
			continue // Git has cleaned it up
		}
		if c := &out[i]; !slices.Contains(c.Changed, r.AtMs) {
			c.Changed = append(c.Changed, r.AtMs)
		}
		if c := &out[i]; r.Path != "" && !slices.Contains(c.Link.Files, r.Path) {
			c.Link.Files = append(c.Link.Files, r.Path)
		}
	}
	for i := range out {
		out[i].Link.Files = some(out[i].Link.Files)
	}
	slices.SortStableFunc(out, func(a, b agentproto.IssueChatCommit) int { return cmp.Compare(a.Link.SeenAtMs, b.Link.SeenAtMs) })
	return out, nil
}

// commitLink is a commit of a repository here as a link.
func (l *Ledger) commitLink(repo string, c gitfacts.Commit) agentproto.ResourceLink {
	return agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceCommit, Device: l.o.Device(), ID: c.ID, Repo: repo},
		Relation: agentproto.RelationProduced, From: agentproto.LinkFromFact,
		ResourceSeen: agentproto.ResourceSeen{Title: c.Subject, SeenAtMs: c.AtMs},
	}
}

// Claim gives a task the changes of a chat, with the commits that hold them and
// the requests of those. What another task had of them it loses. Without a task
// they are for none.
func (l *Ledger) Claim(ctx context.Context, chat Chat, c agentproto.IssueClaim) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	mine := func(r kongdb.IssueChangeRow) bool {
		if c.Undo {
			return r.IssueID == c.Issue.ID
		}
		return r.AtMs >= c.FromMs && (c.ToMs == 0 || r.AtMs < c.ToMs)
	}
	owner := func(r kongdb.IssueChangeRow) string {
		if c.Undo || r.CommitID != "" && slices.Contains(c.Except, r.CommitID) {
			return ""
		}
		return c.Issue.ID
	}
	before, err := l.Of(chat)
	if err != nil {
		return err
	}
	if c.Undo {
		err = l.o.DB.ReleaseIssueChanges(chat.Device, chat.ID, c.Issue.ID)
	} else {
		err = l.o.DB.ClaimIssueChanges(chat.Device, chat.ID, c.FromMs, c.ToMs, c.Issue.Device, c.Issue.ID, c.Except)
	}
	if err != nil {
		return err
	}
	type at struct{ store, commit string }
	var folders []string
	commits, lost := map[at]bool{}, map[at][]agentproto.IssueRef{}
	for _, r := range before {
		if !mine(r) || r.IssueID == owner(r) {
			continue
		}
		folders = append(folders, r.Folder)
		if r.CommitID == "" {
			continue
		}
		k := at{r.Repo, r.CommitID}
		commits[k] = true
		if r.IssueID != "" && !slices.ContainsFunc(lost[k], issueOf(r).Is) {
			lost[k] = append(lost[k], issueOf(r))
		}
	}
	for k := range commits {
		commit, err := gitfacts.Show(ctx, k.store, k.commit)
		if err != nil {
			continue // Git has cleaned it up
		}
		repo := l.repoOf(ctx, k.store)
		for _, ref := range lost[k] {
			left, err := l.o.DB.IssueChanges(kongdb.IssueChangeQuery{CommitID: k.commit, IssueID: ref.ID})
			if err != nil {
				return err
			}
			if len(left) == 0 {
				l.o.Tell(ref, unlink(agentproto.Resource{Kind: agentproto.ResourceCommit, ID: k.commit, Repo: repo, Device: l.o.Device()}))
			} else if err := l.tellCommit(k.store, repo, commit, ref.ID); err != nil {
				return err
			}
		}
		if c.Undo || c.Issue.ID == "" || slices.Contains(c.Except, k.commit) {
			continue
		}
		if err := l.tellCommit(k.store, repo, commit, c.Issue.ID); err != nil {
			return err
		}
		refs, err := gitfacts.Holding(ctx, k.store, k.commit)
		if err != nil {
			return err
		}
		for _, name := range refs {
			ids, err := gitfacts.OnlyOn(ctx, k.store, name, k.commit)
			if err != nil {
				return err
			}
			if slices.Contains(ids, k.commit) {
				if err := l.awaitLocked(k.store, gitfacts.BranchOf(name), ids); err != nil {
					return err
				}
			}
		}
	}
	l.saveLocked()
	return l.tellOpenLocked(ctx, folders)
}
