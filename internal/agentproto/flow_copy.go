package agentproto

// Ways that lie side by side (docs/specs/workflows.md 3.5). A node whose
// session changes files while another one may do the same works in a folder of
// its own: a copy on a branch made from the run's. When it is finished Kong
// brings its work into the run's folder, and judges it there.

// FlowCopy is the folder of its own that a visit works in, and how its work
// stands to that of the run.
type FlowCopy struct {
	Visit  string `json:"visit"`
	Folder string `json:"folder"`
	Branch string `json:"branch"`
	// In says that its work came into the run's folder, with the merge
	// Commit when there was any.
	In     bool   `json:"in,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Conflicts are the files that did not merge the last time Kong tried.
	// They are its session's to resolve.
	Conflicts []string `json:"conflicts,omitempty"`
}

// ChangesFiles reports whether a node may change files of the run while it is
// under way.
func (n FlowNode) ChangesFiles() bool {
	if n.Off {
		return false
	}
	switch n.Kind {
	case FlowNodeAgent, FlowNodeFlow, FlowNodeEach:
		return true
	case FlowNodeScript:
		return n.Script != nil && (n.Script.Grants.Files || len(n.Script.Grants.Commands) > 0)
	}
	return false
}

// Beside reports whether a node may be under way at the same time as another
// one that changes files: both lie on ways that part at one exit and have not
// met again.
func (g *FlowGraph) Beside(node string) bool {
	for _, wires := range g.out {
		var ways []map[string]bool
		exits := map[string][]int{}
		for _, w := range wires {
			if FlowExitFails(w.Exit) {
				continue // of several ways out of a "no" one is taken
			}
			way := g.Ahead(w.To)
			way[w.To] = true
			exits[w.Exit] = append(exits[w.Exit], len(ways))
			ways = append(ways, way)
		}
		for _, side := range exits {
			for _, mine := range side {
				if !ways[mine][node] {
					continue
				}
				for _, other := range side {
					if other != mine && !ways[other][node] && g.changesOutside(ways[other], ways[mine]) {
						return true
					}
				}
			}
		}
	}
	return false
}

// changesOutside reports whether a node of a way that is not on the other one
// too changes files.
func (g *FlowGraph) changesOutside(way, other map[string]bool) bool {
	for id := range way {
		if n, ok := g.Node(id); ok && !other[id] && n.ChangesFiles() {
			return true
		}
	}
	return false
}
