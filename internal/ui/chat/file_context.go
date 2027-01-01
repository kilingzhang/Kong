package chat

import (
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// FileChatTarget returns the chat that files picked in block blockID attach to,
// or nil when no chat is open beside it.
func (a *Controller) FileChatTarget(blockID string) *kit.UIBlock {
	layout := a.Host.WorkspaceLayout()
	if layout == nil {
		return nil
	}
	if wbBlk := a.Host.WorkbenchDockedChatForBlock(blockID); wbBlk != nil {
		return wbBlk
	}
	// A Right Panel tab attaches to the chat its panel belongs to.
	var owner *kit.UIBlock
	if panel := layout.Blocks[a.Host.RightPanelOwningSubBlock(blockID)]; panel != nil {
		owner = a.Host.OwningChatBlockInWindow(layout.WindowContainingBlock(panel.ID), panel)
	}
	return a.resolveSelectionTargetChat(layout.Blocks[blockID], owner)
}

type fileChatAddition struct {
	citation   citpkg.Citation
	attachPath string
}

// prepareFileChatAddition validates a file selection and returns either a
// citation to insert or a whole-file attachment path.
func (a *Controller) prepareFileChatAddition(target *kit.UIBlock, src kit.TextSelectionSource, text string) (fileChatAddition, bool) {
	if a == nil || target == nil || src.FilePath == "" {
		return fileChatAddition{}, false
	}
	chatServer, root, _, _ := a.Host.AgentBlockEffectiveServerAndRoot(target)
	path := src.FilePath
	if root != "" && !remoteAbsPath(path) {
		path = strings.TrimRight(root, "/") + "/" + path
	}
	fileServer := kit.FirstNonEmptyString(src.ServerID, chatServer)
	onThisMac := a.gwMgr.IsLocalMachineNode(fileServer)
	sameMachine := kit.NormalizeServerID(fileServer) == kit.NormalizeServerID(chatServer) ||
		onThisMac && a.gwMgr.IsLocalMachineNode(chatServer)
	if _, agentServer := a.blockServers(target.ID); !sameMachine && !kit.PathInFolder(root, path) {
		// The agent reads its own computer's files too.
		sameMachine = kit.NormalizeServerID(fileServer) == agentServer
	}

	if strings.TrimSpace(text) == "" {
		text = ""
	}
	text = strings.Trim(text, "\r\n")
	if citpkg.RuneLen(text) > citpkg.MaxTextLength {
		// A numbered range the agent can read itself stands in for its text.
		if src.StartLine == 0 || !sameMachine {
			a.Host.QueueToast("warning", a.Host.Tx().AgentCitationTooLong(), "")
			return fileChatAddition{}, false
		}
		text = ""
	}

	if text == "" && src.StartLine == 0 && !src.IsDir {
		// Pictures and audio from this Mac go along as real attachments, so the
		// model sees them. Other files travel as a path unless the chat runs
		// elsewhere, in which case they have to be uploaded.
		media := agentClassifyLocalMedia(path).Kind != agentproto.MediaKindFile
		if onThisMac && (media || !sameMachine) {
			return fileChatAddition{attachPath: path}, true
		}
	}
	if !sameMachine && text == "" {
		a.Host.QueueToast("warning", a.Host.Tx().AgentAddToChatOtherMachine(), "")
		return fileChatAddition{}, false
	}

	cit := citpkg.Citation{
		Version: citpkg.Version, Path: path, Text: text,
		StartLine: src.StartLine, EndLine: max(src.StartLine, src.EndLine),
		Diff: src.Kind == "diff" && text != "",
	}
	if src.IsDir {
		cit.Path = strings.TrimRight(path, "/") + "/"
	}
	if !sameMachine {
		// The host ID names the computer on every device that shows the note.
		cit.EnvironmentID = kit.FirstNonEmptyString(a.gwMgr.DeviceForServer(fileServer), fileServer)
	}
	if !cit.Valid() {
		return fileChatAddition{}, false
	}
	return fileChatAddition{citation: cit}, true
}

// AddFileToChat attaches the file, folder or excerpt described by src and text
// to target's composer. Empty text with no line range attaches the whole file.
func (a *Controller) AddFileToChat(target *kit.UIBlock, src kit.TextSelectionSource, text string) {
	add, ok := a.prepareFileChatAddition(target, src, text)
	if !ok {
		return
	}
	if add.attachPath != "" {
		a.AgentAttachFiles(target.ID, add.attachPath)
		a.revealComposerAddition(target)
		return
	}
	a.insertIntoComposer(target, citpkg.Serialize(add.citation)+" ", " ")
}

// AddFileToChatAndComment inserts a file citation and opens its comment
// editor. Cancelling keeps the citation in the composer.
func (a *Controller) AddFileToChatAndComment(
	target *kit.UIBlock, src kit.TextSelectionSource, text string, anchor ui.Rect,
) {
	add, ok := a.prepareFileChatAddition(target, src, text)
	if !ok {
		return
	}
	if add.attachPath != "" {
		a.AgentAttachFiles(target.ID, add.attachPath)
		a.revealComposerAddition(target)
		// The attachment is a media citation, so the comment lives on that
		// citation like any other file reference.
		pv := a.State.EnsurePaneView(target.ID)
		key, hasKey := AgentMediaDedupKey(agentClassifyLocalMedia(add.attachPath))
		for _, match := range citpkg.Collect(pv.Draft) {
			media, isMedia := AgentCitationToMedia(match.Citation)
			if !isMedia {
				continue
			}
			mediaKey, ok := AgentMediaDedupKey(media)
			if !hasKey || !ok || mediaKey != key {
				continue
			}
			start, _ := AssistantCitationByteRangeToRune(pv.Draft, match.Start, match.End)
			pv.openAgentCitationComment(match.Citation, start, anchor)
			a.Host.InvalidateAllWindows()
			return
		}
		return
	}
	ins := a.insertIntoComposer(target, citpkg.Serialize(add.citation)+" ", " ")
	citationStart := ins.Start
	if strings.HasPrefix(ins.Text, " ") {
		citationStart++
	}
	pv := a.State.EnsurePaneView(target.ID)
	pv.openAgentCitationComment(add.citation, citationStart, anchor)
	a.Host.InvalidateAllWindows()
}

// remoteAbsPath accepts the absolute forms of every machine a chat can run on.
func remoteAbsPath(path string) bool {
	return filepath.IsAbs(path) || strings.HasPrefix(path, "/") || strings.HasPrefix(path, "~") ||
		strings.HasPrefix(path, `\\`) || len(path) > 1 && path[1] == ':'
}

// insertIntoComposer places text at target's caret, set off by sep (a space or
// a line break) from what is before it. A composer that was never focused or is
// off screen appends.
type composerInsertion struct {
	Start int
	Text  string
}

func (a *Controller) insertIntoComposer(target *kit.UIBlock, text, sep string) composerInsertion {
	pv := a.State.EnsurePaneView(target.ID)
	runes := []rune(pv.Draft)
	start, end := len(runes), len(runes)
	box := pv.composer()
	if box != nil {
		if from, to := box.TextSelection(); to > 0 || box.Focused() {
			start = max(0, min(from, len(runes)))
			end = max(start, min(to, len(runes)))
		}
	}
	if start > 0 && runes[start-1] != '\n' && (sep == "\n" || !unicode.IsSpace(runes[start-1])) {
		text = sep + text
	}
	if box != nil {
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: start, End: end, Text: text}
	} else {
		pv.Draft = string(runes[:start]) + text + string(runes[end:])
	}
	a.revealComposerAddition(target)
	return composerInsertion{Start: start, Text: text}
}

// revealComposerAddition focuses the composer that just gained content, or says
// so when it is not on screen.
func (a *Controller) revealComposerAddition(target *kit.UIBlock) {
	pv := a.State.EnsurePaneView(target.ID)
	if pv.composer() != nil {
		pv.FocusComposer()
	} else {
		a.Host.QueueToast("success", a.Host.Tx().AgentAddedToChat(), "")
	}
	if layout := a.Host.WorkspaceLayout(); layout != nil {
		if win := layout.ActiveWindow(); win != nil {
			win.FocusedBlockID = target.ID
		}
	}
	a.Host.InvalidateAllWindows()
}

func fileCitationTooltip(cit citpkg.Citation) string {
	loc := cit.Location()
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(loc)), "data:") {
		if name := strings.TrimSpace(cit.Name); name != "" {
			return name
		}
	}
	return pathfmt.ShortenHome(loc)
}

// agentCitationChipLabel names a citation chip without its comment; sent file
// citations render the full comment below the chip.
func agentCitationChipLabel(tx locales.Messages, cit citpkg.Citation) string {
	label := citpkg.Label(cit)
	if m, ok := AgentCitationToMedia(cit); ok {
		label = AgentMediaDisplayName(tx, m)
	}
	return label
}

// agentCitationDisplayLabel names a composer citation chip. File chips append
// a short comment preview so an added note stays visible after the editor closes.
func agentCitationDisplayLabel(tx locales.Messages, cit citpkg.Citation) string {
	label := agentCitationChipLabel(tx, cit)
	if !cit.IsFile() {
		return label
	}
	comment := strings.Join(strings.Fields(citpkg.Comment(cit)), " ")
	if comment == "" {
		return label
	}
	preview := []rune(comment)
	if len(preview) > 28 {
		preview = append(preview[:28], '…')
	}
	return label + " · " + string(preview)
}

func fileCitationIcon(cit citpkg.Citation) kit.IconRef {
	switch cit.MediaKind {
	case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
		return kit.FileImageIcon
	case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
		return kit.AudioWaveIcon
	case agentproto.MediaKindLocalVideo, agentproto.MediaKindVideo:
		return kit.FileVideoIcon
	}
	if strings.HasSuffix(cit.Path, "/") {
		return kit.FolderIcon
	}
	return kit.FilePreviewIconForPath(cit.Location())
}

// openFileCitation shows an attached file at its lines.
func (a *Controller) openFileCitation(blockID string, cit citpkg.Citation) {
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil {
		blk = a.focusedWorkspaceChat(a.Host.EnsureLayout().ActiveWindow())
	}
	if blk == nil {
		return
	}
	_, root, _, _ := a.Host.AgentBlockEffectiveServerAndRoot(blk)
	target := kit.FilePreviewTarget{Path: strings.TrimSuffix(cit.Path, "/"), Line: cit.StartLine, EndLine: cit.EndLine}
	if cit.EnvironmentID != "" {
		target.ServerID = a.gwMgr.ServerIDForDevice(cit.EnvironmentID)
	}
	a.Host.OpenFilePreviewFromBlock(blk.ID, root, target)
}

// fileChip is a file that a message holds.
type fileChip struct {
	look
	At  UserMessageLocation
	Cit citpkg.Citation
	// Pics are the pictures that stand above the message's words.
	Pics *messagePictures
	// Low is one within a row of a list.
	Low bool
}

func (f fileChip) render() {
	p, tip := f.P, fileCitationTooltip(f.Cit)
	label := agentCitationChipLabel(f.Tx, f.Cit)
	if f.Low {
		label = agentCitationDisplayLabel(f.Tx, f.Cit)
	}
	media, isMedia := AgentCitationToMedia(f.Cit)
	if isMedia && agentMediaHasRichPreview(media) {
		tip = f.Tx.AgentPreviewFileTooltip(AgentMediaDisplayName(f.Tx, media))
	}
	// A picture above the text has only a mark here, by its number when there
	// are several.
	place, above := f.Pics.place(media)
	text := label
	if above {
		label = f.Pics.label(f.Tx, place)
		text = label
		if f.Pics.numbered() {
			text = strconv.Itoa(place + 1)
		}
	}
	chip := ui.ButtonBase().Style(refChipLook(p, f.Low)).Role(ui.RoleLink).Label(label).Tooltip(tip).OnClick(func() {
		kit.PlayTouchHapticSelection()
		switch {
		case above:
			f.openMessagePicture(f.At, f.Pics, f.Tx, place)
		case isMedia:
			f.Host.PreviewMediaAt(f.At, media, label)
		default:
			f.openFileCitation(f.At.BlockID, f.Cit)
		}
	})
	kit.ApplyTouchPressScale(chip, 0.98, kit.MotionContextDisabled())
	kit.KeepPreviewControlInView(chip, f.Low)
	chip.Children(func() {
		fileCitationIcon(f.Cit).View(14, p.AccentOnContainer).Style(s.NoShrink(true))
		refChipText(p, text)
	})
}

// refChipLook is that of what a message refers to, standing in its text.
func refChipLook(p kit.Palette, low bool) s.Attr {
	over := s.Background(p.Accent.Alpha(0.15))
	look := s.Of(
		s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.MaxWidth(480), s.MinWidth(0), s.Padding(5, 8), s.Gap(5), s.Radius(8),
		s.Background(p.Accent.Alpha(0.08)), s.Cursor(s.CursorPointer), s.Hover(over), s.FocusVisible(over),
	)
	if low {
		look = s.Of(look, s.Padding(0, 8), s.Height(kit.AgentSidebarPreviewControlHeight))
	}
	return look
}

func refChipText(p kit.Palette, text string) {
	ui.Text(text).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.AccentOnContainer), s.SingleLine(true), s.MinWidth(0))
}
