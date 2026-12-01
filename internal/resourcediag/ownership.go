package resourcediag

// attributeOwnedProcesses resolves routing boundaries on one process table.
// Diagnostics can include unowned processes, while protection only uses
// processes with independently verified session ownership.
func attributeOwnedProcesses(table []Process, roots map[int]Event, retained map[int]Process,
	discover func([]Process, map[int]Event) map[int]MarkerOwnership) []Process {
	verified := make(map[int]Event, len(roots))
	present := make(map[int]int, len(table))
	for index, p := range table {
		present[p.PID] = index
		if root, ok := roots[p.PID]; ok && root.Started == p.Started {
			verified[p.PID] = root
		}
	}
	var markers map[int]MarkerOwnership
	if discover != nil {
		markers = discover(table, verified)
	}
	// One flat adjacency table avoids allocating a child slice per parent on
	// every sample. Links are index + 1 so zero means absent.
	type links struct{ parent, firstChild, nextSibling int }
	tree := make([]links, len(table))
	for index := len(table) - 1; index >= 0; index-- {
		p := &table[index]
		parent, exists := present[p.PPID]
		if !exists || table[parent].Started > p.Started || parent == index {
			continue
		}
		tree[index].parent = parent + 1
		tree[index].nextSibling = tree[parent].firstChild
		tree[parent].firstChild = index + 1
	}
	queue := make([]int, 0, len(table))
	for index := range tree {
		if tree[index].parent == 0 {
			queue = append(queue, index)
		}
	}
	result := make([]Process, 0, len(roots)+len(retained))
	for head := 0; head < len(queue); head++ {
		index := queue[head]
		p := table[index]
		for child := tree[index].firstChild; child != 0; child = tree[child-1].nextSibling {
			queue = append(queue, child-1)
		}
		if parent := tree[index].parent; parent != 0 {
			inheritOwnership(&p, table[parent-1])
		}
		root, registered := verified[p.PID]
		if registered {
			p.RootPID, p.RootStarted = p.PID, p.Started
			p.Group, p.SessionID, p.TurnID, p.ToolID = root.Group, root.SessionID, root.TurnID, root.ToolID
			p.OwnershipConflict = false
			p.recoveredMarker = false
		}

		// A marker observed by the discoverer is positive evidence. A
		// conflicting marker blocks inheritance across this boundary.
		marker, marked := markers[p.PID]
		switch {
		case registered && p.SessionID == "":
			// A live shared root stays outside every session.
		case marked && (marker.Conflict || (p.SessionID != "" && p.SessionID != marker.SessionID)):
			p.SessionID, p.TurnID, p.ToolID = "", "", ""
			p.OwnershipConflict = true
		case marked && !p.OwnershipConflict && p.SessionID == "":
			p.RootPID, p.RootStarted = p.PID, p.Started
			p.SessionID = marker.SessionID
			if marker.recoveredGroup != "" {
				p.Group = marker.recoveredGroup
				p.recoveredMarker = true
			}
		case !registered && !p.OwnershipConflict && p.SessionID == "":
			if old, ok := retained[p.PID]; ok && old.Started == p.Started &&
				((old.SessionID != "" && p.Group != "terminal") || p.RootPID == 0) {
				root, rebound := verified[old.RootPID]
				if !rebound || root.Started != old.RootStarted || root.SessionID == old.SessionID {
					inheritOwnership(&p, old)
				}
			}
		}
		table[index] = p
		if p.RootPID != 0 || p.OwnershipConflict {
			result = append(result, p)
		}
	}
	return result
}

func inheritOwnership(process *Process, owner Process) {
	process.RootPID, process.RootStarted = owner.RootPID, owner.RootStarted
	process.Group, process.SessionID = owner.Group, owner.SessionID
	process.TurnID, process.ToolID = owner.TurnID, owner.ToolID
	process.OwnershipConflict = owner.OwnershipConflict
	process.recoveredMarker = owner.recoveredMarker
}
