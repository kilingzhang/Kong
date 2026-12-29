//go:build !ios && !android

package flow

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// openFlows is how many runs stay in memory with all their records worked
// out; the others are read again when they are needed.
const openFlows = 64

// Options sets up a Module.
type Options struct {
	DB *kongdb.DB
	// Device returns the ID of this device.
	Device func() string
	Now    func() time.Time
	// OnChanged hears every run that changed, with its new summary and the
	// records that changed it. It is called with the module's lock held, so
	// it must not block or call back.
	OnChanged func(agentproto.FlowSummary, []agentproto.FlowRecord)
	// OnTemplates hears that the Workflows or the kinds of nodes kept here
	// changed. It is called with the module's lock held.
	OnTemplates func()
	// ProjectName returns what a project of this device is called now, or
	// nothing. It is called with the module's lock held.
	ProjectName func(id string) string
	// Address is where calls to a run come in: the address of a path on this
	// computer's Kong server, or "" while it has none.
	Address func(path string) string
}

// Module keeps the runs whose home is this device, and the Workflows and
// kinds of nodes the user keeps here. It is their only writer.
type Module struct {
	db          *kongdb.DB
	device      func() string
	now         func() time.Time
	onChanged   func(agentproto.FlowSummary, []agentproto.FlowRecord)
	onTemplates func()
	projectName func(id string) string
	address     func(path string) string

	mu sync.Mutex
	// known are the summaries of every run here.
	known map[string]agentproto.FlowSummary
	// open are the runs worked out lately, the latest last.
	open []*State
	// templates and kinds are the newest version of each kept here.
	templates map[string]agentproto.FlowTemplate
	kinds     map[string]agentproto.FlowKind
	// declined are the changes the user did not want in a Workflow, by
	// declinedKey.
	declined map[string]bool
	// listens is what each run waits for to happen, nil until somebody asks.
	listens map[string][]Listen
}

// New reads the summaries of the runs and the Workflows kept here.
func New(opts Options) (*Module, error) {
	m := &Module{
		db: opts.DB, device: opts.Device, now: opts.Now, onChanged: opts.OnChanged, onTemplates: opts.OnTemplates, projectName: opts.ProjectName,
		known: map[string]agentproto.FlowSummary{}, templates: map[string]agentproto.FlowTemplate{}, kinds: map[string]agentproto.FlowKind{},
		declined: map[string]bool{}, address: opts.Address,
	}
	if m.db == nil {
		return nil, errors.New("workflows need the database")
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.device == nil {
		m.device = func() string { return "" }
	}
	rows, err := m.db.ListFlows()
	if err != nil {
		return nil, fmt.Errorf("read the workflow runs: %w", err)
	}
	for _, row := range rows {
		var sum agentproto.FlowSummary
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
	tpls, err := m.db.ListFlowTemplates()
	if err != nil {
		return nil, fmt.Errorf("read the workflows: %w", err)
	}
	for _, row := range tpls {
		var tpl agentproto.FlowTemplate
		if err := json.Unmarshal([]byte(row.BodyJSON), &tpl); err != nil {
			return nil, fmt.Errorf("workflow %s: %w", row.ID, err)
		}
		tpl.DeletedAtMs = row.DeletedAtMs
		m.templates[row.ID] = tpl
	}
	kinds, err := m.db.ListFlowKinds()
	if err != nil {
		return nil, fmt.Errorf("read the kinds of nodes: %w", err)
	}
	for _, row := range kinds {
		var k agentproto.FlowKind
		if err := json.Unmarshal([]byte(row.BodyJSON), &k); err != nil {
			return nil, fmt.Errorf("kind of node %s: %w", row.ID, err)
		}
		k.DeletedAtMs = row.DeletedAtMs
		m.kinds[row.ID] = k
	}
	nos, err := m.db.ListFlowDeclined()
	if err != nil {
		return nil, fmt.Errorf("read what was declined: %w", err)
	}
	for _, row := range nos {
		m.declined[declinedKey(row.TemplateID, row.ProjectID, row.Habit)] = true
	}
	return m, nil
}

// Start makes a run and enters its Start node. change is the ID the sender
// gave this; when the run was made before, that one is returned.
func (m *Module) Start(change string, by agentproto.IssueAuthor, said *agentproto.IssueQuote, start agentproto.FlowStart) (agentproto.Flow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, found, err := m.db.FlowOfChange(change); err != nil {
		return agentproto.Flow{}, err
	} else if found {
		s, err := m.load(id)
		if err != nil {
			return agentproto.Flow{}, err
		}
		return m.show(s), nil
	}
	if strings.TrimSpace(start.Name) == "" {
		return agentproto.Flow{}, refuse("a run has a name")
	}
	if marks := start.Drawing.Marks(); len(marks) > 0 {
		return agentproto.Flow{}, refuse("the Workflow does not add up: %s", start.Drawing.MarkWords(marks[0]))
	}
	id, err := newID("flow_")
	if err != nil {
		return agentproto.Flow{}, err
	}
	// What is kept here is written without this device's name.
	if start.TemplateHome == m.device() {
		start.TemplateHome = ""
	}
	if o := &start.Owner; o.Device == m.device() && (o.Kind == agentproto.FlowOwnerChat || o.Kind == agentproto.FlowOwnerBot) {
		o.Device = ""
	}
	first := start.Drawing.Graph().Start()
	batch := []agentproto.FlowRecord{
		{Kind: agentproto.FlowRecordStart, Start: &start, Said: said},
		{Kind: agentproto.FlowRecordEnter, Enter: &agentproto.FlowEnter{Visit: "v1", Node: first, Round: 1}},
	}
	s, _, err := m.commit(NewState(id), change, by, batch)
	if err != nil {
		return agentproto.Flow{}, err
	}
	return m.show(s), nil
}

// Begun returns the run a start with this change already made, so that the
// sender of a start that comes twice prepares nothing a second time.
func (m *Module) Begun(change string) (agentproto.Flow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, found, err := m.db.FlowOfChange(change)
	if err != nil || !found {
		return agentproto.Flow{}, false, err
	}
	s, err := m.load(id)
	if err != nil {
		return agentproto.Flow{}, false, err
	}
	return m.show(s), true, nil
}

// Do changes a run: make gets the run as it is and gives the records to add,
// all of them or none. A change made before is not made again. Records that
// come without an author get by.
func (m *Module) Do(id, change string, by agentproto.IssueAuthor, make func(*State) ([]agentproto.FlowRecord, error)) (agentproto.Flow, []agentproto.FlowRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(id)
	if err != nil {
		return agentproto.Flow{}, nil, err
	}
	if s.Has(change) {
		return m.show(s), nil, nil
	}
	records, err := make(s)
	if err != nil {
		return m.show(s), nil, err
	}
	if len(records) == 0 {
		return m.show(s), nil, nil
	}
	next, numbered, err := m.commit(s, change, by, records)
	if err != nil {
		return m.show(s), nil, err
	}
	return m.show(next), numbered, nil
}

// commit stores a batch as one change. m.mu is held.
func (m *Module) commit(s *State, change string, by agentproto.IssueAuthor, records []agentproto.FlowRecord) (*State, []agentproto.FlowRecord, error) {
	at := max(m.now().UnixMilli(), s.updatedMs)
	batch := slices.Clone(records)
	for i := range batch {
		batch[i].AtMs, batch[i].Change = at, change
		if batch[i].By.Kind == "" {
			batch[i].By = by
		}
		if batch[i].By.IsAgent() && batch[i].By.Device == "" {
			batch[i].By.Device = m.device()
		}
	}
	next, numbered, err := Commit(m.db, s, batch)
	if err != nil {
		return s, nil, err
	}
	m.keep(next)
	sum := m.home(next.Summary())
	m.known[sum.ID] = sum
	m.noteListens(next)
	if m.onChanged != nil {
		m.onChanged(sum, numbered)
	}
	return next, numbered, nil
}

// Flow returns a whole run.
func (m *Module) Flow(id string) (agentproto.Flow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(id)
	if err != nil {
		return agentproto.Flow{}, err
	}
	return m.show(s), nil
}

// State returns a copy of a run as the rules see it.
func (m *Module) State(id string) (*State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(id)
	if err != nil {
		return nil, err
	}
	return s.Clone(), nil
}

// Records returns a run's records after a sequence.
func (m *Module) Records(id string, after int64) ([]agentproto.FlowRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.known[id]; !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoFlow, id)
	}
	return LoadRecords(m.db, id, after)
}

// Flows returns the summaries of every run here, the last changed first.
func (m *Module) Flows() []agentproto.FlowSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]agentproto.FlowSummary, 0, len(m.known))
	for _, sum := range m.known {
		out = append(out, sum)
	}
	slices.SortFunc(out, func(a, b agentproto.FlowSummary) int {
		return cmp.Or(cmp.Compare(b.UpdatedAtMs, a.UpdatedAtMs), strings.Compare(a.ID, b.ID))
	})
	return out
}

// Unfinished are the runs here that are not over.
func (m *Module) Unfinished() []agentproto.FlowSummary {
	return slices.DeleteFunc(m.Flows(), func(s agentproto.FlowSummary) bool { return s.State == agentproto.FlowOver })
}

// OfOwner returns the runs of an owner, the last changed first. A task has
// one that is not over at a time, whether it belongs to the task or to a chat
// that works on it; the earlier ones are its history.
func (m *Module) OfOwner(kind, device, id string) []agentproto.FlowSummary {
	return slices.DeleteFunc(m.Flows(), func(s agentproto.FlowSummary) bool {
		o := s.Owner
		if ref, ok := o.ForTask(); ok && kind == agentproto.FlowOwnerTask {
			o = agentproto.FlowOwner{Kind: kind, Device: ref.Device, ID: ref.ID}
		}
		return o.Kind != kind || o.ID != id || cmp.Or(o.Device, m.device()) != cmp.Or(device, m.device())
	})
}

// Remove removes a run that is over for good.
func (m *Module) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sum, ok := m.known[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoFlow, id)
	}
	if sum.State != agentproto.FlowOver {
		return refuse("only a run that is over can be removed; end it first")
	}
	if err := m.db.RemoveFlow(id); err != nil {
		return err
	}
	delete(m.known, id)
	delete(m.listens, id)
	m.open = slices.DeleteFunc(m.open, func(s *State) bool { return s.id == id })
	if m.onChanged != nil {
		m.onChanged(agentproto.FlowSummary{ID: id, Home: m.device(), Owner: sum.Owner, State: agentproto.FlowOver, EndedAtMs: -1}, nil)
	}
	return nil
}

func (m *Module) home(sum agentproto.FlowSummary) agentproto.FlowSummary {
	sum.Home = m.device()
	return sum
}

// kept is a Workflow as it is handed out: with the device it is kept on,
// and its project under the name the project has now.
func (m *Module) kept(tpl agentproto.FlowTemplate) agentproto.FlowTemplate {
	tpl.Home = m.device()
	if tpl.Project != nil && tpl.Project.Device == "" && m.projectName != nil {
		if name := m.projectName(tpl.Project.ID); name != "" {
			p := *tpl.Project
			p.Name = name
			tpl.Project = &p
		}
	}
	return tpl
}

// hook is the address of a run for calls from outside, where a node of it
// listens for one.
func (m *Module) hook(s *State) *agentproto.BotWebhook {
	if s.start.Hook == "" || s.phase == agentproto.FlowOver || !s.drawing.Calls() {
		return nil
	}
	h := &agentproto.BotWebhook{Path: HookPath + s.id, Key: s.start.Hook}
	if m.address != nil {
		h.URL = m.address(h.Path)
	}
	return h
}

// HookPath begins the path of a run's address on the Kong server.
const HookPath = "/api/hooks/"

// show is a run as it is shown. m.mu is held.
func (m *Module) show(s *State) agentproto.Flow {
	out := s.View()
	out.FlowSummary = m.home(out.FlowSummary)
	out.Hook = m.hook(s)
	if g, err := m.goalOf(s); err == nil && len(out.Fits) > 0 {
		// A difference the Workflow has too by now says so.
		for i, f := range out.Fits {
			if g.there {
				ops, err := Carry(s.start.Drawing, s.drawing, g.tpl.Drawing, f.Node)
				out.Fits[i].Kept = err == nil && len(ops) == 0
			}
		}
		m.often(s, g, out.Fits)
	}
	return out
}

// Take puts what a run did to one node into the Workflow the run began as,
// as that Workflow's next version: from now on, and not for this run alone
// (docs/specs/workflows.md 4.5). A Workflow that comes with Kong is not
// changed: the change goes into the own version the run's project has of it,
// which is made for it. A run of one of Kong's without a project is kept as
// a Workflow instead.
func (m *Module) Take(flowID, node string) (agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(flowID)
	if err != nil {
		return agentproto.FlowTemplate{}, err
	}
	g, err := m.goalOf(s)
	if err != nil {
		return agentproto.FlowTemplate{}, err
	}
	tpl := g.tpl
	i := slices.IndexFunc(s.fits, func(f agentproto.FlowFit) bool { return f.Node == node })
	if i < 0 {
		return tpl, refuse("the run did not change a node %q", node)
	}
	ops, err := Carry(s.start.Drawing, s.drawing, tpl.Drawing, node)
	if err != nil {
		return tpl, err
	}
	if len(ops) == 0 {
		return tpl, refuse("the Workflow has that already")
	}
	if !g.there {
		// One of Kong's is not changed: the run's project gets its own
		// version of it, as Kong has it, and the change is that version's next.
		tpl.Project, tpl.Base = g.in, tpl.ID
		if tpl, err = m.saveTemplate(tpl, agentproto.FlowChangedForProject, nil, false); err != nil {
			return tpl, err
		}
	}
	if tpl.Drawing, err = Edit(tpl.Drawing, ops); err != nil {
		return tpl, err
	}
	return m.saveTemplate(tpl, FitChanged(s.fits[i]), nil, false)
}

// load returns a run worked out from its records. m.mu is held.
func (m *Module) load(id string) (*State, error) {
	if i := slices.IndexFunc(m.open, func(s *State) bool { return s.id == id }); i >= 0 {
		s := m.open[i]
		m.open = append(slices.Delete(m.open, i, i+1), s)
		return s, nil
	}
	if _, ok := m.known[id]; !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoFlow, id)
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
	if len(m.open) > openFlows {
		m.open = slices.Delete(m.open, 0, 1)
	}
}

func newID(prefix string) (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b), nil
}

// Templates returns the Workflows the user keeps here and those that come
// with Kong: the user's own first, the last changed first.
func (m *Module) Templates() []agentproto.FlowTemplate {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentproto.FlowTemplate
	for _, tpl := range m.templates {
		if tpl.DeletedAtMs == 0 {
			out = append(out, m.kept(tpl))
		}
	}
	slices.SortFunc(out, func(a, b agentproto.FlowTemplate) int {
		return cmp.Or(cmp.Compare(b.ChangedAtMs, a.ChangedAtMs), strings.Compare(a.ID, b.ID))
	})
	for _, tpl := range BuiltIn() {
		tpl.Home = m.device()
		out = append(out, tpl)
	}
	return out
}

// Template returns a Workflow, in its newest version or in the one named.
func (m *Module) Template(id string, version int) (agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.template(id, version)
}

func (m *Module) template(id string, version int) (agentproto.FlowTemplate, error) {
	for _, tpl := range BuiltIn() {
		if tpl.ID == id {
			tpl.Home = m.device()
			return tpl, nil
		}
	}
	tpl, ok := m.templates[id]
	if !ok {
		return agentproto.FlowTemplate{}, fmt.Errorf("%w: no Workflow %q", ErrNoFlow, id)
	}
	if version > 0 && version != tpl.Version {
		rows, err := m.db.FlowTemplateVersions(id)
		if err != nil {
			return agentproto.FlowTemplate{}, err
		}
		i := slices.IndexFunc(rows, func(r kongdb.FlowTemplateRow) bool { return r.Version == version })
		if i < 0 {
			return agentproto.FlowTemplate{}, fmt.Errorf("%w: Workflow %q has no version %d", ErrNoFlow, id, version)
		}
		// Into an empty one: what this version leaves out must not keep
		// the newest version's value.
		tpl = agentproto.FlowTemplate{}
		if err := json.Unmarshal([]byte(rows[i].BodyJSON), &tpl); err != nil {
			return agentproto.FlowTemplate{}, err
		}
	}
	return m.kept(tpl), nil
}

// Whole returns a Workflow with everything it needs to run on another
// computer: the scripts of the user's own nodes, and as the body of a node that
// runs another Workflow that one's nodes. One that comes with Kong is on every
// computer and stays a name.
func (m *Module) Whole(id string, version int) (agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tpl, err := m.template(id, version)
	if err != nil {
		return tpl, err
	}
	tpl.Drawing = tpl.Drawing.Clone()
	return tpl, m.whole(&tpl.Drawing, []string{tpl.ID})
}

func (m *Module) whole(d *agentproto.FlowDrawing, around []string) error {
	for i := range d.Nodes {
		n := &d.Nodes[i]
		if n.Off {
			continue
		}
		if err := m.ownNode(n); err != nil {
			return err
		}
		if n.Body != nil {
			if err := m.whole(n.Body, around); err != nil {
				return err
			}
		}
		if n.Kind != agentproto.FlowNodeFlow || n.Template == "" {
			continue
		}
		inner, err := m.template(n.Template, 0)
		switch {
		case err != nil:
			return err
		case inner.BuiltIn:
			continue
		case slices.Contains(around, inner.ID):
			return refuse("%q runs itself inside, so it cannot be taken to another computer", inner.Name)
		}
		body := inner.Drawing.Clone()
		if err := m.whole(&body, append(slices.Clone(around), inner.ID)); err != nil {
			return err
		}
		n.Body = &body
	}
	return nil
}

// TemplateVersions returns every version of a Workflow, the newest first.
func (m *Module) TemplateVersions(id string) ([]agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows, err := m.db.FlowTemplateVersions(id)
	if err != nil {
		return nil, err
	}
	out := make([]agentproto.FlowTemplate, 0, len(rows))
	for _, row := range rows {
		var tpl agentproto.FlowTemplate
		if err := json.Unmarshal([]byte(row.BodyJSON), &tpl); err != nil {
			return nil, err
		}
		out = append(out, m.kept(tpl))
	}
	return out, nil
}

// SaveTemplate keeps a Workflow: a new one when it comes without an ID or
// with the ID of one that comes with Kong, else the next version of the one
// it names. changed says what this version changed. A drawing that does not
// add up is kept too, with its marks: it can be drawn on, and not started.
func (m *Module) SaveTemplate(tpl agentproto.FlowTemplate, changed string) (agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveTemplate(tpl, changed, nil, false)
}

// PlaceTemplate keeps a Workflow as SaveTemplate does, and has one of the
// user's own count for the project it names from now on, or for every project
// where it names none.
func (m *Module) PlaceTemplate(tpl agentproto.FlowTemplate, changed string) (agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveTemplate(tpl, changed, nil, true)
}

func (m *Module) saveTemplate(tpl agentproto.FlowTemplate, changed string, by *agentproto.IssueAuthor, place bool) (agentproto.FlowTemplate, error) {
	tpl.Name = strings.Join(strings.Fields(tpl.Name), " ")
	if tpl.Name == "" {
		return tpl, refuse("a Workflow has a name")
	}
	if len(tpl.Drawing.Nodes) == 0 {
		return tpl, refuse("a Workflow has a Start at least")
	}
	old, own := m.templates[tpl.ID]
	if !own || old.DeletedAtMs != 0 {
		if err := m.placed(&tpl); err != nil {
			return tpl, err
		}
		id, err := newID("wf_")
		if err != nil {
			return tpl, err
		}
		tpl.ID, tpl.Version = id, 1
	} else {
		// It stays the version of what it is one of, and with its project
		// unless it is given another place.
		tpl.Version, tpl.Base = old.Version+1, old.Base
		if !place {
			tpl.Project = old.Project
		} else if err := m.placed(&tpl); err != nil {
			return tpl, err
		}
	}
	tpl.BuiltIn, tpl.Home, tpl.DeletedAtMs = false, "", 0
	tpl.Changed, tpl.ChangedAtMs = strings.TrimSpace(changed), m.now().UnixMilli()
	tpl.Drawing = tpl.Drawing.Clone()
	// A node of a kind that is not here stays as it was drawn: the Workflow
	// is kept with its mark, and cannot be started.
	for i := range tpl.Drawing.Nodes {
		_ = m.ownNode(&tpl.Drawing.Nodes[i])
	}
	m.tell(&tpl, by)
	if err := m.storeTemplate(tpl); err != nil {
		return tpl, err
	}
	return m.kept(tpl), nil
}

// DeleteTemplate takes a Workflow of the user's own out of the list. Its
// versions stay, and runs made from it go on.
func (m *Module) DeleteTemplate(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tpl, ok := m.templates[id]
	if !ok || tpl.DeletedAtMs != 0 {
		return fmt.Errorf("%w: no Workflow %q of your own", ErrNoFlow, id)
	}
	tpl.Version++
	tpl.Changed, tpl.ChangedAtMs, tpl.DeletedAtMs = "Deleted.", m.now().UnixMilli(), m.now().UnixMilli()
	return m.storeTemplate(tpl)
}

func (m *Module) storeTemplate(tpl agentproto.FlowTemplate) error {
	body, err := json.Marshal(tpl)
	if err != nil {
		return err
	}
	row := kongdb.FlowTemplateRow{ID: tpl.ID, Version: tpl.Version, Name: tpl.Name, BodyJSON: string(body), ChangedAtMs: tpl.ChangedAtMs, DeletedAtMs: tpl.DeletedAtMs}
	if tpl.Project != nil {
		row.ProjectDevice, row.ProjectID = tpl.Project.Device, tpl.Project.ID
	}
	if err := m.db.SaveFlowTemplate(row); err != nil {
		return fmt.Errorf("keep the Workflow: %w", err)
	}
	m.templates[tpl.ID] = tpl
	if m.onTemplates != nil {
		m.onTemplates()
	}
	return nil
}

// here names a project as the Workflows of this device do: one of this
// device has no device written to it.
func (m *Module) here(p *agentproto.IssueProject) *agentproto.IssueProject {
	if p == nil || strings.TrimSpace(p.ID) == "" {
		return nil
	}
	out := *p
	if out.Device == m.device() {
		out.Device = ""
	}
	return &out
}

// placed looks at a Workflow that is given the place where it counts. As a
// version of another it names one that is here and is no version itself, and
// there is one version of that for a project, and one for all of them, at
// most. Only one of Kong's has a version for all projects: one of the user's
// own is changed itself.
func (m *Module) placed(tpl *agentproto.FlowTemplate) error {
	if tpl.Project = m.here(tpl.Project); tpl.Base == "" {
		return nil
	}
	base, err := m.template(tpl.Base, 0)
	if err != nil || base.DeletedAtMs != 0 {
		return refuse("a version is made of a Workflow that is here, and %q is not", tpl.Base)
	}
	if base.Project != nil || base.Base != "" {
		return refuse("%q is a project's own already or a version of another; a version is made of a Workflow that counts everywhere", base.Name)
	}
	if tpl.Project == nil && !base.BuiltIn {
		return refuse("%q counts in every project already: change that one", base.Name)
	}
	switch own, ok := m.versionFor(tpl.Base, tpl.Project); {
	case !ok || own.ID == tpl.ID:
	case tpl.Project == nil:
		return refuse("there is a version of %q for every project already: change that one", base.Name)
	default:
		return refuse("the project has its own version of %q already: change that one", base.Name)
	}
	return nil
}

// versionFor is a project's own version of a Workflow, if it has one, and
// without a project the version for all of them.
func (m *Module) versionFor(base string, project *agentproto.IssueProject) (agentproto.FlowTemplate, bool) {
	var found agentproto.FlowTemplate
	p, ok := m.here(project), false
	for _, own := range m.templates {
		if own.DeletedAtMs == 0 && own.Base == base && own.Project.SameAs(p) && (!ok || own.ID < found.ID) {
			found, ok = own, true
		}
	}
	return m.kept(found), ok
}

// ForProject picks the Workflow that runs when one is asked for in a
// project: the project's own version of it, else the version for all of them,
// else the one asked for.
func (m *Module) ForProject(id string, project *agentproto.IssueProject) (agentproto.FlowTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tpl, err := m.template(id, 0)
	if err != nil || tpl.Project != nil {
		return tpl, err
	}
	if tpl.Base != "" {
		id = tpl.Base
	}
	for _, p := range []*agentproto.IssueProject{project, nil} {
		if own, ok := m.versionFor(id, p); ok {
			return own, nil
		}
	}
	return tpl, nil
}

// Kinds returns the kinds of nodes the user made, by name.
func (m *Module) Kinds() []agentproto.FlowKind {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentproto.FlowKind
	for _, k := range m.kinds {
		if k.DeletedAtMs == 0 {
			k.Home = m.device()
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(a, b agentproto.FlowKind) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return out
}

// Kind returns a kind of node the user made.
func (m *Module) Kind(id string) (agentproto.FlowKind, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.kinds[id]
	return k, ok && k.DeletedAtMs == 0
}

// SaveKind keeps a kind of node: a new one without an ID, else its next
// version.
func (m *Module) SaveKind(k agentproto.FlowKind) (agentproto.FlowKind, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k.Name = strings.Join(strings.Fields(k.Name), " ")
	if k.Name == "" {
		return k, refuse("a kind of node has a name")
	}
	if strings.TrimSpace(k.Script.Code) == "" {
		return k, refuse("a kind of node has a script")
	}
	// The app draws the mark, and a form from the fields: both are what it
	// can draw.
	if k.Mark != "" && !slices.Contains(agentproto.FlowKindMarks, k.Mark) {
		return k, refuse("the mark of a kind of node is one of %s", strings.Join(agentproto.FlowKindMarks, ", "))
	}
	seen := map[string]bool{}
	k.Fields = slices.Clone(k.Fields)
	for i := range k.Fields {
		f := &k.Fields[i]
		if f.ID == "" || seen["field "+f.ID] {
			return k, refuse("every field of a kind of node has an id of its own")
		}
		seen["field "+f.ID] = true
		if f.Label = strings.Join(strings.Fields(f.Label), " "); f.Label == "" {
			f.Label = f.ID
		}
		switch f.Kind {
		case "", agentproto.FlowFieldText, agentproto.FlowFieldLines:
		case agentproto.FlowFieldChoice:
			if len(f.Options) == 0 {
				return k, refuse("the field %q is a choice: options says what can be chosen", f.ID)
			}
			if f.Default != "" && !slices.Contains(f.Options, f.Default) {
				return k, refuse("what the field %q holds at first is one of its options", f.ID)
			}
		case agentproto.FlowFieldSwitch:
			if f.Default != "" && f.Default != agentproto.FlowFieldOn {
				return k, refuse("the switch %q holds %q at first when it is on, and nothing when it is off", f.ID, agentproto.FlowFieldOn)
			}
		default:
			return k, refuse("the field %q is of the kind text, lines, choice, or switch", f.ID)
		}
	}
	for _, e := range k.Exits {
		if e.ID == "" || seen["exit "+e.ID] {
			return k, refuse("every exit of a kind of node has an id of its own")
		}
		seen["exit "+e.ID] = true
	}
	old, own := m.kinds[k.ID]
	if !own {
		id, err := newID("kind_")
		if err != nil {
			return k, err
		}
		k.ID, k.Version = id, 1
	} else {
		k.Version = old.Version + 1
	}
	k.Home, k.DeletedAtMs, k.ChangedAtMs = "", 0, m.now().UnixMilli()
	if err := m.storeKind(k); err != nil {
		return k, err
	}
	k.Home = m.device()
	return k, nil
}

// Own gives every node of a kind of the user's own what that kind has now:
// its script with what it may use, its exits, and its fields with what they
// hold when the node says nothing. A run and a Workflow keep that copy, so
// changing or deleting the kind later changes nothing in them. A node whose
// kind this computer does not have keeps the script it carries and is of no
// kind from then on; one that carries none is refused.
func (m *Module) Own(d *agentproto.FlowDrawing) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.own(d)
}

// OwnOps does the same for the nodes a change puts in.
func (m *Module) OwnOps(ops []agentproto.FlowOp) ([]agentproto.FlowOp, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(ops)
	for i := range out {
		if out[i].Node == nil {
			continue
		}
		n := out[i].Node.Clone()
		if err := m.ownNode(&n); err != nil {
			return nil, err
		}
		out[i].Node = &n
	}
	return out, nil
}

func (m *Module) own(d *agentproto.FlowDrawing) error {
	for i := range d.Nodes {
		if err := m.ownNode(&d.Nodes[i]); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) ownNode(n *agentproto.FlowNode) error {
	if n.Body != nil {
		if err := m.own(n.Body); err != nil {
			return err
		}
	}
	if n.Own == "" {
		return nil
	}
	k, ok := m.kinds[n.Own]
	if !ok || k.DeletedAtMs != 0 {
		if n.Script == nil || strings.TrimSpace(n.Script.Code) == "" {
			return refuse("%q is a node of a kind of the user's own that this computer does not have", n.Name)
		}
		n.Own = ""
		return nil
	}
	sc := k.Script
	sc.Grants.Commands, sc.Grants.Addresses, sc.Grants.Sessions = slices.Clone(sc.Grants.Commands), slices.Clone(sc.Grants.Addresses), slices.Clone(sc.Grants.Sessions)
	n.Kind, n.Script = agentproto.FlowNodeScript, &sc
	for _, e := range k.Exits {
		if e.ID != "" && !slices.ContainsFunc(n.Exits, func(o agentproto.FlowExit) bool { return o.ID == e.ID }) {
			n.Exits = append(n.Exits, e)
		}
	}
	for _, f := range k.Fields {
		if _, set := n.Fields[f.ID]; !set && f.ID != "" {
			if n.Fields == nil {
				n.Fields = map[string]string{}
			}
			n.Fields[f.ID] = f.Default
		}
	}
	return nil
}

// DeleteKind takes a kind of node out of the menu. Nodes made from it keep
// working: a run has its own copy of the script.
func (m *Module) DeleteKind(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.kinds[id]
	if !ok || k.DeletedAtMs != 0 {
		return fmt.Errorf("%w: no kind of node %q", ErrNoFlow, id)
	}
	k.Version++
	k.ChangedAtMs, k.DeletedAtMs = m.now().UnixMilli(), m.now().UnixMilli()
	return m.storeKind(k)
}

func (m *Module) storeKind(k agentproto.FlowKind) error {
	body, err := json.Marshal(k)
	if err != nil {
		return err
	}
	if err := m.db.SaveFlowKind(kongdb.FlowKindRow{ID: k.ID, Version: k.Version, Name: k.Name, BodyJSON: string(body), ChangedAtMs: k.ChangedAtMs, DeletedAtMs: k.DeletedAtMs}); err != nil {
		return fmt.Errorf("keep the kind of node: %w", err)
	}
	m.kinds[k.ID] = k
	if m.onTemplates != nil {
		m.onTemplates()
	}
	return nil
}
