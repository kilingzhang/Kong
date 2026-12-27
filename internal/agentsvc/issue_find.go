//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
	"kong/internal/citation"
	"kong/internal/codehost"
	"kong/internal/kongproto"
)

// Finding tasks by what a person or an agent calls them (docs/specs/tasks.md
// 2.3). Every device answers for its own tasks.

// issueAskWait bounds how long the other computers have to answer.
const issueAskWait = 4 * time.Second

var (
	issueNumberRE  = regexp.MustCompile(`(?i)\bT-([1-9]\d{0,8})\b`)
	issueURIRE     = regexp.MustCompile(`kong://task/[\w.%:-]+/[\w-]+`)
	issueAddressRE = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `]+?/(?:pull|merge_requests|issues|work_items)/\d+`)
)

// issueName is one way a text names a task.
type issueName struct {
	text    string // as it stands there
	ref     agentproto.IssueRef
	number  int64
	devices []string // those the name can mean, none for any
	address string   // of a request or issue that a task links
}

// issueNames finds the names of tasks in a text. computers are the user's
// devices with their names.
func issueNames(text string, computers []SessionComputer) []issueName {
	var out []issueName
	add := func(n issueName) {
		if !slices.ContainsFunc(out, func(o issueName) bool {
			return o.ref == n.ref && o.number == n.number && o.address == n.address && slices.Equal(o.devices, n.devices)
		}) {
			out = append(out, n)
		}
	}
	for _, uri := range issueURIRE.FindAllString(text, -1) {
		if ref, ok := agentproto.ParseIssueURI(uri); ok {
			add(issueName{text: uri, ref: ref})
		}
	}
	if len(out) > 0 {
		return out // a reference picked in the message box names it for certain
	}
	for _, at := range issueNumberRE.FindAllStringSubmatchIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:at[0]])
		rest := text[at[1]:]
		if at[0] > 0 && strings.ContainsRune("-_/.\\#", before) || len(rest) > 1 && strings.ContainsRune("-_/.\\", rune(rest[0])) && isWord(rest[1:]) {
			continue // part of a longer name, a path, or a file
		}
		number, _ := strconv.ParseInt(text[at[2]:at[3]], 10, 64)
		n := issueName{text: text[at[0]:at[1]], number: number}
		n.devices, n.text = deviceAfter(rest, n.text, computers)
		add(n)
	}
	for _, address := range issueAddressRE.FindAllString(text, -1) {
		if ref, ok := codehost.ParseAddress(address); ok {
			add(issueName{text: address, address: ref.Address()})
		}
	}
	return out
}

func isWord(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// deviceAfter reads the device that follows a task's number, as in
// "T-128 · dev-remote" or "T-128 dev-remote". Two devices can have one name.
func deviceAfter(rest, name string, computers []SessionComputer) ([]string, string) {
	trimmed := strings.TrimLeft(rest, " \u00a0·•")
	var ids []string
	best := ""
	for _, c := range computers {
		n := c.name()
		if n == "" || len(trimmed) < len(n) || !strings.EqualFold(trimmed[:len(n)], n) || isWord(trimmed[len(n):]) || len(n) < len(best) {
			continue
		}
		if len(n) > len(best) {
			ids, best = nil, n
		}
		ids = append(ids, c.HostID)
	}
	if best == "" {
		return nil, name
	}
	return ids, name + " · " + best
}

// issueNamedIn finds the one task a message names. It answers false when the
// message names none, or more than one, and asks nobody when it holds no name.
// What the user quotes in it names nothing: they answer it, whatever it was about.
func (s *Service) issueNamedIn(ctx context.Context, text string) (agentproto.IssueRef, string, bool) {
	text = citation.OwnWords(text)
	if !strings.Contains(text, "://") && !issueNumberRE.MatchString(text) {
		return agentproto.IssueRef{}, "", false
	}
	names := issueNames(text, s.allComputers())
	var found []agentproto.IssueSummary
	for _, n := range names {
		called, _ := s.issuesCalled(ctx, n)
		for _, sum := range called {
			if !slices.ContainsFunc(found, func(o agentproto.IssueSummary) bool { return o.ID == sum.ID }) {
				found = append(found, sum)
			}
		}
	}
	if open := slices.DeleteFunc(slices.Clone(found), func(sum agentproto.IssueSummary) bool { return sum.State != agentproto.IssueOpenState }); len(open) > 0 {
		found = open
	}
	if len(found) != 1 {
		return agentproto.IssueRef{}, "", false
	}
	return found[0].Ref(), s.issueNameOf(found[0].Ref()), true
}

// issuesCalled are the tasks a name can mean, and the devices that did not say.
func (s *Service) issuesCalled(ctx context.Context, n issueName) (found []agentproto.IssueSummary, silent []string) {
	if n.ref.ID != "" {
		is, err := s.readIssue(ctx, n.ref, 0)
		if err != nil && !issueAnswered(err) {
			return nil, []string{s.computerName(n.ref.Device)}
		}
		if err == nil && is.DeletedAtMs == 0 {
			found = append(found, is.IssueSummary)
		}
		return found, nil
	}
	all, silent := s.searchIssues(ctx, n.devices, agentproto.IssueSearchInput{Number: n.number, Address: n.address})
	for _, f := range all {
		found = append(found, f.IssueSummary)
	}
	return found, silent
}

// issueCalled is the one task a name means, or why there is not one.
func (s *Service) issueCalled(ctx context.Context, n issueName, text string) (agentproto.IssueSummary, error) {
	found, silent := s.issuesCalled(ctx, n)
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		var names []string
		for _, sum := range found {
			names = append(names, fmt.Sprintf("%s, %q, %s", s.issueNameOf(sum.Ref()), sum.Title, agentproto.IssueURI(sum.Ref())))
		}
		return agentproto.IssueSummary{}, fmt.Errorf("%q can mean: %s. Ask the person which one unless it is clear, and give its address", text, strings.Join(names, "; "))
	case len(silent) > 0:
		return agentproto.IssueSummary{}, fmt.Errorf("no task is called %q on the computers that answered; not connected: %s", text, strings.Join(silent, ", "))
	}
	return agentproto.IssueSummary{}, fmt.Errorf("no task is called %q", text)
}

// issueNameOf is what a person reads for a task.
func (s *Service) issueNameOf(ref agentproto.IssueRef) string {
	return agentproto.TaskName(ref.Number, s.computerName(ref.Device))
}

// issueAnswered reports whether a task's home said no, in place of not being
// reached.
func issueAnswered(err error) bool {
	if errors.Is(err, ErrPeerOffline) || kongproto.OutcomeUnknown(err) {
		return false
	}
	if errors.Is(err, issues.ErrNoIssue) || errors.Is(err, issues.ErrDeleted) || errors.Is(err, issues.ErrRefused) {
		return true
	}
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code != kongproto.ErrCodeClientUnavailable
}

// allComputers are the user's devices with this one first.
func (s *Service) allComputers() []SessionComputer {
	self := SessionComputer{HostID: s.thisComputer(), Name: s.thisComputerName(), Online: true}
	return append([]SessionComputer{self}, s.otherComputers()...)
}

// searchIssues asks devices, all of them when none is named, for the tasks that
// fit. The last changed come first. silent names the devices that did not
// answer.
func (s *Service) searchIssues(ctx context.Context, devices []string, in agentproto.IssueSearchInput) (found []agentproto.IssueFound, silent []string) {
	ctx, cancel := context.WithTimeout(ctx, issueAskWait)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range s.allComputers() {
		if len(devices) > 0 && !slices.Contains(devices, c.HostID) {
			continue
		}
		wg.Go(func() {
			var out agentproto.IssueSearchOutput
			err := ErrPeerOffline
			if c.HostID == s.thisComputer() {
				if s.issues.mod != nil {
					out.Found, err = s.issues.mod.Search(in)
				}
			} else if c.Online {
				err = s.callAgentAPI(ctx, c.HostID, "agent.issue.search", in, &out)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				silent = append(silent, c.name())
				return
			}
			found = append(found, out.Found...)
		})
	}
	wg.Wait()
	slices.SortFunc(found, func(a, b agentproto.IssueFound) int {
		return cmp.Or(cmp.Compare(b.UpdatedAtMs, a.UpdatedAtMs), strings.Compare(a.ID, b.ID))
	})
	slices.Sort(silent)
	if in.Limit > 0 && len(found) > in.Limit {
		found = found[:in.Limit]
	}
	return found, silent
}

// readIssue reads a task from its home, wherever it moved.
func (s *Service) readIssue(ctx context.Context, ref agentproto.IssueRef, before int64) (agentproto.Issue, error) {
	return s.atIssueHome(ref, func(home string) (agentproto.Issue, error) {
		if home == s.thisComputer() {
			if s.issues.mod == nil {
				return agentproto.Issue{}, ErrPeerOffline
			}
			is, err := s.issues.mod.Issue(ref.ID)
			return is.Page(before, agentproto.MaxIssuePage), err
		}
		var out agentproto.IssueOutput
		ctx, cancel := context.WithTimeout(ctx, issueAskWait)
		defer cancel()
		err := s.callAgentAPI(ctx, home, "agent.issue.get", agentproto.IssueGetInput{ID: ref.ID, Before: before}, &out)
		return out.Issue, err
	})
}

// atIssueHome does something with a task at its home. A device it moved away
// from answers with the new one, and the call goes on there.
func (s *Service) atIssueHome(ref agentproto.IssueRef, do func(home string) (agentproto.Issue, error)) (is agentproto.Issue, err error) {
	home := cmp.Or(ref.Device, s.thisComputer())
	for range 3 {
		is, err = do(home)
		if err != nil || is.MovedTo == "" || is.MovedTo == home {
			return is, err
		}
		home = is.MovedTo
	}
	return is, err
}
