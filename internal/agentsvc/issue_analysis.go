//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
	"kong/internal/agentsvc/ledger"
	"kong/internal/agentsvc/turnfacts"
)

// Link automatically (docs/specs/tasks.md 3.4): Kong collects what it knows of
// a chat, a model outside the chat says which tasks its turns belong to, and
// code checks every line of the answer. Nothing is linked before the user
// accepts it (issue_accept.go).

const (
	maxCandidates  = 30
	closedLately   = 14 * 24 * time.Hour
	analysisTokens = 8192
	// maxTranscript bounds what a model reads that does not have the chat, and
	// maxUserText and maxReplyText one message in it. In a longer chat the
	// oldest turns keep only how they begin.
	maxTranscript = 80 << 10
	maxUserText   = 2000
	maxReplyText  = 1200
	turnBegins    = 200
)

// ErrNoIssueModel says that there is no model to ask about tasks outside a chat.
var ErrNoIssueModel = errors.New("Kong needs an AI provider for this. Set one up in Settings, under AI providers")

// issueAnalysis is what Kong knows of a chat before a model reads it.
type issueAnalysis struct {
	sess       agentproto.Session
	proj       agentproto.Project
	turns      []analyzedTurn
	commits    []agentproto.IssueChatCommit
	started    []agentproto.ResourceLink
	owned      []issues.Owned
	mentions   []agentproto.IssueRef
	candidates []agentproto.IssueSummary
	files      []string
	silent     []string
}

// analyzedTurn is one turn as the analysis reads it.
type analyzedTurn struct {
	agentproto.HydrateTurn
	atMs  int64
	user  string // what the user wrote, for reading
	reply string
	files []string
}

// AnalyzeIssues works out which tasks a chat belongs to, and changes nothing.
func (s *Service) AnalyzeIssues(ctx context.Context, sessionID string) (agentproto.IssueAnalysis, error) {
	a, err := s.issueFacts(ctx, sessionID)
	if err != nil {
		return agentproto.IssueAnalysis{}, err
	}
	out := a.read()
	answer, err := s.readOutsideChat(ctx, a)
	if err != nil {
		return agentproto.IssueAnalysis{}, err
	}
	out.Stretches, err = a.stretches(out, answer, s.thisComputer())
	return out, err
}

// read is what the analysis begins with: the chat as the user picks from it.
func (a *issueAnalysis) read() agentproto.IssueAnalysis {
	out := agentproto.IssueAnalysis{SessionID: a.sess.ID, Files: len(a.files), Commits: a.commits, Started: a.started, Silent: a.silent}
	for _, t := range a.turns {
		out.Turns = append(out.Turns, agentproto.IssueTurnMark{AtMs: t.atMs, Text: agentproto.ShortText(t.user, turnBegins)})
	}
	return out
}

// issueFacts collects what Kong knows of a chat, in code.
func (s *Service) issueFacts(ctx context.Context, sessionID string) (*issueAnalysis, error) {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok {
		return nil, ErrSessionNotFound
	}
	a := &issueAnalysis{sess: s.issueHolder(sess)}
	if !a.sess.MayWorkOnIssue() {
		return nil, errors.New("this chat cannot work on a task by itself")
	}
	_, a.proj, _ = s.store.FindSessionAny(a.sess.ID)
	turns, err := s.loadTurnsForThreadRead(ctx, a.sess)
	if err != nil {
		return nil, fmt.Errorf("the chat could not be read: %w", err)
	}
	if len(turns) == 0 {
		return nil, errors.New("this chat has no turns yet")
	}
	root := s.resolveSessionCwd(a.sess, a.proj)
	last := int64(0)
	for i, t := range turns {
		at := analyzedTurn{HydrateTurn: t, atMs: max(t.StartedAtMs, last+1)}
		if i == 0 {
			at.atMs = max(1, t.StartedAtMs)
		}
		last = at.atMs
		var said []string
		for _, item := range t.Items {
			if item.Kind == "user" {
				said = append(said, auxUserText(a.sess, item.Text))
			}
		}
		at.user = strings.TrimSpace(strings.Join(said, " "))
		at.reply = auxReplyText(agentproto.FinalAssistantReply(t.Items))
		var paths []string
		for _, e := range turnfacts.Edits(t.Items) {
			paths = append(paths, e.Path)
		}
		at.files = turnfacts.RelativeFiles(root, paths)
		for _, f := range at.files {
			if !slices.Contains(a.files, f) {
				a.files = append(a.files, f)
			}
		}
		a.turns = append(a.turns, at)
	}
	a.commits = s.chatCommits(ctx, a.sess)
	for _, c := range a.commits {
		for _, f := range c.Link.Files {
			if !slices.Contains(a.files, f) {
				a.files = append(a.files, f)
			}
		}
	}
	a.started = s.chatsStartedBy(a.sess)
	a.owned, a.mentions, _ = s.chatStretches(ctx, a.sess)
	a.candidates, a.silent = s.issueCandidates(ctx, a)
	return a, nil
}

// chatCommits are the commits that hold what a chat changed, here and on the
// computer that has its project.
func (s *Service) chatCommits(ctx context.Context, sess agentproto.Session) []agentproto.IssueChatCommit {
	in := agentproto.IssueWorkInput{Device: s.thisComputer(), Chat: sess.ID}
	here, _ := s.CommitsOfChat(ctx, in)
	out := here.Commits
	if sess.ProjectHost != "" {
		ctx, cancel := context.WithTimeout(ctx, issueAskWait)
		defer cancel()
		var there agentproto.IssueWorkOutput
		if s.callAgentAPI(ctx, sess.ProjectHost, "agent.issue.work", in, &there) == nil {
			out = append(out, there.Commits...)
		}
	}
	return out
}

// CommitsOfChat are the commits of this computer that hold what a chat, here or
// elsewhere, changed.
func (s *Service) CommitsOfChat(ctx context.Context, in agentproto.IssueWorkInput) (agentproto.IssueWorkOutput, error) {
	if s.issues.code == nil {
		return agentproto.IssueWorkOutput{}, nil
	}
	commits, err := s.issues.code.Commits(ctx, ledger.Chat{Device: in.Device, ID: in.Chat})
	return agentproto.IssueWorkOutput{Commits: commits}, err
}

// chatsStartedBy are the chats that a chat started and that work on no task.
func (s *Service) chatsStartedBy(sess agentproto.Session) []agentproto.ResourceLink {
	var out []agentproto.ResourceLink
	add := func(device string, all []agentproto.Session) {
		for _, o := range all {
			by := firstNonEmptyString(o.Lineage.SpawnedByDevice, device)
			if o.Lineage.SpawnedBySessionID == sess.ID && by == s.thisComputer() && o.Issue == nil && o.MayWorkOnIssue() {
				seen := agentproto.SessionSeen(o, s.currentTime().UnixMilli())
				seen.SeenAtMs = o.CreatedAt
				out = append(out, agentproto.ResourceLink{
					Resource: agentproto.Resource{Kind: agentproto.ResourceSession, Device: device, ID: o.ID},
					Relation: agentproto.RelationWorksOn, ResourceSeen: seen,
				})
			}
		}
	}
	add(s.thisComputer(), s.Index().Sessions)
	for _, c := range s.otherComputers() {
		add(c.HostID, c.Sessions)
	}
	return out
}

// chatStretches are the stretches of a chat that belong to a task now, and the
// tasks that link it without its working on them.
func (s *Service) chatStretches(ctx context.Context, sess agentproto.Session) (owned []issues.Owned, mentions []agentproto.IssueRef, silent []string) {
	chat := *s.sessionResource(sess)
	found, silent := s.searchIssues(ctx, nil, agentproto.IssueSearchInput{Resource: &chat})
	for _, f := range found {
		at := slices.IndexFunc(f.Links, func(l agentproto.ResourceLink) bool { return l.Key() == chat.Key() })
		if at < 0 {
			continue
		}
		link := f.Links[at]
		if link.Relation != agentproto.RelationWorksOn {
			mentions = append(mentions, f.Ref())
			continue
		}
		spans := link.Spans
		if len(spans) == 0 {
			spans = []agentproto.IssueSpan{{}}
		}
		for _, span := range spans {
			owned = append(owned, issues.Owned{Issue: f.Ref(), Span: span})
		}
	}
	slices.SortStableFunc(owned, func(a, b issues.Owned) int { return int(min(1, max(-1, a.Span.FromMs-b.Span.FromMs))) })
	var out []issues.Owned
	for _, o := range owned {
		out = issues.Give(out, o)
	}
	return withBinding(out, sess.Issue, s.currentTime().UnixMilli()), mentions, silent
}

// withBinding corrects what the tasks said by what the chat knows itself: which
// one it works on now.
func withBinding(owned []issues.Owned, b *agentproto.IssueBinding, nowMs int64) []issues.Owned {
	if b == nil {
		return issues.Take(owned, agentproto.IssueSpan{FromMs: nowMs})
	}
	return issues.Give(owned, issues.Owned{Issue: b.IssueRef, Span: agentproto.IssueSpan{FromMs: b.SinceMs}})
}

// issueCandidates are the tasks a chat can belong to: the open ones of its
// project or of none, on every device, and those closed lately. The ones it has
// already come first, then the last changed.
func (s *Service) issueCandidates(ctx context.Context, a *issueAnalysis) ([]agentproto.IssueSummary, []string) {
	found, silent := s.searchIssues(ctx, nil, agentproto.IssueSearchInput{ClosedSinceMs: s.currentTime().Add(-closedLately).UnixMilli()})
	var project *agentproto.IssueProject
	if a.proj.ID != "" && !a.proj.IsSystem() {
		project = s.issueProject(ctx, a.proj)
	}
	var out, others []agentproto.IssueSummary
	for _, f := range found {
		switch {
		case slices.ContainsFunc(a.owned, func(o issues.Owned) bool { return o.Issue.Is(f.Ref()) }):
			out = append(out, f.IssueSummary)
		case f.Project == nil || f.Project.SameAs(project):
			others = append(others, f.IssueSummary)
		}
	}
	out = append(out, others...)
	return out[:min(len(out), maxCandidates)], silent
}

const issueAnalysisRules = `Work out which tasks this chat between a user and a coding agent belongs to. A task is one thing to get done. The user reads your proposal, corrects it, and accepts it.

Reply with JSON only, in this form:
{"stretches":[{"from":1,"to":4,"name":"","task":"C1","title":"","relation":"works_on","sure":true,"quote":"","why":""}]}

- A stretch is a run of turns about one piece of work, by the numbers of its first and last turn. Most chats have one. Begin another only where the work itself changes, not for a question on the side.
- "task" is the id of the task from the list below, such as C1. Use "new" when none of them fits, with a short "title" for a new task that says what is to be done. Leave turns out that belong to no task, such as small talk or a quick question.
- "relation" is "works_on" when the chat does work for the task, or "mentions" when the task was only talked about.
- "sure" is true only when the user's words or the facts show it. A similar topic alone is not enough.
- "quote" are the user's own words that show it, copied exactly from one message, or empty.
- "why" is one short sentence for the user. "name" says in a few words what the stretch is about.
- Write "name", "title", and "why" in the language the user writes in.
- Reply {"stretches":[]} when nothing in the chat belongs to a task.`

// prompt puts the rules, the tasks, and the turns together. whole gives the
// messages as well, for a model that does not have the chat.
func (a *issueAnalysis) prompt(name func(agentproto.IssueRef) string, whole bool) string {
	var b strings.Builder
	b.WriteString(issueAnalysisRules)
	b.WriteString("\n\nTasks:\n")
	if len(a.candidates) == 0 {
		b.WriteString("(none yet)\n")
	}
	for i, c := range a.candidates {
		fmt.Fprintf(&b, "C%d: %s, %q", i+1, name(c.Ref()), c.Title)
		switch {
		case c.State == agentproto.IssueClosedState:
			b.WriteString(", closed")
		case c.Stage != "":
			b.WriteString(", stage " + c.Stage)
		}
		if len(c.Labels) > 0 {
			b.WriteString(", labels " + strings.Join(c.Labels, " and "))
		}
		if n := a.sharedFiles(c); n > 0 {
			fmt.Fprintf(&b, ", %d of the files this chat changed are linked to it", n)
		}
		for _, span := range issues.SpansOf(a.owned, c.Ref()) {
			if from, to := a.turnsIn(span); from > 0 {
				fmt.Fprintf(&b, ", has turns %d to %d of this chat", from, to)
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("\nTurns:\n")
	parts, chat := make([]string, len(a.turns)), a.read()
	size := 0
	for i := len(a.turns) - 1; i >= 0; i-- {
		parts[i] = a.turnText(chat, i, whole && size < maxTranscript)
		size += len(parts[i])
	}
	b.WriteString(strings.Join(parts, ""))
	return b.String()
}

// turnText is a turn with its facts, and its messages when whole is set.
func (a *issueAnalysis) turnText(chat agentproto.IssueAnalysis, i int, whole bool) string {
	t := a.turns[i]
	var b strings.Builder
	fmt.Fprintf(&b, "Turn %d, %s", i+1, time.UnixMilli(t.atMs).Format("2006-01-02 15:04"))
	if len(t.files) > 0 {
		fmt.Fprintf(&b, ", changed %s", strings.Join(t.files[:min(len(t.files), 8)], ", "))
		if more := len(t.files) - 8; more > 0 {
			fmt.Fprintf(&b, " and %d more", more)
		}
	}
	for _, l := range chat.LinksIn(chat.Span(i+1, i+1)) {
		if l.Kind == agentproto.ResourceCommit {
			fmt.Fprintf(&b, ", commit %q", agentproto.ShortText(l.Title, 100))
		}
	}
	limit := turnBegins
	if whole {
		limit = maxUserText
	}
	fmt.Fprintf(&b, "\nUser: %s\n", agentproto.ShortText(t.user, limit))
	if whole && t.reply != "" {
		fmt.Fprintf(&b, "Agent: %s\n", agentproto.ShortText(t.reply, maxReplyText))
	}
	return b.String()
}

// turnsIn are the first and the last turn that began in a stretch, 0 for none.
func (a *issueAnalysis) turnsIn(span agentproto.IssueSpan) (from, to int) {
	for i, t := range a.turns {
		if span.Holds(t.atMs) {
			if from == 0 {
				from = i + 1
			}
			to = i + 1
		}
	}
	return from, to
}

// sharedFiles counts the files the chat changed that a task's commits hold.
func (a *issueAnalysis) sharedFiles(c agentproto.IssueSummary) int {
	n := 0
	for _, f := range a.files {
		if slices.ContainsFunc(c.Links, func(l agentproto.ResourceLink) bool { return slices.Contains(l.Files, f) }) {
			n++
		}
	}
	return n
}

// readOutsideChat has a model answer about a chat without anything being added
// to it: the engine's own sampler where it has one, which has read the chat, and
// otherwise the AI provider of the settings with the messages.
func (s *Service) readOutsideChat(ctx context.Context, a *issueAnalysis) (string, error) {
	var native error
	if a.sess.EffectiveEngine() == agentproto.EngineCodex && len(a.sess.DistinctProviderEngines()) <= 1 && !s.isTurnActive(a.sess.ID) {
		text, err := s.sampleCodexChat(ctx, a)
		if err == nil {
			return text, nil
		}
		native = err
	}
	gw, ok := s.gatewayAuxSource()
	if !ok {
		if native != nil {
			s.diagEvent("issues", "analysis_failed", map[string]any{"session_id": a.sess.ID, "error": native.Error()})
		}
		return "", ErrNoIssueModel
	}
	return gw.ask(ctx, a.prompt(s.issueNameOf, true), analysisTokens, true)
}

func (s *Service) sampleCodexChat(ctx context.Context, a *issueAnalysis) (string, error) {
	sd, ok := s.codexSamplingDriver()
	if !ok || !s.ProtocolProfile().SupportsPromptSuggestion {
		return "", ErrUnsupportedCapability
	}
	turnID, err := sd.LatestCompletedTurnID(ctx, a.sess, a.proj)
	if err != nil {
		return "", err
	}
	id := "kong-tasks-" + strconv.FormatUint(s.turnRT.sampleSeq.Add(1), 10)
	defer context.AfterFunc(ctx, func() { sd.CancelThreadSample(id) })()
	res, err := sd.SampleThreadText(ctx, ThreadSampleRequest{
		RequestID: id, SessionID: a.sess.ID, ThreadID: a.sess.ActiveNativeThreadID(), ExpectedTurnID: turnID,
		Prompt: a.prompt(s.issueNameOf, false), Effort: "low",
	})
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(res.Text) == "" {
		return "", errors.New("the model answered nothing")
	}
	return res.Text, nil
}

// answeredStretch is a line of a model's answer.
type answeredStretch struct {
	From     int    `json:"from"`
	To       int    `json:"to"`
	Name     string `json:"name"`
	Task     string `json:"task"`
	Title    string `json:"title"`
	Relation string `json:"relation"`
	Sure     bool   `json:"sure"`
	Quote    string `json:"quote"`
	Why      string `json:"why"`
}

// stretches reads a model's answer. Each line is checked against what Kong
// knows, and what does not hold is dropped.
func (a *issueAnalysis) stretches(chat agentproto.IssueAnalysis, answer, device string) ([]agentproto.IssueStretch, error) {
	begin, end := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	var said struct {
		Stretches []answeredStretch `json:"stretches"`
	}
	if begin < 0 || end < begin || json.Unmarshal([]byte(answer[begin:end+1]), &said) != nil {
		return nil, errors.New("the model's answer could not be read. Try again")
	}
	slices.SortStableFunc(said.Stretches, func(x, y answeredStretch) int { return x.From - y.From })
	var out []agentproto.IssueStretch
	for _, l := range said.Stretches {
		st := agentproto.IssueStretch{
			From: l.From, To: min(l.To, len(a.turns)), Name: agentproto.ShortText(oneLine(l.Name), 80),
			Relation: agentproto.RelationWorksOn, Sure: l.Sure, Why: agentproto.ShortText(oneLine(l.Why), 300),
		}
		if l.Relation == agentproto.RelationMentions {
			st.Relation = l.Relation
		}
		if st.From < 1 || st.To < st.From || !a.nameIssue(&st, l.Task, l.Title) {
			continue
		}
		if quote := strings.TrimSpace(l.Quote); quote != "" {
			if st.Said = a.quoted(quote, st, device); st.Said == nil {
				st.Sure = false // it was made up, or the agent said it
			}
		}
		out = addStretch(out, st)
	}
	for i := range out {
		st := &out[i]
		st.Span = chat.Span(st.From, st.To)
		st.Linked = st.Issue.ID != "" && st.Relation == agentproto.RelationWorksOn &&
			len(issues.MinusSpans([]agentproto.IssueSpan{st.Span}, issues.SpansOf(a.owned, st.Issue))) == 0
	}
	return slices.DeleteFunc(out, func(st agentproto.IssueStretch) bool {
		return st.Relation == agentproto.RelationMentions && (slices.ContainsFunc(a.mentions, st.Issue.Is) || len(issues.SpansOf(a.owned, st.Issue)) > 0)
	}), nil
}

// nameIssue finds the task of a line: one of the candidates, or a new one with
// a title.
func (a *issueAnalysis) nameIssue(st *agentproto.IssueStretch, task, title string) bool {
	task = strings.TrimSpace(task)
	if !strings.EqualFold(task, "new") {
		n, err := strconv.Atoi(strings.TrimLeft(task, "Cc"))
		if err != nil || n < 1 || n > len(a.candidates) {
			return false
		}
		st.Issue = a.candidates[n-1].Ref()
		return true
	}
	title = agentproto.ShortText(oneLine(title), agentproto.MaxIssueTitle)
	if title == "" {
		return false
	}
	st.Issue, st.Relation = agentproto.IssueRef{Title: title}, agentproto.RelationWorksOn
	for _, c := range a.candidates {
		if strings.EqualFold(c.Title, title) {
			st.Issue = c.Ref()
		}
	}
	return true
}

// addStretch puts a line behind the ones before it. A turn works for one task:
// the later line has it.
func addStretch(out []agentproto.IssueStretch, st agentproto.IssueStretch) []agentproto.IssueStretch {
	if st.Relation != agentproto.RelationWorksOn {
		return append(out, st)
	}
	at := -1
	for i, o := range out {
		if o.Relation == agentproto.RelationWorksOn {
			at = i
		}
	}
	if at < 0 {
		return append(out, st)
	}
	last := &out[at]
	switch same := last.Issue.Is(st.Issue) || last.Issue.ID == "" && st.Issue.ID == "" && strings.EqualFold(last.Issue.Title, st.Issue.Title); {
	case same && st.From <= last.To+1:
		last.To = max(last.To, st.To)
		return out
	case st.From == last.From:
		return out
	case st.From <= last.To:
		last.To = st.From - 1
	}
	return append(out, st)
}

// quoted finds the user's words of a line in what they wrote, in its own turns
// first.
func (a *issueAnalysis) quoted(quote string, st agentproto.IssueStretch, device string) *agentproto.IssueQuote {
	want, briefed := oneSpaced(quote), briefedTurn(a.sess, a.historyTurns())
	order := make([]int, 0, len(a.turns))
	for i := range a.turns {
		if i+1 >= st.From && i+1 <= st.To {
			order = append(order, i)
		}
	}
	for i := range a.turns {
		if i+1 < st.From || i+1 > st.To {
			order = append(order, i)
		}
	}
	for _, i := range order {
		for at, item := range a.turns[i].Items {
			if i == briefed && at == 0 {
				continue
			}
			for _, text := range userTexts(item) {
				if strings.Contains(oneSpaced(text), want) {
					return &agentproto.IssueQuote{Device: device, SessionID: a.sess.ID, TurnID: a.turns[i].TurnID, Text: agentproto.ShortText(quote, 300)}
				}
			}
		}
	}
	return nil
}

func (a *issueAnalysis) historyTurns() []agentproto.HydrateTurn {
	out := make([]agentproto.HydrateTurn, len(a.turns))
	for i, t := range a.turns {
		out[i] = t.HydrateTurn
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
