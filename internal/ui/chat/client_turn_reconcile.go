package chat

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/locales"
)

func (a *Controller) reconcileAgentTurnCompletedItems(sv *SessionView, ev agentproto.SessionEvent) {
	if sv == nil || ev.TurnID == "" || len(ev.TurnItems) == 0 {
		return
	}
	sess, _ := a.AgentFindSession(ev.SessionID)
	agentchat.ReconcileTurnCompletedItems(&sv.SessionCore, ev, agentchat.ReconcileTurnOpts{
		NormalizeUserText: func(raw string) string {
			return AgentUserMessageText(raw, sess)
		},
		NextOptimisticID: func() string {
			a.State.LocalOptimistic++
			return fmt.Sprintf("evt-item-%d", a.State.LocalOptimistic)
		},
		OnCompactionCompleted: func(_ *agentchat.SessionCore, ri *AgentRenderItem) {
			noteAgentClientCompactionCompleted(sv, ri)
		},
	})
}

// settleOvertakenAgentThoughts reconciles the view after an item update and
// records how often a missing thought completion had to be repaired.
func (a *Controller) settleOvertakenAgentThoughts(sv *SessionView, ev agentproto.SessionEvent) {
	if sv == nil {
		return
	}
	settled := agentchat.SettleOvertakenThoughts(&sv.SessionCore, time.Now())
	if len(settled) == 0 {
		return
	}
	a.recordAgentOvertakenThoughtsDiag(ev.SessionID, ev.ThreadID, settled, len(sv.Items))
}

func (a *Controller) AgentPaneFastMode(pv *PaneView) bool {
	if pv == nil {
		return a.prefs.Interface.FastMode
	}
	if !pv.PickerUI.fastModeInited {
		pv.PickerUI.FastMode = a.prefs.Interface.FastMode
		pv.PickerUI.fastModeInited = true
	}
	return pv.PickerUI.FastMode
}

func (a *Controller) AgentSetPaneFastMode(pv *PaneView, fast bool) {
	if pv != nil {
		pv.PickerUI.FastMode = fast
		pv.PickerUI.fastModeInited = true
	}
	if a.prefs.Interface.FastMode != fast {
		a.prefs.Interface.FastMode = fast
		a.Host.PreferencesChanged()
		return
	}
	a.Host.InvalidateAllWindows()
}

func agentAttachmentFileFilters(tx locales.Messages) []mygo.FileFilter {
	imageExts := []string{"png", "jpg", "jpeg", "webp", "gif", "bmp", "tif", "tiff", "svg"}
	videoExts := []string{"mp4", "mov", "m4v", "webm", "mkv", "avi", "mpg", "mpeg", "3gp", "ogv", "m2ts"}
	audioExts := []string{"wav", "mp3", "m4a", "aac", "ogg", "oga", "flac", "webm", "opus", "mpga", "mpeg"}
	docCodeExts := []string{
		"pdf", "txt", "md", "markdown", "json", "jsonl", "yaml", "yml", "toml", "xml", "csv", "tsv", "log",
		"go", "py", "js", "jsx", "ts", "tsx", "rs", "java", "kt", "swift", "c", "h", "cpp", "hpp", "cc",
		"cs", "rb", "php", "sh", "zsh", "bash", "sql", "html", "css", "scss", "proto", "diff", "patch", "env", "ini", "conf",
	}
	allExts := make([]string, 0, len(imageExts)+len(videoExts)+len(audioExts)+len(docCodeExts))
	seen := make(map[string]struct{}, len(imageExts)+len(videoExts)+len(audioExts)+len(docCodeExts))
	for _, group := range [][]string{imageExts, videoExts, audioExts, docCodeExts} {
		for _, ext := range group {
			if _, ok := seen[ext]; ok {
				continue
			}
			seen[ext] = struct{}{}
			allExts = append(allExts, ext)
		}
	}
	return []mygo.FileFilter{
		{
			Name:       tx.AgentFilterAllSupported(),
			Extensions: allExts,
			MIMETypes:  []string{"image/*", "video/*", "audio/*", "text/*"},
		},
		{
			Name:       tx.AgentFilterImages(),
			Extensions: imageExts,
			MIMETypes:  []string{"image/*"},
		},
		{
			Name:       tx.FilePreviewVideoTitle(),
			Extensions: videoExts,
			MIMETypes:  []string{"video/*"},
		},
		{
			Name:       tx.AgentFilterAudio(),
			Extensions: audioExts,
			MIMETypes:  []string{"audio/*"},
		},
		{
			Name:       tx.AgentFilterDocsCode(),
			Extensions: docCodeExts,
			MIMETypes:  []string{"text/*"},
		},
	}
}

func (a *Controller) AgentAttachFiles(blockID string, paths ...string) {
	if blockID == "" || len(paths) == 0 {
		return
	}
	items := make([]agentproto.MediaInput, 0, len(paths))
	for _, raw := range paths {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		items = append(items, agentClassifyLocalMedia(clean))
	}
	a.AgentAttachMedia(blockID, items...)
}

func AgentAttachmentOpenFilters(tx locales.Messages, desktop bool) []mygo.FileFilter {
	// Mobile document pickers (iOS UIDocumentPickerViewController, Android ACTION_OPEN_DOCUMENT)
	// cannot fall back to an "All Files" dropdown when given a strict extension allowlist,
	// so passing nil unlocks every file type (archives, Office docs, extensionless files, etc.).
	if !desktop {
		return nil
	}
	return agentAttachmentFileFilters(tx)
}

func (a *Controller) AgentOpenAttachmentPicker(blockID string) {
	tx := a.Host.Msg()
	defaultPath := ""
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		if p, ok := a.AgentPaneProject(blk); ok {
			defaultPath = p.RootPath
		}
	}
	if defaultPath == "" {
		if p, ok := a.AgentFindProject(a.State.SidebarSearch.SelectedProjectID); ok {
			defaultPath = p.RootPath
		}
	}
	filters := AgentAttachmentOpenFilters(tx, a.Host.IsDesktopPlatform())
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.Host.MainWindow(),
			Title:       tx.AgentAttachFiles(),
			DefaultPath: defaultPath,
			Filters:     filters,
			Multiple:    true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.Host.AgentRunOnMain(func() {
			a.AgentAttachFiles(blockID, paths...)
		})
	}()
}

func (a *Controller) AgentOpenProjectPicker(targetBlockID string) {
	a.AgentOpenProjectPickerWithDone(targetBlockID, nil)
}

// submittedTurnDelivered reports whether a send whose reply was lost still
// reached the server: its copy of the message is already in the timeline, so
// nothing is left to send.
func submittedTurnDelivered(sv *SessionView, optID, clientMessageID string) bool {
	if it := findAgentItemByOptKey(sv, optID); it != nil && !it.Optimistic {
		return true
	}
	return sv.HasDeliveredClientMessage(clientMessageID)
}

// settleReplayedAgentTurn applies the server's answer to a repeated send: an
// earlier send of this message reached the server and started its turn, and
// the transcript already holds it, or will through events.
func (a *Controller) settleReplayedAgentTurn(o SubmittedTurnOutcome) {
	sv := o.Sv
	removeUnacceptedOptimisticAgentItem(sv, o.optID)
	status := "idle"
	if o.outSession.HasActiveWork() {
		status = "running"
		if o.OutTurnID != "" && !sv.isTurnSettled(o.OutTurnID) {
			sv.ActiveTurnID = o.OutTurnID
		}
	}
	sv.Status = status
	sv.ContentSeq++
	a.SetAgentSessionStatus(o.Req.SessionID, status, "")
}
