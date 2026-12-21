package kongd

import (
	"sort"
	"strings"

	"kong/internal/kongproto"
)

// Names need not be unique (docs/specs/devices.md 3.2), but every saved
// computer shows a name no other one shows here, so it can be told apart and
// picked by name. The computer that held a name first keeps it; each one that
// comes later with the same name shows "name (id)", where id is the start of
// its host ID. A removed device gives its name up to one still in the list.
// The suffix goes away as soon as no other computer shares the name.

// labelSuffixLengths are the host ID prefix lengths a suffix tries, shortest
// first; a longer one is used only when a shorter one is taken.
var labelSuffixLengths = []int{6, 10, 32}

// labelIDPart is the host ID (or, for a record without one, the record ID)
// a suffix is cut from.
func labelIDPart(r kongproto.HostRecord) string {
	if hid := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(r.HostID)), "hostid:"); hid != "" {
		return hid
	}
	return strings.TrimPrefix(strings.TrimSpace(r.ID), "host:")
}

func labelWithSuffix(base string, r kongproto.HostRecord, n int) string {
	id := labelIDPart(r)
	if len(id) > n {
		id = id[:n]
	}
	return base + " (" + id + ")"
}

// labelBase returns the name a record's label stands for, without the suffix
// this file gave it.
func labelBase(r kongproto.HostRecord) string {
	label := strings.TrimSpace(r.Label)
	lower := strings.ToLower(label)
	id := labelIDPart(r)
	for _, n := range labelSuffixLengths {
		part := id
		if len(part) > n {
			part = part[:n]
		}
		if part == "" {
			break
		}
		suffix := " (" + part + ")"
		if strings.HasSuffix(lower, suffix) && len(label) > len(suffix) {
			return strings.TrimSpace(label[:len(label)-len(suffix)])
		}
	}
	if label == "" || strings.EqualFold(label, "local") {
		return strings.TrimSpace(r.HostID)
	}
	return label
}

// settleLabels gives every record in next its name, or its name with a
// suffix when another record shares it. prev is the store as it was before
// this change: a record that already showed the plain name keeps it.
// retired holds the device keys of removed devices.
func settleLabels(prev, next []kongproto.HostRecord, retired map[string]bool) {
	prevLabel := make(map[string]string, len(prev))
	for _, r := range prev {
		prevLabel[r.ID] = r.Label
	}
	bases := make([]string, len(next))
	groups := make(map[string][]int)
	var order []string
	for i, r := range next {
		bases[i] = labelBase(r)
		k := strings.ToLower(bases[i])
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}
	// rank orders a group, lowest first: a device still in the list before a
	// removed one, then the one that showed the plain name, then one saved
	// before this change, then by record ID.
	rank := func(i int) [3]int {
		var out [3]int
		if key := recordDeviceKey(next[i]); key != "" && retired[key] {
			out[0] = 1
		}
		label, existed := prevLabel[next[i].ID]
		if !existed || !strings.EqualFold(strings.TrimSpace(label), bases[i]) {
			out[1] = 1
		}
		if !existed {
			out[2] = 1
		}
		return out
	}
	taken := make(map[string]bool, len(next))
	var later []int
	for _, k := range order {
		idx := groups[k]
		sort.SliceStable(idx, func(a, b int) bool {
			ra, rb := rank(idx[a]), rank(idx[b])
			if ra != rb {
				for j := range ra {
					if ra[j] != rb[j] {
						return ra[j] < rb[j]
					}
				}
			}
			return next[idx[a]].ID < next[idx[b]].ID
		})
		first := idx[0]
		next[first].Label = bases[first]
		taken[strings.ToLower(bases[first])] = true
		later = append(later, idx[1:]...)
	}
	for _, i := range later {
		label := ""
		for _, n := range labelSuffixLengths {
			label = labelWithSuffix(bases[i], next[i], n)
			if !taken[strings.ToLower(label)] {
				break
			}
		}
		next[i].Label = label
		taken[strings.ToLower(label)] = true
	}
}

// setRetired records which device keys belong to removed devices and gives
// their names up. It reports whether a label changed.
func (hs *hostStore) setRetired(keys []string) (bool, kongproto.HostsListOutput) {
	retired := make(map[string]bool, len(keys))
	for _, k := range keys {
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
			retired[k] = true
		}
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	hs.retired = retired
	existing, err := hs.loadRecordsLocked()
	if err != nil || len(existing) == 0 {
		return false, kongproto.HostsListOutput{}
	}
	next := cloneHostRecords(existing)
	settleLabels(existing, next, hs.retired)
	if computeHostsHash(next) == computeHostsHash(existing) {
		return false, kongproto.HostsListOutput{}
	}
	sortHostRecords(next)
	if err := hs.saveRecordsLocked(next); err != nil {
		return false, kongproto.HostsListOutput{}
	}
	publicHash := computeHostsHash(cloneHostRecords(next))
	hs.lastHash = publicHash
	return true, kongproto.HostsListOutput{Hosts: cloneHostRecords(next), Hash: publicHash}
}

func sortHostRecords(records []kongproto.HostRecord) {
	sort.Slice(records, func(i, j int) bool {
		li := strings.ToLower(records[i].Label)
		lj := strings.ToLower(records[j].Label)
		if li != lj {
			return li < lj
		}
		return records[i].ID < records[j].ID
	})
}
