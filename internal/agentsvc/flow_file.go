//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// FileFlowFindings makes tasks of findings of a run here (docs/specs/workflows.md
// 7.4): what is worth doing and not worth doing now, or not here. Each names
// the run's task as the one it was split from, and the run. The run remembers
// them and does not settle them itself any more. A finding that is a task
// already is not made one again.
func (s *Service) FileFlowFindings(ctx context.Context, by agentproto.IssueAuthor, in agentproto.FlowFileInput) (out agentproto.FlowFileOutput, err error) {
	mod := s.Flows()
	if mod == nil {
		return out, errNoFlowEngine
	}
	s.sched.flows.filing.Lock()
	defer s.sched.flows.filing.Unlock()
	if out.Flow, err = mod.Flow(in.Flow); err != nil {
		return out, err
	}
	task, hasTask := out.Flow.Owner.ForTask()
	home := cmp.Or(in.Home, task.Device, s.thisComputer())
	for _, ref := range in.Findings {
		finding, ok := out.Flow.Finding(ref)
		if !ok {
			return out, fmt.Errorf("%w: the run has no finding %q", flow.ErrRefused, ref.Key)
		}
		if issue, ok := out.Flow.FiledAs(finding); ok {
			out.Filed = append(out.Filed, agentproto.FlowFiled{FlowFindingRef: ref, Issue: issue})
			continue
		}
		open := agentproto.IssueOpen{Project: s.issueProjectOfFlow(ctx, out.Flow)}
		open.Title, open.Description = findingAsIssue(finding)
		run := agentproto.Resource{Kind: agentproto.ResourceFlow, Device: s.thisComputer(), ID: out.Flow.ID}
		links := []agentproto.IssueRecord{{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
			Resource: run, Relation: agentproto.RelationMentions, From: agentproto.LinkFromFact, Why: "the run found it", ResourceSeen: agentproto.FlowSeen(out.Flow.FlowSummary, s.nowMs()),
		}}}
		if hasTask {
			links = append(links, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &agentproto.ResourceLink{
				Resource: agentproto.Resource{Kind: agentproto.ResourceIssue, Device: cmp.Or(task.Device, s.thisComputer()), ID: task.ID},
				Relation: agentproto.RelationSplitFrom, From: agentproto.LinkFromFact, Why: "it came up while that task was worked on",
				ResourceSeen: agentproto.ResourceSeen{Title: task.Title, State: agentproto.SeenOpen, Number: task.Number, SeenAtMs: s.nowMs()},
			}})
		}
		change := "flow-" + out.Flow.ID + "-found-" + ref.Node + "-" + ref.Key
		is, err := s.makeIssueOnce(ctx, change, home, by, open, links)
		if errors.Is(err, ErrPeerOffline) {
			err = fmt.Errorf("%s is not connected, so it cannot keep the new task", s.computerName(home))
		}
		if err != nil {
			return out, err
		}
		filed := agentproto.FlowFiled{FlowFindingRef: ref, Issue: is.Ref()}
		if out.Flow, _, err = mod.Do(out.Flow.ID, change, by, func(*flow.State) ([]agentproto.FlowRecord, error) {
			return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordFiled, Filed: &filed}}, nil
		}); err != nil {
			return out, err
		}
		out.Filed = append(out.Filed, filed)
	}
	return out, nil
}

// issueProjectOfFlow is the project of a run here as a task names it.
func (s *Service) issueProjectOfFlow(ctx context.Context, f agentproto.Flow) *agentproto.IssueProject {
	if f.Project == nil || f.Project.ID == "" {
		return nil
	}
	p := *f.Project
	p.Device = cmp.Or(p.Device, s.thisComputer())
	return s.knownProject(ctx, &p)
}

// How long the title of a task may be that a finding became. One that is longer
// than findingTitleGood ends with a clause of it when there is one.
const (
	findingTitle     = 120
	findingTitleGood = 80
)

// findingAsIssue is a finding as a task says it: its first sentence is what
// the task is called, and the rest, with the place and what shows it, is the
// description.
func findingAsIssue(f agentproto.FlowFinding) (title, description string) {
	text := strings.TrimSpace(f.Text)
	title = agentproto.FirstWords(text, agentproto.MaxIssueTitle)
	for _, end := range []string{"。", "！", "？", ". ", "! ", "? "} {
		title, _, _ = strings.Cut(title, end)
	}
	title = agentproto.ShortText(firstClauses(strings.TrimRight(strings.TrimSpace(title), "."), findingTitleGood), findingTitle)
	var parts []string
	if title != strings.TrimRight(text, ".。") {
		parts = append(parts, text)
	}
	if f.Where != "" {
		parts = append(parts, "`"+strings.ReplaceAll(f.Where, "`", "'")+"`")
	}
	if out := strings.TrimSpace(f.Output); out != "" {
		fence := "```"
		for strings.Contains(out, fence) {
			fence += "`"
		}
		parts = append(parts, fence+"\n"+out+"\n"+fence)
	}
	return title, strings.Join(parts, "\n\n")
}

// firstClauses are as many clauses of a sentence, from its beginning, as fit
// into n characters, or all of it when not even one does.
func firstClauses(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	end, seen := 0, 0
	for i, r := range s {
		if seen++; seen > n {
			break
		}
		if strings.ContainsRune("，；：", r) || strings.ContainsRune(",;:", r) && strings.HasPrefix(s[i+1:], " ") {
			end = i
		}
	}
	if end == 0 {
		return s
	}
	return s[:end]
}

// findingLine is a finding as an agent reads it: with its key, and the task it
// became.
func (c flowCall) findingLine(f agentproto.Flow, g agentproto.FlowFinding) string {
	line := fmt.Sprintf("[%s] %s", g.Key, g.Text)
	if issue, ok := f.FiledAs(g); ok {
		line += " (a task of its own now: " + c.issueNameOf(issue) + ")"
	}
	return line
}

// makeTasks is the same for an agent: it names the findings by their keys.
func (c flowCall) makeTasks() (any, error) {
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of the run. Say what you find in your verdict or in done; the person decides what becomes a task", ErrCapabilityDenied)
	}
	id, err := c.meant()
	if err != nil {
		return nil, err
	}
	if len(c.in.Pick) == 0 {
		return nil, errors.New("say in pick which findings are to become tasks, by their keys. Action read shows them")
	}
	f, err := c.sched.flows.mod.Flow(id)
	if err != nil {
		return nil, err
	}
	in := agentproto.FlowFileInput{Flow: id}
	for _, key := range c.in.Pick {
		ref, ok := f.FindingCalled(key)
		if !ok {
			return nil, fmt.Errorf("the run has no finding %q. Action read shows them with their keys", key)
		}
		in.Findings = append(in.Findings, ref)
	}
	out, err := c.FileFlowFindings(c.ctx, c.by(), in)
	if err != nil {
		return nil, err
	}
	type made struct {
		Finding string `json:"finding"`
		Task    string `json:"task"`
		Title   string `json:"title"`
	}
	answer := struct {
		Run   string `json:"run"`
		Tasks []made `json:"tasks"`
		Note  string `json:"note"`
	}{Run: id, Tasks: []made{}, Note: "The run settles these no more. Name them to the person by their title or number."}
	for _, filed := range out.Filed {
		answer.Tasks = append(answer.Tasks, made{Finding: filed.Key, Task: c.issueNameOf(filed.Issue), Title: filed.Issue.Title})
	}
	return answer, nil
}
