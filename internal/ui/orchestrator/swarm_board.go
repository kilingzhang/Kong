package orchestrator

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

type swarmMemberSpriteOpts struct {
	size          float32
	dark          bool
	p             kit.Palette
	role          string
	archetype     string
	status        string
	disableMotion bool
}

type swarmBoardPanelArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
	tx            locales.Messages
	blockID       string
	sessID        string
	contentSeq    uint64
	vb            *SwarmBoardView
	st            *SwarmBoardUIState
	shots         []SwarmScreenshotEntry
	disableMotion bool
}

// ExtractSwarmScreenshots parses structured ScreenshotPath fields and inline "Screenshot:" lines.
func ExtractSwarmScreenshots(messages []agentproto.SwarmBoardMessage) []SwarmScreenshotEntry {
	var out []SwarmScreenshotEntry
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
		out = append(out, SwarmScreenshotEntry{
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

// SwarmMemberStatusLabel returns the localized badge label for a Swarm worker state.
func SwarmMemberStatusLabel(tx locales.Messages, status string) string {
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

	var grid [8]string
	switch {
	case strings.EqualFold(role, "coordinator"):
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

// RenderSwarmBoardBlock renders the Swarm Board companion split pane.
func (ctrl *Controller) RenderSwarmBoardBlock(c *ui.Context, args SwarmBoardBlockArgs) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	t, p, tones, tx := args.Theme, args.Palette, args.Tones, args.Tx
	disableMotion := args.DisableMotion
	vb := args.Board
	st := args.State
	if st == nil {
		st = NewSwarmBoardUIState()
	}

	root := ui.Column(c.Key("swarm-board-root-" + args.BlockID)).Fill().MinWidth(0)
	if args.FadeContent {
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

		mode := "adaptive"
		goalTitle := tx.SwarmBoardTitle()
		hasPlanGoal := false
		if vb.Plan != nil {
			if strings.TrimSpace(vb.Plan.Goal) != "" {
				goalTitle = citation.PromptDisplayText(vb.Plan.Goal)
				hasPlanGoal = true
			}
			if strings.EqualFold(vb.Plan.Mode, "strict") {
				mode = "strict"
			}
		}
		ui.Column(c.Key("swarm-hdr-"+args.BlockID)).FillWidth().Padding(10, 12, 8, 12).Gap(8).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				if hasPlanGoal {
					ctrl.host.RenderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: args.BlockID, Source: goalTitle, Tone: p.Text,
						MaxLines: 1, Title: true, FontSize: 13, FontWeight: 600,
					}).Grow(1).MinWidth(0)
				} else {
					ui.Text(c, goalTitle).FontSize(13).FontWeight(600).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				}
				endBtn := ui.ButtonBase(c.Key("swarm-end-btn-"+args.BlockID)).
					Height(24).Padding(0, 8).Radius(6).Center().Shrink(0).
					Background(p.Danger.Alpha(0.12)).Border(1, p.Danger.Alpha(0.32)).
					Label(tx.SwarmBoardEndAction())
				endBtn.Children(func() {
					ui.Text(c, tx.SwarmBoardEndAction()).FontSize(11).FontWeight(500).TextColor(p.Danger).SingleLine()
				})
				endBtn.OnClick(func() {
					ctrl.host.TriggerSwarmStop(args.SessionID)
				})
			})

			ui.Row(c.Key("swarm-mode-row-" + args.BlockID)).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				st.ModeSeg = 0
				if mode == "strict" {
					st.ModeSeg = 1
				}
				kit.SettingsSegmented(c, c.Key("swarm-mode-seg-"+args.BlockID), args.MotionMode, &st.ModeSeg, tx.SwarmBoardModeAdaptive(), tx.SwarmBoardModeStrict()).
					Width(156).Label(tx.SwarmBoardTitle()).
					OnChange(func() {
						if st.ModeSeg == 1 {
							ctrl.host.TriggerSwarmSetMode(args.SessionID, "strict")
						} else {
							ctrl.host.TriggerSwarmSetMode(args.SessionID, "adaptive")
						}
					})

				ui.Row(c.Key("swarm-seq-jump-" + args.BlockID)).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("swarm-seq-input-"+args.BlockID), &st.JumpSeqInput).
						Placeholder(tx.SwarmBoardJumpSeqPlaceholder()).
						Width(64).Height(26).FontSize(11.5).Radius(6)
					kit.SettingsButton(c, "swarm-seq-go-"+args.BlockID, p, tx.SwarmBoardJumpSeqAction()).OnClick(func() {
						raw := strings.TrimPrefix(strings.TrimSpace(st.JumpSeqInput), "#")
						if seq, err := strconv.ParseInt(raw, 10, 64); err == nil && seq > 0 {
							for _, msg := range vb.Messages {
								if msg.Seq == seq {
									ctrl.host.SwarmBoardJumpToSeq(args.SessionID, seq)
									break
								}
							}
						}
					})
				})
			})
		})

		if reason := strings.TrimSpace(vb.NeedsYouReason); reason != "" {
			banner := ui.Row(c.Key("swarm-needs-you-banner-"+args.BlockID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center)
			style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
				Palette: p,
				BaseBg:  p.SurfaceRaised,
				Tone:    kit.NoticeToneWarning,
				Radius:  0,
				Flat:    true,
			})
			banner.BorderWidth(0, 0, 0.5, 0).BorderColor(style.Border)
			banner.Children(func() {
				ui.Box(c).Padding(2, 8).Radius(10).Background(p.Warning.Alpha(0.18)).Border(0.5, p.Warning.Alpha(0.32)).Shrink(0).Children(func() {
					ui.Text(c, tx.SwarmBoardNeedsYou()).FontSize(10.5).FontWeight(600).TextColor(p.WarningOnContainer).SingleLine()
				})
				ctrl.host.RenderAgentMarkdown(c, AgentMarkdownOpts{
					BlockID: args.BlockID, Source: reason, Tone: style.Text, ToneOverride: true, MaxLines: 3,
				}).Grow(1).MinWidth(0)
			})
		}
		if len(vb.WaitingOnCoordinator) > 0 {
			waitText := tx.SwarmBoardWaitingCoordFmt(strings.Join(vb.WaitingOnCoordinator, ", "))
			ui.Row(c.Key("swarm-waiting-coord-"+args.BlockID)).FillWidth().Padding(6, 12).Gap(6).
				Background(p.SurfaceSubtle.Mix(p.Text, 0.03)).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(tones.Tertiary).Shrink(0)
				ui.Text(c, waitText).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}

		if len(vb.Members) > 0 {
			ctrl.renderSwarmRosterBar(c, swarmBoardPanelArgs{
				t: t, p: p, tones: tones, tx: tx, blockID: args.BlockID, sessID: args.SessionID, vb: vb, st: st, disableMotion: disableMotion,
			})
		}

		shots := ExtractSwarmScreenshots(vb.Messages)
		if len(shots) > 0 {
			ctrl.renderSwarmScreenshotsPanel(c, swarmBoardPanelArgs{
				t: t, p: p, tones: tones, tx: tx, blockID: args.BlockID, st: st, shots: shots,
			})
		}

		ctrl.renderSwarmMessageLog(c, swarmBoardPanelArgs{
			t: t, p: p, tones: tones, tx: tx, blockID: args.BlockID, sessID: args.SessionID, contentSeq: args.ContentSeq, vb: vb, st: st,
		})

		ui.Box(c).FillWidth().Height(1).Background(p.Border)
		ui.Row(c.Key("swarm-post-bar-"+args.BlockID)).FillWidth().Padding(8, 10).Gap(6).
			AlignItems(ui.Center).Children(func() {
			ui.TextInput(c.Key("swarm-post-input-"+args.BlockID), &st.PostDraft).
				Placeholder(tx.SwarmBoardPostPlaceholder()).
				Height(28).Grow(1).FontSize(12).Radius(6)
			sendBtn := kit.SettingsPrimaryButton(c, "swarm-post-send-"+args.BlockID, p, tx.SwarmBoardPostAction())
			sendBtn.OnClick(func() {
				if strings.TrimSpace(st.PostDraft) != "" {
					draft := st.PostDraft
					st.PostDraft = ""
					ctrl.host.TriggerSwarmPost(args.SessionID, draft, func(err error) {
						if err != nil && strings.TrimSpace(st.PostDraft) == "" {
							st.PostDraft = draft
						}
					})
				}
			})
		})
	})
}

// SwarmArchetypeLabel returns the localized role slot label for a Swarm worker archetype.
func SwarmArchetypeLabel(tx locales.Messages, archetype string) string {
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

// SwarmStatusColors resolves foreground and badge background colors for a Swarm member state.
func SwarmStatusColors(p kit.Palette, tones kit.AgentTones, status string) (ui.Color, ui.Color) {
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

// StripSwarmScreenshotLines separates body text from inline Screenshot metadata lines.
func StripSwarmScreenshotLines(raw string) (string, []string) {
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
