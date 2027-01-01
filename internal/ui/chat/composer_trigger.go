package chat

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type AgentSlashCmdID string

const (
	AgentSlashCompact  AgentSlashCmdID = "compact"
	agentSlashNew      AgentSlashCmdID = "new"
	agentSlashClear    AgentSlashCmdID = "clear"
	AgentSlashReview   AgentSlashCmdID = "review"
	AgentSlashHooks    AgentSlashCmdID = "hooks"
	AgentSlashFork     AgentSlashCmdID = "fork"
	agentSlashBtw      AgentSlashCmdID = "btw"
	AgentSlashRollback AgentSlashCmdID = "rollback"
	AgentSlashGoal     AgentSlashCmdID = "goal"
	AgentSlashHive     AgentSlashCmdID = "hive"
	AgentSlashWorkflow AgentSlashCmdID = "workflow"
)

type AgentComposerTrigger struct {
	Kind  string // "", "@", "#", "$", "/"
	Start int    // rune index in draft
	End   int    // rune index of caret
	Query string
	// After is the command already written that this "/" trigger follows.
	After AgentSlashCmdID
}

type AgentComposerPopupItem struct {
	Key           string
	Kind          string
	Title         string
	subtitle      string
	nsBadge       string
	indices       []int
	fileHit       agentproto.FuzzyFileHit
	skill         agentproto.SkillMeta
	app           agentproto.BotApp // an app of the bot whose chat this is
	task          TaskOffer
	SlashID       AgentSlashCmdID
	providerSlash string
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
	if strings.Contains(draft, "[") {
		for _, ref := range CollectAgentPromptReferences(draft) {
			rStart, rEnd := AssistantCitationByteRangeToRune(draft, ref.Start, ref.End)
			if rStart < selStart && selStart <= rEnd {
				return AgentComposerTrigger{}
			}
		}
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
	case '@', '#', '$':
		if start > 0 && !unicode.IsSpace(runes[start-1]) {
			return AgentComposerTrigger{}
		}
		return AgentComposerTrigger{Kind: string(sigil), Start: start, End: selStart, Query: query}
	case '/':
		trig := AgentComposerTrigger{Kind: "/", Start: start, End: selStart, Query: query}
		if before := strings.TrimSpace(string(runes[:start])); before != "" {
			partner, ok := agentSlashPartner(before)
			if !ok {
				return AgentComposerTrigger{}
			}
			trig.After = partner
		}
		return trig
	}
	// Chinese and Japanese put no space before an @ or a #: it starts a mention
	// wherever a sent message would read one.
	for at := selStart - 1; at > start; at-- {
		if (runes[at] == '@' || runes[at] == '#') && agentTypedMentionBoundary(runes[at-1]) {
			return AgentComposerTrigger{Kind: string(runes[at]), Start: at, End: selStart, Query: string(runes[at+1 : selStart])}
		}
	}
	return AgentComposerTrigger{}
}

func AgentComposerFileIcon(path string) kit.IconRef {
	if AgentIsAudioPath(path) {
		return kit.AudioWaveIcon
	}
	if agentproto.IsVideoAttachmentExt(path) || kit.IsVideoPreviewExt(path) {
		return kit.FileVideoIcon
	}
	if agentIsImagePath(path) {
		return kit.FileImageIcon
	}
	switch strings.ToLower(kit.RemotePathExt(path)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".rs", ".py", ".rb", ".swift", ".c", ".cc", ".cpp", ".h", ".java", ".kt", ".json", ".yaml", ".yml", ".toml", ".sh", ".zsh", ".sql", ".css", ".html":
		return kit.FileCodeIcon
	default:
		return kit.FileDocIcon
	}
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

func (a *Controller) agentExecuteSlashRollback(blk *kit.UIBlock) {
	if blk == nil || blk.SessionID == "" {
		return
	}
	sv := a.State.Sessions[blk.SessionID]
	sess, hasSess := a.AgentFindSession(blk.SessionID)
	if (sv != nil && (sv.Status == "running" || sv.RewindInFlight > 0)) || (hasSess && (sess.HasActiveWork() || sess.IsSubagent() || sess.IsBotChat())) {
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
		a.agentRollbackSession(blk.SessionID, "", "", nil, nil)
	}
}

func agentIsImagePath(p string) bool {
	return agentproto.IsImageAttachmentExt(p) || strings.EqualFold(kit.RemotePathExt(p), ".svg")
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
	inlineMedia, _ := AgentExtractInlineCitationMedia(pv.Draft)
	for _, m := range append(inlineMedia, pv.Media...) {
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

// same reports whether the list that is put away was open for what trig asks.
func (trig AgentComposerTrigger) same(other AgentComposerTrigger) bool {
	return trig.Kind != "" && trig.Kind == other.Kind && trig.Start == other.Start && trig.Query == other.Query
}

// closeList closes the list over the message box.
func (st *paneTriggerSearchState) closeList() {
	st.ComposerTriggerKind, st.trig, st.items, st.at = "", AgentComposerTrigger{}, nil, 0
}

// putListAway closes the list until something else is typed.
func (st *paneTriggerSearchState) putListAway() {
	st.putAway = st.trig
	st.closeList()
	st.files.stop()
}

// pops reports whether the list over the box is open.
func (b composer) pops() bool { return b.Pv.TriggerUI.ComposerTriggerKind != "" }

// followTyping has the box go by its text and its caret: no end of the
// selection lies within a chip, and the word at the caret opens a list.
func (b composer) followTyping() {
	in, st := b.at.text, &b.Pv.TriggerUI
	if in == nil || b.locked() {
		return
	}
	draft, names := b.Pv.Draft, b.chipsIn()
	anchor, caret := in.TextAnchorCaret()
	from, to := anchor, caret
	names.Trig = AgentComposerTrigger{}
	if chips := b.composerChips(draft, names); len(chips) > 0 {
		// A name at the end may still be typed on. The list says whether it is.
		end := utf8.RuneCountInString(draft)
		settled := slices.DeleteFunc(slices.Clone(chips), func(c composerChip) bool {
			return c.End == end && (c.Kind == composerChipSkill || c.Kind == composerChipMention)
		})
		from, to = outsideChips(settled, from, to)
	}
	b.followList(draft, min(from, to), max(from, to))
	if len(draft) > 0 {
		from, to = outsideChips(b.composerChips(draft, b.chipsIn()), from, to)
	}
	if (from != anchor || to != caret) && !in.Composing() {
		in.SetTextSelection(from, to)
	}
	if in.Focused() || st.ComposerSelTracked {
		n := utf8.RuneCountInString(draft)
		st.ComposerSelStart = max(0, min(from, to, n))
		st.ComposerSelEnd = max(st.ComposerSelStart, min(max(from, to), n))
		st.ComposerSelTracked = true
	}
}

// chipsIn is what the names in the message are looked up by now.
func (b composer) chipsIn() composerChipsIn {
	return composerChipsIn{Blk: b.Blk, Pv: b.Pv, Proj: b.now.Proj, HasProj: b.now.HasProj, Trig: b.Pv.TriggerUI.trig}
}

// followList opens, fills and closes the list for the word before the caret.
func (b composer) followList(draft string, start, end int) {
	st, proj := &b.Pv.TriggerUI, b.now.Proj
	trig := detectAgentComposerTrigger(draft, start, end)
	if trig.Kind == "" || trig.same(st.putAway) {
		st.files.stop()
		st.closeList()
		if trig.Kind == "" {
			st.putAway = AgentComposerTrigger{}
		}
		return
	}
	st.putAway = AgentComposerTrigger{}
	if st.trig.Kind != trig.Kind {
		st.rows = 0
	}
	if st.trig.Kind != trig.Kind || st.trig.Query != trig.Query {
		st.at = 0
		if trig.Kind == "@" && b.now.HasProj && proj.ID != "" {
			b.agentSearchFilesAsync(b.Blk.ID, proj.ID, trig.Query)
		}
	}
	st.trig = trig
	st.items = b.BuildAgentComposerPopupItems(b.listArgs())
	if len(st.items) == 0 && (trig.Kind == "/" || trig.Kind == "#" && trig.Query != "") {
		// A word that is no command, and a #123 or #tag that is no task, are
		// part of the message.
		st.closeList()
		return
	}
	st.ComposerTriggerKind = trig.Kind
	st.at = max(0, min(st.at, len(st.items)-1))
	if trig.Kind != "@" || !st.files.loading {
		st.rows = len(st.items)
	}
}

func (b composer) listArgs() AgentComposerTriggerArgs {
	n := b.now
	return AgentComposerTriggerArgs{
		Blk: b.Blk, Pv: b.Pv, Proj: n.Proj, HasProj: n.HasProj, EffModel: n.Model, ShownEffort: n.Effort, effSandbox: n.Sandbox, Tx: b.Tx,
		Trig: b.Pv.TriggerUI.trig,
	}
}

// take does what an entry of the list stands for.
func (b composer) take(it AgentComposerPopupItem, fromKey bool) {
	args := b.listArgs()
	args.Item, args.fromKey = it, fromKey
	b.acceptAgentComposerPopupItem(args)
}

func (a *Controller) acceptAgentComposerPopupItem(args AgentComposerTriggerArgs) {
	pv, trig, item := args.Pv, args.Trig, args.Item
	write := func(text string) {
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: trig.Start, End: trig.End, Text: text}
	}
	switch item.Kind {
	case "@":
		if item.app.ID != "" {
			write("@" + item.app.Name + " ")
			break
		}
		name := item.fileHit.Path
		write("@" + name + " ")
		path := name
		if !kit.IsAnyOSAbsPath(path) && item.fileHit.Root != "" {
			path = kit.JoinRemoteOrLocalPath(item.fileHit.Root, path)
		}
		if !slices.ContainsFunc(pv.Mentions, func(m agentproto.MentionInput) bool { return m.Name == name && m.Path == path }) {
			pv.Mentions = append(pv.Mentions, agentproto.MentionInput{Name: name, Path: path})
		}
	case "#":
		// The name alone is what a sent message is read for.
		write(item.task.Name + " ")
	case "$":
		if agentComposerDraftHasSkill(pv.Draft, item.skill.Name, trig.Start, trig.End) {
			write("") // it is named already
		} else {
			write("$" + item.skill.Name + " ")
		}
	case "/":
		if item.providerSlash != "" {
			write("/" + item.providerSlash + " ")
			pv.FocusComposer()
		} else if cmd, ok := agentBuiltinSlashCommand(string(item.SlashID)); ok {
			a.acceptBuiltinSlashCommand(cmd, args)
		}
	}
	pv.TriggerUI.closeList()
	if cmd, _ := agentBuiltinSlashCommand(string(item.SlashID)); !args.fromKey && !cmd.opensSurface {
		pv.FocusComposer()
	}
}

// AgentComposerTriggerArgs is what was picked in the list over the message box.
type AgentComposerTriggerArgs struct {
	Blk         *kit.UIBlock
	Pv          *PaneView
	Proj        agentproto.Project
	HasProj     bool
	EffModel    string
	ShownEffort string
	effSandbox  string
	Tx          locales.Messages
	Trig        AgentComposerTrigger
	Item        AgentComposerPopupItem
	fromKey     bool
}
