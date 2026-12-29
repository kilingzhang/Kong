package agentchat

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

// issueSearch is what the computers found for the last words searched for.
type issueSearch struct {
	text    string
	found   map[string]string
	waiting int
}

// Search finds the tasks that hold all words of a text. The number and the title
// are looked at here; for the description and the comments every computer is
// asked for its own tasks, and what it finds shows as it arrives. The result
// has the sentence that holds the words, "" when the title does.
func (c *IssuesController) Search(text string) (found map[string]string, asking bool) {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		c.searches = nil
		return nil, false
	}
	all := c.All()
	search := c.searchFor(text)
	found = maps.Clone(search.found)
	words := strings.Fields(strings.ToLower(text))
	for _, e := range all {
		if holdsAll(strings.ToLower(IssueNumber(e.Number)+" "+e.Title), words) {
			found[e.ID] = ""
		}
	}
	return found, search.waiting > 0
}

// searchFor gives what the computers found for a text, and asks them the first
// time.
func (c *IssuesController) searchFor(text string) *issueSearch {
	if i := slices.IndexFunc(c.searches, func(s *issueSearch) bool { return s.text == text }); i >= 0 {
		s := c.searches[i]
		if i > 0 {
			c.searches = append([]*issueSearch{s}, slices.Delete(c.searches, i, i+1)...)
		}
		return s
	}
	s := &issueSearch{text: text, found: map[string]string{}}
	c.searches = append([]*issueSearch{s}, c.searches[:min(len(c.searches), 1)]...)
	for sid, st := range c.servers {
		if !st.connected {
			continue
		}
		s.waiting++
		var out agentproto.IssueSearchOutput
		c.call(sid, "agent.issue.search", issueReadTimeout, agentproto.IssueSearchInput{Text: text}, &out, func(err error) {
			if !slices.Contains(c.searches, s) {
				return
			}
			s.waiting--
			for _, f := range out.Found {
				s.found[f.ID] = f.Text
			}
			c.rev++
		})
	}
	return s
}

func holdsAll(s string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}

// IssueNumber is the first part of a task's name, T-128.
func IssueNumber(n int64) string { return "T-" + strconv.FormatInt(n, 10) }
