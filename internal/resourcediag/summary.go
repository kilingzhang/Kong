package resourcediag

import (
	"sort"
	"time"
)

type processRow struct {
	PID                  int    `json:"pid"`
	PPID                 int    `json:"ppid"`
	ParentName           string `json:"parent_name,omitempty"`
	Siblings             int    `json:"same_parent_and_name_count"`
	Started              int64  `json:"start_unix_us"`
	Name                 string `json:"name"`
	Group                string `json:"group"`
	RootPID              int    `json:"root_pid"`
	RootStarted          int64  `json:"root_start_unix_us"`
	SessionID            string `json:"session_id,omitempty"`
	TurnID               string `json:"turn_id,omitempty"`
	ToolID               string `json:"tool_id,omitempty"`
	Footprint            uint64 `json:"footprint_bytes"`
	FootprintUnavailable bool   `json:"footprint_unavailable,omitempty"`
	GrowthBytes          uint64 `json:"growth_bytes,omitempty"`
}

type groupTotals struct {
	Count               int    `json:"process_count"`
	FootprintBytes      uint64 `json:"footprint_bytes"`
	Descendants         int    `json:"descendant_count,omitempty"`
	DescendantFootprint uint64 `json:"descendant_footprint_bytes,omitempty"`
	Unreadable          int    `json:"unavailable_footprints,omitempty"`
}

type summary struct {
	TS                   time.Time              `json:"ts"`
	Kind                 string                 `json:"kind"`
	Pressure             string                 `json:"pressure"`
	PressureNotification bool                   `json:"pressure_notification,omitempty"`
	SwapInBytes          *uint64                `json:"swap_in_bytes_since_boot,omitempty"`
	SwapOutBytes         *uint64                `json:"swap_out_bytes_since_boot,omitempty"`
	IntervalMS           int64                  `json:"interval_ms,omitempty"`
	SwapInPerSecond      *float64               `json:"swap_in_bytes_per_second,omitempty"`
	SwapOutPerSecond     *float64               `json:"swap_out_bytes_per_second,omitempty"`
	Groups               map[string]groupTotals `json:"groups"`
	HostAgentFamilies    []HostAgentFamily      `json:"host_agent_families,omitempty"`
	ServerMemory         *ServerMemory          `json:"server_memory,omitempty"`
	ActiveTurnCount      int                    `json:"active_turn_count"`
	SessionReadings      []sessionUsage         `json:"session_readings,omitempty"`
	ActiveTurns          []activeTurn           `json:"active_turns,omitempty"`
	Largest              []processRow           `json:"largest,omitempty"`
	Growing              []processRow           `json:"growing,omitempty"`
	AfterTurn            []processRow           `json:"alive_after_turn,omitempty"`
	AfterTurnCount       int                    `json:"alive_after_turn_count,omitempty"`
	ObservedGone         []processRow           `json:"observed_gone_after_turn,omitempty"`
	GoneCount            int                    `json:"observed_gone_after_turn_count,omitempty"`
}

type activeTurn struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
}

func (s *summary) setActiveTurns(turns map[turnKey]bool) {
	s.ActiveTurnCount = len(turns)
	for t := range turns {
		s.ActiveTurns = append(s.ActiveTurns, activeTurn{t.session, t.turn})
	}
	sort.Slice(s.ActiveTurns, func(i, j int) bool {
		a, b := s.ActiveTurns[i], s.ActiveTurns[j]
		if a.SessionID == b.SessionID {
			return a.TurnID < b.TurnID
		}
		return a.SessionID < b.SessionID
	})
	s.ActiveTurns = s.ActiveTurns[:min(16, len(s.ActiveTurns))]
}

type sampleHistory struct {
	at              time.Time
	swapOK          bool
	swapIn, swapOut uint64
	processes       map[int]Process
	owners          map[int]Event
	afterTurn       map[int]processRow
}

func (h *sampleHistory) summarize(now time.Time, data SampleData, roots map[int]Event, ended map[turnKey]bool) summary {
	s := summary{TS: now.UTC(), Kind: "sample", Pressure: data.Pressure, Groups: make(map[string]groupTotals), HostAgentFamilies: data.HostAgentFamilies}
	if data.SwapAvailable {
		s.SwapInBytes, s.SwapOutBytes = &data.SwapInBytes, &data.SwapOutBytes
	}
	if !h.at.IsZero() && now.After(h.at) {
		elapsed := now.Sub(h.at)
		s.IntervalMS = elapsed.Milliseconds()
		if h.swapOK && data.SwapAvailable && data.SwapInBytes >= h.swapIn && data.SwapOutBytes >= h.swapOut {
			in := float64(data.SwapInBytes-h.swapIn) / elapsed.Seconds()
			out := float64(data.SwapOutBytes-h.swapOut) / elapsed.Seconds()
			s.SwapInPerSecond, s.SwapOutPerSecond = &in, &out
		}
	}
	next := make(map[int]Process, len(data.Processes))
	type family struct {
		ppid int
		name string
	}
	counts := make(map[family]int)
	for _, p := range data.Processes {
		next[p.PID] = p
		counts[family{p.PPID, p.Name}]++
	}
	settledSessions := make(map[string]bool)
	for key := range ended {
		settledSessions[key.session] = true
	}
	owners := make(map[int]Event)
	survivors := make(map[int]processRow)
	for _, p := range data.Processes {
		prev, seen := h.processes[p.PID]
		same := seen && prev.Started == p.Started
		e := Event{SessionID: p.SessionID, TurnID: p.TurnID, ToolID: p.ToolID}
		if p.SessionID == "" && !p.OwnershipConflict {
			var known bool
			if root, present := next[p.RootPID]; present && root.Started == p.RootStarted {
				e, known = roots[p.RootPID]
			}
			if !known && same && p.RootPID == prev.RootPID && p.RootStarted == prev.RootStarted {
				e = h.owners[p.PID]
			}
		}
		if e.SessionID != "" {
			owners[p.PID] = e
		}
		group := p.Group
		if group == "server" && p.PID != p.RootPID {
			group = "server_children"
		}
		row := processRow{PID: p.PID, PPID: p.PPID, Started: p.Started, Name: p.Name, Group: group, RootPID: p.RootPID, RootStarted: p.RootStarted,
			ParentName: next[p.PPID].Name, Siblings: counts[family{p.PPID, p.Name}],
			SessionID: e.SessionID, TurnID: e.TurnID, ToolID: e.ToolID, Footprint: p.Footprint, FootprintUnavailable: !p.FootprintAvailable}
		total := s.Groups[group]
		total.Count++
		if p.PID != p.RootPID {
			total.Descendants++
			if p.FootprintAvailable {
				total.DescendantFootprint += p.Footprint
			}
		}
		if p.FootprintAvailable {
			total.FootprintBytes += p.Footprint
			// A process first seen after the previous sample was born with a zero baseline.
			if same && prev.FootprintAvailable && p.Footprint > prev.Footprint {
				row.GrowthBytes = p.Footprint - prev.Footprint
			} else if !same && !h.at.IsZero() && p.Started > h.at.UnixMicro() {
				row.GrowthBytes = p.Footprint
			}
			s.Largest = append(s.Largest, row)
			if row.GrowthBytes > 0 {
				s.Growing = append(s.Growing, row)
			}
		} else {
			total.Unreadable++
		}
		s.Groups[group] = total
		old, previouslyAlive := h.afterTurn[p.PID]
		endedTurn := e.TurnID != "" && ended[turnKey{e.SessionID, e.TurnID}]
		// The session's provider may remain warm across turns. Report only its
		// children here; a session-owned PID does not prove turn ownership.
		sessionChild := e.SessionID != "" && e.TurnID == "" && p.PID != p.RootPID && settledSessions[e.SessionID]
		if (previouslyAlive && old.Started == p.Started) || endedTurn || sessionChild {
			survivors[p.PID] = row
			s.AfterTurn = append(s.AfterTurn, row)
		}
	}
	for pid, row := range h.afterTurn {
		if p, ok := next[pid]; !ok || p.Started != row.Started {
			s.ObservedGone = append(s.ObservedGone, row)
		}
	}
	s.AfterTurnCount = len(s.AfterTurn)
	s.GoneCount = len(s.ObservedGone)
	s.Largest = top(s.Largest, false)
	s.Growing = top(s.Growing, true)
	s.AfterTurn = top(s.AfterTurn, false)
	s.ObservedGone = top(s.ObservedGone, false)
	h.at, h.swapOK, h.swapIn, h.swapOut = now, data.SwapAvailable, data.SwapInBytes, data.SwapOutBytes
	h.processes, h.owners, h.afterTurn = next, owners, survivors
	return s
}

func top(rows []processRow, growth bool) []processRow {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].Footprint, rows[j].Footprint
		if growth {
			a, b = rows[i].GrowthBytes, rows[j].GrowthBytes
		}
		if a == b {
			return rows[i].PID < rows[j].PID
		}
		return a > b
	})
	return rows[:min(8, len(rows))]
}

type sessionUsage struct {
	SessionID        string   `json:"session_id"`
	CPUPercent       *float64 `json:"cpu_percent,omitempty"`
	MemoryBytes      *uint64  `json:"memory_bytes,omitempty"`
	CPUIncomplete    bool     `json:"cpu_incomplete,omitempty"`
	MemoryIncomplete bool     `json:"memory_incomplete,omitempty"`
}

func (s *summary) setSessionReadings(readings map[string]sessionReading) {
	for id, reading := range readings {
		row := sessionUsage{SessionID: id, CPUIncomplete: !reading.cpuComplete, MemoryIncomplete: !reading.memoryComplete}
		if reading.cpuKnown {
			row.CPUPercent = &reading.cpu
		}
		if reading.memoryKnown {
			row.MemoryBytes = &reading.memory
		}
		s.SessionReadings = append(s.SessionReadings, row)
	}
	sort.Slice(s.SessionReadings, func(i, j int) bool {
		return s.SessionReadings[i].SessionID < s.SessionReadings[j].SessionID
	})
	s.SessionReadings = s.SessionReadings[:min(64, len(s.SessionReadings))]
}
