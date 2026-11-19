package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

const swarmBoardGoldenSplitPct float32 = 61.8

type swarmScreenshotEntry struct {
	Seq     int64
	Path    string
	Caption string
}

type swarmBoardUIState struct {
	scroll              ui.ScrollState
	pinnedBottom        bool
	inited              bool
	lastContentSeq      uint64
	lastMaxY            float32
	lastRenderedScrollY float32
	modeSeg             int
	jumpSeqInput        string
	highlightSeq        int64
	pendingJumpSeq      int64
	postDraft           string
	sliderVal           float64
	sliderPos           float32
	sliderDragging      bool
	dismissedSwarmID    string
	modelPickerMember   string
	contentHandle       ui.Handle
	sliderHandle        ui.Handle
	seqHandles          map[int64]ui.Handle
	imgCache            map[string]ui.ImageSource
}

func (a *app) ensureSwarmBoardUIState(sessionID string) *swarmBoardUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.swarmBoardUI == nil {
		sv.swarmBoardUI = &swarmBoardUIState{
			pinnedBottom: true,
			inited:       true,
			sliderVal:    0.5,
			sliderPos:    0.5,
			seqHandles:   make(map[int64]ui.Handle),
			imgCache:     make(map[string]ui.ImageSource),
		}
	}
	return sv.swarmBoardUI
}

// findSwarmBoardBlockInWindow returns an existing blockKindSwarmBoard owned by sessionID in win.
func (a *app) findSwarmBoardBlockInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	if win == nil || sessionID == "" {
		return nil
	}
	wl := a.ensureLayout()
	var ids []string
	for _, layer := range win.Layers {
		collectLeafBlockIDs(layer.Layout, &ids)
	}
	for _, id := range ids {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindSwarmBoard && (blk.OwnerSessionID == sessionID || blk.SessionID == sessionID) {
			return blk
		}
	}
	return nil
}

// ensureSwarmBoardSplitOpen opens a blockKindSwarmBoard beside chatBlockID at a 61.8% : 38.2% split.
func (a *app) ensureSwarmBoardSplitOpen(chatBlockID, sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if chatBlockID != "" {
		for _, w := range wl.Windows {
			var wIDs []string
			for _, l := range w.Layers {
				collectLeafBlockIDs(l.Layout, &wIDs)
			}
			for _, id := range wIDs {
				if id == chatBlockID {
					win = w
					break
				}
			}
		}
	}
	if win == nil {
		return ""
	}
	if existing := a.findSwarmBoardBlockInWindow(win, sessionID); existing != nil {
		st := a.ensureSwarmBoardUIState(sessionID)
		st.dismissedSwarmID = ""
		a.invalidateAllWindows()
		return existing.ID
	}
	targetChatID := chatBlockID
	if targetChatID == "" {
		var ids []string
		for _, layer := range win.Layers {
			collectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
				targetChatID = blk.ID
				break
			}
		}
	}
	if targetChatID == "" {
		return ""
	}
	newID := wl.splitBlockSideWithPercent(targetChatID, "right", blockKindSwarmBoard, swarmBoardGoldenSplitPct)
	if newID == "" {
		return ""
	}
	if newBlk := wl.Blocks[newID]; newBlk != nil {
		newBlk.Companion = true
		newBlk.SessionID = sessionID
		newBlk.OwnerSessionID = sessionID
		newBlk.OwnerChatBlockID = targetChatID
		if chatBlk := wl.Blocks[targetChatID]; chatBlk != nil {
			newBlk.ServerID = chatBlk.ServerID
			newBlk.ProjectID = chatBlk.ProjectID
		}
	}
	st := a.ensureSwarmBoardUIState(sessionID)
	st.dismissedSwarmID = ""
	a.invalidateAllWindows()
	return newID
}

// maybeAutoOpenSwarmBoardSplit opens the 61.8% : 38.2% Swarm Board automatically
// when a Swarm becomes active for a session currently visible in an agent-chat pane.
func (a *app) maybeAutoOpenSwarmBoardSplit(sessionID, swarmID string) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(swarmID) == "" {
		return
	}
	st := a.ensureSwarmBoardUIState(sessionID)
	if st.dismissedSwarmID == swarmID {
		return
	}
	wl := a.ensureLayout()
	for _, win := range wl.Windows {
		if a.findSwarmBoardBlockInWindow(win, sessionID) != nil {
			return
		}
		var ids []string
		for _, layer := range win.Layers {
			collectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && !blk.Companion && blk.SessionID == sessionID {
				a.ensureSwarmBoardSplitOpen(blk.ID, sessionID)
				return
			}
		}
	}
}

func (a *app) closeSwarmBoardBlock(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindSwarmBoard {
		return
	}
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	if sessID != "" {
		if sv := a.agent.sessions[sessID]; sv != nil && sv.swarmBoard != nil {
			st := a.ensureSwarmBoardUIState(sessID)
			st.dismissedSwarmID = sv.swarmBoard.SwarmID
		}
	}
}

func (a *app) swarmBoardJumpToSeq(sessionID string, seq int64) {
	if sessionID == "" || seq <= 0 {
		return
	}
	st := a.ensureSwarmBoardUIState(sessionID)
	st.highlightSeq = seq
	st.pendingJumpSeq = seq
	st.pinnedBottom = false
	a.invalidateAllWindows()
}

// extractSwarmScreenshots parses both structured ScreenshotPath fields and
// inline "Screenshot: <path> | <caption>" lines from board messages.
func extractSwarmScreenshots(messages []agentsvc.SwarmBoardMessage) []swarmScreenshotEntry {
	var out []swarmScreenshotEntry
	seen := make(map[string]bool)
	add := func(seq int64, rawPath, caption string) {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			return
		}
		key := fmt.Sprintf("%d:%s", seq, p)
		if seen[key] {
			return
		}
		seen[key] = true
		capText := strings.TrimSpace(caption)
		if capText == "" {
			capText = filepath.Base(p)
		}
		out = append(out, swarmScreenshotEntry{
			Seq:     seq,
			Path:    p,
			Caption: capText,
		})
	}
	for _, m := range messages {
		if strings.TrimSpace(m.ScreenshotPath) != "" {
			add(m.Seq, m.ScreenshotPath, m.ScreenshotTitle)
		}
		for _, line := range strings.Split(m.Text, "\n") {
			trimmed := strings.TrimSpace(line)
			if len(trimmed) < len("Screenshot:") {
				continue
			}
			if !strings.EqualFold(trimmed[:len("Screenshot:")], "Screenshot:") {
				continue
			}
			body := strings.TrimSpace(trimmed[len("Screenshot:"):])
			pathPart, capPart, _ := strings.Cut(body, "|")
			add(m.Seq, pathPart, capPart)
		}
	}
	return out
}

func (a *app) triggerSwarmSetMode(sessionID, mode string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "strict" {
		mode = "adaptive"
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.swarmBoard != nil {
		if sv.swarmBoard.Plan == nil {
			sv.swarmBoard.Plan = &agentsvc.SwarmPlan{}
		}
		sv.swarmBoard.Plan.Mode = mode
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmSetMode(sessionID, mode, nil)
	}
}

func (a *app) triggerSwarmStop(sessionID string) {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.swarmBoard != nil {
		sv.swarmBoard = nil
		sv.contentSeq++
	}
	wl := a.ensureLayout()
	for _, win := range wl.Windows {
		if sb := a.findSwarmBoardBlockInWindow(win, sessionID); sb != nil {
			wl.closeBlock(sb.ID)
		}
	}
	a.invalidateAllWindows()
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmStop(sessionID, nil)
	}
}

func (a *app) triggerSwarmPost(sessionID, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmPost(sessionID, text, nil)
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.swarmBoard == nil {
		return
	}
	nextSeq := sv.swarmBoard.LastSeq + 1
	a.applyAgentSwarmBoardDelta(sessionID, agentsvc.SwarmBoardDelta{
		SwarmID: sv.swarmBoard.SwarmID,
		LastSeq: nextSeq,
		Messages: []agentsvc.SwarmBoardMessage{{
			Seq:         nextSeq,
			SwarmID:     sv.swarmBoard.SwarmID,
			Sender:      "user",
			Kind:        "message",
			Text:        text,
			CreatedAtMs: time.Now().UnixMilli(),
		}},
	})
	a.invalidateAllWindows()
}

func (a *app) triggerSwarmMemberKill(sessionID, name string) {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.swarmBoard != nil {
		for i := range sv.swarmBoard.Members {
			if sv.swarmBoard.Members[i].Name == name {
				sv.swarmBoard.Members[i].DerivedStatus = "killed"
				break
			}
		}
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberKill(sessionID, name, nil)
	}
}

func (a *app) triggerSwarmMemberModel(sessionID, name, profileID string) {
	sv := a.agent.ensureSessionView(sessionID)
	var picked agentsvc.ExecutionProfile
	for _, prof := range a.executionProfilesList() {
		if prof.ID == profileID {
			picked = prof
			break
		}
	}
	if sv.swarmBoard != nil && picked.ID != "" {
		for i := range sv.swarmBoard.Members {
			if sv.swarmBoard.Members[i].Name == name {
				sv.swarmBoard.Members[i].Profile = picked.Clone()
				break
			}
		}
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmMemberModel(sessionID, name, profileID, picked.Model, picked.Effort, nil)
	}
}

func swarmMemberStatusLabel(tx locales.Messages, status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "working":
		return tx.SwarmBoardMemberWorking()
	case "waiting", "waiting_on_coordinator":
		return tx.SwarmBoardMemberWaiting()
	case "done":
		return tx.SwarmBoardMemberDone()
	case "stopped":
		return tx.SwarmBoardMemberStopped()
	case "killed":
		return tx.SwarmBoardMemberKilled()
	default:
		return tx.SwarmBoardMemberIdle()
	}
}

// renderSwarmMemberPixelSprite draws an HD-2D 8x8 pixel-art character sprite
// distinct per archetype/role and live state. Strictly obeys Animation Style: Off
// (zero c.After timers and zero idle redraws when disableMotion is true).
func renderSwarmMemberPixelSprite(
	c *ui.Context, size float32, dark bool, p uiPalette,
	role, archetype, status string, disableMotion bool,
) ui.Element {
	primary, secondary, tertiary := pixelAccents(dark, p)
	bodyColor := primary
	accentColor := tertiary
	switch {
	case strings.EqualFold(role, "coordinator"):
		bodyColor = p.Accent
		accentColor = p.Warning
	case strings.EqualFold(archetype, "verify") || strings.EqualFold(role, "verifier"):
		bodyColor = p.Success
		accentColor = tertiary
	case strings.EqualFold(archetype, "research"):
		bodyColor = tertiary
		accentColor = primary
	case strings.EqualFold(archetype, "complex_module"):
		bodyColor = secondary
		accentColor = p.Accent
	case strings.EqualFold(archetype, "scoped_edit"):
		bodyColor = primary
		accentColor = p.Success
	}
	if strings.EqualFold(status, "killed") || strings.EqualFold(status, "stopped") {
		bodyColor = p.Muted.Alpha(0.55)
		accentColor = p.Muted.Alpha(0.4)
	} else if strings.EqualFold(status, "needs_you") {
		accentColor = p.Warning
	}

	// Distinct 8x8 HD-2D sprite silhouettes per archetype/role.
	var grid [8]string
	switch {
	case strings.EqualFold(role, "coordinator"):
		// Crowned tactician silhouette.
		grid = [8]string{
			".A.AA.A.",
			"..BBBB..",
			".BEEEEB.",
			".BBBBBB.",
			"..BBBB..",
			".ABBBBA.",
			"..B..B..",
			".B....B.",
		}
	case strings.EqualFold(archetype, "verify") || strings.EqualFold(role, "verifier"):
		// Shielded sentinel silhouette.
		grid = [8]string{
			"..AAAA..",
			".ABBBBA.",
			".BEEEEB.",
			".BBBBBB.",
			"AABBBBAA",
			".ABBBBA.",
			"..B..B..",
			"..B..B..",
		}
	case strings.EqualFold(archetype, "research"):
		// Scout with visor silhouette.
		grid = [8]string{
			"..BBBB..",
			".BAAAAB.",
			".BEEEEB.",
			"..BBBB..",
			".BBBBBB.",
			"..B..B..",
			".B....B.",
			"........",
		}
	case strings.EqualFold(archetype, "complex_module"):
		// Dual-crest architect silhouette.
		grid = [8]string{
			"A..BB..A",
			".ABBBBA.",
			".BEEEEB.",
			".BBBBBB.",
			"BBBBBBBB",
			".ABBBBA.",
			"..B..B..",
			".B....B.",
		}
	default:
		// Scoped editor / builder silhouette.
		grid = [8]string{
			"..BBBB..",
			".BBBBBB.",
			".BEEEEB.",
			"..BBBB..",
			".ABBBBA.",
			".BBBBBB.",
			"..B..B..",
			"..B..B..",
		}
	}

	bob := float32(0)
	spark := false
	isWorking := strings.EqualFold(status, "working")
	if isWorking && !disableMotion {
		tick := (c.Now().UnixMilli() / 320) % 2
		if tick == 1 {
			bob = -1.0
			spark = true
		}
		c.After(320 * time.Millisecond)
	}

	eyeColor := ui.RGB(245, 250, 255)
	if !dark {
		eyeColor = ui.RGB(25, 32, 46)
	}

	el := ui.Box(c).Size(size, size).Shrink(0)
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		cell := r.W / 8
		px := max(float32(1.2), cell*0.88)
		off := (cell - px) * 0.5
		for row := 0; row < 8; row++ {
			for col := 0; col < 8; col++ {
				var colr ui.Color
				switch grid[row][col] {
				case 'B':
					colr = bodyColor
				case 'A':
					colr = accentColor
					if spark {
						colr = accentColor.Mix(ui.RGB(255, 255, 255), 0.35)
					}
				case 'E':
					colr = eyeColor
				default:
					continue
				}
				pt.Fill(ui.Rect{
					X: r.X + float32(col)*cell + off,
					Y: r.Y + float32(row)*cell + off + bob,
					W: px,
					H: px,
				}, colr, 0)
			}
		}
	})
	return el
}

func (a *app) renderSwarmBoardBlock(
	c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics,
	blk *UIBlock, fadeContent bool, paneW float32,
) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	disableMotion := a.pillMotionDisabled(c)
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	sv := a.agent.ensureSessionView(sessID)
	vb := sv.swarmBoard
	st := a.ensureSwarmBoardUIState(sessID)

	root := ui.Column(c.Key("swarm-board-root-"+blk.ID)).Fill().MinWidth(0)
	if fadeContent {
		root.Opacity(0.85)
	}
	root.Children(func() {
		if vb == nil {
			ui.Column(c).Fill().Center().Padding(16).Gap(6).Children(func() {
				ui.Text(c, tx.SwarmBoardTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.SwarmBoardEmptyMessages()).FontSize(12).TextColor(tones.Secondary)
			})
			return
		}

		// 1. Header: Plan goal + Adaptive/Strict mode switch + End collaboration.
		mode := "adaptive"
		goalTitle := tx.SwarmBoardTitle()
		if vb.Plan != nil {
			if strings.TrimSpace(vb.Plan.Goal) != "" {
				goalTitle = strings.TrimSpace(vb.Plan.Goal)
			}
			if strings.EqualFold(vb.Plan.Mode, "strict") {
				mode = "strict"
			}
		}
		ui.Column(c.Key("swarm-hdr-"+blk.ID)).FillWidth().Padding(10, 12, 8, 12).Gap(8).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, goalTitle).FontSize(13).FontWeight(600).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				endBtn := ui.ButtonBase(c.Key("swarm-end-btn-"+blk.ID)).
					Height(24).Padding(0, 8).Radius(6).Center().Shrink(0).
					Background(p.Danger.Alpha(0.12)).Border(1, p.Danger.Alpha(0.32)).
					Label(tx.SwarmBoardEndAction())
				endBtn.Children(func() {
					ui.Text(c, tx.SwarmBoardEndAction()).FontSize(11).FontWeight(500).TextColor(p.Danger).SingleLine()
				})
				endBtn.OnClick(func() {
					a.triggerSwarmStop(sessID)
				})
			})

			ui.Row(c.Key("swarm-mode-row-"+blk.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				st.modeSeg = 0
				if mode == "strict" {
					st.modeSeg = 1
				}
				a.segmented(c.Key("swarm-mode-seg-"+blk.ID), &st.modeSeg, tx.SwarmBoardModeAdaptive(), tx.SwarmBoardModeStrict()).
					Width(156).Label(tx.SwarmBoardTitle()).
					OnChange(func() {
						if st.modeSeg == 1 {
							a.triggerSwarmSetMode(sessID, "strict")
						} else {
							a.triggerSwarmSetMode(sessID, "adaptive")
						}
					})

				// #seq jump input.
				ui.Row(c.Key("swarm-seq-jump-"+blk.ID)).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("swarm-seq-input-"+blk.ID), &st.jumpSeqInput).
						Placeholder(tx.SwarmBoardJumpSeqPlaceholder()).
						Width(64).Height(26).FontSize(11.5).Radius(6)
					settingsButton(c, "swarm-seq-go-"+blk.ID, p, tx.SwarmBoardJumpSeqAction()).OnClick(func() {
						raw := strings.TrimPrefix(strings.TrimSpace(st.jumpSeqInput), "#")
						if seq, err := strconv.ParseInt(raw, 10, 64); err == nil && seq > 0 {
							a.swarmBoardJumpToSeq(sessID, seq)
						}
					})
				})
			})
		})

		// 2. Strictly separated alerts: Needs you banner vs calm Waiting on @coordinator indicator.
		if reason := strings.TrimSpace(vb.NeedsYouReason); reason != "" {
			ui.Row(c.Key("swarm-needs-you-banner-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).
				Background(p.Warning.Alpha(0.14)).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Padding(2, 6).Radius(4).Background(p.Warning).Shrink(0).Children(func() {
					ui.Text(c, tx.SwarmBoardNeedsYou()).FontSize(10.5).FontWeight(600).TextColor(ui.RGB(20, 20, 20)).SingleLine()
				})
				ui.Text(c, reason).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0)
			})
		}
		if len(vb.WaitingOnCoordinator) > 0 {
			waitText := tx.SwarmBoardWaitingCoordFmt(strings.Join(vb.WaitingOnCoordinator, ", "))
			ui.Row(c.Key("swarm-waiting-coord-"+blk.ID)).FillWidth().Padding(6, 12).Gap(6).
				Background(p.SurfaceSubtle.Mix(p.Text, 0.03)).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(tones.Tertiary).Shrink(0)
				ui.Text(c, waitText).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}

		// 3. Roster bar with HD-2D pixel-art character sprites + model/kill actions.
		if len(vb.Members) > 0 {
			a.renderSwarmRosterBar(c, t, p, tones, tx, blk, sessID, vb, st, disableMotion)
		}

		// 4. Screenshot comparison slider (when 2+ screenshots) or single preview (when 1).
		shots := extractSwarmScreenshots(vb.Messages)
		if len(shots) > 0 {
			a.renderSwarmScreenshotsPanel(c, t, p, tones, tx, blk, st, shots)
		}

		// 5. #seq-indexed jumpable message log built on TrackScroll with frame-zero unpinning.
		a.renderSwarmMessageLog(c, t, p, tones, tx, blk, sv, vb, st)

		// 6. Board post composer footer.
		ui.Box(c).FillWidth().Height(1).Background(p.Border)
		ui.Row(c.Key("swarm-post-bar-"+blk.ID)).FillWidth().Padding(8, 10).Gap(6).
			AlignItems(ui.Center).Children(func() {
			ui.TextInput(c.Key("swarm-post-input-"+blk.ID), &st.postDraft).
				Placeholder(tx.SwarmBoardPostPlaceholder()).
				Height(28).Grow(1).FontSize(12).Radius(6)
			sendBtn := ui.Button(c.Key("swarm-post-send-"+blk.ID), tx.SwarmBoardPostAction()).
				Height(28).Padding(0, 10).Radius(6).FontSize(12)
			sendBtn.OnClick(func() {
				if strings.TrimSpace(st.postDraft) != "" {
					draft := st.postDraft
					st.postDraft = ""
					a.triggerSwarmPost(sessID, draft)
				}
			})
		})
	})
}

func swarmArchetypeLabel(tx locales.Messages, archetype string) string {
	switch strings.ToLower(strings.TrimSpace(archetype)) {
	case "research":
		return tx.SchedProfilesSlotResearcher()
	case "scoped_edit":
		return tx.SchedProfilesSlotExecutor()
	case "complex_module":
		return tx.SchedProfilesSlotPlanner() + " · " + tx.SchedProfilesSlotExecutor()
	case "verify":
		return tx.SchedProfilesSlotVerifier()
	default:
		return strings.TrimSpace(archetype)
	}
}

func swarmStatusColors(p uiPalette, tones agentTones, status string) (ui.Color, ui.Color) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "working":
		return p.Success, p.Success.Alpha(0.14)
	case "waiting", "waiting_on_coordinator":
		return p.Warning, p.Warning.Alpha(0.14)
	case "needs_you":
		return p.Danger, p.Danger.Alpha(0.14)
	case "done":
		return p.Accent, p.Accent.Alpha(0.14)
	default:
		return tones.Secondary, p.Text.Alpha(0.07)
	}
}

func stripSwarmScreenshotLines(raw string) (string, []string) {
	lines := strings.Split(raw, "\n")
	kept := make([]string, 0, len(lines))
	var captions []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(trimmed), "screenshot:") {
			rest := strings.TrimSpace(trimmed[len("screenshot:"):])
			caption := rest
			if _, capPart, ok := strings.Cut(rest, "|"); ok && strings.TrimSpace(capPart) != "" {
				caption = strings.TrimSpace(capPart)
			}
			if caption != "" {
				captions = append(captions, caption)
			}
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), captions
}

func (a *app) renderSwarmRosterBar(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, sessID string, vb *agentSwarmBoardView, st *swarmBoardUIState, disableMotion bool,
) {
	profiles := a.executionProfilesList()
	ui.Column(c.Key("swarm-roster-"+blk.ID)).FillWidth().Padding(6, 12, 8, 12).Gap(5).Children(func() {
		for _, member := range vb.Members {
			m := member
			statusFg, statusBg := swarmStatusColors(p, tones, m.DerivedStatus)
			card := ui.Row(c.Key("swarm-member-"+m.Name+"-"+blk.ID)).
				FillWidth().Padding(6, 9).Radius(8).Gap(8).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.03)).Border(1, p.Border)
			card.Children(func() {
				renderSwarmMemberPixelSprite(c, 22, t.Dark, p, m.Role, m.Archetype, m.DerivedStatus, disableMotion)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Text(c, "@"+m.Name).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Box(c).Padding(1, 6).Radius(99).Background(statusBg).Shrink(0).Children(func() {
							ui.Text(c, swarmMemberStatusLabel(tx, m.DerivedStatus)).FontSize(10).FontWeight(500).TextColor(statusFg).SingleLine()
						})
					})
					meta := m.Profile.Model
					if meta == "" {
						meta = m.Profile.ID
					}
					if arch := swarmArchetypeLabel(tx, m.Archetype); arch != "" {
						if meta != "" {
							meta = arch + " · " + meta
						} else {
							meta = arch
						}
					}
					if meta != "" {
						ui.Text(c, meta).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
					}
				})

				if !strings.EqualFold(m.Role, "coordinator") && !strings.EqualFold(m.DerivedStatus, "killed") {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
						switchBtn := ui.ButtonBase(c.Key("swarm-member-model-"+m.Name+"-"+blk.ID)).
							Height(22).Padding(0, 7).Radius(5).Center().
							Background(p.Text.Alpha(0.05)).Border(1, p.Border).
							Label(tx.SwarmBoardMemberSwitchModel()).Tooltip(tx.SwarmBoardMemberSwitchModel())
						switchBtn.Children(func() {
							ui.Text(c, tx.SwarmBoardMemberSwitchModel()).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						})
						switchBtn.OnClick(func() {
							if len(profiles) > 0 {
								nextIdx := 0
								for i, pr := range profiles {
									if pr.ID == m.Profile.ID {
										nextIdx = (i + 1) % len(profiles)
										break
									}
								}
								a.triggerSwarmMemberModel(sessID, m.Name, profiles[nextIdx].ID)
							}
						})

						killBtn := ui.ButtonBase(c.Key("swarm-member-kill-"+m.Name+"-"+blk.ID)).
							Height(22).Padding(0, 7).Radius(5).Center().
							Background(p.Danger.Alpha(0.10)).Border(1, p.Danger.Alpha(0.28)).
							Label(tx.SwarmBoardMemberKill()).Tooltip(tx.SwarmBoardMemberKill())
						killBtn.Children(func() {
							ui.Text(c, tx.SwarmBoardMemberKill()).FontSize(10.5).FontWeight(500).TextColor(p.Danger).SingleLine()
						})
						killBtn.OnClick(func() {
							a.triggerSwarmMemberKill(sessID, m.Name)
						})
					})
				}
			})
		}
	})
}

func (a *app) loadSwarmScreenshotImage(st *swarmBoardUIState, path string) ui.ImageSource {
	if st == nil || path == "" {
		return nil
	}
	if img, ok := st.imgCache[path]; ok {
		return img
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		st.imgCache[path] = nil
		return nil
	}
	src, err := ui.DecodeBitmap(data)
	if err != nil {
		st.imgCache[path] = nil
		return nil
	}
	st.imgCache[path] = src
	return src
}

func (a *app) renderSwarmScreenshotsPanel(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, st *swarmBoardUIState, shots []swarmScreenshotEntry,
) {
	if st.sliderPos < 0.05 || st.sliderPos > 0.95 {
		st.sliderPos = 0.5
	}
	ui.Column(c.Key("swarm-screenshots-"+blk.ID)).FillWidth().Padding(8, 12).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SwarmBoardScreenshotsTitle()).FontSize(11.5).FontWeight(600).TextColor(p.Text)
			if len(shots) >= 2 {
				ui.Text(c, tx.SwarmBoardSliderBefore()+" / "+tx.SwarmBoardSliderAfter()).FontSize(10.5).TextColor(tones.Tertiary)
			}
		})

		if len(shots) == 1 {
			shot := shots[0]
			src := a.loadSwarmScreenshotImage(st, shot.Path)
			box := ui.Box(c.Key("swarm-shot-single-"+blk.ID)).FillWidth().Height(92).Radius(6).
				Background(p.SurfaceSubtle.Mix(p.Text, 0.05)).Border(1, p.Border).Clip()
			box.Children(func() {
				if src != nil {
					ui.Image(c, src).Fill().Fit(ui.Cover)
				}
			})
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, shot.Caption).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				ui.Text(c, fmt.Sprintf("#%d", shot.Seq)).FontSize(10.5).TextColor(tones.Tertiary).SingleLine()
			})
			return
		}

		// 2+ screenshots: interactive before/after drag comparison slider.
		before := shots[len(shots)-2]
		after := shots[len(shots)-1]
		beforeSrc := a.loadSwarmScreenshotImage(st, before.Path)
		afterSrc := a.loadSwarmScreenshotImage(st, after.Path)

		if st.sliderVal < 0.05 || st.sliderVal > 0.95 {
			st.sliderVal = 0.5
		}
		slider := ui.SliderBase(c.Key("swarm-screenshot-slider-"+blk.ID), &st.sliderVal, 0.05, 0.95).
			Step(0.01).FocusRing(false).FillWidth().Height(112).Radius(8).
			Background(p.SurfaceSubtle.Mix(p.Text, 0.05)).Border(1, p.Border).Clip().
			Bind(&st.sliderHandle).Label(tx.SwarmBoardSliderCompare())

		// Rely solely on ui.SliderBase's native pointer tracking so drag stays 1:1.
		st.sliderPos = float32(st.sliderVal)

		beforeTint := p.SurfaceSubtle.Mix(p.Warning, 0.14)
		afterTint := p.SurfaceSubtle.Mix(p.Accent, 0.16)
		dividerColor := ui.RGB(255, 255, 255)
		if !t.Dark {
			dividerColor = p.Accent
		}

		slider.Children(func() {
			// Full-bleed After layer underneath.
			ui.Box(c).Absolute().Left(0).Top(0).Fill().Background(afterTint).IgnoreInput(true).Children(func() {
				if afterSrc != nil {
					ui.Image(c, afterSrc).Fill().Fit(ui.Cover).IgnoreInput(true)
				}
			})
			// Clipped Before layer on the left up to sliderPos%.
			ui.Box(c).Absolute().Left(0).Top(0).WidthPercent(st.sliderPos*100).FillHeight().
				Background(beforeTint).Clip().IgnoreInput(true).Children(func() {
				if beforeSrc != nil {
					ui.Image(c, beforeSrc).Fill().Fit(ui.Cover).IgnoreInput(true)
				}
			})
			// Vertical wipe divider line + center handle knob rendered on top.
			ui.Box(c).Absolute().LeftPercent(st.sliderPos*100).Top(0).FillHeight().Width(2).
				Translate(-1, 0).Background(dividerColor).IgnoreInput(true)
			ui.Box(c).Absolute().LeftPercent(st.sliderPos*100).TopPercent(50).Size(16, 22).
				Translate(-8, -11).Radius(8).Background(dividerColor).
				Border(1, ui.RGBA(0, 0, 0, 0.25)).Center().IgnoreInput(true).Children(func() {
				ui.Text(c, "↔").FontSize(10).FontWeight(700).TextColor(ui.RGB(20, 24, 34)).SingleLine()
			})
		})

		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Gap(8).Children(func() {
			ui.Text(c, tx.SwarmBoardSliderBefore()+": "+before.Caption).FontSize(10.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, tx.SwarmBoardSliderAfter()+": "+after.Caption).FontSize(10.5).TextColor(p.Accent).SingleLine().Ellipsis("…")
		})
	})
}

func (a *app) renderSwarmMessageLog(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, sv *agentSessionView, vb *agentSwarmBoardView, st *swarmBoardUIState,
) {
	// TrackScroll frame-zero unpinning contract:
	// - Unpin immediately on any upward scroll (> 1pt) from mouse wheel, small trackpad swipe, or scrollbar drag.
	// - Only write math.MaxFloat32 when pinnedBottom && !st.scroll.Active() && followBottom.
	prevMaxY := st.lastMaxY
	maxYGrewWhilePinned := st.pinnedBottom && st.scroll.MaxY > prevMaxY && st.scroll.Y >= prevMaxY-1 && st.scroll.Y < st.scroll.MaxY-1
	if st.scroll.MaxY > 0 && !maxYGrewWhilePinned {
		distFromBottom := st.scroll.MaxY - st.scroll.Y
		if st.pinnedBottom && distFromBottom > 1 {
			st.pinnedBottom = false
		} else if !st.pinnedBottom && !st.scroll.Active() && distFromBottom <= 1 {
			st.pinnedBottom = true
		}
	}
	followBottom := st.lastContentSeq != sv.contentSeq || maxYGrewWhilePinned
	if st.pendingJumpSeq > 0 {
		st.pinnedBottom = false
		followBottom = false
	}
	if st.pinnedBottom && !st.scroll.Active() && followBottom {
		st.scroll.Y = math.MaxFloat32
	}

	wrap := ui.Box(c.Key("swarm-log-wrap-"+blk.ID)).Grow(1).FillWidth().MinHeight(0).Clip()
	wrap.Children(func() {
		scroll := ui.Scroll(c.Key("swarm-board-scroll-" + blk.ID)).Fill().TrackScroll(&st.scroll)
		scroll.Draw(func(_ *ui.Painter, _ ui.Rect) {
			if st.pinnedBottom && !st.scroll.Active() && followBottom && st.scroll.MaxY > st.scroll.Y+0.5 {
				st.scroll.Y = st.scroll.MaxY
			}
		})
		scroll.Children(func() {
			content := ui.Column(c.Key("swarm-log-content-"+blk.ID)).FillWidth().Padding(8, 10).Gap(6).Bind(&st.contentHandle)
			content.Children(func() {
				if len(vb.Messages) == 0 {
					ui.Text(c, tx.SwarmBoardEmptyMessages()).FontSize(12).TextColor(tones.Tertiary).Padding(8, 4)
					return
				}
				for _, msg := range vb.Messages {
					m := msg
					isHighlighted := st.highlightSeq == m.Seq
					rowBg := p.SurfaceSubtle.Mix(p.Text, 0.025)
					rowBorder := p.Border
					if isHighlighted {
						rowBg = p.Accent.Alpha(0.14)
						rowBorder = p.Accent.Alpha(0.45)
					} else if m.Done {
						rowBg = p.Success.Alpha(0.08)
						rowBorder = p.Success.Alpha(0.28)
					}
					h := st.seqHandles[m.Seq]
					row := ui.Column(c.Key(fmt.Sprintf("swarm-msg-%s-%d", blk.ID, m.Seq))).
						FillWidth().Padding(7, 9).Radius(7).Gap(3).
						Background(rowBg).Border(1, rowBorder).Bind(&h)
					st.seqHandles[m.Seq] = h
					row.Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								seqBtn := ui.ButtonBase(c.Key(fmt.Sprintf("swarm-msg-seq-%s-%d", blk.ID, m.Seq))).
									Height(18).Padding(0, 5).Radius(4).Background(p.Text.Alpha(0.07)).
									Label(fmt.Sprintf("#%d", m.Seq))
								seqBtn.Children(func() {
									ui.Text(c, fmt.Sprintf("#%d", m.Seq)).FontSize(10.5).FontWeight(600).TextColor(tones.Secondary).SingleLine()
								})
								seqVal := m.Seq
								seqBtn.OnClick(func() {
									st.highlightSeq = seqVal
								})
								ui.Text(c, "@"+m.Sender).FontSize(11.5).FontWeight(600).TextColor(p.Text).SingleLine()
								if m.Done {
									ui.Box(c).Padding(1, 5).Radius(4).Background(p.Success.Alpha(0.16)).Children(func() {
										ui.Text(c, "[done]").FontSize(10).FontWeight(600).TextColor(p.Success).SingleLine()
									})
								}
							})
						})
						bodyText, shotCaps := stripSwarmScreenshotLines(m.Text)
						if bodyText != "" {
							ui.Text(c, bodyText).FontSize(12).TextColor(p.Text).FillWidth().MinWidth(0)
						}
						if len(shotCaps) > 0 {
							ui.Row(c).FillWidth().Gap(5).Wrap().Padding(2, 0, 0, 0).Children(func() {
								for i, capText := range shotCaps {
									ui.Box(c.Key(fmt.Sprintf("swarm-msg-shot-%d-%d", m.Seq, i))).
										Padding(2, 7).Radius(5).Background(p.Accent.Alpha(0.12)).Border(1, p.Accent.Alpha(0.25)).Children(func() {
										ui.Text(c, tx.SwarmBoardScreenshotsTitle()+": "+capText).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…")
									})
								}
							})
						}
					})
				}
				if vb.HasMore {
					sessID := blk.OwnerSessionID
					if sessID == "" {
						sessID = blk.SessionID
					}
					moreBtn := ui.Button(c.Key("swarm-load-more-"+blk.ID), tx.SwarmBoardLoadMore()).
						Height(26).Padding(0, 10).Radius(6).FontSize(11.5)
					moreBtn.OnClick(func() {
						a.requestSwarmBoardDeltaOnce(sessID, vb.SwarmID, vb.LastSeq)
					})
				}
			})
		})

		// Resolve pending #seq jump once message bounds are available.
		if st.pendingJumpSeq > 0 {
			if targetH, ok := st.seqHandles[st.pendingJumpSeq]; ok {
				contentRect := st.contentHandle.Bounds(c)
				targetRect := targetH.Bounds(c)
				if targetRect.H > 0 && contentRect.H > 0 {
					targetY := max(float32(0), targetRect.Y-contentRect.Y-8)
					if st.scroll.MaxY > 0 && targetY > st.scroll.MaxY {
						targetY = st.scroll.MaxY
					}
					st.scroll.Y = targetY
					st.pendingJumpSeq = 0
				}
			}
		}

		// Jump to latest pill when unpinned.
		if !st.pinnedBottom && st.scroll.MaxY > 24 && (st.scroll.MaxY-st.scroll.Y) > 36 {
			jp := ui.ButtonBase(c.Key("swarm-jump-latest-"+blk.ID)).
				Absolute().Right(12).Bottom(10).ZIndex(10).
				Height(24).Padding(0, 10).Radius(12).Center().
				Background(p.Accent).Label(tx.SwarmBoardJumpLatest())
			jp.Children(func() {
				ui.Text(c, tx.SwarmBoardJumpLatest()).FontSize(11).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
			jp.OnClick(func() {
				st.pinnedBottom = true
				st.highlightSeq = 0
				st.scroll.Y = math.MaxFloat32
			})
		}
	})

	if st.pinnedBottom && !st.scroll.Active() && followBottom {
		st.scroll.Y = math.MaxFloat32
	}
	st.lastMaxY = st.scroll.MaxY
	st.lastRenderedScrollY = st.scroll.Y
	st.lastContentSeq = sv.contentSeq
}
