package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"math"
	"strconv"
	"strings"
	"time"

	"kong/internal/pathfmt"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

func agentItemCopyState(c *ui.Context, sv *agentSessionView, itemID string) bool {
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

func turnFooterActionSize(c *ui.Context) (w, h float32) {
	if kit.UsesTouchControls(c) {
		return 22, 30
	}
	return 22, 22
}

func renderTurnCopyButton(c *ui.Context, o agentTurnCopyOpts) {
	tones, p, btnKey, swapKey, copyLabel, copiedLabel, textToCopy, copied, disableMotion, sv, itemID :=
		o.tones, o.p, o.btnKey, o.swapKey, o.copyLabel, o.copiedLabel, o.textToCopy, o.copied, o.disableMotion, o.sv, o.itemID
	label := copyLabel
	icon := kit.CopyIcon
	iconColor := tones.Secondary
	if copied {
		label = copiedLabel
		icon = kit.CopiedIcon
		iconColor = p.Accent
	}
	btnW, btnH := turnFooterActionSize(c)
	cb := ui.ButtonBase(c.Key(btnKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
		Label(label).Tooltip(label)
	styleTurnGhostAction(c, cb, p, copied, disableMotion)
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

func (a *app) renderAgentUserMetaRow(c *ui.Context, args agentUserMetaRowArgs) {
	tones, p, tx, blockID, item, sv, turnHovered :=
		args.tones, args.p, args.tx, args.blockID, args.item, args.sv, args.turnHovered
	if item == nil {
		return
	}
	now := c.Now()
	sessID := ""
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	sess, hasSess := a.agentFindSession(sessID)
	workMs, live := agentUserMetaWorkedMsWithSession(sv, sess, hasSess, item, now)
	if live && !c.WindowHidden() {
		// The elapsed time ticks once a second while the turn is still running.
		c.After(time.Second)
	}
	sentAtMs := item.SentAtMs
	if sentAtMs <= 0 && live && hasSess && sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
		sentAtMs = *sess.TurnStartedAt
	}
	sentAt := formatAgentSentTime(sentAtMs, now)
	showWork := workMs > 0
	canCopy := strings.TrimSpace(item.Text) != ""
	// Rolling back is turn-level: it rewinds to before the message that started
	// the turn. Mid-turn guidance and read-only subagent prompts show no rollback.
	isSubagentSess := hasSess && sess.IsSubagent()
	canRollback := !isSubagentSess && sessID != "" && sv != nil && sv.Status != "running" && !(hasSess && sess.HasActiveWork()) && strings.TrimSpace(item.TurnID) != "" &&
		!agentIsMidTurnSteer(sv, item)
	if sentAt == "" && !showWork && !canCopy && !canRollback {
		return
	}

	itemKey := agentchat.ItemKey(item)
	copied := canCopy && agentItemCopyState(c, sv, itemKey)
	disableMotion := a.agentMotionDisabled(c)

	touchControls := kit.UsesTouchControls(c)
	btnW, btnH := turnFooterActionSize(c)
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
			ui.Text(c, sentAt).FontSize(11).FontFeatures("tnum").TextColor(tones.Secondary).
				SingleLine().Tooltip(tx.AgentTurnSentAt(full))
		}
		if showWork {
			if label := formatAgentWorkDuration(workMs); label != "" {
				if sentAt != "" {
					ui.Text(c, "·").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
				ui.Text(c, tx.AgentTurnWorkedFor(label)).FontSize(11).FontFeatures("tnum").
					TextColor(tones.Secondary).SingleLine()
			}
		}

		if canCopy || canRollback {
			ui.Row(c).Gap(actionGap).AlignItems(ui.Center).Shrink(0).Children(func() {
				if canCopy {
					renderTurnCopyButton(c, agentTurnCopyOpts{
						tones: tones, p: p,
						btnKey: "user-copy-" + itemKey, swapKey: "user-copy-swap-" + itemKey,
						copyLabel: tx.AgentCopyUserMessage(), copiedLabel: tx.AgentCopiedUserMessage(), textToCopy: a.translation().UserBubbleDisplayText(translationItemSnapshot(item)),
						copied: copied, disableMotion: disableMotion, sv: sv, itemID: itemKey,
					})
				}

				if canRollback {
					rewindKey := agentPendingOpKey(agentPendingRewind, sessID)
					rewindActive := a.agentPendingOpActive(c, rewindKey)
					rewindTarget := a.agentPendingOpDetail(rewindKey)
					rewindThis := rewindActive && rewindTarget != "" && rewindTarget == item.TurnID
					rollbackLabel := tx.AgentTurnRollbackAction()
					if rewindThis {
						rollbackLabel = tx.AgentRollingBackAction()
					}
					rb := ui.ButtonBase(c.Key("user-rollback-"+itemKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
						Label(rollbackLabel).Tooltip(tx.AgentTurnRollbackTooltip()).Disabled(rewindThis)
					styleTurnGhostAction(c, rb, p, false, disableMotion)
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
					if !rewindThis {
						rb.OnClick(func() {
							a.agentOpenRollbackConfirm(blockID, sv, item)
						})
					}
				}
			})
		}
	})
}

func (a *app) agentOpenRollbackConfirm(blockID string, sv *agentSessionView, item *agentRenderItem) {
	if sv == nil || item == nil || sv.Status == "running" || strings.TrimSpace(item.TurnID) == "" {
		return
	}
	sessID := ""
	if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
	}
	if sessID == "" {
		return
	}
	if sess, ok := a.agentFindSession(sessID); ok && sess.HasActiveWork() {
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

	projectRoot := ""
	if sess, ok := a.agentFindSession(sessID); ok {
		if proj, ok := a.agentFindProject(sess.ProjectID); ok {
			projectRoot = proj.RootPath
		}
	}

	st := &a.agent.mediaModals.rollbackConfirm
	*st = agentRollbackConfirm{
		open:        true,
		blockID:     blockID,
		sessionID:   sessID,
		turnID:      item.TurnID,
		projectRoot: projectRoot,
		restore: agentRestoreDraft{
			blockID:     blockID,
			text:        translationui.UserOriginalPromptForItem(translationItemSnapshot(item)),
			attachments: agentchat.CloneStrings(item.Attachments),
			media:       agentchat.CloneMedia(item.Media),
			skills:      agentchat.CloneSkills(item.Skills),
			mentions:    agentchat.CloneMentions(item.Mentions),
		},
		expandedFiles: make(map[int]bool),
	}

	allFiles := make(map[string]struct{})
	shownFiles := make(map[string]int)
	userTurnCount := 0
	for i := start; i < len(sv.Items); i++ {
		it := sv.Items[i]
		if it == nil {
			continue
		}
		if it.Kind == "user" && it.Phase != "steer" && !isInternalSchedulerHandoffPrompt(it.Text) {
			userTurnCount++
		}
		if it.Kind != "file_change" {
			continue
		}
		for _, ch := range it.Changes {
			rawPath := kit.FirstNonEmptyString(ch.Path, ch.MovePath)
			if rawPath == "" {
				continue
			}
			adds, dels := ch.Additions, ch.Deletions
			if adds == 0 && dels == 0 {
				_, _, adds, dels = kit.ParseFileChangeDiffRows(ch)
			}
			idx, shown := shownFiles[rawPath]
			if !shown {
				if _, seen := allFiles[rawPath]; !seen {
					allFiles[rawPath] = struct{}{}
				}
				if len(st.files) >= agentRollbackMaxFiles {
					continue
				}
				idx = len(st.files)
				shownFiles[rawPath] = idx
				st.files = append(st.files, agentRollbackFile{
					Path: rawPath,
					Rel:  kit.FirstNonEmptyString(kit.RelPath(projectRoot, rawPath), rawPath),
					Kind: ch.Kind,
				})
			}
			f := &st.files[idx]
			if ch.MovePath != "" {
				f.MovePath = ch.MovePath
				if f.Kind == "" {
					f.Kind = "move"
				}
			} else if ch.Kind == "delete" {
				f.Kind = "delete"
			} else if ch.Kind == "add" && f.Kind == "" {
				f.Kind = "add"
			}
			f.Additions += adds
			f.Deletions += dels
			f.Changes = append(f.Changes, ch)
			st.totalAdditions += adds
			st.totalDeletions += dels
		}
	}
	st.fileCount = len(allFiles)
	st.turnCount = userTurnCount
	if st.turnCount < 1 {
		st.turnCount = 1
	}
	a.invalidateAllWindows()
}

func (a *app) agentRestoreDraft(sessionID string, restore *agentRestoreDraft) {
	if restore == nil || sessionID == "" {
		return
	}
	apply := func(blk *UIBlock) {
		pv := a.agent.ensurePaneView(blk.ID)
		pv.draft = restore.text
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: restore.text}
		pv.attachments = agentchat.CloneStrings(restore.attachments)
		pv.media = agentchat.CloneMedia(restore.media)
		pv.selectedSkills = agentchat.CloneSkills(restore.skills)
		pv.mentions = agentchat.CloneMentions(restore.mentions)
		pv.compFocus.composerHandle.Focus()
		a.savePersistedPaneDraft(blk, pv, "")
	}
	if blk := a.wsCtrl().EnsureLayout().Blocks[restore.blockID]; blk != nil && blk.SessionID == sessionID {
		apply(blk)
		a.invalidateAllWindows()
		return
	}
	applied := false
	for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.SessionID == sessionID {
			apply(blk)
			applied = true
		}
	}
	if !applied {
		a.restoreAgentFailedDraftToSessionView(sessionID, restore.text, restore.attachments, restore.media, restore.skills, restore.mentions)
	}
	a.invalidateAllWindows()
}

func (a *app) agentRollbackOverlay(c *ui.Context, t *ui.Theme, p kit.Palette) {
	st := &a.agent.mediaModals.rollbackConfirm
	if !st.open {
		return
	}
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)

	rewindPending := a.agentPendingOpActive(c, agentPendingOpKey(agentPendingRewind, st.sessionID))
	closeDialog := func() {
		st.open = false
		a.invalidateAllWindows()
	}
	confirmDialog := func() {
		if !st.open || rewindPending {
			return
		}
		sessionID := st.sessionID
		turnID := st.turnID
		restore := st.restore
		st.err = ""
		a.agentRevertSession(sessionID, turnID, &restore, func(err error) {
			if a.agent.mediaModals.rollbackConfirm.sessionID != sessionID {
				return
			}
			if err != nil {
				// Keep the dialog open with the reason here: it is where the
				// user just confirmed, and the transcript banner may be far away.
				a.agent.mediaModals.rollbackConfirm.err = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.agent.mediaModals.rollbackConfirm.open = false
			a.invalidateAllWindows()
		})
	}

	ui.DialogBase(c.Key("codex-rollback-confirm"), &st.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		sheet, bodyMaxH := a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, 600)
		panel.Column().
			Background(surf.PopoverBg).
			Shadow(0, 18, 48, 0, ui.RGBA(0, 0, 0, 0.30)).
			Gap(12).Clip()
		a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if !st.open {
			return
		}
		if a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "codex-rollback-confirm", Sheet: sheet, Open: &st.open, OnDismiss: closeDialog, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder}) {
			return
		}
		c.OnWindowShortcut(0, ui.KeyEscape, closeDialog)
		btnH := a.wsCtrl().TouchControlSize(c, 28)
		listMaxH := min(float32(330), max(float32(120), bodyMaxH-80))

		panel.Children(func() {
			ui.Text(c, tx.AgentRollbackConfirmTitle()).FontSize(15).FontWeight(600).TextColor(p.Text).Shrink(0)
			ui.Text(c, tx.AgentRollbackConfirmBody(st.turnCount)).FontSize(12.5).TextColor(tones.Secondary).Shrink(0)
			ui.Text(c, tx.AgentRollbackFilesNote()).FontSize(11).TextColor(tones.Tertiary).Shrink(0)

			if st.fileCount == 0 {
				ui.Text(c, tx.AgentRollbackNoFiles()).FontSize(12).TextColor(tones.Secondary)
			} else {
				a.renderAgentRollbackFilesList(c, agentRollbackViewArgs{
					t: t, p: p, tones: tones, surf: surf, listMaxH: listMaxH,
				})
			}

			if st.err != "" && !rewindPending {
				ui.Row(c.Key("codex-rollback-error")).FillWidth().Padding(7, 10).Radius(8).Gap(8).AlignItems(ui.Center).
					Background(p.DangerContainer.Alpha(0.72)).Border(0.5, p.Danger.Alpha(0.30)).Children(func() {
					kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
					ui.Text(c, pathfmt.ShortenHomeInText(st.err)).FontSize(12).FontWeight(500).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
				})
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				if rewindPending {
					ui.Row(c.Key("codex-rollback-busy")).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
						ui.Text(c, tx.AgentRollingBackAction()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
					})
					return
				}
				kit.SettingsButton(c, "codex-rollback-cancel", p, tx.AgentRollbackCancelAction()).
					MinHeight(btnH).OnClick(closeDialog)
				kit.SettingsDangerButton(c, "codex-rollback-confirm", p, tx.AgentRollbackConfirmAction()).
					MinHeight(btnH).OnClick(confirmDialog)
			})
		})
	})
}

func (a *app) renderAgentRollbackFilesList(c *ui.Context, args agentRollbackViewArgs) {
	t, p, tones, surf, listMaxH := args.t, args.p, args.tones, args.surf, args.listMaxH
	st := &a.agent.mediaModals.rollbackConfirm
	tx := a.tx(c)
	ct := a.agentCardColors(t, p, tones)
	monoFont := a.monoFontFamily()
	headerFont := a.scaledCardMonoFont(12)

	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, tx.AgentRollbackFilesTitle()).FontSize(11.5).FontWeight(600).TextColor(tones.Tertiary)
		ui.Text(c, tx.AgentRollbackFileCount(st.fileCount)).FontSize(11.5).
			FontFeatures("tnum").TextColor(tones.Tertiary)
		if st.totalAdditions > 0 {
			ui.Text(c, "+"+fmt.Sprint(st.totalAdditions)).FontSize(11.5).
				TextColor(p.Success).FontFeatures("tnum").SingleLine()
		}
		if st.totalDeletions > 0 {
			ui.Text(c, "-"+fmt.Sprint(st.totalDeletions)).FontSize(11.5).
				TextColor(p.Danger).FontFeatures("tnum").SingleLine()
		}
		ui.Box(c).Grow(1)
		ui.Text(c, tx.AgentRollbackFilesHint()).FontSize(10.5).TextColor(tones.Tertiary.Alpha(0.8)).SingleLine()
	})

	if st.fileCount > 8 {
		ui.TextInputBase(c.Key("codex-rollback-file-filter"), &st.fileFilter).
			Bind(&st.fileFilterH).FillWidth().Height(a.wsCtrl().TouchControlSize(c, 26)).Radius(7).Padding(0, 8).FontSize(11.5).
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
			for idx := range st.files {
				f := &st.files[idx]
				if !matchesFilter(f) {
					continue
				}
				if shownAny {
					ui.Box(c).Height(0.5).FillWidth().Background(ct.Sep)
				}
				shownAny = true
				expanded := st.expandedFiles[idx]
				hdr := ui.ButtonBase(c.Key("codex-rollback-file-"+strconv.Itoa(idx))).
					Height(30).Padding(5, 8).Gap(6).AlignItems(ui.Center).Justify(ui.Start).
					FillWidth().MinWidth(0).Label(f.Rel).Tooltip(tx.AgentRollbackFilesHint())
				if hdr.Pressed() {
					hdr.Background(p.Pressed)
				} else if hdr.Hovered() {
					hdr.Background(p.Hover)
				}
				openProg := a.agentProgress(hdr, "rollback-file-open-"+strconv.Itoa(idx), expanded, c)
				hdr.Children(func() {
					switch f.Kind {
					case "add":
						kit.RenderToolCardBadge(c, p.SuccessContainer, ui.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
					case "delete":
						kit.RenderToolCardBadge(c, p.DangerContainer, ui.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
					case "move":
						kit.RenderToolCardBadge(c, p.InfoContainer, ui.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
					}
					ui.Text(c, f.Rel).Font(monoFont).FontSize(headerFont).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					ui.Box(c).Grow(1)
					if f.Additions > 0 {
						ui.Text(c, "+"+fmt.Sprint(f.Additions)).Font(monoFont).FontSize(11.5).
							TextColor(p.Success).FontFeatures("tnum").SingleLine().Shrink(0)
					}
					if f.Deletions > 0 {
						ui.Text(c, "-"+fmt.Sprint(f.Deletions)).Font(monoFont).FontSize(11.5).
							TextColor(p.Danger).FontFeatures("tnum").SingleLine().Shrink(0)
					}
					kit.RenderDisclosureChevron(c, 12, 1, openProg*90, tones.Tertiary)
				})
				hdr.OnClick(func() {
					st.expandedFiles[idx] = !st.expandedFiles[idx]
					a.invalidateAllWindows()
				})
				if !expanded {
					continue
				}
				if !f.RowsLoaded {
					var rows []kit.DiffRow
					for _, ch := range f.Changes {
						parsed, _, _, _ := kit.ParseFileChangeDiffRows(ch)
						rows = append(rows, parsed...)
					}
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
						ui.Text(c, tx.AgentRollbackMoreLines(f.Truncated)).Font(monoFont).FontSize(10).
							TextColor(tones.Tertiary).SingleLine()
					})
				}
			}
			if !shownAny {
				ui.Row(c).Padding(8, 10).MinWidth(0).Children(func() {
					ui.Text(c, tx.AgentRollbackNoMatches()).FontSize(11.5).
						TextColor(tones.Secondary).SingleLine()
				})
			}
			if hidden := st.fileCount - len(st.files); hidden > 0 && filter == "" {
				ui.Row(c).Padding(4, 8).MinWidth(0).Children(func() {
					ui.Text(c, tx.AgentRollbackMoreFiles(hidden)).FontSize(10.5).
						TextColor(tones.Tertiary).SingleLine()
				})
			}
		})
	})
}

func (a *app) renderAgentRollbackFileRows(c *ui.Context, args agentRollbackViewArgs, rows []kit.DiffRow) {
	t, p, tones := args.t, args.p, args.tones
	ct := a.agentCardColors(t, p, tones)
	monoFont := a.monoFontFamily()
	codeFont := a.scaledCardMonoFont(11.5)
	for _, r := range rows {
		switch r.Kind {
		case "hunk":
			ui.Row(c).Padding(2, 8).FillWidth().Background(ct.HunkBg).MinWidth(0).Children(func() {
				ui.Text(c, r.Raw).Font(monoFont).FontSize(10.5).TextColor(tones.Tertiary).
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
