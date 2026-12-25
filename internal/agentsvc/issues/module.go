//go:build !ios && !android

package issues

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// openIssues is how many issues stay in memory with all their records worked
// out; the others are read again when they are needed.
const openIssues = 64

// Options sets up a Module.
type Options struct {
	DB *kongdb.DB
	// Dir is where the attachments are kept, a folder for each issue.
	Dir string
	// Device returns the ID of this device.
	Device func() string
	Now    func() time.Time
	// OnChanged hears every issue that changed, with its new summary; one
	// that is gone for good comes with only its ID and DeletedAtMs. It is
	// called with the module's lock held, so it must not block or call back.
	OnChanged func(agentproto.IssueSummary)
}

// Module keeps the issues whose home is this device. It is their only writer.
type Module struct {
	db        *kongdb.DB
	dir       string
	device    func() string
	now       func() time.Time
	onChanged func(agentproto.IssueSummary)

	mu sync.Mutex
	// known are the summaries of every issue here, the pointers of moved ones
	// included.
	known map[string]agentproto.IssueSummary
	// open are the issues worked out lately, the latest last.
	open []*State
}

// New reads the summaries of the issues here and removes for good the ones
// deleted too long ago to be restored.
func New(opts Options) (*Module, error) {
	m := &Module{
		db: opts.DB, dir: opts.Dir, device: opts.Device, now: opts.Now, onChanged: opts.OnChanged,
		known: map[string]agentproto.IssueSummary{},
	}
	if m.db == nil {
		return nil, errors.New("tasks need the database")
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.device == nil {
		m.device = func() string { return "" }
	}
	rows, err := m.db.ListIssues()
	if err != nil {
		return nil, fmt.Errorf("read the tasks: %w", err)
	}
	for _, row := range rows {
		var sum agentproto.IssueSummary
		if err := json.Unmarshal([]byte(row.SummaryJSON), &sum); err != nil {
			// The records are the truth; the summary only saves reading them.
			s, err := Load(m.db, row.ID)
			if err != nil {
				return nil, err
			}
			sum = s.Summary()
		}
		m.known[row.ID] = sum
	}
	m.RemoveExpired()
	return m, nil
}

// Create makes an issue. More records, such as links, can come with it; they
// are stored with it or not at all. change is the ID the sender gave this; when
// it was made before, the issue made then is returned.
func (m *Module) Create(change string, by agentproto.IssueAuthor, open agentproto.IssueOpen, more ...agentproto.IssueRecord) (agentproto.Issue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, err := m.madeBefore(change); s != nil || err != nil {
		return m.show(s), err
	}
	number, err := m.db.NextIssueNumber()
	if err != nil {
		return agentproto.Issue{}, err
	}
	open.Number = number
	id, err := newID()
	if err != nil {
		return agentproto.Issue{}, err
	}
	batch := append([]agentproto.IssueRecord{{Kind: agentproto.IssueRecordOpen, Open: &open}}, more...)
	return m.commit(NewState(id), change, by, batch)
}

// Change adds records to an issue, all of them or none. A change made before
// is not made again.
func (m *Module) Change(id, change string, by agentproto.IssueAuthor, records ...agentproto.IssueRecord) (agentproto.Issue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(id)
	if err != nil {
		return agentproto.Issue{}, err
	}
	if s.Has(change) {
		return m.show(s), nil
	}
	if m.away(s.MovedTo()) {
		return m.show(s), ErrMoved
	}
	return m.commit(s, change, by, records)
}

// commit stores a batch as one change, with notes for other devices. m.mu is
// held.
func (m *Module) commit(s *State, change string, by agentproto.IssueAuthor, records []agentproto.IssueRecord, notes ...kongdb.PeerNoteRow) (agentproto.Issue, error) {
	at := max(m.now().UnixMilli(), s.updateMs)
	batch := slices.Clone(records)
	for i := range batch {
		batch[i].AtMs, batch[i].By, batch[i].Change = at, by, change
		m.nameDevice(&batch[i])
	}
	next, _, err := Commit(m.db, m.device(), s, batch, notes...)
	if err != nil {
		return agentproto.Issue{}, err
	}
	m.keep(next)
	m.changed(next.Summary())
	return m.show(next), nil
}

// nameDevice puts this device's ID where a sender on it left the device out.
func (m *Module) nameDevice(rec *agentproto.IssueRecord) {
	fill := func(device *string) {
		if *device == "" {
			*device = m.device()
		}
	}
	project := func(p *agentproto.IssueProject) *agentproto.IssueProject {
		if p == nil || p.ID == "" {
			return p
		}
		cp := *p
		fill(&cp.Device)
		return &cp
	}
	if rec.By.IsAgent() {
		fill(&rec.By.Device)
	}
	switch {
	case rec.Open != nil:
		cp := *rec.Open
		cp.Project = project(cp.Project)
		rec.Open = &cp
	case rec.Edit != nil:
		cp := *rec.Edit
		cp.Project = project(cp.Project)
		rec.Edit = &cp
	case rec.Link != nil:
		cp := *rec.Link
		cp.Resource = *m.nameResource(&cp.Resource)
		rec.Link = &cp
	case rec.Unlink != nil:
		cp := *rec.Unlink
		cp.Resource = m.nameResource(cp.Resource)
		rec.Unlink = &cp
	case rec.Seen != nil:
		cp := *rec.Seen
		cp.Resource = m.nameResource(cp.Resource)
		rec.Seen = &cp
	case rec.Check != nil:
		cp := *rec.Check
		fill(&cp.Device)
		rec.Check = &cp
	}
}

// nameResource puts this device's ID in a resource that is on a device and
// does not say on which.
func (m *Module) nameResource(r *agentproto.Resource) *agentproto.Resource {
	if r == nil || r.Device != "" || !onDevice[r.Kind] && (!inRepo[r.Kind] || r.Repo != "") {
		return r
	}
	cp := *r
	cp.Device = m.device()
	return &cp
}

// Issue returns a whole issue. For one that moved away it is the pointer:
// MovedTo names its new home.
func (m *Module) Issue(id string) (agentproto.Issue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(id)
	if err != nil {
		return agentproto.Issue{}, err
	}
	return m.show(s), nil
}

// Issues returns the summaries of every issue here, the last changed first,
// the deleted ones and the pointers of moved ones included.
func (m *Module) Issues() []agentproto.IssueSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]agentproto.IssueSummary, 0, len(m.known))
	for _, sum := range m.known {
		out = append(out, m.home(sum))
	}
	slices.SortFunc(out, func(a, b agentproto.IssueSummary) int {
		if a.UpdatedAtMs != b.UpdatedAtMs {
			return int(min(1, max(-1, b.UpdatedAtMs-a.UpdatedAtMs)))
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// byID returns the summaries by ID, so a page stays where it is while issues
// change.
func (m *Module) byID() []agentproto.IssueSummary {
	out := m.Issues()
	slices.SortFunc(out, func(a, b agentproto.IssueSummary) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Search finds the issues here that fit what is asked, the last changed first.
// Deleted and moved ones are left out.
func (m *Module) Search(in agentproto.IssueSearchInput) ([]agentproto.IssueFound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	words := strings.Fields(strings.ToLower(in.Text))
	fits, err := m.withWords(words)
	if err != nil {
		return nil, err
	}
	var out []agentproto.IssueFound
	for id, sum := range m.known {
		if sum.DeletedAtMs != 0 || m.away(sum.MovedTo) || fits != nil && !fits[id] || !m.fits(sum, in) {
			continue
		}
		found := agentproto.IssueFound{IssueSummary: m.home(sum)}
		if len(words) > 0 {
			s, err := m.load(id)
			if err != nil {
				return nil, err
			}
			text, ok := s.find(words)
			if !ok {
				continue
			}
			found.Text = text
		}
		out = append(out, found)
	}
	slices.SortFunc(out, func(a, b agentproto.IssueFound) int {
		return cmp.Or(cmp.Compare(b.UpdatedAtMs, a.UpdatedAtMs), strings.Compare(a.ID, b.ID))
	})
	if in.Limit > 0 && len(out) > in.Limit {
		out = out[:in.Limit]
	}
	return out, nil
}

// withWords narrows the issues down to those that can hold every word, or
// returns nil when there is no word. m.mu is held.
func (m *Module) withWords(words []string) (map[string]bool, error) {
	var fits map[string]bool
	for _, w := range words {
		ids, err := m.db.IssuesWithText(w)
		if err != nil {
			return nil, err
		}
		has := map[string]bool{}
		for _, id := range ids {
			has[id] = true
		}
		for id, sum := range m.known {
			if strings.Contains(numberText(sum.Number), w) {
				has[id] = true
			}
		}
		if fits == nil {
			fits = has
			continue
		}
		maps.DeleteFunc(fits, func(id string, _ bool) bool { return !has[id] })
	}
	return fits, nil
}

func (m *Module) fits(sum agentproto.IssueSummary, in agentproto.IssueSearchInput) bool {
	switch {
	case in.OpenOnly && sum.State != agentproto.IssueOpenState,
		in.ClosedSinceMs != 0 && sum.State != agentproto.IssueOpenState && sum.ClosedAtMs < in.ClosedSinceMs,
		in.Repo != "" && (sum.Project == nil || sum.Project.Repo != in.Repo):
		return false
	}
	if in.Number != 0 && sum.Number != in.Number {
		return false
	}
	if in.Resource != nil && !slices.ContainsFunc(sum.Links, func(l agentproto.ResourceLink) bool { return l.Key() == in.Resource.Key() }) {
		return false
	}
	return in.Address == "" || slices.ContainsFunc(sum.Links, func(l agentproto.ResourceLink) bool {
		return l.Device == "" && l.ID == in.Address
	})
}

func numberText(n int64) string { return fmt.Sprintf("t-%d", n) }

// find reports whether the issue holds every word, and the line that holds
// most of those the title and the number do not.
func (s *State) find(words []string) (string, bool) {
	head := numberText(s.number) + " " + strings.ToLower(s.title)
	var missing []string
	for _, w := range words {
		if !strings.Contains(head, w) {
			missing = append(missing, w)
		}
	}
	if len(missing) == 0 {
		return "", true
	}
	texts := []string{s.description}
	for _, c := range s.comments {
		texts = append(texts, c.Text)
	}
	seen := map[string]bool{}
	best, most := "", 0
	for _, text := range texts {
		for line := range strings.Lines(text) {
			lower, n := strings.ToLower(line), 0
			for _, w := range missing {
				if strings.Contains(lower, w) {
					seen[w] = true
					n++
				}
			}
			if n > most {
				best, most = strings.TrimSpace(line), n
			}
		}
	}
	return agentproto.ShortText(best, 200), len(seen) == len(missing)
}

// LinksTo returns the open links the issues here have to a resource.
func (m *Module) LinksTo(r agentproto.Resource) []IssueLink {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows, err := m.db.IssueLinksTo(r.Kind, r.ID)
	if err != nil {
		return nil
	}
	var out []IssueLink
	for _, row := range rows {
		sum, ok := m.known[row.IssueID]
		if !ok || sum.DeletedAtMs != 0 || m.away(sum.MovedTo) {
			continue
		}
		for _, l := range sum.Links {
			if l.LinkID == row.LinkID && l.Key() == r.Key() {
				out = append(out, IssueLink{Issue: m.home(sum), Link: l})
			}
		}
	}
	return out
}

// IssueLink is a link with the issue it belongs to.
type IssueLink struct {
	Issue agentproto.IssueSummary
	Link  agentproto.ResourceLink
}

// RemoveExpired removes for good what was deleted too long ago to be restored,
// with its attachments.
func (m *Module) RemoveExpired() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, sum := range m.known {
		if sum.DeletedAtMs == 0 || time.Duration(m.now().UnixMilli()-sum.DeletedAtMs)*time.Millisecond <= restoreFor {
			continue
		}
		if err := m.db.RemoveIssue(id); err != nil {
			continue
		}
		if m.dir != "" {
			_ = os.RemoveAll(filepath.Join(m.dir, id))
		}
		delete(m.known, id)
		m.open = slices.DeleteFunc(m.open, func(s *State) bool { return s.id == id })
		if m.onChanged != nil {
			m.onChanged(m.home(agentproto.IssueSummary{ID: id, DeletedAtMs: sum.DeletedAtMs}))
		}
	}
}

// away reports whether movedTo is another device than this one.
func (m *Module) away(movedTo string) bool { return movedTo != "" && movedTo != m.device() }

// home fills in what the records do not say: which device this is.
func (m *Module) home(sum agentproto.IssueSummary) agentproto.IssueSummary {
	sum.Home = m.device()
	if !m.away(sum.MovedTo) {
		sum.MovedTo = ""
	}
	return sum
}

func (m *Module) show(s *State) agentproto.Issue {
	if s == nil {
		return agentproto.Issue{}
	}
	out := s.View()
	out.IssueSummary = m.home(out.IssueSummary)
	return out
}

func (m *Module) changed(sum agentproto.IssueSummary) {
	m.known[sum.ID] = sum
	if m.onChanged != nil {
		m.onChanged(m.home(sum))
	}
}

// madeBefore returns the issue a change is already part of. m.mu is held.
func (m *Module) madeBefore(change string) (*State, error) {
	id, found, err := m.db.IssueOfChange(change)
	if err != nil || !found {
		return nil, err
	}
	return m.load(id)
}

// load returns an issue worked out from its records. m.mu is held.
func (m *Module) load(id string) (*State, error) {
	if i := slices.IndexFunc(m.open, func(s *State) bool { return s.id == id }); i >= 0 {
		s := m.open[i]
		m.open = append(slices.Delete(m.open, i, i+1), s)
		return s, nil
	}
	if _, ok := m.known[id]; !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoIssue, id)
	}
	s, err := Load(m.db, id)
	if err != nil {
		return nil, err
	}
	m.keep(s)
	return s, nil
}

func (m *Module) keep(s *State) {
	m.open = append(slices.DeleteFunc(m.open, func(o *State) bool { return o.id == s.id }), s)
	if len(m.open) > openIssues {
		m.open = slices.Delete(m.open, 0, 1)
	}
}

func newID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "issue_" + hex.EncodeToString(b), nil
}
