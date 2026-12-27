package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
)

// issueWorld is several of the user's computers with a network between them
// that loses calls and answers.
type issueWorld struct {
	svc map[string]*Service
	off map[string]bool
	// lose says what happens to the next call: 1 it does not arrive, 2 its
	// answer does not.
	lose func() int
}

var errLost = errors.New("the connection broke")

func newIssueWorld(t *testing.T, devices ...string) *issueWorld {
	t.Helper()
	w := &issueWorld{svc: map[string]*Service{}, off: map[string]bool{}, lose: func() int { return 0 }}
	for _, d := range devices {
		svc := newPropService(t, Options{StateDir: t.TempDir()})
		w.svc[d] = svc
		svc.SetSessionDirectory(SessionDirectory{
			Self: d,
			AgentAPI: func(_ context.Context, device, method string, in, out any) error {
				return w.call(d, device, func() (any, error) { return w.answer(device, method, in) }, out)
			},
		})
	}
	return w
}

// call carries one call from a device to another.
func (w *issueWorld) call(from, to string, run func() (any, error), out any) error {
	if w.off[from] || w.off[to] || w.svc[to] == nil {
		return ErrPeerOffline
	}
	lost := w.lose()
	if lost == 1 {
		return errLost
	}
	got, err := run()
	if lost == 2 {
		return errLost
	}
	if err != nil {
		return err
	}
	b, err := json.Marshal(got)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func (w *issueWorld) answer(device, method string, in any) (any, error) {
	mod := w.svc[device].Issues()
	switch in := in.(type) {
	case agentproto.IssueNumberInput:
		n, err := mod.Number(in.ID, in.Take)
		return agentproto.IssueNumberOutput{Number: n}, err
	case agentproto.IssueRecordsInput:
		// A page of one or two records, so a long history takes several.
		records, more, err := mod.Records(in.ID, in.After, 300)
		return agentproto.IssueRecordsOutput{Records: records, More: more}, err
	case agentproto.IssueFileInput:
		return w.svc[device].IssueFile(in)
	}
	return nil, fmt.Errorf("no %s here", method)
}

// carryNotes sends what waits on every device, until a connection breaks.
func (w *issueWorld) carryNotes() {
	for from, svc := range w.svc {
		svc.SetPeerNoteDeliverer(func(ctx context.Context, to string, notes []agentproto.PeerNote) (int64, error) {
			var applied int64
			err := w.call(from, to, func() (any, error) {
				return w.svc[to].ApplyPeerNotes(ctx, agentproto.DeliverPeerNotesInput{From: from, Notes: notes})
			}, &applied)
			return applied, err
		})
		for to := range w.svc {
			if to != from {
				_ = svc.sendWaitingNotes(to)
			}
		}
		// Only this test sends, so nothing happens on the side.
		svc.SetPeerNoteDeliverer(nil)
	}
}

// home finds the device an issue lives on, following the pointers from at.
func (w *issueWorld) home(at, id string) (string, agentproto.Issue, error) {
	for range len(w.svc) + 1 {
		is, err := w.svc[at].Issues().Issue(id)
		if err != nil || is.MovedTo == "" {
			return at, is, err
		}
		at = is.MovedTo
	}
	return "", agentproto.Issue{}, errors.New("the pointers go in a circle")
}

// TestProp_TasksSurviveTheNetwork: while devices come and go and calls and
// answers get lost, a task has one home at most, every change somebody was told
// is stored is there once, and one that was only tried is there once or not at
// all.
func TestProp_TasksSurviveTheNetwork(t *testing.T) {
	devices := []string{"a", "b", "c"}
	w := newIssueWorld(t, devices...)
	you := agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	n := 0
	rapid.Check(t, func(rt *rapid.T) {
		w.lose = func() int { return rapid.SampledFrom([]int{0, 0, 0, 1, 2}).Draw(rt, "lose") }
		clear(w.off)
		n++
		run := n
		made := agentproto.IssueCreateInput{Change: fmt.Sprintf("new-%d", run), Open: agentproto.IssueOpen{Title: "Fix"}}
		first := rapid.SampledFrom(devices).Draw(rt, "first")
		var id string
		// The sender did not hear the first answer and sends it again.
		for range rapid.IntRange(1, 3).Draw(rt, "sent") {
			is, err := w.svc[first].Issues().Create(made.Change, you, made.Open)
			if err != nil {
				rt.Fatal(err)
			}
			if id != "" && is.ID != id {
				rt.Fatalf("one task was made twice: %s and %s", id, is.ID)
			}
			id = is.ID
		}
		told, tried := map[string]bool{}, map[string]bool{}
		at := first
		for step := range rapid.IntRange(1, 25).Draw(rt, "steps") {
			switch rapid.SampledFrom([]string{"say", "say", "move", "off", "on", "notes", "notes"}).Draw(rt, "do") {
			case "say":
				text := fmt.Sprintf("%d-%d", run, step)
				tried[text] = true
				say := agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text}}
				for range rapid.IntRange(1, 2).Draw(rt, "sent") {
					device, _, err := w.home(at, id)
					if err != nil {
						continue // on its way
					}
					_, err = w.svc[device].Issues().Change(id, text, you, say)
					if err != nil {
						rt.Fatalf("the home %s refused a comment: %v", device, err)
					}
					told[text] = true
				}
			case "move":
				device, _, err := w.home(at, id)
				if err != nil {
					continue
				}
				to := rapid.SampledFrom(devices).Draw(rt, "to")
				if device == to || w.off[device] {
					continue
				}
				is, err := w.svc[device].MoveIssue(context.Background(), you, agentproto.IssueMoveInput{ID: id, Change: fmt.Sprintf("move-%d-%d", run, step), To: to})
				if err == nil && is.MovedTo != to {
					rt.Fatalf("moved to %s, but its old home points to %q", to, is.MovedTo)
				}
				if err != nil && !errors.Is(err, errLost) && !strings.Contains(err.Error(), "not connected") {
					rt.Fatal(err)
				}
			case "off":
				w.off[rapid.SampledFrom(devices).Draw(rt, "device")] = true
			case "on":
				w.off[rapid.SampledFrom(devices).Draw(rt, "device")] = false
			case "notes":
				w.carryNotes()
			}
			homes := 0
			for _, d := range devices {
				if is, err := w.svc[d].Issues().Issue(id); err == nil && is.MovedTo == "" {
					homes++
				}
			}
			if homes > 1 {
				rt.Fatalf("the task has %d homes", homes)
			}
		}

		// In the end everything is connected.
		clear(w.off)
		w.lose = func() int { return 0 }
		for range devices {
			w.carryNotes()
		}
		home, is, err := w.home(first, id)
		if err != nil {
			rt.Fatalf("the task is lost: %v", err)
		}
		if is.Home != home {
			rt.Fatalf("the task on %s says its home is %s", home, is.Home)
		}
		seen := map[string]int{}
		for _, c := range is.Comments {
			seen[c.Text]++
		}
		for text := range tried {
			if seen[text] > 1 || told[text] && seen[text] != 1 {
				rt.Fatalf("comment %s is there %d times, told: %v", text, seen[text], told[text])
			}
		}
		// Every short name it ever had finds it.
		numbers := map[string]int64{home: is.Number}
		for _, name := range is.Names {
			numbers[name.Device] = name.Number
		}
		for _, d := range devices {
			row, ok, err := w.svc[d].db.GetIssue(id)
			if err != nil {
				rt.Fatal(err)
			}
			if ok && row.Number != numbers[d] {
				rt.Fatalf("on %s the task is T-%d, and it says T-%d", d, row.Number, numbers[d])
			}
		}
	})
}

// TestATaskMovesWhole: links, checks, and files go along, in parts when they
// are large, and back on its first home the task has its old number.
func TestATaskMovesWhole(t *testing.T) {
	w := newIssueWorld(t, "a", "b")
	you := agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	a, b := w.svc["a"].Issues(), w.svc["b"].Issues()
	if _, err := b.Create("", you, agentproto.IssueOpen{Title: "Already here"}); err != nil {
		t.Fatal(err)
	}
	chat := agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
		Resource: agentproto.Resource{Kind: agentproto.ResourceSession, ID: "s1"}, Relation: agentproto.RelationWorksOn,
	}}
	is, err := a.Create("", you, agentproto.IssueOpen{Title: "Fix"}, chat)
	if err != nil {
		t.Fatal(err)
	}
	picture := strings.Repeat("picture ", 100_000)
	var file *agentproto.IssueFile
	for offset := 0; offset < len(picture); offset += issueFilePart {
		end := min(len(picture), offset+issueFilePart)
		file, err = a.AddFile(agentproto.IssueFileAddInput{
			ID: is.ID, Key: "up1", Name: "../screen.png", Offset: int64(offset), Data: []byte(picture[offset:end]), Last: end == len(picture),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if file == nil || file.Name != "screen.png" || file.Size != int64(len(picture)) {
		t.Fatalf("file = %+v", file)
	}
	text := "Look"
	comment := agentproto.IssueRecord{Kind: agentproto.IssueRecordComment, Comment: &agentproto.IssueComment{Text: &text, Files: []agentproto.IssueFile{*file}}}
	if is, err = a.Change(is.ID, "", you, comment); err != nil {
		t.Fatal(err)
	}

	move := func(from, to, change string) agentproto.Issue {
		t.Helper()
		if _, err := w.svc[from].MoveIssue(context.Background(), you, agentproto.IssueMoveInput{ID: is.ID, Change: change, To: to}); err != nil {
			t.Fatal(err)
		}
		w.carryNotes()
		got, err := w.svc[to].Issues().Issue(is.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	there := move("a", "b", "m1")
	if there.Number != 2 || there.Home != "b" || there.MovedTo != "" || there.Links[0].Device != "a" || len(there.Comments) != 1 {
		t.Errorf("on b: %+v", there)
	}
	data, size, err := b.ReadFile(is.ID, file.Path, int64(len(picture)-7), 100)
	if err != nil || size != int64(len(picture)) || string(data) != "icture " {
		t.Errorf("the file on b: %q of %d, %v", data, size, err)
	}
	if _, err := a.Change(is.ID, "", you, comment); !errors.Is(err, issues.ErrMoved) {
		t.Errorf("the old home still takes changes: %v", err)
	}
	if back := move("b", "a", "m2"); back.Number != 1 || back.Home != "a" {
		t.Errorf("back on a: %+v", back.IssueSummary)
	}
}
