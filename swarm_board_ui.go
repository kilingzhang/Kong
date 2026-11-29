package main

import (
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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
}

func (a *app) ensureSwarmBoardUIState(sessionID string) *swarmBoardUIState {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoardUI == nil {
		sv.schedUI.swarmBoardUI = &swarmBoardUIState{
			pinnedBottom: true,
			inited:       true,
			sliderVal:    0.5,
			sliderPos:    0.5,
			seqHandles:   make(map[int64]ui.Handle),
		}
	}
	return sv.schedUI.swarmBoardUI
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
	return a.ensureCompanionSplitOpen(chatBlockID, sessionID, blockKindSwarmBoard, swarmBoardGoldenSplitPct, a.findSwarmBoardBlockInWindow, false, func() {
		st := a.ensureSwarmBoardUIState(sessionID)
		st.dismissedSwarmID = ""
	})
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
		if sv := a.agent.sessions[sessID]; sv != nil && sv.schedUI.swarmBoard != nil {
			st := a.ensureSwarmBoardUIState(sessID)
			st.dismissedSwarmID = sv.schedUI.swarmBoard.SwarmID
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
func extractSwarmScreenshots(messages []agentproto.SwarmBoardMessage) []swarmScreenshotEntry {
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
	if sv.schedUI.swarmBoard != nil {
		if sv.schedUI.swarmBoard.Plan == nil {
			sv.schedUI.swarmBoard.Plan = &agentproto.SwarmPlan{}
		}
		sv.schedUI.swarmBoard.Plan.Mode = mode
		sv.contentSeq++
		a.invalidateAllWindows()
	}
	if a.hasAttachedServerForSession(sessionID) {
		a.agentSwarmSetMode(sessionID, mode, nil)
	}
}

func (a *app) triggerSwarmStop(sessionID string) {
	sv := a.agent.ensureSessionView(sessionID)
	if sv.schedUI.swarmBoard != nil {
		sv.schedUI.swarmBoard = nil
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
	if sv.schedUI.swarmBoard == nil {
		return
	}
	nextSeq := sv.schedUI.swarmBoard.LastSeq + 1
	a.applyAgentSwarmBoardDelta(sessionID, agentproto.SwarmBoardDelta{
		SwarmID: sv.schedUI.swarmBoard.SwarmID,
		LastSeq: nextSeq,
		Messages: []agentproto.SwarmBoardMessage{{
			Seq:         nextSeq,
			SwarmID:     sv.schedUI.swarmBoard.SwarmID,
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
	if sv.schedUI.swarmBoard != nil {
		for i := range sv.schedUI.swarmBoard.Members {
			if sv.schedUI.swarmBoard.Members[i].Name == name {
				sv.schedUI.swarmBoard.Members[i].DerivedStatus = "killed"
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
	var picked agentproto.ExecutionProfile
	for _, prof := range a.settings.ExecutionProfilesList() {
		if prof.ID == profileID {
			picked = prof
			break
		}
	}
	if sv.schedUI.swarmBoard != nil && picked.ID != "" {
		for i := range sv.schedUI.swarmBoard.Members {
			if sv.schedUI.swarmBoard.Members[i].Name == name {
				sv.schedUI.swarmBoard.Members[i].Profile = picked.Clone()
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
func renderSwarmMemberPixelSprite(c *ui.Context, o swarmMemberSpriteOpts) ui.Element {
	size, dark, p, role, archetype, status, disableMotion :=
		o.size, o.dark, o.p, o.role, o.archetype, o.status, o.disableMotion
	primary, secondary, tertiary := kit.PixelAccents(dark, p)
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
	c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics,
	blk *UIBlock, fadeContent bool, paneW float32,
) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	disableMotion := a.agentMotionDisabled(c)
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	sv := a.agent.ensureSessionView(sessID)
	vb := sv.schedUI.swarmBoard
	st := a.ensureSwarmBoardUIState(sessID)

	root := ui.Column(c.Key("swarm-board-root-" + blk.ID)).Fill().MinWidth(0)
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

			ui.Row(c.Key("swarm-mode-row-" + blk.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				st.modeSeg = 0
				if mode == "strict" {
					st.modeSeg = 1
				}
				kit.SettingsSegmented(c, c.Key("swarm-mode-seg-"+blk.ID), kit.MotionMode(a.motion), &st.modeSeg, tx.SwarmBoardModeAdaptive(), tx.SwarmBoardModeStrict()).
					Width(156).Label(tx.SwarmBoardTitle()).
					OnChange(func() {
						if st.modeSeg == 1 {
							a.triggerSwarmSetMode(sessID, "strict")
						} else {
							a.triggerSwarmSetMode(sessID, "adaptive")
						}
					})

				// #seq jump input.
				ui.Row(c.Key("swarm-seq-jump-" + blk.ID)).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("swarm-seq-input-"+blk.ID), &st.jumpSeqInput).
						Placeholder(tx.SwarmBoardJumpSeqPlaceholder()).
						Width(64).Height(26).FontSize(11.5).Radius(6)
					kit.SettingsButton(c, "swarm-seq-go-"+blk.ID, p, tx.SwarmBoardJumpSeqAction()).OnClick(func() {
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
			a.renderSwarmRosterBar(c, swarmBoardPanelArgs{
				t: t, p: p, tones: tones, tx: tx, blk: blk, sessID: sessID, vb: vb, st: st, disableMotion: disableMotion,
			})
		}

		// 4. Screenshot comparison slider (when 2+ screenshots) or single preview (when 1).
		shots := extractSwarmScreenshots(vb.Messages)
		if len(shots) > 0 {
			a.renderSwarmScreenshotsPanel(c, swarmBoardPanelArgs{
				t: t, p: p, tones: tones, tx: tx, blk: blk, st: st, shots: shots,
			})
		}

		// 5. #seq-indexed jumpable message log built on TrackScroll with frame-zero unpinning.
		a.renderSwarmMessageLog(c, swarmBoardPanelArgs{
			t: t, p: p, tones: tones, tx: tx, blk: blk, sv: sv, vb: vb, st: st,
		})

		// 6. Board post composer footer.
		ui.Box(c).FillWidth().Height(1).Background(p.Border)
		ui.Row(c.Key("swarm-post-bar-"+blk.ID)).FillWidth().Padding(8, 10).Gap(6).
			AlignItems(ui.Center).Children(func() {
			ui.TextInput(c.Key("swarm-post-input-"+blk.ID), &st.postDraft).
				Placeholder(tx.SwarmBoardPostPlaceholder()).
				Height(28).Grow(1).FontSize(12).Radius(6)
			sendBtn := kit.SettingsPrimaryButton(c, "swarm-post-send-"+blk.ID, p, tx.SwarmBoardPostAction())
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

func swarmStatusColors(p kit.Palette, tones agentTones, status string) (ui.Color, ui.Color) {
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
