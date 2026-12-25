//go:build !ios && !android

package agentsvc

import (
	"context"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/codehost"
)

// Requests and issues on GitHub and GitLab change without Kong. The home of a
// task looks after those it links (docs/specs/tasks.md 6.3), and only reads.

const (
	// linksLookEvery is how often Kong checks which links are due.
	linksLookEvery = time.Minute
	// openLinkAge is how old the state of an open request gets, and shownLinkAge
	// that of one whose task is being looked at.
	openLinkAge  = 10 * time.Minute
	shownLinkAge = time.Minute
)

// hostLinks remembers when each address was read last.
type hostLinks struct {
	reading sync.Mutex // held while hosts are asked, one address after the other

	mu   sync.Mutex
	read map[string]time.Time
}

// due reports whether an address was not read for age, and counts it as read.
func (h *hostLinks) due(address string, now time.Time, age time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if at, ok := h.read[address]; ok && now.Sub(at) < age {
		return false
	}
	if h.read == nil {
		h.read = map[string]time.Time{}
	}
	h.read[address] = now
	return true
}

func (h *hostLinks) forget(address string) {
	h.mu.Lock()
	delete(h.read, address)
	h.mu.Unlock()
}

func (s *Service) followHostLinks(ctx context.Context) {
	tick := time.NewTicker(linksLookEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.readHostLinks(ctx, "", openLinkAge)
		}
	}
}

// IssueShown has the links of a task read again that somebody looks at.
func (s *Service) IssueShown(id string) {
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		s.readHostLinks(s.serviceRunCtx(), id, shownLinkAge)
	}()
}

// branchPushed makes the requests of a branch due: their checks run again.
func (s *Service) branchPushed(branch string) {
	for _, sum := range s.issues.mod.Issues() {
		for _, l := range sum.Links {
			if l.Kind == agentproto.ResourceRequest && l.Branch == branch {
				s.issues.links.forget(l.ID)
			}
		}
	}
}

// readHostLinks reads the requests and issues that open tasks link, or all of
// one task, where the last reading is older than age. An address is read once
// however many tasks link it.
func (s *Service) readHostLinks(ctx context.Context, only string, age time.Duration) {
	s.issues.links.reading.Lock()
	defer s.issues.links.reading.Unlock()
	type linked struct {
		issue agentproto.IssueRef
		link  agentproto.ResourceLink
	}
	by, order := map[string][]linked{}, []string{}
	for _, sum := range s.issues.mod.Issues() {
		if sum.DeletedAtMs != 0 || sum.MovedTo != "" {
			continue
		}
		wanted := only != "" && sum.ID == only || only == "" && sum.State == agentproto.IssueOpenState
		for _, l := range sum.Links {
			if l.Kind != agentproto.ResourceRequest && l.Kind != agentproto.ResourceHostIssue || l.State == agentproto.SeenMerged || only == "" && l.State == agentproto.SeenClosed {
				continue
			}
			if wanted && by[l.ID] == nil {
				order = append(order, l.ID)
			}
			by[l.ID] = append(by[l.ID], linked{issue: sum.Ref(), link: l})
		}
	}
	for _, address := range order {
		ref, ok := codehost.ParseAddress(address)
		if ctx.Err() != nil || !ok || !s.issues.links.due(address, s.currentTime(), age) {
			continue
		}
		out := s.resolveOnHost(ctx, ref, false)
		if out.Note != "" {
			continue // nobody can read it now; the last known state stays
		}
		for _, l := range by[address] {
			s.linkSeen(l.issue, l.link, out.Link.ResourceSeen)
		}
	}
}

// linkSeen tells a task how something it links looks now, and closes it when the
// user asked for that.
func (s *Service) linkSeen(ref agentproto.IssueRef, link agentproto.ResourceLink, seen agentproto.ResourceSeen) {
	if seen.SameState(link.ResourceSeen) {
		return
	}
	records := []agentproto.IssueRecord{{Kind: agentproto.IssueRecordSeen, Seen: &agentproto.IssueSeen{Resource: &link.Resource, ResourceSeen: seen}}}
	if seen.State == agentproto.SeenMerged && link.CloseWhenMerged {
		records = append(records, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueCompleted, LinkID: link.LinkID}})
	}
	s.tellIssue(ref, records...)
}
