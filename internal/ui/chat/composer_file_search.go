package chat

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const (
	// fileSearchDebounce is the pause in typing after which files are looked up.
	fileSearchDebounce = 150 * time.Millisecond
	// fileWordsKept bounds the words whose files a pane remembers.
	fileWordsKept = 64
)

// paneFileSearch finds the files that an @ in the message box offers.
type paneFileSearch struct {
	projectID string
	query     string
	seq       uint64 // of the newest search
	loading   bool
	found     map[string][]agentproto.FuzzyFileHit // by the word looked up
	timer     *time.Timer
	underWay  []fileSearchRun // oldest first
}

type fileSearchRun struct {
	seq    uint64
	cancel context.CancelFunc
}

// stop ends the search: nobody asks for its files any more.
func (f *paneFileSearch) stop() {
	if !f.loading && len(f.underWay) == 0 {
		return
	}
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	f.endBefore(f.seq + 1)
	f.loading = false
	f.seq++
}

// lookForFiles starts a search. Until its answer is there, the popup offers
// what is known of these letters, or else the files found for the letters
// before that hold these too: never one that does not match what was typed.
func (st *paneTriggerSearchState) lookForFiles(projectID, query string) uint64 {
	f := &st.files
	if f.projectID != projectID {
		f.stop()
		f.projectID, f.found, st.fileHits = projectID, nil, nil
	}
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	if !strings.HasPrefix(query, f.query) {
		// No answer that is still on its way is about these letters.
		f.endBefore(f.seq + 1)
	}
	f.seq++
	f.query, f.loading = query, true
	if known, ok := f.found[query]; ok {
		st.fileHits = known
	} else {
		st.fileHits = filesWithLetters(st.fileHits, query)
	}
	return f.seq
}

// send notes that the search seq is on its way. The oldest one goes on too, as
// its files come first and those with the letters typed since are of use. The
// ones between them are not.
func (f *paneFileSearch) send(seq uint64) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	if len(f.underWay) > 1 {
		for _, run := range f.underWay[1:] {
			run.cancel()
		}
		f.underWay = f.underWay[:1]
	}
	f.underWay = append(f.underWay, fileSearchRun{seq, cancel})
	return ctx
}

// endBefore ends the searches older than seq.
func (f *paneFileSearch) endBefore(seq uint64) {
	for len(f.underWay) > 0 && f.underWay[0].seq < seq {
		f.underWay[0].cancel()
		f.underWay = f.underWay[1:]
	}
}

// takeFiles uses the answer to the search seq for query. It says whether the
// popup changes.
func (st *paneTriggerSearchState) takeFiles(seq uint64, query string, hits []agentproto.FuzzyFileHit, err error) bool {
	f := &st.files
	i := slices.IndexFunc(f.underWay, func(run fileSearchRun) bool { return run.seq == seq })
	if i < 0 {
		return false
	}
	newest := seq == f.seq
	if newest {
		f.loading = false
	}
	if err != nil {
		f.underWay[i].cancel()
		f.underWay = slices.Delete(f.underWay, i, i+1)
		return newest
	}
	f.endBefore(seq + 1)
	if len(f.found) >= fileWordsKept {
		clear(f.found)
	}
	if f.found == nil {
		f.found = map[string][]agentproto.FuzzyFileHit{}
	}
	f.found[query] = hits
	if !newest {
		hits = filesWithLetters(hits, f.query)
	}
	st.fileHits = hits
	return true
}

func (a *Controller) agentSearchFilesAsync(blockID, projectID, query string) {
	if blockID == "" || projectID == "" {
		return
	}
	st := &a.State.EnsurePaneView(blockID).TriggerUI
	seq := st.lookForFiles(projectID, query)
	a.Host.InvalidateAllWindows()

	sid, _ := kit.SplitServerEntityID(projectID)
	gen := a.gwMgr.ServerGenFor(sid)
	send := func() {
		ctx := st.files.send(seq)
		a.gwMgr.RunAgentRPC(func() {
			var out struct {
				Hits []agentproto.FuzzyFileHit `json:"hits"`
			}
			_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.files.search", map[string]any{
				"project_id": projectID,
				"query":      query,
				"limit":      20,
			}, &out)
			a.AgentRunMain(func() {
				if a.gwMgr.ServerGenFor(sid) != gen {
					err = context.Canceled
				}
				if st.takeFiles(seq, query, out.Hits, err) {
					st.memo.popupValid = false
					a.Host.InvalidateAllWindows()
				}
			})
		})
	}
	if !a.Host.RuntimeReady() || query == "" {
		send()
		return
	}
	st.files.timer = time.AfterFunc(fileSearchDebounce, func() {
		a.AgentRunMain(func() {
			if st.files.seq == seq {
				send()
			}
		})
	})
}

// filesWithLetters returns the files whose path holds the letters of query one
// after another, which is what a computer looks for as well.
func filesWithLetters(hits []agentproto.FuzzyFileHit, query string) []agentproto.FuzzyFileHit {
	letters := []rune(strings.Map(unicode.ToLower, strings.TrimSpace(query)))
	var out []agentproto.FuzzyFileHit
	for _, hit := range hits {
		if at, ok := lettersIn(hit.Path, letters); ok {
			hit.Indices = at
			out = append(out, hit)
		}
	}
	return out
}

// lettersIn finds the letters in path, as near to its end as they go: a name
// is typed more often than its folder.
func lettersIn(path string, letters []rune) (at []int, ok bool) {
	in := []rune(strings.Map(unicode.ToLower, path))
	at = make([]int, len(letters))
	next := len(in)
	for i := len(letters) - 1; i >= 0; i-- {
		next--
		for next >= 0 && in[next] != letters[i] {
			next--
		}
		if next < 0 {
			return nil, false
		}
		at[i] = next
	}
	return at, true
}
