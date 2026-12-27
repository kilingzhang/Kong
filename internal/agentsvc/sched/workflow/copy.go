//go:build !ios && !android

package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// Nodes that change files side by side (docs/specs/workflows.md 3.5). Each
// works in a copy of the run's folder, on a branch of its own. When its session
// says that it is finished, Kong merges its work into the run's folder and
// judges it there, so what is judged and what comes after always stands on
// whole work of the others and never on half of it.

// besideOthers reports whether something else may change files of the run while
// one of its nodes is under way.
func besideOthers(st *flow.State, node string) bool {
	if st.Start().Beside || st.Graph().Beside(node) {
		return true
	}
	n, _ := st.Graph().Node(node)
	return n.Kind == agentproto.FlowNodeEach && n.Abreast
}

// ownCopy reports whether a node works in a copy of its own. One that reaches
// others works on what the run has, and the members of a hive have copies
// anyway.
func (m *Module) ownCopy(st *flow.State, node agentproto.FlowNode) bool {
	start := st.Start()
	return node.Kind == agentproto.FlowNodeAgent && !node.Reaches && !wantsHive(node) &&
		start.Worktree && start.Folder != "" && m.folders != nil && besideOthers(st, node.ID)
}

// runFolder is the folder of a run, and the project it is of.
func runFolder(st *flow.State) (folder Folder, project string) {
	start := st.Start()
	if start.Project != nil {
		project = start.Project.ID
	}
	return Folder{Path: start.Folder, Branch: start.Branch, Base: start.Base}, project
}

// worksIn is the folder a visit works in: its copy, or the run's.
func worksIn(st *flow.State, v agentproto.FlowVisit) Folder {
	if v.Copy != nil {
		return Folder{Path: v.Copy.Folder, Branch: v.Copy.Branch, Base: st.Start().Branch}
	}
	folder, _ := runFolder(st)
	return folder
}

func copyRec(c agentproto.FlowCopy) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordCopy, Copy: &c}
}

// copyName names the copy of a node after it. After every start over at the
// node or before it there is a new copy: the one before holds what is not
// wanted any more, and stays for whoever wants it back.
func copyName(st *flow.State, node string) string {
	over, behind := 0, st.Graph().Behind(node)
	for _, v := range st.Visits() {
		if v.How == agentproto.FlowStartOver && (v.Node == node || behind[v.Node]) {
			over++
		}
	}
	name := branchSafe(node)
	if name != node {
		name = strings.Trim(name+"-"+shortHash(node), "-")
	}
	if st.Start().Owner.Kind == agentproto.FlowOwnerNode {
		name = shortHash(st.ID()) + "-" + name // runs inside a node share the branch of the run
	}
	if over > 0 {
		name += fmt.Sprintf("-over%d", over)
	}
	return name
}

// branchSafe keeps of an ID what every Git and every file system takes.
func branchSafe(id string) string {
	id = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(id))
	return strings.Trim(id[:min(len(id), 24)], "-")
}

// shortHash tells IDs apart that look the same once they are cleaned.
func shortHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:4])
}

// folderUse knows what Kong does in the folders of the runs.
type folderUse struct {
	mu sync.Mutex
	// commands counts what runs in a folder now, and locks has one for each
	// folder that work is merged into or copied from.
	commands map[string]int
	locks    map[string]*sync.Mutex
}

// lock has one at a time merge into a folder or copy it. No command begins
// there meanwhile.
func (u *folderUse) lock(path string) (unlock func()) {
	u.mu.Lock()
	mu := u.locks[path]
	if mu == nil {
		mu = &sync.Mutex{}
		u.locks[path] = mu
	}
	u.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// merge is lock for who brings work in, and is refused while a command runs
// there: what a command judges must not change under it.
func (u *folderUse) merge(path string) (unlock func(), err error) {
	unlock = u.lock(path)
	u.mu.Lock()
	busy := u.commands[path] > 0
	u.mu.Unlock()
	if busy {
		unlock()
		return nil, fmt.Errorf("%w: a command runs there", ErrFolderBusy)
	}
	return unlock, nil
}

// run counts a command in a folder until it is over.
func (u *folderUse) run(path string) (over func()) {
	defer u.lock(path)()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.commands[path]++
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.commands[path]--; u.commands[path] == 0 {
			delete(u.commands, path)
		}
	}
}

// runIn runs a command in a folder. Nothing is merged there meanwhile.
func (m *Module) runIn(ctx context.Context, folder, command string) ShellResult {
	defer m.inUse.run(folder)()
	return m.shell.Run(ctx, folder, command)
}

// copyFor makes the copy a visit works in, or brings the one of the rounds
// before up to the run's folder. Starting over takes what the node did before
// out of its new copy, and leaves what the others did.
func (m *Module) copyFor(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) (agentproto.FlowCopy, error) {
	if err := m.there(ctx, st); err != nil {
		return agentproto.FlowCopy{}, err
	}
	var without []string
	if v.How == agentproto.FlowStartOver {
		visits := st.Visits()
		for i := len(visits) - 1; i >= 0; i-- {
			if u := visits[i]; u.Node == node.ID && u.Copy != nil && u.Copy.Commit != "" {
				without = append(without, u.Copy.Commit)
			}
		}
	}
	run, project := runFolder(st)
	defer m.inUse.lock(run.Path)()
	at, err := m.folders.Copy(ctx, project, run, copyName(st, node.ID), without)
	return agentproto.FlowCopy{Visit: v.ID, Folder: at.Path, Branch: at.Branch}, err
}

// bringIn merges what a visit did in its copy into the run's folder, and says
// how the copy stands then.
func (m *Module) bringIn(ctx context.Context, st *flow.State, node agentproto.FlowNode, c agentproto.FlowCopy) (agentproto.FlowCopy, error) {
	if err := m.there(ctx, st); err != nil {
		return c, err
	}
	run, project := runFolder(st)
	unlock, err := m.inUse.merge(run.Path)
	if err != nil {
		return c, err
	}
	defer unlock()
	merge, conflicts, err := m.folders.BringIn(ctx, project, run, Folder{Path: c.Folder, Branch: c.Branch, Base: run.Branch},
		fmt.Sprintf("Workflow run %s: %s", st.Start().Name, orText(node.Name, node.ID)))
	c.Commit, c.Conflicts, c.In = merge, conflicts, err == nil && len(conflicts) == 0
	return c, err
}

// comeIn brings the work of a visit into the run's folder before it is judged.
// held says that it is not there yet, and changed that the run changed. What
// does not merge goes back to its session, and to the user when the session
// leaves it as it was.
func (m *Module) comeIn(ctx context.Context, st *flow.State, r *run, t flow.Todo) (changed, held bool) {
	v, ok := st.Visit(t.Visit)
	if !ok || v.Copy == nil || v.Copy.In || v.Work != agentproto.FlowWorkDone {
		return false, false
	}
	c, err := m.bringIn(ctx, st, t.Node, *v.Copy)
	files := strings.Join(c.Conflicts, ", ")
	switch {
	case errors.Is(err, ErrFolderBusy):
		return m.waitFolder(ctx, st, v, agentproto.FlowWhyCopyBusy.Text()), true
	case err != nil:
		text := agentproto.FlowWhyCopyNotIn.Text(err.Error())
		if w := v.Wait; w != nil && w.For == agentproto.FlowWaitFolder && w.Text == text {
			return false, true
		}
		return m.step(ctx, st, waitRec(v.ID, agentproto.FlowWaitFolder, text, 0)), true
	case c.In:
		// The merge was made, whatever became of the visit meanwhile.
		_, _, err = m.write(ctx, st.ID(), "", kong, func(*flow.State) ([]agentproto.FlowRecord, error) {
			return []agentproto.FlowRecord{copyRec(c)}, nil
		})
		return err == nil, true
	case v.Session == nil || slices.Equal(c.Conflicts, v.Copy.Conflicts):
		m.stepVisit(ctx, st, v.ID, copyRec(c), waitRec(v.ID, agentproto.FlowWaitStuck, agentproto.FlowWhyCopyConflict.Text(files), 0))
		return true, true
	}
	if m.stepVisit(ctx, st, v.ID, copyRec(c)) {
		m.wake(ctx, st, r, v.ID, *v.Session, t.Node, "What you did does not merge with the work of a node beside yours: "+files+".")
	}
	return true, true
}

// waitFolder has a visit wait a moment for the run's folder.
func (m *Module) waitFolder(ctx context.Context, st *flow.State, v agentproto.FlowVisit, text string) bool {
	now := m.now()
	if w := v.Wait; w != nil && w.For == agentproto.FlowWaitFolder && w.Text == text && w.UntilMs > now.UnixMilli() {
		return false
	}
	return m.step(ctx, st, waitRec(v.ID, agentproto.FlowWaitFolder, text, now.Add(wakeAgain).UnixMilli()))
}

// passes brings in what a node did that could not go on and that the user
// counts as passed: what comes after stands on it. Of an act that the rules
// refuse nothing goes in.
func (m *Module) passes(ctx context.Context, in agentproto.FlowAct) ([]agentproto.FlowRecord, error) {
	if in.Do != agentproto.FlowDoPass || m.folders == nil {
		return nil, nil
	}
	st, err := m.flows.State(in.Flow)
	if err != nil {
		return nil, err
	}
	if _, err := st.Pass(in.Node, ""); err != nil {
		return nil, err
	}
	v, _ := st.Visit(st.NodeState(in.Node).Visit)
	if v.Copy == nil || v.Copy.In {
		return nil, nil
	}
	node, _ := st.Graph().Node(v.Node)
	c, err := m.bringIn(ctx, st, node, *v.Copy)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: what it did could not be brought into the run's folder: %w", flow.ErrRefused, err)
	case !c.In:
		return nil, fmt.Errorf("%w: what it did does not merge with the run's folder: %s", flow.ErrRefused, strings.Join(c.Conflicts, ", "))
	}
	return []agentproto.FlowRecord{copyRec(c)}, nil
}
