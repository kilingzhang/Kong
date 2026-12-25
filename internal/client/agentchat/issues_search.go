package agentchat

import (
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
		c.search = issueSearch{}
		return nil, false
	}
	all := c.All()
	if c.search.text != text {
		c.search = issueSearch{text: text, found: map[string]string{}}
		for sid, st := range c.servers {
			if !st.connected {
				continue
			}
			c.search.waiting++
			var out agentproto.IssueSearchOutput
			c.call(sid, "agent.issue.search", issueReadTimeout, agentproto.IssueSearchInput{Text: text}, &out, func(err error) {
				if c.search.text != text {
					return
				}
				c.search.waiting--
				for _, f := range out.Found {
					c.search.found[f.ID] = f.Text
				}
				c.rev++
			})
		}
	}
	found = map[string]string{}
	for id, line := range c.search.found {
		found[id] = line
	}
	words := strings.Fields(strings.ToLower(text))
	for _, e := range all {
		if holdsAll(strings.ToLower(IssueNumber(e.Number)+" "+e.Title), words) {
			found[e.ID] = ""
		}
	}
	return found, c.search.waiting > 0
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
