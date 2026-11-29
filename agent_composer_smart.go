package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type agentSlashCmdID string

const (
	agentSlashCompact      agentSlashCmdID = "compact"
	agentSlashNew          agentSlashCmdID = "new"
	agentSlashModel        agentSlashCmdID = "model"
	agentSlashEffort       agentSlashCmdID = "effort"
	agentSlashSandbox      agentSlashCmdID = "sandbox"
	agentSlashFast         agentSlashCmdID = "fast"
	agentSlashClear        agentSlashCmdID = "clear"
	agentSlashReview       agentSlashCmdID = "review"
	agentSlashFork         agentSlashCmdID = "fork"
	agentSlashBtw          agentSlashCmdID = "btw"
	agentSlashRollback     agentSlashCmdID = "rollback"
	agentSlashGoal         agentSlashCmdID = "goal"
	agentSlashOrchestrator agentSlashCmdID = "orchestrator"
	agentSlashOrc          agentSlashCmdID = "orc"
	agentSlashSwarm        agentSlashCmdID = "swarm"
)

type agentComposerTrigger struct {
	kind  string // "", "@", "$", "/"
	start int    // rune index in draft
	end   int    // rune index of caret
	query string
}

type agentComposerPopupItem struct {
	key           string
	kind          string
	title         string
	subtitle      string
	extBadge      string
	indices       []int
	fileHit       agentproto.FuzzyFileHit
	skill         agentproto.SkillMeta
	slashID       agentSlashCmdID
	providerSlash string
}

type agentComposerSmartLocal struct {
	initialized     bool
	dismissKind     string
	dismissStart    int
	dismissQuery    string
	steerVisible    bool
	steerAppearedAt time.Time
	// skillCardHovered is the pointer over the skill preview card in the last
	// frame, which keeps it open while the pointer moves from the token onto it.
	skillCardHovered bool
}

type agentContextPopoverLocal struct {
	openedAt          time.Time
	initialized       bool
	hoveredIdx        int
	weights           [4]float32
	lifts             [4]float32
	pillY             float32
	pillAlpha         float32
	pillColor         ui.Color
	animFrac          float32
	animUsed          float64
	animSegs          [4][2]float32
	sweepStartedAt    time.Time
	sweepDur          float64
	sweepFromFrac     float32
	sweepFromUsed     float64
	sweepFromSegs     [4][2]float32
	lastTargetUsed    int64
	lastTargetFrac    float32
	lastTick          time.Time
	donutHandle       ui.Handle
	rowHandles        [4]ui.Handle
	rowsColHandle     ui.Handle
	selectedModel     string
	lastSessionID     string
	modelFilterScroll ui.ScrollState
}

func (s *agentComposerSmartLocal) isDismissed(trig agentComposerTrigger) bool {
	return trig.kind != "" &&
		s.dismissKind == trig.kind &&
		s.dismissStart == trig.start &&
		s.dismissQuery == trig.query
}

func (s *agentComposerSmartLocal) dismiss(trig agentComposerTrigger) {
	s.dismissKind = trig.kind
	s.dismissStart = trig.start
	s.dismissQuery = trig.query
}

func (s *agentComposerSmartLocal) clearDismiss() {
	s.dismissKind = ""
	s.dismissStart = 0
	s.dismissQuery = ""
}

// detectCodexComposerTrigger inspects the token immediately before the caret
// using rune offsets so CJK and Unicode text align with MyGo TextSelection/ReplaceText.
func detectAgentComposerTrigger(draft string, selStart, selEnd int) agentComposerTrigger {
	if selStart != selEnd || selStart <= 0 {
		return agentComposerTrigger{}
	}
	runes := []rune(draft)
	if selStart > len(runes) {
		return agentComposerTrigger{}
	}
	start := selStart - 1
	for start >= 0 && !unicode.IsSpace(runes[start]) {
		start--
	}
	start++
	if start >= selStart {
		return agentComposerTrigger{}
	}

	sigil := runes[start]
	query := string(runes[start+1 : selStart])
	switch sigil {
	case '@', '$':
		if start > 0 && !unicode.IsSpace(runes[start-1]) {
			return agentComposerTrigger{}
		}
		return agentComposerTrigger{kind: string(sigil), start: start, end: selStart, query: query}
	case '/':
		if strings.TrimSpace(string(runes[:start])) != "" {
			return agentComposerTrigger{}
		}
		return agentComposerTrigger{kind: "/", start: start, end: selStart, query: query}
	default:
		return agentComposerTrigger{}
	}
}

func agentComposerFileIcon(path string) kit.IconRef {
	if agentIsAudioPath(path) {
		return kit.AudioWaveIcon
	}
	if agentIsImagePath(path) {
		return kit.FileImageIcon
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".rs", ".py", ".rb", ".swift", ".c", ".cc", ".cpp", ".h", ".java", ".kt", ".json", ".yaml", ".yml", ".toml", ".sh", ".zsh", ".sql", ".css", ".html":
		return kit.FileCodeIcon
	default:
		return kit.FileDocIcon
	}
}

func (a *app) agentCycleSandboxMode(tx locales.Messages, serverID, engine, cwd, current string) string {
	opts, disabled := a.sandboxModesAndLimitsFor(tx, serverID, engine, cwd, current)
	eff := agentproto.NormalizeRuntimeMode(current)
	curIdx := -1
	for i, opt := range opts {
		if opt.Value == eff {
			curIdx = i
			break
		}
	}
	for step := 1; step <= len(opts); step++ {
		cand := opts[(curIdx+step+len(opts))%len(opts)].Value
		if _, restricted := disabled[cand]; !restricted {
			return cand
		}
	}
	return eff
}

func (a *app) agentCycleReasoningEffortForEngine(tx locales.Messages, serverID, engine, effModel, currentEffort string) string {
	opts := a.settingsCtrl().EffortSelectOptionsForEngine(tx, serverID, engine, effModel)
	if len(opts) == 0 {
		return currentEffort
	}
	cur := strings.TrimSpace(currentEffort)
	if cur == "" {
		cur = a.settingsCtrl().DefaultEffortForEngineModel(serverID, engine, effModel)
	}
	for i, opt := range opts {
		if opt.Value == cur {
			return opts[(i+1)%len(opts)].Value
		}
	}
	return opts[0].Value
}

func agentPrepareSubmitText(pv *agentPaneView, text string) string {
	if pv == nil {
		return text
	}
	if strings.TrimSpace(text) != "" || len(pv.media) > 0 || len(pv.attachments) > 0 || len(pv.selectedSkills) == 0 {
		return text
	}
	parts := make([]string, 0, len(pv.selectedSkills))
	for _, sk := range pv.selectedSkills {
		name := strings.TrimSpace(sk.Name)
		if name != "" {
			parts = append(parts, "$"+name)
		}
	}
	return strings.Join(parts, " ")
}

func (a *app) syncAgentComposerTrigger(
	in ui.Element, args agentComposerTriggerArgs,
) (agentComposerTrigger, []agentComposerPopupItem) {
	blk, pv, hasProj, proj, local := args.blk, args.pv, args.hasProj, args.proj, args.local
	selStart, selEnd := in.TextSelection()
	trig := detectAgentComposerTrigger(pv.draft, selStart, selEnd)
	if trig.kind == "" {
		local.clearDismiss()
		if pv.triggerUI.composerTriggerKind != "" || pv.triggerUI.composerTriggerQuery != "" || pv.triggerUI.composerTriggerIdx != 0 || pv.triggerUI.composerTriggerShown != "" {
			pv.triggerUI.composerTriggerKind = ""
			pv.triggerUI.composerTriggerQuery = ""
			pv.triggerUI.composerTriggerStart = 0
			pv.triggerUI.composerTriggerEnd = 0
			pv.triggerUI.composerTriggerIdx = 0
			pv.triggerUI.composerTriggerShown = ""
		}
		return agentComposerTrigger{}, nil
	}
	if local.isDismissed(trig) {
		pv.triggerUI.composerTriggerKind = ""
		return agentComposerTrigger{}, nil
	}
	local.clearDismiss()

	changed := pv.triggerUI.composerTriggerKind != trig.kind || pv.triggerUI.composerTriggerQuery != trig.query
	pv.triggerUI.composerTriggerKind = trig.kind
	pv.triggerUI.composerTriggerStart = trig.start
	pv.triggerUI.composerTriggerEnd = trig.end
	pv.triggerUI.composerTriggerQuery = trig.query
	if changed {
		pv.triggerUI.composerTriggerIdx = 0
		pv.triggerUI.composerTriggerShown = ""
		if trig.kind == "@" && hasProj && proj.ID != "" {
			a.agentSearchFilesAsync(blk.ID, proj.ID, trig.query)
		}
	}

	args.trig = trig
	items := a.buildAgentComposerPopupItems(args)
	if trig.kind == "/" && len(items) == 0 {
		// Unrecognized /command word leaves normal message submission unobstructed.
		pv.triggerUI.composerTriggerKind = ""
		pv.triggerUI.composerTriggerIdx = 0
		return agentComposerTrigger{}, nil
	}
	if len(items) == 0 {
		pv.triggerUI.composerTriggerIdx = 0
	} else {
		if pv.triggerUI.composerTriggerIdx < 0 {
			pv.triggerUI.composerTriggerIdx = 0
		} else if pv.triggerUI.composerTriggerIdx >= len(items) {
			pv.triggerUI.composerTriggerIdx = len(items) - 1
		}
	}
	return trig, items
}

func (a *app) acceptAgentComposerPopupItem(c *ui.Context, args agentComposerTriggerArgs) {
	blk, pv, proj, effModel, shownEffort, effSandbox, trig, item, fromKey :=
		args.blk, args.pv, args.proj, args.effModel, args.shownEffort, args.effSandbox, args.trig, args.item, args.fromKey
	switch item.kind {
	case "@":
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{
			Start: trig.start,
			End:   trig.end,
			Text:  "@" + item.fileHit.Path + " ",
		}
		mentionPath := item.fileHit.Path
		if !filepath.IsAbs(mentionPath) && item.fileHit.Root != "" {
			mentionPath = filepath.Join(item.fileHit.Root, mentionPath)
		}
		dup := false
		for _, m := range pv.mentions {
			if m.Name == item.fileHit.Path && m.Path == mentionPath {
				dup = true
				break
			}
		}
		if !dup {
			pv.mentions = append(pv.mentions, agentproto.MentionInput{
				Name: item.fileHit.Path,
				Path: mentionPath,
			})
		}
	case "$":
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{
			Start: trig.start,
			End:   trig.end,
			Text:  "",
		}
		dup := false
		for _, sk := range pv.selectedSkills {
			if sk.Name == item.skill.Name && sk.Path == item.skill.Path {
				dup = true
				break
			}
		}
		if !dup {
			pv.selectedSkills = append(pv.selectedSkills, agentproto.SkillInput{
				Name: item.skill.Name,
				Path: item.skill.Path,
			})
		}
	case "/":
		slashSID := a.blockWorkspaceServerID(blk)
		if slashSID == localServerID && proj.ID != "" {
			slashSID, _ = splitServerEntityID(proj.ID)
		}
		effEngine := a.effectivePaneEngine(blk, pv)
		if item.providerSlash != "" {
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/" + item.providerSlash + " ",
			}
			pv.compFocus.composerHandle.Focus(c)
			break
		}
		switch item.slashID {
		case agentSlashGoal:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/goal ",
			}
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashOrchestrator, agentSlashOrc:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/orchestrator ",
			}
			pv.pickerUI.modelPickerOpen = true
			pv.pickerUI.modelListOpen = true
			pv.pickerUI.modelPickerScope = composerScopeOrchestration
			pv.pickerUI.modelPickerOpenedAt = c.Now()
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashSwarm:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/swarm ",
			}
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashCompact:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk.SessionID != "" && a.settingsCtrl().SupportsManualCompactionForServer(slashSID, effEngine) {
				a.agentCompactSession(blk.SessionID)
			}
		case agentSlashNew:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			a.agentCreateSession(proj.ID, blk.ID)
		case agentSlashModel:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.pickerUI.modelPickerOpen = true
			pv.pickerUI.modelPickerOpenedAt = c.Now()
		case agentSlashEffort:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.pickerUI.effortOverride = a.agentCycleReasoningEffortForEngine(a.tx(c), slashSID, effEngine, effModel, shownEffort)
			a.agentRememberComposerSelection(blk, pv)
		case agentSlashSandbox:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.pickerUI.sandboxOverride = a.agentCycleSandboxMode(a.tx(c), slashSID, effEngine, proj.RootPath, effSandbox)
			a.agentRememberComposerSelection(blk, pv)
		case agentSlashFast:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if a.settingsCtrl().ModelSupportsFastForEngine(slashSID, effEngine, effModel) {
				a.agentSetPaneFastMode(pv, !a.agentPaneFastMode(pv))
			}
		case agentSlashClear:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.clearDraftAll()
			pv.composerSelProject = ""
			a.clearPersistedComposerDraftForPane(blk, pv)
		case agentSlashReview:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" && a.settingsCtrl().SupportsNativeReviewForServer(slashSID, effEngine) {
				a.agentOpenReviewPopover(pv, c.Now())
			}
		case agentSlashFork:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" {
				a.agentForkSession(blk.SessionID, "")
			}
		case agentSlashBtw:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: trig.start, End: trig.end, Text: "/btw "}
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashRollback:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" {
				// Route /rollback through the same confirmation dialog as the turn Revert button.
				if sv := a.agent.sessions[blk.SessionID]; sv != nil {
					var lastUser *agentRenderItem
					for i := len(sv.Items) - 1; i >= 0; i-- {
						if sv.Items[i] != nil && sv.Items[i].Kind == "user" {
							lastUser = sv.Items[i]
							break
						}
					}
					if lastUser != nil {
						a.agentOpenRollbackConfirm(blk.ID, sv, lastUser)
						if a.agent.mediaModals.rollbackConfirm.open {
							break
						}
					}
				}
				a.agentRollbackSession(blk.SessionID, 1)
			}
		}
	}

	pv.triggerUI.composerTriggerKind = ""
	pv.triggerUI.composerTriggerQuery = ""
	pv.triggerUI.composerTriggerStart = 0
	pv.triggerUI.composerTriggerEnd = 0
	pv.triggerUI.composerTriggerIdx = 0
	pv.triggerUI.composerTriggerShown = ""
	if !fromKey && item.slashID != agentSlashModel && item.slashID != agentSlashReview {
		pv.compFocus.composerHandle.Focus(c)
	}
}

type agentUnifiedComposerArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	proj          agentproto.Project
	effModel      string
	shownEffort   string
	effSandbox    string
	sideChatWidth float32
	hasProj       bool
	running       bool
	isDraft       bool
	onSubmit      func(string)
	onInterrupt   func()
}

type agentBottomContextStripArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	sv            *agentSessionView
	proj          agentproto.Project
	effModel      string
	shownEffort   string
	effSandbox    string
	sideChatWidth float32
	hasProj       bool
}

type agentComposerTriggerPopupArgs struct {
	t           *ui.Theme
	p           kit.Palette
	tones       agentTones
	tx          locales.Messages
	blk         *UIBlock
	pv          *agentPaneView
	proj        agentproto.Project
	effModel    string
	shownEffort string
	effSandbox  string
	local       *agentComposerSmartLocal
	trig        agentComposerTrigger
	items       []agentComposerPopupItem
}

func (a *app) renderAgentComposerTriggerPopup(c *ui.Context, card ui.Element, args agentComposerTriggerPopupArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	blk, pv, proj := args.blk, args.pv, args.proj
	effModel, shownEffort, effSandbox := args.effModel, args.shownEffort, args.effSandbox
	local, trig, items := args.local, args.trig, args.items
	if trig.kind == "" {
		return
	}
	surf := a.agentSurfaces(t, p)
	popoverBg := surf.PopoverBg
	popoverBg.A = 255
	popupOpen := true
	ui.PopoverBase(c, card, &popupOpen, func(panel ui.Element) {
		// 0ms open/close — keyboard-driven 100+/day action stays instant with zero motion.
		panel.Column().
			Width(440).MaxWidthPercent(94).
			Padding(6, 0).Gap(2).Radius(12).
			Background(popoverBg).
			Shadow(0, 6, 22, 0, ui.RGBA(0, 0, 0, 0.22)).
			Margin(0, 0, 6, 0).AttachEdgeMargin(8).
			AttachTo(card, ui.AnchorTopStart, ui.AnchorBottomStart)
		kit.ApplyHD2DCrystalRim(panel, t.Dark, c.Preferences().HighContrast, p, 12, 0.24)

		header := tx.AgentMentionHeader()
		emptyMsg := tx.AgentMentionEmpty()
		switch trig.kind {
		case "$":
			header = tx.AgentSkillHeader()
			emptyMsg = tx.AgentSkillEmpty()
		case "/":
			header = tx.AgentSlashHeader()
			emptyMsg = ""
		}

		ui.Row(c.Key("composer-trigger-hdr-"+blk.ID)).FillWidth().Padding(3, 12, 4, 12).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, header).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
			if kit.UsesTouchControls(c) {
				closeBtn := ui.ButtonBase(c.Key("composer-trigger-close-"+blk.ID)).
					Size(38, 38).Radius(8).Center().Shrink(0).
					KeepFocus().Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
				if closeBtn.Pressed() {
					closeBtn.Background(p.Pressed)
				}
				kit.ApplyTouchPressScale(c, closeBtn, 0.92, a.agentMotionDisabled(c))
				closeBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
				closeBtn.OnClick(func() {
					a.wsCtrl().TouchHapticLight(c)
					local.dismiss(trig)
					pv.triggerUI.composerTriggerKind = ""
					pv.triggerUI.composerTriggerIdx = 0
					pv.triggerUI.composerTriggerShown = ""
				})
			}
		})

		if len(items) == 0 {
			if trig.kind == "@" && pv.triggerUI.fileSearchLoading {
				ui.Row(c.Key("composer-trigger-loading-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
					ui.Text(c, tx.AgentMentionHeader()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
				return
			}
			if trig.kind == "$" && proj.ID != "" && a.agentIsSkillsLoading(proj.ID, a.effectivePaneEngine(blk, pv)) {
				ui.Row(c.Key("composer-trigger-skill-loading-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
					ui.Text(c, tx.AgentSkillHeader()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
				return
			}
			if emptyMsg != "" {
				ui.Row(c.Key("composer-trigger-empty-"+blk.ID)).FillWidth().Padding(8, 12).Children(func() {
					ui.Text(c, emptyMsg).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
			}
			return
		}

		vp := a.viewport
		if vp.WindowW == 0 {
			vp = a.wsCtrl().UpdateViewportProfile(c)
		}
		touch := a.wsCtrl().UseTouchUI(c)
		maxScrollH := float32(220)
		availAboveKB := vp.WindowH - vp.SafeTop - vp.SafeBottom - pv.composerH - 64
		if availAboveKB > 0 {
			maxScrollH = min(float32(240), max(float32(110), availAboveKB))
		}
		ui.Scroll(c.Key("composer-trigger-scroll-"+blk.ID)).FillWidth().MaxHeight(maxScrollH).Padding(0, 5).Children(func() {
			ui.Column(c).FillWidth().Gap(1).MinWidth(0).Children(func() {
				for idx, item := range items {
					i := idx
					it := item
					selected := i == pv.triggerUI.composerTriggerIdx
					minRowH := float32(30)
					if touch {
						minRowH = 44
					}
					row := ui.ButtonBase(c.Key("composer-trigger-row-"+it.key+"-"+strconv.Itoa(i))).
						FillWidth().MinHeight(minRowH).Padding(5, 10).Radius(8).Gap(8).
						AlignItems(ui.Center).MinWidth(0).
						Label(it.title).AccessSelected(selected)
					if row.Pressed() {
						row.Background(p.Pressed)
					} else if selected {
						row.Background(surf.RowSelected)
						primary, _, tertiary := kit.PixelAccents(t.Dark, p)
						row.Draw(func(pt *ui.Painter, r ui.Rect) {
							kit.DrawHD2DGlow(pt, r.X+4, r.Y+r.H*0.5, 16, tertiary.Mix(primary, 0.4), kit.MapBoolFloat(t.Dark, 0.24, 0.14))
							pt.Fill(ui.Rect{X: r.X + 1, Y: r.Y + 6, W: 2, H: max(4, r.H-12)}, primary, 0)
						})
					} else if kit.TouchHover(c, row) {
						row.Background(surf.RowHover)
					}
					kit.ApplyTouchPressScale(c, row, 0.98, a.agentMotionDisabled(c))
					if selected {
						shownKey := trig.kind + ":" + strconv.Itoa(i) + ":" + it.key
						if pv.triggerUI.composerTriggerShown != shownKey {
							pv.triggerUI.composerTriggerShown = shownKey
							row.ScrollIntoView()
						}
					}
					row.Children(func() {
						switch it.kind {
						case "@":
							iconCol := tones.Secondary
							if selected {
								iconCol = p.Accent
							}
							agentComposerFileIcon(it.fileHit.Path).StandardView(c, iconCol).Shrink(0)
							renderAgentHighlightedFilePath(c, p, tones, it.title, it.indices)
						case "$":
							ui.Box(c).Padding(1, 5).Radius(5).Shrink(0).
								Background(p.Accent.Alpha(0.12)).Children(func() {
								ui.Text(c, "$").FontSize(11).FontWeight(600).TextColor(p.Accent).SingleLine()
							})
							ui.Text(c, it.title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
							if it.extBadge != "" && !strings.HasPrefix(strings.ToLower(it.title), it.extBadge+":") {
								ui.Box(c).Padding(1, 5).Radius(4).Shrink(0).
									Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.24)).Children(func() {
									ui.Text(c, it.extBadge).FontSize(10).FontWeight(500).TextColor(p.Accent).SingleLine()
								})
							}
							if it.subtitle != "" {
								ui.Text(c, it.subtitle).FontSize(11.5).TextColor(tones.Secondary).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
						case "/":
							ui.Text(c, it.title).FontSize(12.5).FontWeight(600).TextColor(p.Accent).SingleLine().Shrink(0)
							if it.subtitle != "" {
								ui.Text(c, it.subtitle).FontSize(11.5).TextColor(tones.Secondary).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
						}
					})
					row.OnClick(func() {
						a.wsCtrl().TouchHapticSelection(c)
						a.acceptAgentComposerPopupItem(c, agentComposerTriggerArgs{
							blk: blk, pv: pv, proj: proj,
							effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox,
							trig: trig, item: it, fromKey: false,
						})
					})
				}
			})
		})
	})

	if !popupOpen {
		local.dismiss(trig)
		pv.triggerUI.composerTriggerKind = ""
		pv.triggerUI.composerTriggerIdx = 0
		pv.triggerUI.composerTriggerShown = ""
	}
}

func agentIsImagePath(p string) bool {
	return agentproto.IsImageAttachmentExt(p) || strings.EqualFold(filepath.Ext(strings.TrimSpace(p)), ".svg")
}

func agentIsRasterImagePath(p string) bool {
	return agentproto.IsImageAttachmentExt(p)
}

func agentIsAudioPath(p string) bool {
	return agentproto.IsAudioAttachmentExt(p)
}

func agentSliceHasModality(modalities []string, target string) bool {
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" {
		return false
	}
	for _, raw := range modalities {
		if strings.EqualFold(strings.TrimSpace(raw), target) {
			return true
		}
	}
	return false
}

func (a *app) agentDraftUnsupportedModalityForEngine(serverID, engine string, pv *agentPaneView, modelID string) string {
	if a == nil || pv == nil {
		return ""
	}
	modalities := a.settingsCtrl().ModelModalitiesForEngine(serverID, engine, modelID)
	if len(modalities) == 0 {
		return ""
	}
	hasAudioMod := agentSliceHasModality(modalities, "audio")
	hasImageMod := agentSliceHasModality(modalities, "image")

	hasAudioDraft := false
	hasImageDraft := false
	for _, m := range pv.media {
		switch m.Kind {
		case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
			hasAudioDraft = true
		case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
			hasImageDraft = true
		}
	}
	for _, att := range pv.attachments {
		if agentIsAudioPath(att) {
			hasAudioDraft = true
		} else if agentIsRasterImagePath(att) {
			hasImageDraft = true
		}
	}

	if hasAudioDraft && !hasAudioMod {
		return "audio"
	}
	if hasImageDraft && !hasImageMod {
		return "image"
	}
	return ""
}

func (a *app) agentFindBestModelWithModalityForEngine(serverID, engine, currentModelID, modality string) (agentproto.ModelOption, bool) {
	_ = currentModelID
	if a == nil {
		return agentproto.ModelOption{}, false
	}
	models := a.settingsCtrl().ModelsForEngine(serverID, engine)
	if len(models) == 0 {
		return agentproto.ModelOption{}, false
	}
	target := strings.ToLower(strings.TrimSpace(modality))
	if target == "" {
		return agentproto.ModelOption{}, false
	}

	for _, m := range models {
		if m.IsDefault && agentSliceHasModality(m.InputModalities, target) {
			return m, true
		}
	}

	hasAnyExplicit := false
	for _, m := range models {
		if len(m.InputModalities) > 0 {
			hasAnyExplicit = true
			if agentSliceHasModality(m.InputModalities, target) {
				return m, true
			}
		}
	}

	if !hasAnyExplicit {
		for _, m := range models {
			if m.IsDefault {
				return m, true
			}
		}
		return models[0], true
	}
	return agentproto.ModelOption{}, false
}
