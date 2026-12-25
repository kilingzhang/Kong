//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// How an agent reads a whole task (docs/specs/tasks.md 5).

var issueLinkID = regexp.MustCompile(`^l\d+$`)

type issueWhole struct {
	issueShown
	// Stages are those it can have, where its project has its own.
	Stages      []string        `json:"stages,omitempty"`
	Description string          `json:"description,omitempty"`
	Links       []linkShown     `json:"links,omitempty"`
	Comments    []commentShown  `json:"comments,omitempty"`
	Proposals   []proposalShown `json:"proposals_waiting_for_the_person,omitempty"`
	Checks      []string        `json:"checks,omitempty"`
	History     []string        `json:"history,omitempty"`
	Earlier     int64           `json:"earlier,omitempty"`
}

type linkShown struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Relation string `json:"relation"`
	Title    string `json:"title,omitempty"`
	Resource string `json:"resource"`
	Computer string `json:"computer,omitempty"`
	State    string `json:"state,omitempty"`
	Note     string `json:"note,omitempty"`
	Why      string `json:"why,omitempty"`
}

type commentShown struct {
	ID       string `json:"id"`
	By       string `json:"by"`
	At       string `json:"at"`
	Text     string `json:"text"`
	Decision bool   `json:"decision,omitempty"`
}

type proposalShown struct {
	By          string `json:"by"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

func (c issueCall) whole(is agentproto.Issue) issueWhole {
	out := issueWhole{issueShown: c.shown(is.IssueSummary), Description: is.Description, Earlier: is.Earlier}
	if stages, _ := c.stagesOf(is.Project); !slices.Equal(stages, agentproto.DefaultIssueStages) {
		out.Stages = stages
	}
	for _, l := range is.Links {
		out.Links = append(out.Links, c.linkShown(l))
	}
	for _, m := range is.Comments {
		out.Comments = append(out.Comments, commentShown{ID: m.ID, By: c.who(m.By), At: issueTime(m.AtMs), Text: m.Text, Decision: m.Decision})
	}
	for _, p := range is.Proposals {
		out.Proposals = append(out.Proposals, proposalShown{By: c.who(p.By), Title: deref(p.Title), Description: deref(p.Description)})
	}
	last := map[string]bool{}
	for _, check := range slices.Backward(is.Checks) {
		if last[check.Command] {
			continue
		}
		last[check.Command] = true
		word := map[bool]string{true: "passed", false: "failed"}[check.Passed]
		if check.Outdated {
			word += ", before later edits"
		}
		out.Checks = append(out.Checks, fmt.Sprintf("%s: %s, %s", check.Command, word, issueTime(check.AtMs)))
	}
	for _, e := range is.Timeline {
		if line := c.eventLine(e); line != "" {
			out.History = append(out.History, issueTime(e.AtMs)+" "+line)
		}
	}
	return out
}

func (c issueCall) linkShown(l agentproto.ResourceLink) linkShown {
	seen := l.ResourceSeen
	if now, ok := c.seenNow(l.Resource); ok {
		seen = now
	}
	out := linkShown{
		ID: l.LinkID, Kind: l.Kind, Relation: l.Relation, Title: seen.Title, Resource: l.ID, State: seen.State, Note: seen.Note, Why: l.Why,
	}
	if l.Device != "" {
		out.Computer = c.computerName(l.Device)
	}
	switch {
	case l.Kind == agentproto.ResourceSession && !l.Current():
		out.State = "worked on it before"
	case l.Kind == agentproto.ResourceSession && c.holder != nil && l.ID == c.holder.ID:
		out.Note = "this chat"
	case l.Kind == agentproto.ResourceIssue:
		out.Resource = agentproto.IssueURI(agentproto.IssueRef{Device: l.Device, ID: l.ID})
	}
	for _, more := range []string{seen.Checks, seen.Review} {
		if more != "" {
			out.State += ", " + map[string]string{
				agentproto.SeenPassed: "checks passed", agentproto.SeenPending: "checks running", agentproto.SeenBroken: "checks failed",
				agentproto.SeenApproved: "approved", agentproto.SeenChanges: "changes requested",
			}[more]
		}
	}
	return out
}

func (c issueCall) who(a agentproto.IssueAuthor) string {
	switch {
	case a.Kind == agentproto.IssueByPerson:
		return "the person"
	case a.Kind == agentproto.IssueByKong:
		return "Kong"
	case c.holder != nil && a.Kind == agentproto.IssueBySession && a.ID == c.holder.ID:
		return "this chat"
	case a.Kind == agentproto.IssueByBot:
		return "the Bot " + a.Name
	}
	return fmt.Sprintf("the chat %q", a.Name)
}

// eventLine is one change in words. Comments and checks are listed on their
// own.
func (c issueCall) eventLine(e agentproto.IssueEvent) string {
	did := ""
	switch e.Kind {
	case agentproto.IssueRecordOpen:
		did = "made the task"
	case agentproto.IssueRecordEdit, agentproto.IssueRecordProposal:
		if e.Field == agentproto.IssueFieldDescription {
			did = "changed the description"
			break
		}
		none := func(s string) string {
			if s == "" {
				return "none"
			}
			return s
		}
		did = fmt.Sprintf("changed the %s from %s to %s", e.Field, none(e.Was), none(e.Now))
	case agentproto.IssueRecordBox:
		did = map[bool]string{true: "cleared", false: "ticked"}[e.Now == ""] + " " + agentproto.ShortText(e.Field, 80)
	case agentproto.IssueRecordLink, agentproto.IssueRecordUnlink:
		if e.Link == nil {
			return ""
		}
		did = "linked " + linkName(*e.Link)
		if e.Kind == agentproto.IssueRecordUnlink {
			did = "took away the link to " + linkName(*e.Link)
		}
	case agentproto.IssueRecordSeen:
		if e.Link == nil {
			return ""
		}
		return fmt.Sprintf("%s is %s now", linkName(*e.Link), e.Now)
	case agentproto.IssueRecordClose:
		did = "closed it: " + strings.ReplaceAll(e.Now, "_", " ")
	case agentproto.IssueRecordReopen:
		did = "opened it again"
	case agentproto.IssueRecordMoved:
		did = fmt.Sprintf("moved it from %s to %s", c.computerName(e.Was), c.computerName(e.Now))
	default:
		return ""
	}
	return c.who(e.By) + " " + did
}
