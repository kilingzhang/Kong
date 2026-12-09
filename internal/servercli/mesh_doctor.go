//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// meshDoctorTimeout bounds reading one computer.
const meshDoctorTimeout = 8 * time.Second

func dispatchMeshGroup(target cliTarget, args []string) int {
	if len(args) == 0 {
		printMeshUsage(os.Stderr)
		return 2
	}
	switch args[0] {
	case "doctor":
		return meshDoctorCommand(target, args[1:])
	case "-h", "--help", "help":
		printMeshUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown mesh subcommand %q\n\n", args[0])
		printMeshUsage(os.Stderr)
		return 2
	}
}

func printMeshUsage(w io.Writer) {
	fmt.Fprintln(w, "Inspect the links between your devices")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  Kong [-S <host|endpoint>] mesh doctor [--since 1h] [--json]")
}

// meshComputerReport is what one computer reported: its live links and its
// journal with the phones' journals uploaded to it.
type meshComputerReport struct {
	HostID  string                            `json:"host_id,omitempty"`
	Label   string                            `json:"label"`
	Error   string                            `json:"error,omitempty"`
	Stats   *kongrpc.MeshLinksStatsOutput     `json:"stats,omitempty"`
	Journal *kongproto.MeshLinksJournalOutput `json:"journal,omitempty"`
}

func meshDoctorCommand(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("mesh doctor", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "computer to start from: host label or endpoint")
	since := fs.Duration("since", time.Hour, "how far back the journals are read")
	jsonOut := fs.Bool("json", false, "output what every computer reported as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	candidates, err := resolveClientCandidates(*stateDir, effectiveServerSelector(*stateDir, *serverFlag))
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve target: %v\n", err)
		return 1
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect server: %v\n", err)
		return 1
	}
	defer c.Close(ctx)

	reports := readMeshComputers(ctx, c)
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(reports)
		return 0
	}
	writeMeshDoctor(os.Stdout, reports, time.Now(), *since)
	return 0
}

// readMeshComputers reads the computer the client is connected to, then
// every other computer it knows, through it.
func readMeshComputers(ctx context.Context, c *kongrpc.Client) []meshComputerReport {
	first := readMeshComputer(ctx, c, "")
	reports := []meshComputerReport{first}
	if first.Stats == nil {
		return reports
	}
	var others []kongrpc.MeshPeerLinkStats
	for _, p := range first.Stats.Peers {
		if p.HostID != "" && !strings.HasPrefix(p.ID, "client:") {
			others = append(others, p)
		}
	}
	out := make([]meshComputerReport, len(others))
	var wg sync.WaitGroup
	for i, p := range others {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !p.Online {
				out[i] = meshComputerReport{HostID: p.HostID, Label: p.Label, Error: "offline"}
				return
			}
			r := readMeshComputer(ctx, c, p.HostID)
			if r.Label == "" {
				r.Label = p.Label
			}
			out[i] = r
		}()
	}
	wg.Wait()
	return append(reports, out...)
}

func readMeshComputer(ctx context.Context, c *kongrpc.Client, node string) meshComputerReport {
	ctx, cancel := context.WithTimeout(ctx, meshDoctorTimeout)
	defer cancel()
	r := meshComputerReport{HostID: node}
	var stats kongrpc.MeshLinksStatsOutput
	if err := c.CallNode(ctx, node, "mesh.links.stats", nil, &stats); err != nil {
		r.Error = meshDoctorError(err)
		return r
	}
	r.Stats = &stats
	r.Label = stats.IngressLabel
	if r.HostID == "" {
		r.HostID = stats.IngressHostID
	}
	var journal kongproto.MeshLinksJournalOutput
	if err := c.CallNode(ctx, node, "mesh.links.journal", nil, &journal); err != nil {
		r.Error = "journal: " + meshDoctorError(err)
		return r
	}
	r.Journal = &journal
	return r
}

func meshDoctorError(err error) string {
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		if apiErr.Code == kongproto.ErrCodeUnsupportedByPeer || apiErr.Code == kongproto.ErrCodeMethodNotFound {
			return "needs a newer Kong"
		}
		return apiErr.Code
	}
	return err.Error()
}

// meshNames names devices by their key or host ID.
type meshNames map[string]string

func (n meshNames) add(id, label string) {
	id, label = strings.ToLower(strings.TrimSpace(id)), strings.TrimSpace(label)
	if id != "" && label != "" {
		if _, ok := n[id]; !ok {
			n[id] = label
		}
	}
}

func (n meshNames) of(id string) string {
	if label, ok := n[strings.ToLower(strings.TrimSpace(id))]; ok {
		return label
	}
	if len(id) > 8 {
		return id[:8]
	}
	if id == "" {
		return "?"
	}
	return id
}

func collectMeshNames(reports []meshComputerReport) meshNames {
	names := meshNames{}
	for _, r := range reports {
		names.add(r.HostID, r.Label)
		if r.Stats != nil {
			names.add(r.Stats.IngressHostID, r.Stats.IngressLabel)
			for _, p := range r.Stats.Peers {
				names.add(p.DeviceKey, p.Label)
				names.add(p.HostID, p.Label)
			}
		}
		if r.Journal != nil {
			names.add(r.Journal.Self.Device, r.Journal.Self.Label)
			for _, ph := range r.Journal.Phones {
				names.add(ph.Device, ph.Label)
			}
		}
	}
	return names
}

// meshPairCounts is what one device's journal says about its link to one
// other device over the window.
type meshPairCounts struct {
	drops, pathChanges, unanswered, slow, pauses, floods int
	// moves counts path changes by why the link moved.
	moves map[string]int
	last  kongproto.LinkJournalEntry
}

func countMeshJournal(j kongproto.MeshJournal, names meshNames, from int64) map[string]*meshPairCounts {
	pairs := map[string]*meshPairCounts{}
	get := func(device string) *meshPairCounts {
		k := names.of(device)
		if pairs[k] == nil {
			pairs[k] = &meshPairCounts{}
		}
		return pairs[k]
	}
	for _, e := range j.Links {
		count := max(e.Count, 1)
		if max(e.LastAtMs, e.AtMs) < from {
			continue
		}
		pc := get(e.Device)
		switch e.Event {
		case "down":
			pc.drops += count
		case "path_changed":
			pc.pathChanges += count
			if pc.moves == nil {
				pc.moves = map[string]int{}
			}
			pc.moves[firstNonEmpty(e.Reason, "unexplained")] += count
		case "paused":
			pc.pauses += count
		case "flood_detected":
			pc.floods += count
		}
		if e.Event != "flood_detected" && e.Event != "paused" {
			pc.last = e
		}
	}
	for _, e := range j.Requests {
		if e.AtMs < from {
			continue
		}
		pc := get(e.Device)
		if e.Outcome == "ok" {
			pc.slow++
		} else {
			pc.unanswered++
		}
	}
	return pairs
}

// writeMeshDoctor prints every pair each computer and each phone reported:
// state, path, delay, loss, then drops, path changes, hung and slow
// requests, and floods over the window; then the requests that stalled or
// failed, newest first, each with its pair, method and path.
func writeMeshDoctor(w io.Writer, reports []meshComputerReport, now time.Time, since time.Duration) {
	names := collectMeshNames(reports)
	from := now.Add(-since).UnixMilli()
	fmt.Fprintf(w, "Kong mesh doctor, last %s\n", shortDuration(since))
	type stalled struct {
		from string
		e    kongproto.RequestJournalEntry
	}
	var stalls []stalled
	for _, r := range reports {
		fmt.Fprintln(w)
		label := firstNonEmpty(r.Label, names.of(r.HostID))
		if r.Error != "" && r.Stats == nil {
			fmt.Fprintf(w, "%s: not read (%s)\n", label, r.Error)
			continue
		}
		fmt.Fprintf(w, "%s\n", label)
		if r.Error != "" {
			fmt.Fprintf(w, "  journal not read (%s)\n", r.Error)
		}
		var counts map[string]*meshPairCounts
		if r.Journal != nil {
			counts = countMeshJournal(r.Journal.Self, names, from)
			for _, e := range r.Journal.Self.Requests {
				if e.AtMs >= from {
					stalls = append(stalls, stalled{label, e})
				}
			}
		}
		shown := map[string]bool{}
		for _, p := range r.Stats.Peers {
			name := p.Label
			if id := firstNonEmpty(p.DeviceKey, p.HostID); id != "" {
				name = names.of(id)
			}
			shown[name] = true
			fmt.Fprintf(w, meshPairRow, name, meshLiveText(p), counts[name].text())
			writeMeshPaths(w, p.Link.Paths)
		}
		for _, name := range sortedPairNames(counts) {
			if !shown[name] {
				shown[name] = true
				fmt.Fprintf(w, meshPairRow, name, "not linked now", counts[name].text())
			}
		}
		if len(shown) == 0 {
			fmt.Fprintln(w, "  no other devices")
		}
		if r.Journal == nil {
			continue
		}
		for _, ph := range r.Journal.Phones {
			phLabel := firstNonEmpty(ph.Label, names.of(ph.Device))
			fmt.Fprintf(w, "\n%s (phone, journal from %s ago, via %s)\n", phLabel, shortDuration(now.Sub(time.UnixMilli(ph.UploadedAtMs)).Round(time.Second)), label)
			phCounts := countMeshJournal(ph, names, from)
			for _, name := range sortedPairNames(phCounts) {
				fmt.Fprintf(w, meshPairRow, name, meshJournalStateText(phCounts[name].last), phCounts[name].text())
			}
			for _, e := range ph.Requests {
				if e.AtMs >= from {
					stalls = append(stalls, stalled{phLabel, e})
				}
			}
		}
	}
	fmt.Fprintln(w)
	if len(stalls) == 0 {
		fmt.Fprintln(w, "No request stalled or failed.")
		return
	}
	sort.Slice(stalls, func(i, k int) bool { return stalls[i].e.AtMs > stalls[k].e.AtMs })
	fmt.Fprintln(w, "Requests that stalled or failed, newest first")
	for _, s := range stalls {
		e := s.e
		took := (time.Duration(e.DurationMs) * time.Millisecond).Round(100 * time.Millisecond).String()
		if e.DeadlineMs > 0 {
			took += " of " + (time.Duration(e.DeadlineMs) * time.Millisecond).Round(100*time.Millisecond).String()
		}
		fmt.Fprintf(w, "  %s  %s → %s  %s (%s)  %s  %s  %s%s\n",
			time.UnixMilli(e.AtMs).Format("15:04:05"), s.from, names.of(e.Device), e.Method, e.Lane, took, e.Outcome, firstNonEmpty(e.Path, "no path"), requestTimingText(e))
	}
}

// requestTimingText says where a request's time went: its wait for its
// lane, when its reply started, how long the other device's handler ran,
// and how much the reply carried.
func requestTimingText(e kongproto.RequestJournalEntry) string {
	ms := func(v int64) string {
		return (time.Duration(v) * time.Millisecond).Round(100 * time.Millisecond).String()
	}
	var parts []string
	if e.QueuedMs >= 100 {
		parts = append(parts, "queued "+ms(e.QueuedMs))
	}
	switch {
	case e.ReplyStartMs > 0:
		parts = append(parts, "reply at "+ms(e.ReplyStartMs))
	case e.Outcome != "ok":
		parts = append(parts, "no reply")
	}
	if e.HandlerMs > 0 {
		parts = append(parts, "handler "+ms(e.HandlerMs))
	}
	if e.ReplyBytes > 0 {
		parts = append(parts, byteCount(e.ReplyBytes))
	}
	if len(parts) == 0 {
		return ""
	}
	return "  (" + strings.Join(parts, ", ") + ")"
}

func byteCount(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// shortDuration drops the zero minutes and seconds: "1h", "30m", "1h30m".
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func sortedPairNames(m map[string]*meshPairCounts) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// meshPairRow prints one pair: the other device, where the link stands, and
// what the journal counted.
const meshPairRow = "  ↔ %-20s %-35s %s\n"

func meshLiveText(p kongrpc.MeshPeerLinkStats) string {
	switch {
	case p.Link.Connected:
		return meshUpText(firstNonEmpty(p.Link.PathKind, p.Link.Transport), int64(p.Link.RTTMs), p.Link.LossPermille)
	case p.Connecting:
		return "connecting"
	default:
		return "down"
	}
}

// writeMeshPaths lists a link's paths under its row: the one this side
// sends on first and starred, then the live ones by delay, then the silent.
func writeMeshPaths(w io.Writer, paths []kongrpc.MeshPathStats) {
	ps := slices.Clone(paths)
	sort.SliceStable(ps, func(i, k int) bool {
		if ps[i].Selected != ps[k].Selected {
			return ps[i].Selected
		}
		if ps[i].Alive != ps[k].Alive {
			return ps[i].Alive
		}
		return ps[i].RTTMs < ps[k].RTTMs
	})
	for _, p := range ps {
		mark := " "
		if p.Selected {
			mark = "*"
		}
		state := fmt.Sprintf("%6s  loss %4.1f%%", fmt.Sprintf("%d ms", p.RTTMs), float64(p.LossPermille)/10)
		if !p.Alive {
			state = "silent"
		}
		fmt.Fprintf(w, "      %s %-8s %-36s %s\n", mark, p.Kind, p.Addr, state)
	}
}

func meshUpText(path string, rttMs, lossPermille int64) string {
	return fmt.Sprintf("up   %-8s %6s  loss %4.1f%%", path, fmt.Sprintf("%d ms", rttMs), float64(lossPermille)/10)
}

// meshJournalStateText is where a phone's link stood at its last journaled
// event.
func meshJournalStateText(e kongproto.LinkJournalEntry) string {
	if e.State == "" {
		return ""
	}
	if e.State != "up" || e.Path == "" {
		return e.State
	}
	return meshUpText(e.Path, e.RTTMs, e.LossPermille)
}

func (c *meshPairCounts) text() string {
	if c == nil {
		return ""
	}
	var parts []string
	add := func(n int, what string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", what, n))
		}
	}
	add(c.drops, "drops")
	if c.pathChanges > 0 {
		reasons := make([]string, 0, len(c.moves))
		for r := range c.moves {
			reasons = append(reasons, r)
		}
		sort.Slice(reasons, func(i, k int) bool {
			if c.moves[reasons[i]] != c.moves[reasons[k]] {
				return c.moves[reasons[i]] > c.moves[reasons[k]]
			}
			return reasons[i] < reasons[k]
		})
		for i, r := range reasons {
			reasons[i] = fmt.Sprintf("%s %d", r, c.moves[r])
		}
		parts = append(parts, fmt.Sprintf("path changes %d (%s)", c.pathChanges, strings.Join(reasons, ", ")))
	}
	add(c.unanswered, "hung")
	add(c.slow, "slow")
	add(c.pauses, "paused")
	add(c.floods, "floods")
	return strings.Join(parts, ", ")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
