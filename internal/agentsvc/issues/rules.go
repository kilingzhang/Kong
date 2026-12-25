//go:build !ios && !android

package issues

import (
	"slices"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"
)

func checkAuthor(by agentproto.IssueAuthor) error {
	switch by.Kind {
	case agentproto.IssueByPerson, agentproto.IssueByKong:
		return nil
	case agentproto.IssueBySession, agentproto.IssueByBot:
		if by.ID == "" {
			return refuse("an agent says which one it is")
		}
		return nil
	}
	return refuse("unknown author %q", by.Kind)
}

// forUser accepts what the user does, and what an agent does on their word,
// which it has to show.
func forUser(by agentproto.IssueAuthor, said *agentproto.IssueQuote, what string) error {
	switch {
	case by.Kind == agentproto.IssueByPerson:
		return nil
	case by.IsAgent() && said != nil && strings.TrimSpace(said.Text) != "" && said.SessionID != "":
		if utf8.RuneCountInString(said.Text) > agentproto.MaxIssueQuote {
			return refuse("the quote is longer than %d characters", agentproto.MaxIssueQuote)
		}
		return nil
	case by.IsAgent():
		return refuse("only the user can %s; an agent quotes the words with which they asked for it", what)
	}
	return refuse("only the user can %s", what)
}

func cleanTitle(title string) (string, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "", refuse("a task has a title")
	}
	if utf8.RuneCountInString(title) > agentproto.MaxIssueTitle {
		return "", refuse("the title is longer than %d characters", agentproto.MaxIssueTitle)
	}
	return title, nil
}

func checkText(text string) error {
	if len(text) > agentproto.MaxIssueText {
		return refuse("the text is longer than %d KB", agentproto.MaxIssueText/1024)
	}
	return nil
}

func cleanLabels(labels []string) ([]string, error) {
	labels = agentproto.CleanLabels(labels)
	if len(labels) > agentproto.MaxIssueLabels {
		return nil, refuse("a task has at most %d labels", agentproto.MaxIssueLabels)
	}
	for _, l := range labels {
		if utf8.RuneCountInString(l) > agentproto.MaxIssueLabel {
			return nil, refuse("a label is longer than %d characters", agentproto.MaxIssueLabel)
		}
	}
	return labels, nil
}

func checkPriority(p string) error {
	if !slices.Contains(agentproto.IssuePriorities, p) {
		return refuse("unknown priority %q", p)
	}
	return nil
}

func cleanStage(stage string) (string, error) {
	stage = strings.Join(strings.Fields(stage), " ")
	if utf8.RuneCountInString(stage) > agentproto.MaxIssueStage {
		return "", refuse("a stage is longer than %d characters", agentproto.MaxIssueStage)
	}
	return stage, nil
}

// CleanStages are the stages a project gets from what somebody wrote, none for
// the usual ones.
func CleanStages(stages []string) ([]string, error) {
	var out []string
	for _, s := range stages {
		s, err := cleanStage(s)
		if err != nil {
			return nil, err
		}
		if s == "" {
			continue
		}
		if slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, s) }) {
			return nil, refuse("two stages are called %q", s)
		}
		out = append(out, s)
	}
	if len(out) > agentproto.MaxIssueStages {
		return nil, refuse("a project has at most %d stages", agentproto.MaxIssueStages)
	}
	if slices.Equal(out, agentproto.DefaultIssueStages) {
		return nil, nil
	}
	return out, nil
}

func cleanProject(p *agentproto.IssueProject) *agentproto.IssueProject {
	if p == nil || strings.TrimSpace(p.ID) == "" {
		return nil
	}
	cp := *p
	return &cp
}

func projectKey(p *agentproto.IssueProject) string {
	if p == nil {
		return ""
	}
	return p.Device + "\x00" + p.ID
}

func projectName(p *agentproto.IssueProject) string {
	if p == nil {
		return ""
	}
	return p.Name
}

func sameProject(a, b *agentproto.IssueProject) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
