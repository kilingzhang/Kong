//go:build !ios && !android

package issues

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

type bench struct {
	*Module
	t    *testing.T
	db   *kongdb.DB
	dir  string
	at   time.Time
	news []agentproto.IssueSummary
}

func newBench(t *testing.T) *bench {
	t.Helper()
	dir := t.TempDir()
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	b := &bench{t: t, db: db, dir: filepath.Join(dir, "issues"), at: time.UnixMilli(1_700_000_000_000)}
	b.restart()
	return b
}

// restart reads everything back from the database.
func (b *bench) restart() {
	b.t.Helper()
	m, err := New(Options{
		DB: b.db, Dir: b.dir, Device: func() string { return "dev" }, Now: func() time.Time { return b.at },
		OnChanged: func(sum agentproto.IssueSummary) { b.news = append(b.news, sum) },
	})
	if err != nil {
		b.t.Fatal(err)
	}
	b.Module = m
}

func (b *bench) create(change, title string, more ...rec) agentproto.Issue {
	b.t.Helper()
	is, err := b.Create(change, you, agentproto.IssueOpen{Title: title}, more...)
	if err != nil {
		b.t.Fatal(err)
	}
	return is
}

func (b *bench) change(id, change string, by agentproto.IssueAuthor, records ...rec) agentproto.Issue {
	b.t.Helper()
	is, err := b.Change(id, change, by, records...)
	if err != nil {
		b.t.Fatal(err)
	}
	return is
}

// TestAChangeCountsOnce: a change that arrives twice is made once, also when
// Kong restarted in between, and both senders get the task.
func TestAChangeCountsOnce(t *testing.T) {
	b := newBench(t)
	first := b.create("new-1", "Fix the crash")
	if first.Number != 1 || first.Home != "dev" {
		t.Fatalf("made %+v", first.IssueSummary)
	}
	b.change(first.ID, "say-1", you, commentRec(you, "hello"))
	b.restart()
	if again := b.create("new-1", "Fix the crash"); again.ID != first.ID {
		t.Errorf("made a second task %s", again.ID)
	}
	if is := b.change(first.ID, "say-1", you, commentRec(you, "hello")); len(is.Comments) != 1 {
		t.Errorf("%d comments", len(is.Comments))
	}
	if second := b.create("new-2", "Another"); second.Number != 2 {
		t.Errorf("the next number is %d", second.Number)
	}
	if n := len(b.news); n != 3 {
		t.Errorf("%d changes were told, want 3", n)
	}
}

// TestARefusedChangeIsNotStored: a change with one record that is not allowed
// stores none, and a task is never made in part.
func TestARefusedChangeIsNotStored(t *testing.T) {
	b := newBench(t)
	is := b.create("", "Fix")
	if _, err := b.Change(is.ID, "x", chat, commentRec(chat, "done"), closeRec(chat, agentproto.IssueCompleted)); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v", err)
	}
	if _, err := b.Create("y", you, agentproto.IssueOpen{Title: "Other"}, linkRec(you, agentproto.Resource{Kind: "ship", ID: "1"}, agentproto.RelationRelated)); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v", err)
	}
	b.restart()
	got, err := b.Issue(is.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, is) || len(b.Issues()) != 1 {
		t.Errorf("stored %+v, want %+v; %d tasks", got, is, len(b.Issues()))
	}
	if _, err := b.Change("nothing", "", you, commentRec(you, "x")); !errors.Is(err, ErrNoIssue) {
		t.Errorf("err = %v", err)
	}
}

// TestDeletedForAMonth: a deleted task comes back whole within 30 days; after
// that it and its attachments are gone, and its number is not used again.
func TestDeletedForAMonth(t *testing.T) {
	b := newBench(t)
	is := b.create("", "Fix", linkRec(you, session, agentproto.RelationWorksOn), commentRec(you, "hello"))
	files := filepath.Join(b.dir, is.ID, "files")
	if err := os.MkdirAll(files, 0o700); err != nil {
		t.Fatal(err)
	}
	remove := rec{Kind: agentproto.IssueRecordDelete, Delete: &agentproto.IssueDelete{}}
	b.change(is.ID, "", you, remove)
	b.at = b.at.Add(29 * 24 * time.Hour)
	b.restart()
	back := b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordRestore, Restore: &agentproto.IssueRestore{}})
	if back.DeletedAtMs != 0 || !reflect.DeepEqual(back.Links, is.Links) || !reflect.DeepEqual(back.Comments, is.Comments) {
		t.Errorf("restored %+v", back)
	}
	b.change(is.ID, "", you, remove)
	b.at = b.at.Add(31 * 24 * time.Hour)
	b.RemoveExpired()
	if _, err := b.Issue(is.ID); !errors.Is(err, ErrNoIssue) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(files); !os.IsNotExist(err) {
		t.Errorf("the attachments are still there: %v", err)
	}
	if next := b.create("", "Next"); next.Number != 2 {
		t.Errorf("the next number is %d", next.Number)
	}
}

// TestFoundFromTheResource: a task is found from what it links, whatever kind
// that is, with this device filled in where the sender left it out.
func TestFoundFromTheResource(t *testing.T) {
	b := newBench(t)
	for _, kind := range agentproto.ResourceKinds {
		r := agentproto.Resource{Kind: kind, ID: "x-" + kind}
		is := b.create("", kind, linkRec(you, r, agentproto.RelationRelated))
		if onDevice[kind] {
			r.Device = "dev"
		}
		r = is.Links[0].Resource
		found := b.LinksTo(r)
		if len(found) != 1 || found[0].Issue.ID != is.ID || found[0].Link.Kind != kind {
			t.Errorf("%s: found %+v", kind, found)
		}
		if r.Device = "mini"; onDevice[kind] && len(b.LinksTo(r)) != 0 {
			t.Errorf("%s: found for another device", kind)
		}
	}
}

// TestSearch: every word is somewhere in the task as it is now, and the line
// that holds what the title does not is shown.
func TestSearch(t *testing.T) {
	b := newBench(t)
	is := b.create("", "Fix the Sign-in crash", commentRec(you, "It happens\nafter the token was refreshed\nonly"))
	b.at = b.at.Add(time.Second)
	b.create("", "Sign-in page looks odd")
	search := func(in agentproto.IssueSearchInput) string {
		t.Helper()
		got, err := b.Search(in)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range got {
			out = append(out, strings.TrimSpace(fmt.Sprintf("T-%d %s", f.Number, f.Text)))
		}
		return strings.Join(out, "|")
	}
	for text, want := range map[string]string{
		"sign-IN crash": "T-1",
		"crash token":   "T-1 after the token was refreshed",
		"t-1":           "T-1",
		"sign-in":       "T-2|T-1", // the last changed first
		"token odd":     "",
	} {
		if got := search(agentproto.IssueSearchInput{Text: text}); got != want {
			t.Errorf("%q finds %q, want %q", text, got, want)
		}
	}

	const pull = "https://github.com/acme/app/pull/7"
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceRequest, ID: pull}, Relation: agentproto.RelationProduced,
	}})
	repo := agentproto.IssueProject{ID: "p", Name: "app", Repo: "github.com/acme/app"}
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordEdit, Edit: &agentproto.IssueEdit{Project: &repo}})
	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted}})
	closed := b.at.UnixMilli()
	for want, ins := range map[string][]agentproto.IssueSearchInput{
		"T-1": {{Number: 1}, {Address: pull}, {Repo: repo.Repo}, {Repo: repo.Repo, ClosedSinceMs: closed}, {Text: "crash", Address: pull}},
		"":    {{Number: 9}, {Address: pull, OpenOnly: true}, {Repo: repo.Repo, ClosedSinceMs: closed + 1}, {Address: pull + "0"}, {Number: 2, Text: "crash"}},
		"T-2": {{OpenOnly: true}},
	} {
		for _, in := range ins {
			if got := search(in); got != want {
				t.Errorf("%+v finds %q, want %q", in, got, want)
			}
		}
	}

	b.change(is.ID, "", you, rec{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{ID: "c2", Removed: true}})
	if got := search(agentproto.IssueSearchInput{Text: "token"}); got != "" {
		t.Errorf("a removed comment is found: %s", got)
	}
}
