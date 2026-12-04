package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type AgentSlashCmdID string

const (
	AgentSlashCompact      AgentSlashCmdID = "compact"
	agentSlashNew          AgentSlashCmdID = "new"
	agentSlashModel        AgentSlashCmdID = "model"
	agentSlashEffort       AgentSlashCmdID = "effort"
	agentSlashSandbox      AgentSlashCmdID = "sandbox"
	agentSlashFast         AgentSlashCmdID = "fast"
	agentSlashClear        AgentSlashCmdID = "clear"
	AgentSlashReview       AgentSlashCmdID = "review"
	AgentSlashFork         AgentSlashCmdID = "fork"
	agentSlashBtw          AgentSlashCmdID = "btw"
	AgentSlashRollback     AgentSlashCmdID = "rollback"
	AgentSlashGoal         AgentSlashCmdID = "goal"
	AgentSlashOrchestrator AgentSlashCmdID = "orchestrator"
	AgentSlashOrc          AgentSlashCmdID = "orc"
	AgentSlashSwarm        AgentSlashCmdID = "swarm"
)

type AgentComposerTrigger struct {
	Kind  string // "", "@", "$", "/"
	Start int    // rune index in draft
	End   int    // rune index of caret
	Query string
}

type AgentComposerPopupItem struct {
	Key           string
	Kind          string
	Title         string
	subtitle      string
	extBadge      string
	indices       []int
	fileHit       agentproto.FuzzyFileHit
	skill         agentproto.SkillMeta
	SlashID       AgentSlashCmdID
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
	OpenedAt          time.Time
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
	LastSessionID     string
	modelFilterScroll ui.ScrollState
}

func (s *agentComposerSmartLocal) isDismissed(trig AgentComposerTrigger) bool {
	return trig.Kind != "" &&
		s.dismissKind == trig.Kind &&
		s.dismissStart == trig.Start &&
		s.dismissQuery == trig.Query
}

func (s *agentComposerSmartLocal) dismiss(trig AgentComposerTrigger) {
	s.dismissKind = trig.Kind
	s.dismissStart = trig.Start
	s.dismissQuery = trig.Query
}

func (s *agentComposerSmartLocal) clearDismiss() {
	s.dismissKind = ""
	s.dismissStart = 0
	s.dismissQuery = ""
}

// detectCodexComposerTrigger inspects the token immediately before the caret
// using rune offsets so CJK and Unicode text align with MyGo TextSelection/ReplaceText.
func detectAgentComposerTrigger(draft string, selStart, selEnd int) AgentComposerTrigger {
	if selStart != selEnd || selStart <= 0 {
		return AgentComposerTrigger{}
	}
	runes := []rune(draft)
	if selStart > len(runes) {
		return AgentComposerTrigger{}
	}
	start := selStart - 1
	for start >= 0 && !unicode.IsSpace(runes[start]) {
		start--
	}
	start++
	if start >= selStart {
		return AgentComposerTrigger{}
	}

	sigil := runes[start]
	query := string(runes[start+1 : selStart])
	switch sigil {
	case '@', '$':
		if start > 0 && !unicode.IsSpace(runes[start-1]) {
			return AgentComposerTrigger{}
		}
		return AgentComposerTrigger{Kind: string(sigil), Start: start, End: selStart, Query: query}
	case '/':
		if strings.TrimSpace(string(runes[:start])) != "" {
			return AgentComposerTrigger{}
		}
		return AgentComposerTrigger{Kind: "/", Start: start, End: selStart, Query: query}
	default:
		return AgentComposerTrigger{}
	}
}

func AgentComposerFileIcon(path string) kit.IconRef {
	if AgentIsAudioPath(path) {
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

func (a *Controller) AgentCycleSandboxMode(tx locales.Messages, serverID, engine, cwd, current string) string {
	opts, disabled := a.SandboxModesAndLimitsFor(tx, serverID, engine, cwd, current)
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

func (a *Controller) AgentCycleReasoningEffortForEngine(tx locales.Messages, serverID, engine, effModel, currentEffort string) string {
	opts := a.Host.EffortSelectOptionsForEngine(tx, serverID, engine, effModel)
	if len(opts) == 0 {
		return currentEffort
	}
	cur := strings.TrimSpace(currentEffort)
	if cur == "" {
		cur = a.Host.DefaultEffortForEngineModel(serverID, engine, effModel)
	}
	for i, opt := range opts {
		if opt.Value == cur {
			return opts[(i+1)%len(opts)].Value
		}
	}
	return opts[0].Value
}

func AgentPrepareSubmitText(pv *PaneView, text string) string {
	if pv == nil {
		return text
	}
	if strings.TrimSpace(text) != "" || len(pv.Media) > 0 || len(pv.Attachments) > 0 || len(pv.SelectedSkills) == 0 {
		return text
	}
	parts := make([]string, 0, len(pv.SelectedSkills))
	for _, sk := range pv.SelectedSkills {
		name := strings.TrimSpace(sk.Name)
		if name != "" {
			parts = append(parts, "$"+name)
		}
	}
	return strings.Join(parts, " ")
}

func (a *Controller) syncAgentComposerTrigger(
	in ui.Element, args AgentComposerTriggerArgs,
) (AgentComposerTrigger, []AgentComposerPopupItem) {
	blk, pv, hasProj, proj, local := args.Blk, args.Pv, args.HasProj, args.Proj, args.local
	selStart, selEnd := in.TextSelection()
	memo := &pv.TriggerUI.memo
	var trig AgentComposerTrigger
	if memo.detectValid && memo.detectDraft == pv.Draft && memo.detectSelStart == selStart && memo.detectSelEnd == selEnd {
		trig = memo.detectTrig
	} else {
		trig = detectAgentComposerTrigger(pv.Draft, selStart, selEnd)
		memo.detectValid = true
		memo.detectDraft = pv.Draft
		memo.detectSelStart = selStart
		memo.detectSelEnd = selEnd
		memo.detectTrig = trig
	}
	if trig.Kind == "" {
		local.clearDismiss()
		memo.popupValid = false
		if pv.TriggerUI.ComposerTriggerKind != "" || pv.TriggerUI.composerTriggerQuery != "" || pv.TriggerUI.composerTriggerIdx != 0 || pv.TriggerUI.composerTriggerShown != "" {
			pv.TriggerUI.ComposerTriggerKind = ""
			pv.TriggerUI.composerTriggerQuery = ""
			pv.TriggerUI.composerTriggerStart = 0
			pv.TriggerUI.composerTriggerEnd = 0
			pv.TriggerUI.composerTriggerIdx = 0
			pv.TriggerUI.composerTriggerShown = ""
		}
		return AgentComposerTrigger{}, nil
	}
	if local.isDismissed(trig) {
		pv.TriggerUI.ComposerTriggerKind = ""
		return AgentComposerTrigger{}, nil
	}
	local.clearDismiss()

	changed := pv.TriggerUI.ComposerTriggerKind != trig.Kind || pv.TriggerUI.composerTriggerQuery != trig.Query
	pv.TriggerUI.ComposerTriggerKind = trig.Kind
	pv.TriggerUI.composerTriggerStart = trig.Start
	pv.TriggerUI.composerTriggerEnd = trig.End
	pv.TriggerUI.composerTriggerQuery = trig.Query
	if changed {
		pv.TriggerUI.composerTriggerIdx = 0
		pv.TriggerUI.composerTriggerShown = ""
		if trig.Kind == "@" && hasProj && proj.ID != "" {
			a.agentSearchFilesAsync(blk.ID, proj.ID, trig.Query)
		}
	}

	args.Trig = trig
	projID := ""
	if hasProj {
		projID = proj.ID
	}
	blkID := ""
	if blk != nil {
		blkID = blk.ID
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	skillsLen := 0
	if trig.Kind == "$" && projID != "" {
		skillsLen = len(a.agentEnsureSkillsLoadedForEngine(projID, effEngine, false))
	}
	var items []AgentComposerPopupItem
	if memo.popupValid &&
		memo.popupKind == trig.Kind &&
		memo.popupQuery == trig.Query &&
		memo.popupProjID == projID &&
		memo.popupBlockID == blkID &&
		memo.popupEngine == effEngine &&
		memo.popupModel == args.EffModel &&
		memo.popupEffort == args.ShownEffort &&
		memo.popupFileSeq == pv.TriggerUI.fileSearchSeq &&
		memo.popupSkillsLen == skillsLen &&
		(trig.Kind != "$" || skillsLen > 0) &&
		trig.Kind != "/" {
		items = memo.popupItems
	} else {
		items = a.BuildAgentComposerPopupItems(args)
		memo.popupValid = true
		memo.popupKind = trig.Kind
		memo.popupQuery = trig.Query
		memo.popupProjID = projID
		memo.popupBlockID = blkID
		memo.popupEngine = effEngine
		memo.popupModel = args.EffModel
		memo.popupEffort = args.ShownEffort
		memo.popupFileSeq = pv.TriggerUI.fileSearchSeq
		memo.popupSkillsLen = skillsLen
		memo.popupItems = items
	}
	if trig.Kind == "/" && len(items) == 0 {
		// Unrecognized /command word leaves normal message submission unobstructed.
		pv.TriggerUI.ComposerTriggerKind = ""
		pv.TriggerUI.composerTriggerIdx = 0
		return AgentComposerTrigger{}, nil
	}
	if len(items) == 0 {
		pv.TriggerUI.composerTriggerIdx = 0
	} else {
		if pv.TriggerUI.composerTriggerIdx < 0 {
			pv.TriggerUI.composerTriggerIdx = 0
		} else if pv.TriggerUI.composerTriggerIdx >= len(items) {
			pv.TriggerUI.composerTriggerIdx = len(items) - 1
		}
	}
	return trig, items
}

func (a *Controller) acceptAgentComposerPopupItem(c *ui.Context, args AgentComposerTriggerArgs) {
	blk, pv, proj, effModel, shownEffort, effSandbox, trig, item, fromKey :=
		args.Blk, args.Pv, args.Proj, args.EffModel, args.ShownEffort, args.effSandbox, args.Trig, args.Item, args.fromKey
	switch item.Kind {
	case "@":
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
			Start: trig.Start,
			End:   trig.End,
			Text:  "@" + item.fileHit.Path + " ",
		}
		mentionPath := item.fileHit.Path
		if !filepath.IsAbs(mentionPath) && item.fileHit.Root != "" {
			mentionPath = filepath.Join(item.fileHit.Root, mentionPath)
		}
		dup := false
		for _, m := range pv.Mentions {
			if m.Name == item.fileHit.Path && m.Path == mentionPath {
				dup = true
				break
			}
		}
		if !dup {
			pv.Mentions = append(pv.Mentions, agentproto.MentionInput{
				Name: item.fileHit.Path,
				Path: mentionPath,
			})
		}
	case "$":
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
			Start: trig.Start,
			End:   trig.End,
			Text:  "",
		}
		dup := false
		for _, sk := range pv.SelectedSkills {
			if sk.Name == item.skill.Name && sk.Path == item.skill.Path {
				dup = true
				break
			}
		}
		if !dup {
			pv.SelectedSkills = append(pv.SelectedSkills, agentproto.SkillInput{
				Name: item.skill.Name,
				Path: item.skill.Path,
			})
		}
	case "/":
		slashSID := a.Host.BlockWorkspaceServerID(blk)
		if slashSID == gateway.LocalServerID && proj.ID != "" {
			slashSID, _ = kit.SplitServerEntityID(proj.ID)
		}
		effEngine := a.effectivePaneEngine(blk, pv)
		if item.providerSlash != "" {
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
				Start: trig.Start,
				End:   trig.End,
				Text:  "/" + item.providerSlash + " ",
			}
			pv.CompFocus.ComposerHandle.Focus(c)
			break
		}
		switch item.SlashID {
		case AgentSlashGoal:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
				Start: trig.Start,
				End:   trig.End,
				Text:  "/goal ",
			}
			pv.CompFocus.ComposerHandle.Focus(c)
		case AgentSlashOrchestrator, AgentSlashOrc:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
				Start: trig.Start,
				End:   trig.End,
				Text:  "/orchestrator ",
			}
			pv.PickerUI.ModelPickerOpen = true
			pv.PickerUI.ModelListOpen = true
			pv.PickerUI.ModelPickerScope = ComposerScopeOrchestration
			pv.PickerUI.ModelPickerOpenedAt = c.Now()
			pv.CompFocus.ComposerHandle.Focus(c)
		case AgentSlashSwarm:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{
				Start: trig.Start,
				End:   trig.End,
				Text:  "/swarm ",
			}
			pv.CompFocus.ComposerHandle.Focus(c)
		case AgentSlashCompact:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk.SessionID != "" && a.Host.SupportsManualCompactionForServer(slashSID, effEngine) {
				a.agentCompactSession(blk.SessionID)
			}
		case agentSlashNew:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			a.AgentCreateSession(proj.ID, blk.ID)
		case agentSlashModel:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.PickerUI.ModelPickerOpen = true
			pv.PickerUI.ModelPickerOpenedAt = c.Now()
		case agentSlashEffort:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.PickerUI.EffortOverride = a.AgentCycleReasoningEffortForEngine(a.Host.Tx(c), slashSID, effEngine, effModel, shownEffort)
			a.AgentRememberComposerSelection(blk, pv)
		case agentSlashSandbox:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.PickerUI.SandboxOverride = a.AgentCycleSandboxMode(a.Host.Tx(c), slashSID, effEngine, proj.RootPath, effSandbox)
			a.AgentRememberComposerSelection(blk, pv)
		case agentSlashFast:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if a.Host.ModelSupportsFastForEngine(slashSID, effEngine, effModel) {
				a.AgentSetPaneFastMode(pv, !a.AgentPaneFastMode(pv))
			}
		case agentSlashClear:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.ClearDraftAll()
			pv.ComposerSelProject = ""
			a.ClearPersistedComposerDraftForPane(blk, pv)
		case AgentSlashReview:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" && a.Host.SupportsNativeReviewForServer(slashSID, effEngine) {
				a.AgentOpenReviewPopover(pv, c.Now())
			}
		case AgentSlashFork:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" {
				a.AgentForkSession(blk.SessionID, "")
			}
		case agentSlashBtw:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: trig.Start, End: trig.End, Text: "/btw "}
			pv.CompFocus.ComposerHandle.Focus(c)
		case AgentSlashRollback:
			pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			a.agentExecuteSlashRollback(blk)
		}
	}

	pv.TriggerUI.ComposerTriggerKind = ""
	pv.TriggerUI.composerTriggerQuery = ""
	pv.TriggerUI.composerTriggerStart = 0
	pv.TriggerUI.composerTriggerEnd = 0
	pv.TriggerUI.composerTriggerIdx = 0
	pv.TriggerUI.composerTriggerShown = ""
	if !fromKey && item.SlashID != agentSlashModel && item.SlashID != AgentSlashReview {
		pv.CompFocus.ComposerHandle.Focus(c)
	}
}

func (a *Controller) agentExecuteSlashRollback(blk *kit.UIBlock) {
	if blk == nil || blk.SessionID == "" {
		return
	}
	sv := a.State.Sessions[blk.SessionID]
	sess, hasSess := a.AgentFindSession(blk.SessionID)
	if (sv != nil && (sv.Status == "running" || sv.RewindInFlight > 0)) || (hasSess && (sess.HasActiveWork() || sess.IsSubagent())) {
		return
	}
	// Route /rollback through the same confirmation dialog as the turn Revert button.
	if sv != nil {
		var lastUser *AgentRenderItem
		for i := len(sv.Items) - 1; i >= 0; i-- {
			it := sv.Items[i]
			if it != nil && it.Kind == "user" && strings.TrimSpace(it.TurnID) != "" &&
				!AgentIsMidTurnSteer(sv, it) && !IsInternalSchedulerHandoffPrompt(it.Text) {
				lastUser = it
				break
			}
		}
		if lastUser != nil {
			a.AgentOpenRollbackConfirm(blk.ID, sv, lastUser)
			return
		}
		if sv.Hydration.Hydrated {
			return
		}
	}
	if hasSess && sess.MessageCount > 0 {
		a.agentRollbackSession(blk.SessionID, 1)
	}
}

type AgentUnifiedComposerArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	Blk         *kit.UIBlock
	Pv          *PaneView
	Proj        agentproto.Project
	EffModel    string
	ShownEffort string
	effSandbox  string
	columnWidth float32
	sideChatRow bool
	HasProj     bool
	Running     bool
	IsDraft     bool
	OnSubmit    func(string)
	onInterrupt func()
}

type agentBottomContextStripArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	Blk         *kit.UIBlock
	Pv          *PaneView
	Sv          *SessionView
	Proj        agentproto.Project
	EffModel    string
	ShownEffort string
	effSandbox  string
	columnWidth float32
	sideChatRow bool
	HasProj     bool
}

type agentComposerTriggerPopupArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	Blk         *kit.UIBlock
	Pv          *PaneView
	Proj        agentproto.Project
	EffModel    string
	ShownEffort string
	effSandbox  string
	local       *agentComposerSmartLocal
	Trig        AgentComposerTrigger
	items       []AgentComposerPopupItem
}

func (a *Controller) renderAgentComposerTriggerPopup(c *ui.Context, card ui.Element, args agentComposerTriggerPopupArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	blk, pv, proj := args.Blk, args.Pv, args.Proj
	effModel, shownEffort, effSandbox := args.EffModel, args.ShownEffort, args.effSandbox
	local, trig, items := args.local, args.Trig, args.items
	if trig.Kind == "" {
		return
	}
	surf := a.Host.AgentSurfaces(t, p)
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
		switch trig.Kind {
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
				kit.ApplyTouchPressScale(c, closeBtn, 0.92, a.Host.AgentMotionDisabled(c))
				closeBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
				closeBtn.OnClick(func() {
					a.Host.TouchHapticLight(c)
					local.dismiss(trig)
					pv.TriggerUI.ComposerTriggerKind = ""
					pv.TriggerUI.composerTriggerIdx = 0
					pv.TriggerUI.composerTriggerShown = ""
				})
			}
		})

		if len(items) == 0 {
			if trig.Kind == "@" && pv.TriggerUI.fileSearchLoading {
				ui.Row(c.Key("composer-trigger-loading-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.Host.AgentMotionDisabled(c))
					ui.Text(c, tx.AgentMentionHeader()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
				return
			}
			if trig.Kind == "$" && proj.ID != "" && a.agentIsSkillsLoading(proj.ID, a.effectivePaneEngine(blk, pv)) {
				ui.Row(c.Key("composer-trigger-skill-loading-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.Host.AgentMotionDisabled(c))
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

		vp := a.Host.Viewport()
		if vp.WindowW == 0 {
			vp = a.Host.UpdateViewportProfile(c)
		}
		touch := a.Host.UseTouchUI(c)
		maxScrollH := float32(220)
		availAboveKB := vp.WindowH - vp.SafeTop - vp.SafeBottom - pv.ComposerH - 64
		if availAboveKB > 0 {
			maxScrollH = min(float32(240), max(float32(110), availAboveKB))
		}
		ui.Scroll(c.Key("composer-trigger-scroll-"+blk.ID)).FillWidth().MaxHeight(maxScrollH).Padding(0, 5).Children(func() {
			ui.Column(c).FillWidth().Gap(1).MinWidth(0).Children(func() {
				for idx, item := range items {
					i := idx
					it := item
					selected := i == pv.TriggerUI.composerTriggerIdx
					minRowH := float32(30)
					if touch {
						minRowH = 44
					}
					row := ui.ButtonBase(c.Key("composer-trigger-row-"+it.Key+"-"+strconv.Itoa(i))).
						FillWidth().MinHeight(minRowH).Padding(5, 10).Radius(8).Gap(8).
						AlignItems(ui.Center).MinWidth(0).
						Label(it.Title).AccessSelected(selected)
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
					kit.ApplyTouchPressScale(c, row, 0.98, a.Host.AgentMotionDisabled(c))
					if selected {
						shownKey := trig.Kind + ":" + strconv.Itoa(i) + ":" + it.Key
						if pv.TriggerUI.composerTriggerShown != shownKey {
							pv.TriggerUI.composerTriggerShown = shownKey
							row.ScrollIntoView()
						}
					}
					row.Children(func() {
						switch it.Kind {
						case "@":
							iconCol := tones.Secondary
							if selected {
								iconCol = p.Accent
							}
							AgentComposerFileIcon(it.fileHit.Path).StandardView(c, iconCol).Shrink(0)
							renderAgentHighlightedFilePath(c, p, tones, it.Title, it.indices)
						case "$":
							ui.Box(c).Padding(1, 5).Radius(5).Shrink(0).
								Background(p.Accent.Alpha(0.12)).Children(func() {
								ui.Text(c, "$").FontSize(11).FontWeight(600).TextColor(p.Accent).SingleLine()
							})
							ui.Text(c, it.Title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
							if it.extBadge != "" && !strings.HasPrefix(strings.ToLower(it.Title), it.extBadge+":") {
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
							ui.Text(c, it.Title).FontSize(12.5).FontWeight(600).TextColor(p.Accent).SingleLine().Shrink(0)
							if it.subtitle != "" {
								ui.Text(c, it.subtitle).FontSize(11.5).TextColor(tones.Secondary).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
						}
					})
					row.OnClick(func() {
						a.Host.TouchHapticSelection(c)
						a.acceptAgentComposerPopupItem(c, AgentComposerTriggerArgs{
							Blk: blk, Pv: pv, Proj: proj,
							EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox,
							Trig: trig, Item: it, fromKey: false,
						})
					})
				}
			})
		})
	})

	if !popupOpen {
		local.dismiss(trig)
		pv.TriggerUI.ComposerTriggerKind = ""
		pv.TriggerUI.composerTriggerIdx = 0
		pv.TriggerUI.composerTriggerShown = ""
	}
}

func agentIsImagePath(p string) bool {
	return agentproto.IsImageAttachmentExt(p) || strings.EqualFold(filepath.Ext(strings.TrimSpace(p)), ".svg")
}

func agentIsRasterImagePath(p string) bool {
	return agentproto.IsImageAttachmentExt(p)
}

func AgentIsAudioPath(p string) bool {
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

func (a *Controller) AgentDraftUnsupportedModalityForEngine(serverID, engine string, pv *PaneView, modelID string) string {
	if a == nil || pv == nil {
		return ""
	}
	modalities := a.Host.ModelModalitiesForEngine(serverID, engine, modelID)
	if len(modalities) == 0 {
		return ""
	}
	hasAudioMod := agentSliceHasModality(modalities, "audio")
	hasImageMod := agentSliceHasModality(modalities, "image")

	hasAudioDraft := false
	hasImageDraft := false
	for _, m := range pv.Media {
		switch m.Kind {
		case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
			hasAudioDraft = true
		case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
			hasImageDraft = true
		}
	}
	for _, att := range pv.Attachments {
		if AgentIsAudioPath(att) {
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

func (a *Controller) agentFindBestModelWithModalityForEngine(serverID, engine, currentModelID, modality string) (agentproto.ModelOption, bool) {
	_ = currentModelID
	if a == nil {
		return agentproto.ModelOption{}, false
	}
	models := a.Host.ModelsForEngine(serverID, engine)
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
