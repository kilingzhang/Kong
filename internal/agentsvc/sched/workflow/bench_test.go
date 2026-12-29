//go:build !ios && !android

package workflow

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
	"kong/internal/agentsvc/flow/script"
	"kong/internal/kongdb"
)

var you = agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}

// bench is everything around the engine in a test: Kong's sessions, the
// shell, the folder, and the world outside. Nothing in it calls a model or
// starts a real agent.
type bench struct {
	t   *testing.T
	db  *kongdb.DB
	fl  *flow.Module
	m   *Module
	now time.Time
	// die stops the engine that runs, as the end of Kong's process does.
	die context.CancelFunc
	// mode is the permission mode runs are started with.
	mode string

	mu       sync.Mutex
	sessions map[string]*agentproto.Session
	made     []NodeChat // the chats Kong started for nodes
	wakes    []wake     // turns Kong asked for that have not started
	stopped  []string   // sessions whose turn Kong stopped
	wakeErr  error
	n        int

	// commands says how a command ends; nil lets every command end well.
	commands func(command string) ShellResult
	ran      []string
	// hold makes commands wait until it is closed.
	hold chan struct{}

	gone     error    // why the run's own folder cannot be brought back
	snaps    []string // names of snapshots taken
	dropped  []string // names whose snapshots were dropped, with the branch
	restored []string // refs the folder was put back to
	owned    []OwnFolder
	copied   []string // copies made or brought up, with what they start without
	merged   []string // branches merged into the run's folder, by name
	// merges says how merging a copy's branch goes; nil has all merge.
	merges  func(branch string) (conflicts []string, err error)
	copyErr error // why no copy can be made
	// beside is what goes on in the run while Kong copies or merges a folder,
	// and making while it makes a chat.
	beside  func()
	making  func()
	changed []string // files the run changed
	open    []string // items still open
	total   int
	stands  agentproto.FlowSensed // how what a run waits for stands
	asked   []flow.Listen         // what the engine asked that of

	// agent says what the session of a node says in a turn: nil ends the
	// turn without a word to Kong.
	agent func(node string, round int, brief string) *agentproto.FlowSay
	// briefs are what each turn was given, by node, in order.
	briefs map[string][]string
	// touched are the files a turn of a node changed.
	touched func(node string) []string
	// spends is what a turn uses, by its session, and turns counts them.
	spends func(session string) (agentproto.ModelUse, time.Duration)
	turns  int
	// limited says whose agent is at its usage limit, by session.
	limited func(session string) bool

	// folder is a real folder runs work in, for scripts that use files.
	folder string
	// web answers what a script fetches; fetched are the addresses asked.
	web     func(req *http.Request) (*http.Response, error)
	fetched []string
	// told is what scripts told the user, comments what they wrote on the
	// task, each with the change it came with.
	told, comments []string

	// unread is why the task of a run and its request cannot be read now.
	unread error

	// hives are the hives nodes had, in the order they were opened.
	hives []*benchHive
	// opening runs while a hive is being opened for a session.
	opening func(lead string)
	hiveErr error // why none can be opened
	// placed are the folders chats were put into, by chat.
	placed map[string]string

	// device is this computer. link joins it to another bench, which is the
	// user's other computer; nil for the only one there is.
	device string
	link   *benchLink
}

// benchHive is a hive as the engine sees it: the test says how it stands.
type benchHive struct {
	NodeHive
	Hive
	paused, brought int
	conflicts       []string
	bringErr        error
	added           []string
}

type wake struct{ session, prompt string }

func newBench(t *testing.T, before ...func(*bench)) *bench {
	t.Helper()
	db, err := kongdb.OpenStateDir(t.TempDir())
	if err != nil {
		t.Fatalf("open the database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	b := &bench{t: t, db: db, mode: agentproto.RuntimeModeWorkspaceWrite, device: "mac-1", now: time.UnixMilli(1_800_000_000_000), sessions: map[string]*agentproto.Session{}, briefs: map[string][]string{}}
	b.agent = func(string, int, string) *agentproto.FlowSay {
		return &agentproto.FlowSay{Say: agentproto.FlowSayDone, Text: "Done."}
	}
	for _, do := range before {
		do(b)
	}
	b.restart()
	return b
}

// restart opens the runs and the engine again on what is stored, as a new
// start of Kong does. Turns that ran are gone.
func (b *bench) restart() {
	b.t.Helper()
	if b.die != nil {
		// Kong's process ends: nothing of the old engine runs on.
		b.die()
		old := b.m
		deadline := time.Now().Add(5 * time.Second)
		for {
			old.mu.Lock()
			left := 0
			for _, r := range old.runs {
				left += len(r.jobs)
			}
			old.mu.Unlock()
			if left == 0 {
				break
			}
			if time.Now().After(deadline) {
				b.t.Fatalf("%d jobs of the engine that was stopped still run", left)
			}
			time.Sleep(time.Millisecond)
		}
	}
	fl, err := flow.New(flow.Options{DB: b.db, Device: func() string { return b.device }, Now: b.clock})
	if err != nil {
		b.t.Fatalf("open the runs: %v", err)
	}
	opts := Options{
		Flows: fl, Now: b.clock, Chats: b, Shell: b, Folders: b, World: b, Desk: b, Web: benchWeb{b}, Hives: benchHives{b},
		Rules: script.New(script.Options{Slice: 200 * time.Millisecond}),
	}
	if b.link != nil {
		opts.Link = b.link
	}
	m, err := New(b, opts)
	if err != nil {
		b.t.Fatalf("new engine: %v", err)
	}
	b.mu.Lock()
	b.wakes = nil
	for _, s := range b.sessions {
		s.Status = "idle"
	}
	b.mu.Unlock()
	b.fl, b.m = fl, m
	ctx, cancel := context.WithCancel(context.Background())
	b.t.Cleanup(cancel)
	b.die = cancel
	m.Start(ctx)
}

func (b *bench) clock() time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.now = b.now.Add(time.Millisecond)
	return b.now
}

// The host: only what the engine is allowed to use. Anything else panics on
// the nil interface.
var _ agentsvc.SchedulerHost = (*bench)(nil)

func (b *bench) StateDir() string { return "" }

func (b *bench) FindSession(id string) (agentproto.Session, agentproto.Project, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.sessions[id]
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return agentproto.CloneSession(*s), agentproto.Project{ID: s.ProjectID, RootPath: "/project"}, true
}

func (b *bench) FindSessionAny(id string) (agentproto.Session, agentproto.Project, bool) {
	return b.FindSession(id)
}

func (b *bench) ChildSessions(string) []agentproto.Session {
	panic("the engine lists no child sessions")
}

func (b *bench) UpdateSession(id string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.sessions[id]
	if !ok {
		return agentproto.Session{}, agentsvc.ErrSessionNotFound
	}
	fn(s)
	return agentproto.CloneSession(*s), nil
}

func (b *bench) ResolveProfile(string, agentproto.Session) (agentproto.ExecutionProfile, error) {
	panic("the engine resolves no model")
}

func (b *bench) WakeSession(_ context.Context, id, prompt string, _ *agentproto.ExecutionProfile, _ *agentproto.HandoffBundle) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wakeErr != nil {
		return b.wakeErr
	}
	if _, ok := b.sessions[id]; !ok {
		return agentsvc.ErrSessionNotFound
	}
	for _, w := range b.wakes {
		if w.session == id {
			b.t.Errorf("%s was woken again before its last wake started", id)
		}
	}
	if !agentproto.IsSystemEventPrompt(prompt) {
		b.t.Errorf("a wake is not a system event: %q", prompt)
	}
	b.wakes = append(b.wakes, wake{id, prompt})
	return nil
}

func (b *bench) InterruptSession(_ context.Context, id string) error {
	b.mu.Lock()
	b.stopped = append(b.stopped, id)
	b.wakes = slices.DeleteFunc(b.wakes, func(w wake) bool { return w.session == id })
	b.mu.Unlock()
	return nil
}

func (b *bench) CloseChildSession(context.Context, string, bool) error {
	panic("the engine closes no session")
}

func (b *bench) SessionDiffAndCommands(string) (string, []agentproto.CommandSummary, []string) {
	panic("the engine reads no diff")
}

func (b *bench) EmitSchedulerEvent(string, agentproto.SchedulerEventMeta) {}

func (b *bench) Gateway() agentsvc.MCPGateway { return nil }

func (b *bench) Worktrees() agentsvc.WorktreeManager { return nil }

// Chats.
func (b *bench) Start(_ context.Context, c NodeChat) (agentproto.Session, error) {
	if b.making != nil {
		b.making()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if c.At != "" {
		b.made = append(b.made, c)
		return b.link.start(c)
	}
	b.n++
	id := fmt.Sprintf("s%d-%s", b.n, c.Node.ID)
	if b.device != "mac-1" {
		id = b.device + "-" + id // no two computers have the same IDs
	}
	s := &agentproto.Session{ID: id, Title: c.Title, Status: "idle", ProjectID: c.ProjectID, RuntimeMode: c.Mode, WorktreePath: c.Folder}
	// A node that names no agent runs on the one this computer picks.
	pick := agentproto.NewUserSelectionProfile(cmp.Or(c.Who.Agent, agentproto.EngineCodex), c.Who.Model, c.Who.Effort, "")
	s.UserSelection = pick
	b.sessions[s.ID] = s
	b.made = append(b.made, c)
	return agentproto.CloneSession(*s), nil
}

func (b *bench) Place(_ context.Context, id, folder, _ string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.placed == nil {
		b.placed = map[string]string{}
	}
	b.placed[id] = folder
	return nil
}

// benchHives are the hives of a bench.
type benchHives struct{ b *bench }

func (h benchHives) Open(_ context.Context, n NodeHive) (string, error) {
	if h.b.opening != nil {
		h.b.opening(n.Lead.SessionID)
	}
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	if h.b.hiveErr != nil {
		return "", h.b.hiveErr
	}
	for _, old := range h.b.hives {
		if old.Lead.SessionID == n.Lead.SessionID && !old.Over {
			h.b.t.Errorf("%s leads a hive already", n.Lead.SessionID)
		}
	}
	id := fmt.Sprintf("hive%d", len(h.b.hives)+1)
	branch := "kong/" + id
	if n.Shared {
		branch = ""
	}
	h.b.hives = append(h.b.hives, &benchHive{NodeHive: n, Hive: Hive{ID: id, Branch: branch}})
	if n.Lead.Device != "" {
		// The hive wakes its lead on the other computer by itself.
		far := h.b.link.far
		far.mu.Lock()
		far.wakes = append(far.wakes, wake{n.Lead.SessionID, "the hive opened"})
		far.mu.Unlock()
		return id, nil
	}
	h.b.wakes = append(h.b.wakes, wake{n.Lead.SessionID, "the hive opened"})
	return id, nil
}

// one runs f on a hive, and says whether there is one.
func (h benchHives) one(pick func(*benchHive) bool, f func(*benchHive)) bool {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	for i := len(h.b.hives) - 1; i >= 0; i-- {
		if pick(h.b.hives[i]) {
			f(h.b.hives[i])
			return true
		}
	}
	return false
}

func byID(id string) func(*benchHive) bool {
	return func(x *benchHive) bool { return x.ID == id }
}

func (h benchHives) Hive(id string) (out Hive, ok bool) {
	ok = h.one(byID(id), func(x *benchHive) { out = x.Hive })
	return out, ok
}

func (h benchHives) Led(sessionID string) (out Hive, ok bool) {
	ok = h.one(func(x *benchHive) bool { return x.Lead.SessionID == sessionID && !x.Over }, func(x *benchHive) { out = x.Hive })
	return out, ok
}

func (h benchHives) BringIn(_ context.Context, id string) (conflicts []string, err error) {
	h.one(byID(id), func(x *benchHive) {
		if conflicts, err = x.conflicts, x.bringErr; err == nil && len(conflicts) == 0 {
			x.brought++
		}
	})
	return conflicts, err
}

func (h benchHives) Add(_ context.Context, id, title, details string) error {
	h.one(byID(id), func(x *benchHive) { x.added, x.Finished = append(x.added, title+": "+details), false })
	return nil
}

func (h benchHives) Pause(_ context.Context, id string) error {
	h.one(byID(id), func(x *benchHive) { x.paused, x.Waits = x.paused+1, "the Workflow run it works for was paused" })
	return nil
}

func (h benchHives) Resume(_ context.Context, id string) error {
	h.one(byID(id), func(x *benchHive) { x.Waits = "" })
	return nil
}

func (h benchHives) End(_ context.Context, id string) error {
	h.one(byID(id), func(x *benchHive) { x.Over, x.Busy, x.Waits = true, false, "" })
	return nil
}

// hive changes the n-th hive and tells the engine, as the hives do.
func (b *bench) hive(n int, change func(*benchHive)) {
	b.t.Helper()
	b.mu.Lock()
	if n > len(b.hives) {
		b.mu.Unlock()
		b.t.Fatalf("there are only %d hives", len(b.hives))
	}
	x := b.hives[n-1]
	change(x)
	lead := x.Lead.SessionID
	b.mu.Unlock()
	if id, _, ok := b.m.SeatOf(lead); ok {
		b.m.Look(context.Background(), id)
	}
}

// Shell.
func (b *bench) Run(ctx context.Context, _, command string) ShellResult {
	b.mu.Lock()
	b.ran = append(b.ran, command)
	hold, how := b.hold, b.commands
	b.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ShellResult{Stopped: true}
		}
	}
	if how == nil {
		return ShellResult{OK: true, Output: "ok"}
	}
	return how(command)
}

// Folders.
func (b *bench) Own(_ context.Context, want OwnFolder) (Folder, error) {
	b.mu.Lock()
	b.owned = append(b.owned, want)
	b.mu.Unlock()
	projectID, name := want.ProjectID, want.Name
	switch projectID {
	case "plain":
		return Folder{}, ErrNoGit
	case "full":
		return Folder{}, errors.New("no space left on the disk")
	}
	if b.folder != "" {
		return Folder{Path: b.folder, Branch: "kong/" + name, Base: "main"}, nil
	}
	return Folder{Path: "/worktrees/" + name, Branch: "kong/" + name, Base: "main"}, nil
}

func (b *bench) Root(string, string) (string, error) { return "/project", nil }

func (b *bench) Ready(context.Context, string, Folder) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gone
}

func (b *bench) Snapshot(_ context.Context, _, name string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snaps = append(b.snaps, name)
	return fmt.Sprintf("snap%d", len(b.snaps)), nil
}

func (b *bench) Restore(_ context.Context, _, ref string) error {
	b.mu.Lock()
	b.restored = append(b.restored, ref)
	b.mu.Unlock()
	return nil
}

func (b *bench) Copy(_ context.Context, _ string, run Folder, name string, without []string) (Folder, error) {
	if b.beside != nil {
		b.beside()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.copyErr != nil {
		return Folder{}, b.copyErr
	}
	b.copied = append(b.copied, strings.TrimSpace(name+" "+strings.Join(without, ",")))
	return Folder{Path: run.Path + "-" + name, Branch: run.Branch + "-" + name, Base: run.Branch}, nil
}

func (b *bench) BringIn(_ context.Context, _ string, run, from Folder, _ string) (string, []string, error) {
	if b.beside != nil {
		b.beside()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	name := strings.TrimPrefix(from.Branch, run.Branch+"-")
	if b.merges != nil {
		if conflicts, err := b.merges(name); err != nil || len(conflicts) > 0 {
			return "", conflicts, err
		}
	}
	b.merged = append(b.merged, name)
	return "merge-" + name + fmt.Sprint(len(b.merged)), nil, nil
}

func (b *bench) Drop(_ context.Context, _ string, f Folder, keeps string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dropped = append(b.dropped, keeps+" "+f.Branch)
	return nil
}

func (b *bench) Changed(context.Context, string, string) ([]Change, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var all []Change
	for _, p := range b.changed {
		all = append(all, Change{Path: p, Added: 10, Removed: 2})
	}
	return all, nil
}

// World.
func (b *bench) Items(context.Context, agentproto.Flow) ([]string, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.open), b.total, b.unread
}

func (b *bench) Request(context.Context, agentproto.Flow, string) (bool, bool, string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unread != nil {
		return false, false, "", b.unread
	}
	return false, true, "The checks still run.", nil
}

// Sensed says how what a run waits for stands, as the test has it, and Address
// where this computer's Kong server is.
func (b *bench) Sensed(_ context.Context, l flow.Listen) (agentproto.FlowSensed, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, l)
	return b.stands, nil
}

func (b *bench) Address(path string) string { return "http://studio:7777" + path }

// Desk.
func (b *bench) Devices(context.Context) []Device {
	return []Device{{ID: "mac-1", Name: "Studio", Online: true, This: true}, {ID: "win-1", Name: "Tower", Online: false}}
}

func (b *bench) Task(_ context.Context, f agentproto.Flow, comment, change string) (map[string]any, error) {
	if f.Owner.Kind != agentproto.FlowOwnerTask {
		return nil, errors.New("The run belongs to no task.")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if comment != "" && !slices.Contains(b.comments, change+": "+comment) {
		b.comments = append(b.comments, change+": "+comment)
	}
	return map[string]any{"name": "T-7 · Studio", "title": f.Owner.Title, "comments": len(b.comments)}, nil
}

func (b *bench) Tell(_ context.Context, _ agentproto.Flow, node, text, change string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !slices.Contains(b.told, change+" "+node+": "+text) {
		b.told = append(b.told, change+" "+node+": "+text)
	}
	return nil
}

// benchWeb is the network of a bench.
type benchWeb struct{ b *bench }

func (w benchWeb) RoundTrip(req *http.Request) (*http.Response, error) {
	w.b.mu.Lock()
	w.b.fetched = append(w.b.fetched, req.Method+" "+req.URL.String())
	how := w.b.web
	w.b.mu.Unlock()
	if how == nil {
		return nil, errors.New("the bench has no network")
	}
	return how(req)
}

// begin starts a run of a Workflow that comes with Kong.
func (b *bench) begin(template string) agentproto.Flow {
	b.t.Helper()
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Mode: b.mode, Change: "start-" + template + fmt.Sprint(len(b.fl.Flows())), Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial},
		Template: template, Wanted: "The app closes after signing in. It has to stay open.", ProjectID: "p1",
	})
	if err != nil {
		b.t.Fatalf("begin: %v", err)
	}
	return f
}

// draw starts a run of a drawing made for the test.
func (b *bench) draw(d agentproto.FlowDrawing) agentproto.Flow {
	b.t.Helper()
	f, err := b.m.Begin(context.Background(), you, nil, agentproto.FlowBegin{
		Mode: b.mode, Change: fmt.Sprintf("draw-%d", len(b.fl.Flows())), Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTrial},
		Drawing: &d, Name: "Test", Wanted: "Something.", ProjectID: "p1",
	})
	if err != nil {
		b.t.Fatalf("begin: %v", err)
	}
	return f
}

// turn runs the next turn Kong asked for, as Kong's turn loop does: the
// hooks before it, what the agent says in it, and the hooks after it. It
// reports whether there was one.
func (b *bench) turn() bool {
	b.t.Helper()
	b.mu.Lock()
	if len(b.wakes) == 0 {
		b.mu.Unlock()
		return false
	}
	w := b.wakes[0]
	b.wakes = b.wakes[1:]
	sess := b.sessions[w.session]
	sess.Status = "running"
	copy := agentproto.CloneSession(*sess)
	b.mu.Unlock()

	ctx := context.Background()
	plan := &agentsvc.TurnPlan{IsSchedulerTurn: true}
	if err := b.m.BeforeTurnStart(ctx, &copy, plan); err != nil {
		b.t.Fatalf("before the turn: %v", err)
	}
	brief := strings.Join(plan.UserTurnContext, "\n")
	// home is the computer of the run.
	home, by := b, agentproto.IssueAuthor{Kind: agentproto.IssueBySession, ID: w.session}
	if runElsewhere(&copy) != "" {
		home, by.Device = b.link.far, b.device
	}
	_, node, _ := home.m.SeatOf(w.session)
	home.mu.Lock()
	home.briefs[node] = append(home.briefs[node], brief)
	home.mu.Unlock()
	if len(brief) > maxBrief {
		b.t.Errorf("the brief of %s has %d bytes, more than %d", node, len(brief), maxBrief)
	}
	outcome := agentsvc.TurnOutcome{Status: "completed", AssistantText: "I looked at it."}
	if b.limited != nil && b.limited(w.session) {
		outcome = agentsvc.TurnOutcome{Status: "failed", IsRateLimited: true, ErrorText: "You have hit your usage limit."}
	} else if say := home.agent(node, home.round(w.session), brief); say != nil {
		if say.Shown == nil && !say.Holds && say.Say != agentproto.FlowSayStuck {
			say.Shown = &agentproto.FlowShown{Short: "This is " + node + ".", Items: []agentproto.FlowItem{{Text: "The app stays open", Proof: "Sign in", Done: true}}}
		}
		if _, err := home.m.Say(ctx, by, w.session, *say); err != nil {
			b.t.Fatalf("%s says %s: %v", node, say.Say, err)
		}
	}
	if home.touched != nil {
		outcome.TouchedFiles = home.touched(node)
	}
	b.turns++
	if outcome.TurnID = fmt.Sprintf("turn-%d", b.turns); home.spends != nil {
		use, took := home.spends(w.session)
		outcome.Use, outcome.DurationMs = use, took.Milliseconds()
	}
	b.mu.Lock()
	sess.Status = "idle"
	b.mu.Unlock()
	if err := b.m.OnSessionIdle(ctx, &copy, outcome); err != nil {
		b.t.Fatalf("after the turn: %v", err)
	}
	return true
}

// round is the round of the visit a session works on.
func (b *bench) round(session string) int {
	id, _, ok := b.m.SeatOf(session)
	if !ok {
		return 0
	}
	st, err := b.fl.State(id)
	if err != nil {
		return 0
	}
	if v, ok := seatVisit(st, session); ok {
		return v.Round
	}
	return 0
}

// play runs turns, and waits for commands that run beside the engine, until
// the run asks for nothing more.
func (b *bench) play(id string) agentproto.Flow {
	b.t.Helper()
	for i := 0; i < 400; i++ {
		if b.turn() {
			continue
		}
		if b.busy(id) {
			time.Sleep(time.Millisecond)
			continue
		}
		break
	}
	return b.flow(id)
}

// busy says whether a command of a run still runs, or somebody looks at it.
func (b *bench) busy(id string) bool {
	b.m.mu.Lock()
	defer b.m.mu.Unlock()
	if r := b.m.runs[id]; r != nil && (len(r.jobs) > 0 || r.looking) {
		return true
	}
	for other, r := range b.m.runs {
		if other != id && (len(r.jobs) > 0 || r.looking) {
			return true
		}
	}
	return false
}

func (b *bench) flow(id string) agentproto.Flow {
	b.t.Helper()
	f, err := b.fl.Flow(id)
	if err != nil {
		b.t.Fatalf("read the run: %v", err)
	}
	return f
}

// do does something to a run by hand, as the user.
func (b *bench) do(id, what, node, exit, text string) agentproto.Flow {
	b.t.Helper()
	f, err := b.m.Act(context.Background(), you, nil, agentproto.FlowAct{Flow: id, Do: what, Node: node, Exit: exit, Text: text})
	if err != nil {
		b.t.Fatalf("%s %s: %v", what, node, err)
	}
	return f
}

// path is the nodes the run passed, each with its round, called-off visits
// left out.
func way(f agentproto.Flow) string {
	var out []string
	for _, v := range f.Visits {
		if !v.Off && v.Into == "" {
			out = append(out, fmt.Sprintf("%s%d", v.Node, v.Round))
		}
	}
	return strings.Join(out, " ")
}

// at is the nodes the run stands at, with what each waits for.
func at(f agentproto.Flow) string {
	var out []string
	for _, v := range f.Visits {
		if v.LeftMs != 0 || v.Off {
			continue
		}
		s := v.Node
		if v.Wait != nil {
			s += ":" + v.Wait.For
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func (b *bench) sessionOf(f agentproto.Flow, node string) string {
	for i := len(f.Visits) - 1; i >= 0; i-- {
		if v := f.Visits[i]; v.Node == node && v.Session != nil {
			return v.Session.SessionID
		}
	}
	return ""
}

func (b *bench) chat(node string) (NodeChat, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.made) - 1; i >= 0; i-- {
		if b.made[i].Node.ID == node {
			return b.made[i], true
		}
	}
	return NodeChat{}, false
}
