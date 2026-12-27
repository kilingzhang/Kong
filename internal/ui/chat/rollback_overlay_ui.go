package chat

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"math"
	"strconv"
	"strings"
	"time"

	"kong/internal/pathfmt"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

func agentItemCopyState(c *ui.Context, sv *SessionView, itemID string) bool {
	if sv == nil || sv.Disclosures.CopiedItemID != itemID {
		return false
	}
	if sv.CopiedAt.IsZero() {
		sv.CopiedAt = c.Now()
	}
	rem := 1260*time.Millisecond - c.Now().Sub(sv.CopiedAt)
	if rem > 0 {
		c.After(rem)
		return true
	}
	sv.Disclosures.CopiedItemID = ""
	sv.CopiedAt = time.Time{}
	return false
}

// TurnFooterActionSize returns the size of an action under a message. On touch
// screens the actions stand far enough apart that a finger presses only one.
func TurnFooterActionSize(c *ui.Context) (w, h float32) {
	if kit.UsesTouchControls(c) {
		return 36, 30
	}
	return 22, 22
}

// turnActionInset is the room at each side of an action's icon that the wider
// action on touch screens adds. A row of actions takes it back at its outer
// edge, so the icon stays in line with the text.
func turnActionInset(c *ui.Context) float32 {
	w, _ := TurnFooterActionSize(c)
	return (w - 22) / 2
}

func renderTurnCopyButton(c *ui.Context, o agentTurnCopyOpts) {
	tones, p, btnKey, swapKey, copyLabel, copiedLabel, textToCopy, copied, disableMotion, sv, itemID :=
		o.Tones, o.P, o.btnKey, o.swapKey, o.copyLabel, o.copiedLabel, o.textToCopy, o.copied, o.DisableMotion, o.Sv, o.ItemID
	label := copyLabel
	icon := kit.CopyIcon
	iconColor := tones.Secondary
	if copied {
		label = copiedLabel
		icon = kit.CopiedIcon
		iconColor = p.Accent
	}
	btnW, btnH := TurnFooterActionSize(c)
	cb := ui.ButtonBase(c.Key(btnKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
		Label(label).Tooltip(label)
	StyleTurnGhostAction(c, cb, p, copied, disableMotion)
	if !copied && (kit.TouchHover(c, cb) || cb.Pressed()) {
		iconColor = p.Text
	}
	cb.Children(func() {
		kit.RenderPillSwap(c, swapKey, strconv.FormatBool(copied), disableMotion, func(ctx *ui.Context) {
			icon.StandardView(ctx, iconColor)
		})
	})
	services := c.Services()
	cb.OnClick(func() {
		kit.PlayTouchHapticSuccess(c)
		services.WriteClipboard(textToCopy)
		if sv != nil {
			sv.Disclosures.CopiedItemID = itemID
			sv.CopiedAt = time.Time{}
		}
	})
}

func (a *Controller) renderAgentUserMetaRow(c *ui.Context, args agentUserMetaRowArgs) {
	tones, p, tx, blockID, item, sv, turnHovered :=
		args.Tones, args.P, args.Tx, args.BlockID, args.Item, args.Sv, args.turnHovered
	if item == nil {
		return
	}
	now := c.Now()
	sessID := ""
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	sess, hasSess := a.AgentFindSession(sessID)
	workMs, live := AgentUserMetaWorkedMsWithSession(sv, sess, hasSess, item, now)
	sentAtMs := item.SentAtMs
	if sentAtMs <= 0 && live && hasSess && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
		sentAtMs = *sess.TurnStartedAt
	}
	sentAt := FormatAgentSentTime(sentAtMs, now)
	// While the turn runs, the status row under the reply owns the only live
	// clock. This bubble shows the turn's total once it has finished.
	showWork := workMs > 0 && !live
	canCopy := strings.TrimSpace(item.Text) != ""
	// Rolling back is turn-level: it rewinds to before the message that started
	// the turn. Mid-turn guidance and read-only subagent prompts show no rollback,
	// and neither does a bot's one permanent conversation.
	isSubagentSess := hasSess && (sess.IsSubagent() || sess.IsBotChat())
	canRollback := !isSubagentSess && sessID != "" && sv != nil && sv.Status != "running" && !(hasSess && sess.HasActiveWork()) && strings.TrimSpace(item.TurnID) != "" &&
		!AgentIsMidTurnSteer(sv, item) && item.Source != agentproto.TurnItemSourceFlowStart
	if sentAt == "" && !showWork && !canCopy && !canRollback {
		return
	}

	itemKey := agentchat.ItemKey(item)
	copied := canCopy && agentItemCopyState(c, sv, itemKey)
	disableMotion := a.Host.AgentMotionDisabled(c)

	touchControls := kit.UsesTouchControls(c)
	btnW, btnH := TurnFooterActionSize(c)
	metaGap := float32(4)
	actionGap := float32(1)
	if touchControls {
		metaGap = 2
		actionGap = 0
	}
	userMetaRow := ui.Row(c.Key("user-meta-" + itemKey)).Shrink(0).MinWidth(0).Gap(metaGap).
		AlignItems(ui.Center)
	if touchControls {
		userMetaRow.MinHeight(btnH).Wrap()
	} else {
		userMetaRow.Height(btnH)
	}
	metaTarget := float32(0)
	if touchControls || turnHovered || copied || userMetaRow.Hovered() {
		metaTarget = 1
	}
	if vis := turnActionVisibility(userMetaRow, "umeta-vis", metaTarget, disableMotion); vis < 0.999 {
		userMetaRow.Opacity(vis)
	}
	userMetaRow.Children(func() {
		if sentAt != "" {
			full := time.UnixMilli(sentAtMs).Local().Format("2006-01-02 15:04:05")
			ui.Text(c, sentAt).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Secondary).
				SingleLine().Tooltip(tx.AgentTurnSentAt(full))
		}
		if showWork {
			if label := FormatAgentWorkDuration(workMs); label != "" {
				if sentAt != "" {
					ui.Text(c, "·").FontSize(kit.FontCaption).TextColor(tones.Tertiary).SingleLine()
				}
				ui.Text(c, tx.AgentTurnWorkedFor(label)).FontSize(kit.FontCaption).FontFeatures("tnum").
					TextColor(tones.Secondary).SingleLine()
			}
		}

		if canCopy || canRollback {
			ui.Row(c).Gap(actionGap).AlignItems(ui.Center).Shrink(0).Margin(0, -turnActionInset(c), 0, -turnActionInset(c)).Children(func() {
				if canCopy {
					renderTurnCopyButton(c, agentTurnCopyOpts{
						Tones: tones, P: p,
						btnKey: "user-copy-" + itemKey, swapKey: "user-copy-swap-" + itemKey,
						copyLabel: tx.AgentCopyUserMessage(), copiedLabel: tx.AgentCopiedUserMessage(), textToCopy: a.Host.Translation().UserBubbleDisplayText(a.TranslationSnapshotForBlock(args.BlockID, item)),
						copied: copied, DisableMotion: disableMotion, Sv: sv, ItemID: itemKey,
					})
				}

				if canRollback {
					rewindKey := AgentPendingOpKey(AgentPendingRewind, sessID)
					rewindActive := a.AgentPendingOpActive(c, rewindKey)
					rewindTarget := a.AgentPendingOpDetail(rewindKey)
					rewindThis := rewindActive && rewindTarget != "" && rewindTarget == item.TurnID
					rollbackLabel := tx.AgentTurnRollbackAction()
					if rewindThis {
						rollbackLabel = tx.AgentRollingBackAction()
					}
					rb := ui.ButtonBase(c.Key("user-rollback-"+itemKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
						Label(rollbackLabel).Tooltip(tx.AgentTurnRollbackTooltip()).Disabled(rewindActive)
					StyleTurnGhostAction(c, rb, p, false, disableMotion)
					rbColor := tones.Secondary
					if rb.Hovered() || rb.Pressed() {
						rbColor = p.Text
					}
					rb.Children(func() {
						if rewindThis {
							kit.RenderPixelOrbitSpinner(c, 12.5, c.Theme().Dark, p, disableMotion)
							return
						}
						agentRollbackIcon.StandardView(c, rbColor)
					})
					if !rewindActive {
						rb.OnClick(func() {
							a.AgentOpenRollbackConfirm(blockID, sv, item)
						})
					}
				}
			})
		}
	})
}

func (a *Controller) AgentOpenRollbackConfirm(blockID string, sv *SessionView, item *AgentRenderItem) {
	if sv == nil || item == nil || sv.Status == "running" || sv.RewindInFlight > 0 || strings.TrimSpace(item.TurnID) == "" {
		return
	}
	sessID := ""
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	if sessID == "" {
		return
	}
	if sess, ok := a.AgentFindSession(sessID); ok && sess.HasActiveWork() {
		return
	}
	start := -1
	for i, it := range sv.Items {
		if it == nil {
			continue
		}
		if it == item || (item.ID != "" && it.ID == item.ID && (item.TurnID == "" || it.TurnID == item.TurnID)) {
			start = i
			break
		}
	}
	if start < 0 {
		return
	}

	st := &a.State.MediaModals.RollbackConfirm
	*st = AgentRollbackConfirm{
		Open:      true,
		BlockID:   blockID,
		SessionID: sessID,
		turnID:    item.TurnID,
		Restore: agentRestoreDraft{
			BlockID:     blockID,
			Text:        translationui.UserOriginalPromptForItem(a.TranslationSnapshotForBlock(blockID, item)),
			Attachments: agentchat.CloneStrings(item.Attachments),
			Media:       agentchat.CloneMedia(item.Media),
			Skills:      agentchat.CloneSkills(item.Skills),
			Mentions:    agentchat.CloneMentions(item.Mentions),
		},
		ExpandedFiles: make(map[int]bool),
	}

	userTurnCount := 0
	for _, it := range sv.Items[start:] {
		if it != nil && it.Kind == "user" && it.Phase != "steer" && !IsInternalSchedulerHandoffPrompt(it.Text) {
			userTurnCount++
		}
	}
	st.TurnCount = userTurnCount
	if st.TurnCount < 1 {
		st.TurnCount = 1
	}
	a.agentPreviewRollback(sessID, item.TurnID)
	a.Host.InvalidateAllWindows()
}

// showFiles takes over what the server says about the files.
func (st *AgentRollbackConfirm) showFiles(files agentproto.RollbackFiles) {
	rel := func(path string) string { return kit.FirstNonEmptyString(kit.RelPath(files.Root, path), path) }
	st.filesToken, st.filesReason, st.filesPath = files.Token, files.Reason, rel(files.Path)
	st.withFiles = files.Token != "" && files.Count > 0
	st.Files, st.FileCount, st.TotalAdditions, st.TotalDeletions = nil, files.Count, 0, 0
	st.ExpandedFiles = map[int]bool{}
	for _, ch := range files.Changes {
		st.TotalAdditions += ch.Additions
		st.TotalDeletions += ch.Deletions
		st.Files = append(st.Files, agentRollbackFile{Path: ch.Path, Rel: rel(ch.Path), change: ch})
	}
}

func (a *Controller) AgentRestoreDraft(sessionID string, restore *agentRestoreDraft) {
	if restore == nil || sessionID == "" {
		return
	}
	apply := func(blk *kit.UIBlock) {
		pv := a.State.EnsurePaneView(blk.ID)
		pv.Draft = restore.Text
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: restore.Text}
		pv.Media, pv.Attachments = AgentFilterMediaNotInPrompt(restore.Text, restore.Media, restore.Attachments)
		pv.SelectedSkills = agentchat.CloneSkills(restore.Skills)
		pv.Mentions = agentchat.CloneMentions(restore.Mentions)
		pv.CompFocus.ComposerHandle.Focus()
		a.SavePersistedPaneDraft(blk, pv, "")
	}
	if blk := a.Host.EnsureLayout().Blocks[restore.BlockID]; blk != nil && blk.SessionID == sessionID {
		apply(blk)
		a.Host.InvalidateAllWindows()
		return
	}
	applied := false
	for _, blk := range a.Host.EnsureLayout().Blocks {
		if blk != nil && blk.SessionID == sessionID {
			apply(blk)
			applied = true
		}
	}
	if !applied {
		a.restoreAgentFailedDraftToSessionView(sessionID, restore.Text, restore.Attachments, restore.Media, restore.Skills, restore.Mentions)
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) AgentRollbackOverlay(c *ui.Context, t *ui.Theme, p kit.Palette) {
	st := &a.State.MediaModals.RollbackConfirm
	if !st.Open {
		return
	}
	tx := a.Host.Tx(c)
	tones := a.Host.AgentChatTones(t, p)
	surf := a.Host.AgentSurfaces(t, p)

	rewindPending := a.AgentPendingOpActive(c, AgentPendingOpKey(AgentPendingRewind, st.SessionID))
	closeDialog := func() {
		st.Open = false
		a.Host.InvalidateAllWindows()
	}
	confirmDialog := func() {
		if !st.Open || rewindPending || st.checking {
			return
		}
		sessionID := st.SessionID
		turnID := st.turnID
		restore := st.Restore
		files := ""
		if st.withFiles {
			files = st.filesToken
		}
		st.Err = ""
		a.agentRollbackSession(sessionID, turnID, files, &restore, func(err error) {
			if a.State.MediaModals.RollbackConfirm.SessionID != sessionID {
				return
			}
			if err != nil {
				// Keep the dialog open with the reason here: it is where the
				// user just confirmed, and the transcript banner may be far away.
				a.State.MediaModals.RollbackConfirm.Err = err.Error()
				if files != "" {
					a.agentPreviewRollback(sessionID, turnID) // the files may have changed
				}
				a.Host.InvalidateAllWindows()
				return
			}
			a.State.MediaModals.RollbackConfirm.Open = false
			a.Host.InvalidateAllWindows()
		})
	}

	ui.DialogBase(c.Key("codex-rollback-confirm"), &st.Open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, bodyMaxH := a.Host.ConfigureAdaptiveDialog(c, backdrop, panel, 600)
		panel.Column().
			Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).
			Gap(12).Clip()
		a.Host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if !st.Open {
			return
		}
		if a.Host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "codex-rollback-confirm", Sheet: sheet, Open: &st.Open, OnDismiss: closeDialog, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder}) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := a.Host.TouchControlSize(c, 28)
		listMaxH := min(float32(330), max(float32(120), bodyMaxH-80))

		panel.Children(func() {
			ui.Text(c, tx.AgentRollbackConfirmTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Shrink(0)
			ui.Text(c, tx.AgentRollbackConfirmBody(st.TurnCount)).FontSize(kit.FontBody).TextColor(tones.Secondary).Shrink(0)
			ui.Text(c, tx.AgentRollbackForgetsNote()).FontSize(kit.FontCaption).TextColor(tones.Tertiary).Shrink(0)
			if st.Summary {
				ui.Text(c.Key("codex-rollback-summary"), tx.AgentRollbackSummaryNote()).FontSize(kit.FontLabel).TextColor(p.Warning).Shrink(0)
			}

			switch {
			case st.checking || st.filesReason != "" || st.FileCount > 0:
				a.renderAgentRollbackScope(c, p, tones, surf)
			case st.filesToken != "":
				ui.Text(c, tx.AgentRollbackNoFiles()).FontSize(kit.FontLabel).TextColor(tones.Secondary)
			}
			if st.withFiles {
				a.renderAgentRollbackFilesList(c, agentRollbackViewArgs{
					T: t, P: p, Tones: tones, Surf: surf, listMaxH: listMaxH,
				})
			}

			if st.Err != "" && !rewindPending {
				ui.Row(c.Key("codex-rollback-error")).FillWidth().Padding(7, 10).Radius(8).Gap(8).AlignItems(ui.Center).
					Background(p.DangerContainer.Alpha(0.72)).Border(0.5, p.Danger.Alpha(0.30)).Children(func() {
					kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
					ui.Text(c, pathfmt.ShortenHomeInText(st.Err)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
				})
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				if rewindPending {
					ui.Row(c.Key("codex-rollback-busy")).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.Host.AgentMotionDisabled(c))
						ui.Text(c, tx.AgentRollingBackAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
					})
					return
				}
				kit.SettingsButton(c, "codex-rollback-cancel", p, tx.AgentRollbackCancelAction()).
					MinHeight(btnH).OnClick(closeDialog)
				kit.SettingsDangerButton(c, "codex-rollback-confirm", p, tx.AgentRollbackConfirmAction()).
					Disabled(st.checking).MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}

// renderAgentRollbackScope asks whether the files go back as well. Where they
// cannot, it says why.
func (a *Controller) renderAgentRollbackScope(c *ui.Context, p kit.Palette, tones kit.AgentTones, surf kit.AgentSurfaceSpec) {
	st := &a.State.MediaModals.RollbackConfirm
	tx := a.Host.Tx(c)
	filesNote := ""
	switch {
	case st.checking:
		filesNote = tx.AgentRollbackFilesChecking()
	case st.filesReason == agentproto.RollbackFilesNoWorktree:
		filesNote = tx.AgentRollbackFilesNoWorktree()
	case st.filesReason == agentproto.RollbackFilesOffline:
		filesNote = tx.AgentRollbackFilesOffline()
	case st.filesReason == agentproto.RollbackFilesShared:
		filesNote = tx.AgentRollbackFilesShared()
	case st.filesReason == agentproto.RollbackFilesMoved:
		filesNote = tx.AgentRollbackFilesMoved()
	case st.filesReason == agentproto.RollbackFilesConflict:
		filesNote = tx.AgentRollbackFilesConflict(st.filesPath)
	case st.filesReason != "":
		filesNote = tx.AgentRollbackFilesNotRecorded()
	default:
		filesNote = tx.AgentRollbackScopeFilesNote(st.FileCount)
	}
	option := func(key, title, note string, on, off bool, pick func()) {
		b := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(a.Host.TouchControlSize(c, 44)).Padding(8, 12).Gap(10).Radius(10).
			AlignItems(ui.Center).Justify(ui.Start).Role(ui.RoleRadio).Checked(on).Label(title).Disabled(off).Border(1, surf.PopoverBorder)
		ring := tones.Tertiary
		if on {
			ring = p.Accent
			b.Background(p.Accent.Alpha(0.08)).Border(1, p.Accent.Alpha(0.55))
		} else if !off && b.Hovered() {
			b.Background(p.Hover)
		}
		titleColor := p.Text
		if off {
			titleColor = tones.Tertiary
		}
		b.OnClick(pick).Children(func() {
			ui.Row(c).Size(16, 16).Radius(8).Center().Shrink(0).Border(1.5, ring).Children(func() {
				if on {
					ui.Box(c).Size(8, 8).Radius(4).Background(p.Accent)
				}
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(titleColor)
				ui.Text(c.Key("note"), note).FontSize(kit.FontLabel).TextColor(tones.Secondary)
			})
		})
	}
	set := func(withFiles bool) func() {
		return func() {
			st.withFiles = withFiles
			a.Host.InvalidateAllWindows()
		}
	}
	ui.Column(c.Key("codex-rollback-scope")).FillWidth().Gap(6).Shrink(0).Role(ui.RoleRadioGroup).Label(tx.AgentRollbackScope()).Children(func() {
		option("messages", tx.AgentRollbackScopeMessages(), tx.AgentRollbackScopeMessagesNote(), !st.withFiles, false, set(false))
		option("files", tx.AgentRollbackScopeFiles(), filesNote, st.withFiles, st.checking || st.filesReason != "", set(true))
	})
}

func (a *Controller) renderAgentRollbackFilesList(c *ui.Context, args agentRollbackViewArgs) {
	t, p, tones, surf, listMaxH := args.T, args.P, args.Tones, args.Surf, args.listMaxH
	st := &a.State.MediaModals.RollbackConfirm
	tx := a.Host.Tx(c)
	ct := a.Host.AgentCardColors(t, p, tones)
	monoFont := a.Host.MonoFontFamily()
	headerFont := a.Host.ScaledCardMonoFont(kit.FontLabel)

	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, tx.AgentRollbackFilesTitle()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine()
		if st.TotalAdditions > 0 {
			ui.Text(c, "+"+fmt.Sprint(st.TotalAdditions)).FontSize(kit.FontLabel).
				TextColor(p.Success).FontFeatures("tnum").SingleLine()
		}
		if st.TotalDeletions > 0 {
			ui.Text(c, "-"+fmt.Sprint(st.TotalDeletions)).FontSize(kit.FontLabel).
				TextColor(p.Danger).FontFeatures("tnum").SingleLine()
		}
		ui.Box(c).Grow(1)
		if !kit.UsesTouchControls(c) {
			ui.Text(c, tx.AgentRollbackFilesHint()).FontSize(kit.FontCaption).TextColor(tones.Tertiary.Alpha(0.8)).SingleLine()
		}
	})

	if st.FileCount > 8 {
		ui.TextInputBase(c.Key("codex-rollback-file-filter"), &st.fileFilter).
			Bind(&st.fileFilterH).FillWidth().Height(a.Host.TouchControlSize(c, 26)).Radius(7).Padding(0, 8).FontSize(kit.FontLabel).
			Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).
			TextColor(p.Text).PlaceholderColor(tones.Tertiary).
			Placeholder(tx.AgentRollbackFileFilter()).Label(tx.AgentRollbackFileFilter()).Shrink(0)
	}

	filter := strings.ToLower(strings.TrimSpace(st.fileFilter))
	matchesFilter := func(f *agentRollbackFile) bool {
		if filter == "" {
			return true
		}
		return strings.Contains(strings.ToLower(f.Rel), filter) ||
			strings.Contains(strings.ToLower(f.Path), filter)
	}

	ui.Scroll(c.Key("codex-rollback-files-scroll")).FillWidth().MaxHeight(listMaxH).Shrink(1).MinWidth(0).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Radius(8).Clip().
			Background(ct.HeaderBg).Border(0.5, surf.PopoverBorder).Children(func() {
			shownAny := false
			for idx := range st.Files {
				f := &st.Files[idx]
				if !matchesFilter(f) {
					continue
				}
				if shownAny {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
				shownAny = true
				expanded := st.ExpandedFiles[idx]
				hdr := ui.ButtonBase(c.Key("codex-rollback-file-"+strconv.Itoa(idx))).
					Height(a.Host.TouchControlSize(c, 30)).Padding(5, 8).Gap(6).AlignItems(ui.Center).Justify(ui.Start).
					FillWidth().MinWidth(0).Label(f.Rel).Tooltip(tx.AgentRollbackFilesHint())
				if hdr.Pressed() {
					hdr.Background(p.Pressed)
				} else if hdr.Hovered() {
					hdr.Background(p.Hover)
				}
				openProg := a.Host.AgentProgress(hdr, "rollback-file-open-"+strconv.Itoa(idx), expanded, c)
				hdr.Children(func() {
					switch f.change.Kind {
					case "add":
						kit.RenderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentRollbackFileReturns(), false)
					case "delete":
						kit.RenderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentRollbackFileRemoved(), false)
					}
					ui.Text(c, f.Rel).Font(monoFont).FontSize(headerFont).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					ui.Box(c).Grow(1)
					if f.change.Additions > 0 {
						ui.Text(c, "+"+fmt.Sprint(f.change.Additions)).Font(monoFont).FontSize(kit.FontLabel).
							TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
					}
					if f.change.Deletions > 0 {
						ui.Text(c, "-"+fmt.Sprint(f.change.Deletions)).Font(monoFont).FontSize(kit.FontLabel).
							TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
					}
					kit.RenderDisclosureChevron(c, 12, 1, openProg*90, tones.Tertiary)
				})
				hdr.OnClick(func() {
					st.ExpandedFiles[idx] = !st.ExpandedFiles[idx]
					a.Host.InvalidateAllWindows()
				})
				if !expanded {
					continue
				}
				if !f.RowsLoaded {
					rows, _, _, _ := kit.ParseFileChangeDiffRows(f.change)
					if len(rows) > agentRollbackMaxRowsPerFile {
						f.Truncated = len(rows) - agentRollbackMaxRowsPerFile
						rows = rows[:agentRollbackMaxRowsPerFile]
					}
					f.Rows = rows
					f.RowsLoaded = true
				}
				a.renderAgentRollbackFileRows(c, args, f.Rows)
				if f.Truncated > 0 {
					ui.Row(c).Padding(2, 8).MinWidth(0).Children(func() {
						ui.Text(c, tx.AgentRollbackMoreLines(f.Truncated)).Font(monoFont).FontSize(kit.FontMicro).
							TextColor(tones.Tertiary).SingleLine()
					})
				}
			}
			if !shownAny {
				ui.Row(c).Padding(8, 10).MinWidth(0).Children(func() {
					ui.Text(c, tx.AgentRollbackNoMatches()).FontSize(kit.FontLabel).
						TextColor(tones.Secondary).SingleLine()
				})
			}
			if hidden := st.FileCount - len(st.Files); hidden > 0 && filter == "" {
				ui.Row(c).Padding(4, 8).MinWidth(0).Children(func() {
					ui.Text(c, tx.AgentRollbackMoreFiles(hidden)).FontSize(kit.FontCaption).
						TextColor(tones.Tertiary).SingleLine()
				})
			}
		})
	})
}

func (a *Controller) renderAgentRollbackFileRows(c *ui.Context, args agentRollbackViewArgs, rows []kit.DiffRow) {
	t, p, tones := args.T, args.P, args.Tones
	ct := a.Host.AgentCardColors(t, p, tones)
	monoFont := a.Host.MonoFontFamily()
	codeFont := a.Host.ScaledCardMonoFont(kit.FontLabel)
	for _, r := range rows {
		switch r.Kind {
		case "hunk":
			ui.Row(c).Padding(2, 8).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
				ui.Text(c, r.Raw).Font(monoFont).FontSize(kit.FontCaption).TextColor(tones.Tertiary).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		default:
			rowBg := ui.Color{}
			barCol := ui.Color{}
			textCol := tones.Secondary
			switch r.Kind {
			case "add":
				rowBg = ct.AddBg
				barCol = ct.AddBar
				textCol = p.Text
			case "del":
				rowBg = ct.DelBg
				barCol = ct.DelBar
				textCol = p.Text.Mix(p.Danger, 0.2)
			}
			row := ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Stretch)
			if rowBg.A > 0 {
				row.Background(rowBg)
			}
			row.Children(func() {
				if barCol.A > 0 {
					ui.Box(c).Width(2).Shrink(0).Background(barCol)
				}
				ui.Text(c, r.Raw).Font(monoFont).FontSize(codeFont).TextColor(textCol).
					SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Padding(1, 8, 1, 6)
			})
		}
	}
}

// renderAgentRolledBackBanner tells about the last rollback, and offers to undo
// it where that is possible, until the next message is sent.
func (a *Controller) renderAgentRolledBackBanner(c *ui.Context, b agentComposerBannerCtx) {
	rb := b.Sess.Rollback
	text := b.Tx.AgentRolledBack(rb.Messages)
	if rb.Summary {
		text = b.Tx.AgentRolledBackSummary(rb.Messages)
	}
	if rb.Files > 0 {
		if strings.HasSuffix(text, ".") { // Chinese puts no space between sentences
			text += " "
		}
		text += b.Tx.AgentRolledBackFiles(rb.Files)
	}
	undo := b.Tx.AgentRollbackUndo()
	if rb.Final { // the messages stay removed
		undo = b.Tx.AgentRollbackUndoFiles()
	}
	var actions []agentBannerAction
	if !rb.Final || rb.FilesID != "" {
		actions = []agentBannerAction{{
			Key: "rolled-back-undo-" + b.BlockID, Label: undo,
			OnClick: func() { a.agentUndoRollback(b.Sess.ID) },
		}}
	}
	renderAgentSessionStatusBanner(a, c, agentStatusBannerArgs{
		T: b.T, P: b.P, Tones: b.Tones, Tx: b.Tx,
		Key:     "rolled-back-banner-" + b.BlockID + "-" + b.Sess.ID,
		Text:    text,
		AvailW:  b.AvailW,
		Icon:    &agentRollbackIcon,
		Long:    rb.Summary || rb.Files > 0,
		Actions: actions,
	}, rb.ID, nil)
}
