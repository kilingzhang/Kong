package chat

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type agentHooksRPCRequest struct {
	serverID      string
	engine        string
	rawSessionID  string
	cwd           string
	threadID      string
	method        string
	targets       []agentproto.HookTrustTarget
	all           bool
	toggleKey     string
	toggleEnabled bool
	isList        bool
}

func (r agentHooksRPCRequest) targetKey() string {
	return agentHooksCacheKey(r.serverID, r.engine, r.cwd)
}

func (a *Controller) ensureHooksTargetState(key string, serverGen uint64) *agentchat.HooksTargetState {
	if a.State.StatCaches.HooksByTarget == nil {
		a.State.StatCaches.HooksByTarget = make(map[string]*agentchat.HooksTargetState)
	}
	st := a.State.StatCaches.HooksByTarget[key]
	if st == nil {
		st = &agentchat.HooksTargetState{ServerGen: serverGen}
		a.State.StatCaches.HooksByTarget[key] = st
		return st
	}
	if st.ServerGen != serverGen {
		st.ServerGen = serverGen
		st.Loaded = false
		st.Loading = false
		st.Mutating = false
		st.Err = ""
		st.Result = agentproto.HooksListResult{}
	}
	return st
}

func (a *Controller) agentBlockHooksTarget(blk *kit.UIBlock, pv *PaneView) (sid, engine, rawSessionID, cwd, threadID string) {
	sid = gateway.LocalServerID
	if blk == nil {
		return sid, agentproto.EngineCodex, "", "", ""
	}
	sid = a.Host.BlockWorkspaceServerID(blk)
	if proj, ok := a.AgentPaneProject(blk); ok {
		if psid, _ := kit.SplitServerEntityID(proj.ID); psid != "" {
			sid = psid
		}
		cwd = strings.TrimSpace(proj.RootPath)
	}
	sid = pathfmt.NormalizeServerID(sid)
	engine = a.effectivePaneEngine(blk, pv)
	if blk.SessionID != "" {
		// The agent runs where the chat is, which can be another computer than
		// the one with the project.
		sid, rawSessionID = kit.SplitServerEntityID(blk.SessionID)
		sid = pathfmt.NormalizeServerID(sid)
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			if engine != "" {
				threadID = strings.TrimSpace(sess.NativeThreadIDForEngine(engine))
			}
			if threadID == "" && (engine == "" || strings.EqualFold(engine, sess.ActiveEngine())) {
				threadID = strings.TrimSpace(sess.ActiveNativeThreadID())
			}
			if wt := strings.TrimSpace(sess.WorktreePath); wt != "" {
				cwd = wt
			} else if cwd == "" && sess.ProjectID != "" {
				if proj, ok := a.AgentFindProject(sess.ProjectID); ok {
					cwd = strings.TrimSpace(proj.RootPath)
				}
			}
		}
	}
	return sid, engine, rawSessionID, cwd, threadID
}

func (a *Controller) agentBlockSupportsHooks(blockID string) bool {
	if a == nil || a.Host == nil || strings.TrimSpace(blockID) == "" {
		return false
	}
	wl := a.Host.EnsureLayout()
	if wl == nil {
		return false
	}
	blk := wl.Blocks[blockID]
	if blk == nil {
		return false
	}
	pv := a.State.Panes[blockID]
	return a.paneSupports(blk, pv, a.effectivePaneEngine(blk, pv), a.Host.SupportsHooksForServer)
}

func agentHooksCacheKey(sid, engine, cwd string) string {
	return pathfmt.NormalizeServerID(sid) + "\x00" + agentproto.NormalizeEngine(engine) + "\x00" + strings.TrimSpace(cwd)
}

func (a *Controller) AgentOpenHooksPopover(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || blk == nil || pv == nil {
		return
	}
	pv.ReqDeck.ReviewPopoverOpen = false
	pv.ReqDeck.ContextPopoverOpen = false
	pv.ReqDeck.CreationPopoverOpen = false
	pv.ReqDeck.HooksPopoverOpen = true
	a.agentRefreshHooksForPane(blk, pv)
}

// AgentOpenHooksPopoverForBlock opens the composer /hooks popover for blockID.
func (a *Controller) AgentOpenHooksPopoverForBlock(blockID string) {
	if a == nil || a.Host == nil || strings.TrimSpace(blockID) == "" {
		return
	}
	wl := a.Host.EnsureLayout()
	if wl == nil {
		return
	}
	blk := wl.Blocks[blockID]
	if blk == nil {
		return
	}
	pv := a.State.EnsurePaneView(blockID)
	a.AgentOpenHooksPopover(blk, pv)
	a.Host.InvalidateAllWindows()
}

func (a *Controller) agentRefreshHooksForPane(blk *kit.UIBlock, pv *PaneView) {
	if a == nil || blk == nil {
		return
	}
	sid, engine, rawSessionID, cwd, threadID := a.agentBlockHooksTarget(blk, pv)
	a.agentRunHooksRPC(agentHooksRPCRequest{
		serverID:     sid,
		engine:       engine,
		rawSessionID: rawSessionID,
		cwd:          cwd,
		threadID:     threadID,
		method:       "provider.hooks.list",
		isList:       true,
	})
}

func (a *Controller) agentRunHooksRPC(req agentHooksRPCRequest) {
	if a == nil || a.gwMgr == nil {
		return
	}
	key := req.targetKey()
	gen := a.gwMgr.ServerGenFor(req.serverID)
	st := a.ensureHooksTargetState(key, gen)
	if (req.isList && st.Loading) || (!req.isList && st.Mutating) {
		return
	}
	if req.isList {
		st.Loading = true
	} else {
		st.Mutating = true
	}
	st.Err = ""
	a.Host.InvalidateAllWindows()

	if !a.gwMgr.HasControlBackendFor(req.serverID) {
		if req.isList {
			st.Loading = false
		} else {
			st.Mutating = false
		}
		st.Err = a.Host.Msg().ServerDisconnected()
		a.Host.InvalidateAllWindows()
		return
	}

	payload := map[string]any{
		"driver":     req.engine,
		"session_id": req.rawSessionID,
		"thread_id":  req.threadID,
	}
	if cwd := strings.TrimSpace(req.cwd); cwd != "" {
		payload["cwds"] = []string{cwd}
	}
	switch req.method {
	case "provider.hooks.trust":
		payload["targets"] = req.targets
		payload["all"] = req.all
	case "provider.hooks.set_enabled":
		payload["key"] = req.toggleKey
		payload["enabled"] = req.toggleEnabled
	}

	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.HooksListResult
		err := a.gwMgr.CallServerNode(ctx, req.serverID, req.method, payload, &res)
		a.Host.RunOnCodexBinaryMain(func() {
			if a.gwMgr.ServerGenFor(req.serverID) != gen {
				return
			}
			cur := a.ensureHooksTargetState(key, gen)
			if req.isList {
				cur.Loading = false
			} else {
				cur.Mutating = false
			}
			if err != nil {
				cur.Err = err.Error()
				a.Host.InvalidateAllWindows()
				return
			}
			cur.Loaded = true
			cur.Err = ""
			cur.Result = res
			cur.UpdatedAt = time.Now()
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) renderAgentHookCardReviewAction(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blockID, itemKey string,
) {
	disableMotion := a.Host.AgentMotionDisabled(c)
	ui.Row(c.Key("hook-card-actions-"+itemKey)).FillWidth().Padding(2, 0, 0, 0).Justify(ui.Start).Children(func() {
		btn := ui.ButtonBase(c.Key("hook-card-review-"+itemKey)).Height(24).Padding(0, 9).Radius(7).
			Gap(5).Center().Shrink(0).Label(tx.AgentHooksReviewAction()).
			Background(p.Accent.Alpha(0.11)).Border(0.5, p.Accent.Alpha(0.32))
		if btn.Pressed() {
			btn.Background(p.Accent.Alpha(0.22))
		} else if kit.TouchHover(c, btn) {
			btn.Background(p.Accent.Alpha(0.17))
		}
		kit.ApplyHoverColorTransition(c, btn)
		kit.ApplyTouchPressScale(c, btn, 0.96, disableMotion)
		btn.Children(func() {
			kit.AgentShieldFullIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, tx.AgentHooksReviewAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
		})
		bid := blockID
		btn.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			a.AgentOpenHooksPopoverForBlock(bid)
		})
	})
}

func (a *Controller) renderAgentHooksPopover(
	c *ui.Context, args AgentComposerDeckArgs, serverID string, anchor ui.Element,
) {
	t, p, tones, tx, pv, blk := args.T, args.P, args.Tones, args.Tx, args.Pv, args.Blk
	if blk == nil || pv == nil || (!pv.ReqDeck.HooksPopoverOpen && !kit.IsPhoneWorkspace(c)) {
		return
	}
	sid, engine, rawSessionID, cwd, threadID := a.agentBlockHooksTarget(blk, pv)
	if serverID != "" {
		sid = pathfmt.NormalizeServerID(serverID)
	}
	if args.effEngine != "" {
		engine = args.effEngine
	}
	surf := a.Host.AgentSurfaces(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	sheetKey := "hooks-sheet-" + blk.ID

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:         sheetKey,
		Open:        &pv.ReqDeck.HooksPopoverOpen,
		Title:       tx.AgentHooksTitle(),
		SheetBg:     surf.PopoverBg,
		BorderCol:   surf.PopoverBorder,
		OnOpenSheet: func() { pv.CompFocus.ComposerFocused = false },
	}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			pv.ReqDeck.HooksPopoverOpen = false
		})
		if !sheet {
			renderSessionActionPopoverFrame(c, t, surf, panel, 420, tx.AgentHooksTitle(), anchor)
		}

		var gen uint64
		if a.gwMgr != nil {
			gen = a.gwMgr.ServerGenFor(sid)
		}
		baseReq := agentHooksRPCRequest{
			serverID:     sid,
			engine:       engine,
			rawSessionID: rawSessionID,
			cwd:          cwd,
			threadID:     threadID,
		}
		st := a.ensureHooksTargetState(agentHooksCacheKey(sid, engine, cwd), gen)
		if !st.Loaded && !st.Loading && st.Err == "" {
			listReq := baseReq
			listReq.method = "provider.hooks.list"
			listReq.isList = true
			a.agentRunHooksRPC(listReq)
		}
		hooks := agentchat.UniqueHooks(st.Result)
		pendingTargets := agentchat.PendingTrustTargets(st.Result)
		warnings, loadErrs := agentchat.UniqueHookWarningsAndErrors(st.Result)
		busy := st.Loading || st.Mutating

		hctx := hooksPopoverRenderCtx{
			args:           args,
			surf:           surf,
			st:             st,
			baseReq:        baseReq,
			hooks:          hooks,
			pendingTargets: pendingTargets,
			warnings:       warnings,
			loadErrs:       loadErrs,
			busy:           busy,
			disableMotion:  disableMotion,
			sheet:          sheet,
		}
		a.renderAgentHooksPopoverHeader(c, hctx)
		a.renderAgentHooksPopoverNotices(c, hctx)

		if st.Loading && len(hooks) == 0 {
			ui.Row(c.Key("hooks-pop-loading-"+blk.ID)).FillWidth().Padding(10, 4).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
				ui.Text(c, tx.AgentHooksLoading()).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine()
			})
			return
		}
		if st.Loaded && len(hooks) == 0 && st.Err == "" {
			ui.Row(c.Key("hooks-pop-empty-"+blk.ID)).FillWidth().Padding(10, 4).Children(func() {
				ui.Text(c, tx.AgentHooksEmpty()).FontSize(kit.FontLabel).TextColor(tones.Secondary)
			})
			return
		}
		a.renderAgentHooksPopoverList(c, hctx)
	})
}

type hooksPopoverRenderCtx struct {
	args           AgentComposerDeckArgs
	surf           kit.AgentSurfaceSpec
	st             *agentchat.HooksTargetState
	baseReq        agentHooksRPCRequest
	hooks          []agentproto.HookInfo
	pendingTargets []agentproto.HookTrustTarget
	warnings       []string
	loadErrs       []string
	busy           bool
	disableMotion  bool
	sheet          bool
}

func (a *Controller) renderAgentHooksPopoverHeader(c *ui.Context, hctx hooksPopoverRenderCtx) {
	t, p, tones, tx, blk := hctx.args.T, hctx.args.P, hctx.args.Tones, hctx.args.Tx, hctx.args.Blk
	surf, st, baseReq, pendingTargets, busy, disableMotion := hctx.surf, hctx.st, hctx.baseReq, hctx.pendingTargets, hctx.busy, hctx.disableMotion
	ui.Row(c.Key("hooks-pop-hdr-" + blk.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		kit.AgentShieldFullIcon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, tx.AgentHooksTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()

		refBtn := ui.ButtonBase(c.Key("hooks-pop-refresh-"+blk.ID)).Size(26, 26).Radius(7).Center().Shrink(0).
			Label(tx.AgentHooksRefresh()).Tooltip(tx.AgentHooksRefresh()).Disabled(busy)
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, refBtn) {
			refBtn.Background(surf.RowHover)
		}
		refBtn.Children(func() {
			if st.Loading {
				kit.RenderPixelOrbitSpinner(c, 12, t.Dark, p, disableMotion)
			} else {
				kit.RefreshIcon.StandardView(c, tones.Secondary)
			}
		})
		refBtn.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			req := baseReq
			req.method = "provider.hooks.list"
			req.isList = true
			a.agentRunHooksRPC(req)
		})

		if len(pendingTargets) > 0 {
			trustLbl := tx.AgentHooksTrustAll()
			if st.Mutating {
				trustLbl = tx.AgentHooksTrusting()
			}
			trustBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
				Palette: p, Tones: tones, Surface: surf,
				Key:           "hooks-pop-trust-all-" + blk.ID,
				Label:         trustLbl,
				Primary:       true,
				Disabled:      busy,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.Host.TouchHapticSelection(c)
					req := baseReq
					req.method = "provider.hooks.trust"
					req.targets = pendingTargets
					req.all = true
					a.agentRunHooksRPC(req)
				},
			})
			trustBtn.Children(func() {
				fg := p.AccentOnSolid
				if busy {
					fg = tones.Secondary
				}
				if st.Mutating {
					kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
				}
				ui.Text(c, trustLbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
			})
		}
	})
}

func (a *Controller) renderAgentHooksPopoverNotices(c *ui.Context, hctx hooksPopoverRenderCtx) {
	p, tones, surf, blk := hctx.args.P, hctx.args.Tones, hctx.surf, hctx.args.Blk
	blockID, errText, loadErrs, warnings := blk.ID, hctx.st.Err, hctx.loadErrs, hctx.warnings
	if msg := strings.TrimSpace(errText); msg != "" {
		errRow := kit.ApplyCollapseTransition(c, ui.Row(c.Key("hooks-pop-err-"+blockID)).FillWidth().Padding(6, 9).Gap(8).AlignItems(ui.Center))
		errStyle := kit.ApplyNoticeSurface(errRow, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: tones.CardBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneDanger,
			Radius:     10,
			Flat:       true,
		})
		errRow.Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(kit.FontLabel).TextColor(errStyle.Text).Grow(1).MinWidth(0).Selectable()
		})
	}
	for idx, msg := range loadErrs {
		ui.Row(c.Key("hooks-load-err-"+strconv.Itoa(idx))).FillWidth().Padding(5, 8).Radius(8).
			Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.24)).Gap(6).Children(func() {
			ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(kit.FontCaption).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
		})
	}
	for idx, warn := range warnings {
		ui.Row(c.Key("hooks-load-warn-"+strconv.Itoa(idx))).FillWidth().Padding(5, 8).Radius(8).
			Background(p.Warning.Alpha(0.09)).Border(0.5, p.Warning.Alpha(0.28)).Gap(6).Children(func() {
			ui.Text(c, pathfmt.ShortenHomeInText(warn)).FontSize(kit.FontCaption).TextColor(p.Warning).Grow(1).MinWidth(0).Selectable()
		})
	}
}

func (a *Controller) renderAgentHooksPopoverList(c *ui.Context, hctx hooksPopoverRenderCtx) {
	p, tones, tx, blk := hctx.args.P, hctx.args.Tones, hctx.args.Tx, hctx.args.Blk
	surf, baseReq, hooks, busy, disableMotion, sheet := hctx.surf, hctx.baseReq, hctx.hooks, hctx.busy, hctx.disableMotion, hctx.sheet
	maxListH := float32(320)
	if sheet {
		maxListH = 420
	}
	sbStyle := kit.AgentReqScrollbarStyle(tones)
	scroll := ui.Scroll(c.Key("hooks-pop-list-"+blk.ID)).FillWidth().MaxHeight(maxListH).
		ScrollbarAxes(false, true).ScrollbarStyle(sbStyle)
	if len(hooks) > 4 {
		scroll.KeepScrollbars(!kit.UsesTouchControls(c)).Padding(0, sbStyle.TrackWidth+4, 0, 0)
	}
	scroll.Children(func() {
		ui.Column(c).FillWidth().Gap(6).MinWidth(0).Children(func() {
			for idx, hook := range hooks {
				h := hook
				rowKey := strconv.Itoa(idx) + "-" + h.Key
				needsTrust := agentchat.HookNeedsTrust(h)
				badgeLbl, badgeFg, badgeBg, badgeBorder := kit.HookTrustBadgeSpec(tx, p, h.TrustStatus)
				row := ui.Row(c.Key("hook-row-"+rowKey)).FillWidth().Padding(8, 10).Radius(10).Gap(10).
					AlignItems(ui.Center).MinWidth(0).
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
				row.Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, h.EventName).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
							kit.AgentReqPillBadge(c, badgeBg, badgeBorder, badgeFg, badgeLbl, false)
							if !h.Enabled {
								kit.AgentReqPillBadge(c, p.SurfaceSubtle, p.Border, p.Muted, tx.AgentHooksDisabledBadge(), false)
							}
						})
						if detail := kit.HookDetailLine(tx, hctx.args.ProjectRoot, h); detail != "" {
							ui.Text(c, detail).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
						}
					})

					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						if needsTrust {
							rowTrustBtn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
								Palette: p, Tones: tones, Surface: surf,
								Key:           "hook-trust-" + rowKey,
								Label:         tx.AgentHooksTrustAction(),
								Primary:       true,
								Disabled:      busy,
								DisableMotion: disableMotion,
								OnClick: func() {
									a.Host.TouchHapticSelection(c)
									req := baseReq
									req.method = "provider.hooks.trust"
									req.targets = []agentproto.HookTrustTarget{{Key: h.Key, CurrentHash: h.CurrentHash}}
									a.agentRunHooksRPC(req)
								},
							})
							rowTrustBtn.Children(func() {
								fg := p.AccentOnSolid
								if busy {
									fg = tones.Secondary
								}
								ui.Text(c, tx.AgentHooksTrustAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
							})
						}
						if !h.IsManaged {
							enabledVal := h.Enabled
							kit.SettingsSwitchKeyed(c.Key("hook-en-"+rowKey), &enabledVal).
								Label(tx.AgentHooksEnabledLabel()).
								Disabled(busy).
								OnChange(func() {
									req := baseReq
									req.method = "provider.hooks.set_enabled"
									req.toggleKey = h.Key
									req.toggleEnabled = enabledVal
									a.agentRunHooksRPC(req)
								})
						}
					})
				})
			}
		})
	})
}
