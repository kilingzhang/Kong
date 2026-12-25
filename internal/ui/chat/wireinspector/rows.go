package wireinspector

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type rowDrawCtx struct {
	dark     bool
	p        kit.Palette
	hairline ui.Color
	tx       locales.Messages
	blk      BlockRef
	st       *SessionState
	mono     string
	paneW    float32
}

func (c *Controller) renderTurnStream(
	ctx *ui.Context, wd rowDrawCtx, turns []agentproto.CodexWireTurnSummary,
) {
	p, tx, blk, st := wd.p, wd.tx, wd.blk, wd.st
	if st.Loading && len(turns) == 0 {
		ui.Column(ctx.Key("wire-loading-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(ctx, 13, wd.dark, p, c.host.MotionDisabled(ctx))
				ui.Text(ctx, tx.WireInspectorLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
		})
		return
	}
	if st.LoadErr != "" && len(turns) == 0 {
		sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
		ui.Column(ctx.Key("wire-err-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Gap(8).Children(func() {
			ui.Text(ctx, tx.WireInspectorLoadFailed()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Text(ctx, st.LoadErr).FontSize(kit.FontCaption).TextColor(p.Muted).MaxLines(3).Ellipsis("…").FillWidth().MaxWidth(460).
				TextAlign(ui.Center).Tooltip(st.LoadErr).Selectable()
			retryBtn := ui.ButtonBase(ctx.Key("wire-err-retry-empty-"+blk.ID)).Height(24).Padding(0, 10).Radius(6).
				Center().Shrink(0).Background(p.SurfaceRaised).Border(0.5, p.Border).Label(tx.WireInspectorRetry())
			if retryBtn.Pressed() {
				retryBtn.Background(p.Pressed)
			} else if retryBtn.Hovered() {
				retryBtn.Background(p.Hover)
			}
			retryBtn.Children(func() {
				ui.Text(ctx, tx.WireInspectorRetry()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
			})
			retryBtn.OnClick(func() {
				c.FetchTrace(sessID, true)
			})
		})
		return
	}
	if len(turns) == 0 {
		ui.Column(ctx.Key("wire-empty-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(ctx, tx.WireInspectorEmptyNoThread()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		return
	}

	filtered := make([]agentproto.CodexWireTurnSummary, 0, len(turns))
	for _, t := range turns {
		if turnMatchesModel(t, st.ModelFilter) && turnMatchesFilter(t, st.FilterMode) {
			filtered = append(filtered, t)
		}
	}
	if st.LoadErr != "" {
		sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
		ui.Row(ctx.Key("wire-err-banner-"+blk.ID)).FillWidth().Padding(5, 12).Gap(8).AlignItems(ui.Center).
			Background(p.Danger.Alpha(0.08)).Children(func() {
			ui.Text(ctx, tx.WireInspectorLoadFailed()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Danger).
				SingleLine().Shrink(0)
			ui.Text(ctx, st.LoadErr).FontSize(kit.FontCaption).TextColor(p.Danger.Alpha(0.72)).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Tooltip(st.LoadErr)
			retryBtn := ui.ButtonBase(ctx.Key("wire-err-retry-"+blk.ID)).Height(20).Padding(0, 7).Radius(4).Center().Shrink(0).
				Label(tx.WireInspectorRetry())
			retryTone := p.Danger
			if retryBtn.Pressed() {
				retryBtn.Background(p.Pressed)
			} else if retryBtn.Hovered() {
				retryBtn.Background(p.Hover)
			}
			retryBtn.Children(func() {
				ui.Text(ctx, tx.WireInspectorRetry()).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(retryTone).SingleLine()
			})
			retryBtn.OnClick(func() {
				st.LoadErr = ""
				c.FetchTrace(sessID, true)
			})
		})
	}
	if len(filtered) == 0 {
		ui.Column(ctx.Key("wire-empty-flt-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(ctx, tx.WireInspectorEmptyFiltered()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		return
	}

	sortMode := st.SortMode
	if sortMode == "" && !st.newestFirst {
		sortMode = "oldest"
	}
	switch sortMode {
	case "cost":
		sort.SliceStable(filtered, func(i, j int) bool {
			if filtered[i].CostUSD != filtered[j].CostUSD {
				return filtered[i].CostUSD > filtered[j].CostUSD
			}
			return filtered[i].InputTokens > filtered[j].InputTokens
		})
	case "low_cache":
		sort.SliceStable(filtered, func(i, j int) bool {
			hi, hj := filtered[i].HasCacheRate, filtered[j].HasCacheRate
			if hi != hj {
				return hi
			}
			if hi && filtered[i].CacheHitRate != filtered[j].CacheHitRate {
				return filtered[i].CacheHitRate < filtered[j].CacheHitRate
			}
			return filtered[i].InputTokens > filtered[j].InputTokens
		})
	case "oldest":
		// Already in chronological oldest-first order.
	default:
		// Newest first.
		for l, r := 0, len(filtered)-1; l < r; l, r = l+1, r-1 {
			filtered[l], filtered[r] = filtered[r], filtered[l]
		}
	}

	stream := ui.Scroll(ctx.Key("wire-stream-scroll-" + blk.ID)).Grow(1).FillWidth().MinHeight(0).TrackScroll(&st.Scroll)
	stream.Children(func() {
		streamCol := ui.Column(ctx.Key("wire-stream-list-"+blk.ID)).FillWidth().Padding(4, 0, 20, 0).Gap(0).Selectable()
		c.host.AttachSelectable(ctx, blk.ID, kit.TextSelectionSource{Kind: "wire"}, streamCol)
		streamCol.Children(func() {
			n := len(filtered)
			kit.RenderVirtualChunks(ctx, kit.VirtualChunkOpts{
				CacheKey:  "wire-turns-" + blk.ID,
				KeySig:    sortMode + "|" + filtered[0].TurnID,
				Total:     n,
				Scroll:    &st.Scroll,
				ListY:     4,
				ViewH:     kit.ScrollViewH(ctx, stream),
				FillWidth: true,
				KeepLive:  kit.TextInUse(streamCol, "turns"),
				EstRowH:   func(int) float32 { return 52 },
				RenderRow: func(i int) { c.renderTurnRow(ctx, wd, filtered[i], i < n-1) },
			})
		})
	})
}

func (c *Controller) renderTurnHeader(
	ctx *ui.Context, wd rowDrawCtx, turn agentproto.CodexWireTurnSummary,
	tKey, turnIdxLbl, promptLine, modelText string,
) {
	p, tx, blk, st, mono, paneW := wd.p, wd.tx, wd.blk, wd.st, wd.mono, wd.paneW
	expanded := st.ExpandedTurns[tKey]
	narrow := paneW > 0 && paneW < 420
	showTime := paneW <= 0 || paneW >= 420
	showMeta := paneW <= 0 || paneW >= 400
	padH, padV, rad := float32(14), float32(9), float32(0)
	if expanded {
		padH, padV, rad = 11, 10, 10
	}
	hdr := ui.ButtonBase(ctx.Key("wire-turn-hdr-"+blk.ID+"-"+tKey)).
		FillWidth().Padding(padV, padH).Radius(rad).Label(turnIdxLbl + " " + promptLine).Tooltip(turnTooltip(tx, turn))
	if hdr.Pressed() {
		hdr.Background(p.Pressed)
	} else if hdr.Hovered() {
		hdr.Background(p.Hover)
	}
	hdr.Children(func() {
		ui.Column(ctx).FillWidth().Gap(3.5).Children(func() {
			ui.Row(ctx).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				chevTone := p.Text.Alpha(0.36)
				if expanded {
					chevTone = p.Accent
				}
				ui.Box(ctx).Width(10).Height(12).Center().Shrink(0).Children(func() {
					if expanded {
						kit.WSChevronDownIcon.View(ctx, 10, chevTone)
					} else {
						kit.WSChevronRightIcon.View(ctx, 10, chevTone)
					}
				})
				ui.Text(ctx, turnIdxLbl).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightMedium).
					TextColor(p.Text.Alpha(0.42)).Width(34).Shrink(0).SingleLine()
				ui.Text(ctx, promptLine).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

				ui.Row(ctx).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					if turn.NetDeltaTokens != 0 {
						deltaStr := formatDeltaSigned(turn.NetDeltaTokens)
						deltaTone := deltaColor(turn.NetDeltaTokens, p)
						w := kit.WeightMedium
						if turn.NetDeltaTokens >= 30_000 || turn.NetDeltaTokens < 0 {
							w = kit.WeightStrong
						}
						ui.Text(ctx, deltaStr).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(w).
							TextColor(deltaTone).Width(48).TextAlign(ui.End).SingleLine()
					} else {
						ui.Box(ctx).Width(48)
					}
					if turn.HasCacheRate {
						cTone := CacheColor(turn.CacheHitRate, p)
						ui.Text(ctx, fmt.Sprintf("%.0f%%", turn.CacheHitRate*100.0)).
							Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightStrong).
							TextColor(cTone).Width(32).TextAlign(ui.End).SingleLine()
					} else {
						ui.Text(ctx, "—").Font(mono).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.28)).Width(32).TextAlign(ui.End).SingleLine()
					}
					costStr, isPriced := formatOptionalUSD(turn.CostUSD, turn.CostSource)
					costTone := p.Text.Alpha(0.88)
					if !isPriced {
						costTone = p.Text.Alpha(0.30)
					}
					ui.Text(ctx, costStr).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").FontWeight(kit.WeightMedium).
						TextColor(costTone).Width(44).TextAlign(ui.End).SingleLine()
					if showTime {
						ts := formatShortTime(kit.FirstNonEmptyString(turn.EndedAt, turn.StartedAt), false)
						ui.Text(ctx, ts).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").
							TextColor(p.Text.Alpha(0.40)).Width(34).TextAlign(ui.End).SingleLine()
					}
				})
			})
			ui.Row(ctx).FillWidth().Padding(0, 0, 0, 56).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(ctx).Gap(6).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					if modelText != "" {
						ui.Text(ctx, modelText).Font(mono).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.54)).
							SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
					if turn.DeveloperCount > 0 {
						ui.Text(ctx, fmt.Sprintf("· DEV %d", turn.DeveloperCount)).Font(mono).FontSize(kit.FontMicro).
							TextColor(p.Accent.Alpha(0.80)).SingleLine().Shrink(0)
					}
					if turn.RPCCount > 0 {
						ui.Text(ctx, fmt.Sprintf("· RPC %d", turn.RPCCount)).Font(mono).FontSize(kit.FontMicro).
							TextColor(p.Accent.Alpha(0.80)).SingleLine().Shrink(0)
					}
					if turn.CompactionCount > 0 {
						cmpTxt := fmt.Sprintf("CMP %d", turn.CompactionCount)
						if !narrow {
							cmpTxt = fmt.Sprintf("%s → %s", formatTokensCompact(turn.CompactionPreTok), formatTokensCompact(turn.CompactionPostTok))
							if turn.CompactionPreTok <= 0 || turn.CompactionPostTok <= 0 {
								cmpTxt = fmt.Sprintf("CMP %d", turn.CompactionCount)
							}
						}
						ui.Box(ctx).Padding(0.5, 5).Radius(4).Background(p.Danger.Alpha(0.11)).Shrink(0).Children(func() {
							ui.Text(ctx, cmpTxt).Font(mono).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(p.Danger).SingleLine()
						})
					}
				})
				if showMeta && (turn.Calls > 0 || turn.ToolCalls > 0) {
					meta := tx.WireInspectorTurnMetaFmt(turn.Calls, turn.ToolCalls)
					ui.Text(ctx, meta).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
			})
		})
	})
	hdr.OnClick(func() {
		if st.ExpandedTurns[tKey] {
			delete(st.ExpandedTurns, tKey)
		} else {
			st.ExpandedTurns[tKey] = true
			if _, hasFull := st.loadedTurns[turn.Index]; !hasFull && turnNeedsDetail(turn) {
				sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
				c.fetchTraceTurn(sessID, turn.Index)
			}
		}
		ctx.Services().Invalidate()
	})
}

func (c *Controller) renderTurnDetailError(
	ctx *ui.Context, wd rowDrawCtx, turn agentproto.CodexWireTurnSummary, tKey, errText string,
) {
	p, tx, blk, st := wd.p, wd.tx, wd.blk, wd.st
	sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
	ui.Row(ctx.Key("wire-turn-err-"+blk.ID+"-"+tKey)).FillWidth().Padding(6, 4).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(ctx, tx.WireInspectorTurnLoadFailed()).FontSize(kit.FontCaption).TextColor(p.Danger).SingleLine().Ellipsis("…")
			ui.Text(ctx, errText).FontSize(kit.FontCaption).TextColor(p.Danger.Alpha(0.72)).
				SingleLine().Ellipsis("…").Tooltip(errText)
		})
		retryBtn := ui.ButtonBase(ctx.Key("wire-turn-retry-"+blk.ID+"-"+tKey)).Height(20).Padding(0, 7).Radius(4).Center().Shrink(0).
			Label(tx.WireInspectorRetry())
		retryTone := p.Danger
		if retryBtn.Pressed() {
			retryBtn.Background(p.Pressed)
		} else if retryBtn.Hovered() {
			retryBtn.Background(p.Hover)
		}
		retryBtn.Children(func() {
			ui.Text(ctx, tx.WireInspectorRetry()).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(retryTone).SingleLine()
		})
		retryBtn.OnClick(func() {
			delete(st.turnErrs, turn.Index)
			c.fetchTraceTurn(sessID, turn.Index)
		})
	})
}

func (c *Controller) renderTurnBody(ctx *ui.Context, wd rowDrawCtx, turn agentproto.CodexWireTurnSummary, tKey string) {
	p, hairline, tx, blk, st := wd.p, wd.hairline, wd.tx, wd.blk, wd.st
	ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
	ui.Column(ctx.Key("wire-turn-body-"+blk.ID+"-"+tKey)).FillWidth().Padding(4, 11, 8, 11).Gap(0).Children(func() {
		entries := turn.Entries
		if loaded, ok := st.loadedTurns[turn.Index]; ok {
			entries = loaded
		}
		if len(entries) == 0 {
			if st.loadingTurns[turn.Index] {
				ui.Box(ctx).FillWidth().Padding(10, 4).Children(func() {
					ui.Row(ctx).Gap(6).AlignItems(ui.Center).Children(func() {
						kit.RenderPixelOrbitSpinner(ctx, 11, wd.dark, p, c.host.MotionDisabled(ctx))
						ui.Text(ctx, tx.WireInspectorTurnLoading()).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.50))
					})
				})
				return
			}
			if errText := st.turnErrs[turn.Index]; errText != "" {
				c.renderTurnDetailError(ctx, wd, turn, tKey, errText)
				return
			}
			if _, loadedTurn := st.loadedTurns[turn.Index]; turn.EntriesTrimmed && !loadedTurn {
				ui.Box(ctx).FillWidth().Padding(10, 4).Children(func() {
					ui.Text(ctx, tx.WireInspectorTurnTrimmedNotice()).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.50))
				})
				return
			}
			ui.Box(ctx).FillWidth().Padding(10, 4).Children(func() {
				ui.Text(ctx, tx.WireInspectorTurnNoEntries()).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.50))
			})
			return
		}
		if errText := st.turnErrs[turn.Index]; errText != "" {
			c.renderTurnDetailError(ctx, wd, turn, tKey, errText)
		}
		segs := buildTurnSegments(tKey, entries)
		if len(segs) == 0 {
			ui.Box(ctx).FillWidth().Padding(10, 4).Children(func() {
				ui.Text(ctx, tx.WireInspectorTurnNoEntries()).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.50))
			})
			return
		}
		subHairline := hairline.Alpha(0.65)
		for idx, seg := range segs {
			if idx > 0 {
				ui.Box(ctx).FillWidth().Padding(0, 0, 0, 22).Children(func() {
					ui.Box(ctx).FillWidth().Height(0.5).Background(subHairline)
				})
			}
			if seg.isExecRun {
				if len(seg.steps) == 1 && !seg.steps[0].isThinking {
					c.renderPairedToolRow(ctx, wd, turn.Index, seg.steps[0])
				} else {
					c.renderExecGroupRow(ctx, wd, turn.Index, seg)
				}
			} else if seg.single != nil {
				c.renderSingleEntryRow(ctx, wd, turn.Index, *seg.single)
			}
		}
	})
}

func (c *Controller) renderTurnRow(
	ctx *ui.Context, wd rowDrawCtx, turn agentproto.CodexWireTurnSummary, showDivider bool,
) {
	p, hairline, tx, blk, st := wd.p, wd.hairline, wd.tx, wd.blk, wd.st
	tKey := wireTurnKey(turn)
	expanded := st.ExpandedTurns[tKey]
	turnIdxLbl := fmt.Sprintf("#%d", turn.Index)
	if turn.Index == 0 {
		turnIdxLbl = "INIT"
	}
	modelText := formatModelTransition(turn.Models, turn.Model)
	promptLine := strings.TrimSpace(turn.PromptPreview)
	if promptLine == "" {
		if turn.Index == 0 {
			promptLine = tx.WireInspectorTurnInit()
		} else if turn.CompactionCount > 0 && turn.CompactionPostTok > 0 {
			promptLine = tx.WireInspectorTurnCompactedFmt(
				formatTokensCompact(turn.CompactionPreTok),
				formatTokensCompact(turn.CompactionPostTok),
			)
		} else {
			promptLine = modelText
		}
	}
	outer := ui.Box(ctx.Key("wire-turn-slot-" + blk.ID + "-" + tKey)).FillWidth()
	if expanded {
		outer.Padding(6, 3, 8, 3)
	}
	outer.Children(func() {
		wrap := ui.Column(ctx.Key("wire-turn-" + blk.ID + "-" + tKey)).FillWidth()
		if expanded {
			wrap.Radius(10).Background(p.SurfaceRaised).Border(0.5, p.Border)
		}
		wrap.Children(func() {
			c.renderTurnHeader(ctx, wd, turn, tKey, turnIdxLbl, promptLine, modelText)
			if expanded {
				c.renderTurnBody(ctx, wd, turn, tKey)
			}
		})
	})
	if !expanded && showDivider {
		ui.Box(ctx).FillWidth().Padding(0, 14).Children(func() {
			ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
		})
	}
}

func (c *Controller) renderExecGroupRow(
	ctx *ui.Context, wd rowDrawCtx, turnIndex int, seg turnSegment,
) {
	p, hairline, tx, blk, st, mono := wd.p, wd.hairline, wd.tx, wd.blk, wd.st, wd.mono
	expanded := st.ExpandedGroups[seg.id]
	showBytes := wd.paneW <= 0 || wd.paneW >= 430
	groupLbl := "EXEC"
	groupTone := p.Warning
	if seg.toolCount == 0 {
		groupLbl = "THINK"
		groupTone = p.Muted
	}
	var label string
	switch {
	case seg.toolCount > 0 && seg.thinkCount > 0:
		label = tx.WireInspectorToolGroupFmt(seg.toolCount, seg.thinkCount)
	case seg.toolCount > 0:
		label = tx.WireInspectorToolGroupToolsOnlyFmt(seg.toolCount)
	default:
		label = tx.WireInspectorToolGroupThinkOnlyFmt(seg.thinkCount)
	}

	ui.Column(ctx.Key("wire-grp-" + blk.ID + "-" + seg.id)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(ctx.Key("wire-grp-hdr-"+blk.ID+"-"+seg.id)).
			FillWidth().Padding(6, 4).Radius(6).Label(label)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Row(ctx).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				chevTone := p.Text.Alpha(0.38)
				if expanded {
					chevTone = p.Accent
				}
				ui.Box(ctx).Width(10).Height(12).Center().Shrink(0).Children(func() {
					if expanded {
						kit.WSChevronDownIcon.View(ctx, 10, chevTone)
					} else {
						kit.WSChevronRightIcon.View(ctx, 10, chevTone)
					}
				})
				ui.Box(ctx).Size(6, 6).Radius(3).Background(groupTone).Shrink(0)
				ui.Text(ctx, groupLbl).Font(mono).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(groupTone).Width(36).Shrink(0).SingleLine()
				ui.Text(ctx, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

				ui.Row(ctx).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if seg.deltaSum != 0 {
						ui.Text(ctx, formatDeltaSigned(seg.deltaSum)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").
							FontWeight(kit.WeightMedium).TextColor(deltaColor(seg.deltaSum, p)).SingleLine()
					}
					if seg.cacheWeight > 0 {
						avgCache := seg.cacheSum / float64(seg.cacheWeight)
						ui.Text(ctx, fmt.Sprintf("%.0f%%", avgCache*100.0)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").
							FontWeight(kit.WeightStrong).TextColor(CacheColor(avgCache, p)).SingleLine()
					}
					if seg.costSum >= 0.0001 {
						ui.Text(ctx, formatUSD(seg.costSum)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
					}
					if seg.bytesSum > 0 && showBytes {
						ui.Text(ctx, formatBytesCompact(seg.bytesSum)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
					}
				})
			})
		})
		hdr.OnClick(func() {
			if st.ExpandedGroups[seg.id] {
				delete(st.ExpandedGroups, seg.id)
			} else {
				st.ExpandedGroups[seg.id] = true
			}
			ctx.Services().Invalidate()
		})

		if expanded {
			ui.Row(ctx.Key("wire-grp-body-"+blk.ID+"-"+seg.id)).FillWidth().Padding(2, 0, 6, 12).Gap(10).AlignItems(ui.Stretch).Children(func() {
				ui.Box(ctx).Width(1.5).Radius(1).Background(hairline).Shrink(0)
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
					for _, step := range seg.steps {
						if step.isThinking {
							c.renderSingleEntryRow(ctx, wd, turnIndex, step.thinking)
						} else {
							c.renderPairedToolRow(ctx, wd, turnIndex, step)
						}
					}
				})
			})
		}
	})
}

func (c *Controller) renderPairedToolRow(
	ctx *ui.Context, wd rowDrawCtx, turnIndex int, step pairedStep,
) {
	p, tx, blk, st, mono := wd.p, wd.tx, wd.blk, wd.st, wd.mono
	expanded := st.ExpandedEntries[step.id]
	showSize := wd.paneW <= 0 || wd.paneW >= 430
	title := "tool"
	preview := ""
	if step.call != nil {
		title = kit.FirstNonEmptyString(step.call.ToolName, step.call.Title, "tool")
		preview = step.call.Preview
	} else if step.output != nil {
		title = kit.FirstNonEmptyString(step.output.ToolName, step.output.Title, "tool_output")
		preview = step.output.Preview
	}
	sizeStr := ""
	switch {
	case step.call != nil && step.output != nil:
		sizeStr = formatBytesCompact(step.call.RawBytes) + " → " + formatBytesCompact(step.output.RawBytes)
	case step.call != nil:
		sizeStr = formatBytesCompact(step.call.RawBytes)
	case step.output != nil:
		sizeStr = formatBytesCompact(step.output.RawBytes)
	}

	ui.Column(ctx.Key("wire-tool-" + blk.ID + "-" + step.id)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(ctx.Key("wire-tool-hdr-"+blk.ID+"-"+step.id)).
			FillWidth().Padding(5, 4).Radius(6).Label(title)
		if preview != "" {
			hdr.Tooltip(preview)
		}
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Column(ctx).FillWidth().Gap(2).Children(func() {
				ui.Row(ctx).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					chevTone := p.Text.Alpha(0.38)
					if expanded {
						chevTone = p.Accent
					}
					ui.Box(ctx).Width(10).Height(12).Center().Shrink(0).Children(func() {
						if expanded {
							kit.WSChevronDownIcon.View(ctx, 10, chevTone)
						} else {
							kit.WSChevronRightIcon.View(ctx, 10, chevTone)
						}
					})
					ui.Box(ctx).Size(5, 5).Radius(2.5).Background(p.Warning.Alpha(0.85)).Shrink(0)
					ui.Text(ctx, "TOOL").Font(mono).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(p.Warning).Width(36).Shrink(0).SingleLine()
					ui.Text(ctx, title).Font(mono).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

					ui.Row(ctx).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						if d := step.deltaTokens(); d != 0 {
							ui.Text(ctx, formatDeltaSigned(d)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").
								TextColor(deltaColor(d, p)).SingleLine()
						}
						if cr, ok := step.cacheRate(); ok {
							ui.Text(ctx, fmt.Sprintf("%.0f%%", cr*100.0)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").
								FontWeight(kit.WeightStrong).TextColor(CacheColor(cr, p)).SingleLine()
						}
						if cost := step.costUSD(); cost >= 0.0001 {
							ui.Text(ctx, formatUSD(cost)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
						}
						if sizeStr != "" && showSize {
							ui.Text(ctx, sizeStr).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
						}
					})
				})
				if !expanded && preview != "" {
					ui.Text(ctx, preview).Font(mono).FontSize(kit.FontMicro).TextColor(p.Text.Alpha(0.48)).
						Padding(0, 0, 0, 72).SingleLine().Ellipsis("…").FillWidth()
				}
			})
		})
		hdr.OnClick(func() {
			if st.ExpandedEntries[step.id] {
				delete(st.ExpandedEntries, step.id)
			} else {
				st.ExpandedEntries[step.id] = true
				needUpgrade := (step.call != nil && step.call.Truncated) || (step.output != nil && step.output.Truncated)
				if needUpgrade {
					if _, hasFull := st.loadedTurns[turnIndex]; !hasFull {
						sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
						c.fetchTraceTurn(sessID, turnIndex)
					}
				}
			}
			ctx.Services().Invalidate()
		})

		if expanded {
			ui.Column(ctx.Key("wire-tool-body-"+blk.ID+"-"+step.id)).FillWidth().Padding(4, 2, 8, 22).Gap(8).Children(func() {
				if step.call != nil {
					c.renderRawSection(ctx, wd, step.id+"-in", tx.WireInspectorToolInputLabel(), *step.call, true)
				}
				if step.output != nil {
					c.renderRawSection(ctx, wd, step.id+"-out", tx.WireInspectorToolOutputLabel(), *step.output, true)
				}
			})
		}
	})
}

func (c *Controller) renderSingleEntryRow(
	ctx *ui.Context, wd rowDrawCtx, turnIndex int, entry agentproto.CodexWireTraceEntry,
) {
	p, blk, st, mono, paneW := wd.p, wd.blk, wd.st, wd.mono, wd.paneW
	expanded := st.ExpandedEntries[entry.ID]
	kindLbl, kindTone := kindStyle(entry.Kind, p)
	showBytes := paneW <= 0 || paneW >= 430
	showTime := paneW <= 0 || paneW >= 420

	ui.Column(ctx.Key("wire-card-" + blk.ID + "-" + entry.ID)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(ctx.Key("wire-card-hdr-"+blk.ID+"-"+entry.ID)).
			FillWidth().Padding(6, 4).Radius(6).Label(kit.FirstNonEmptyString(entry.Title, entry.Kind))
		if entry.Preview != "" {
			hdr.Tooltip(entry.Preview)
		}
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Column(ctx).FillWidth().Gap(2).Children(func() {
				ui.Row(ctx).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					chevTone := p.Text.Alpha(0.38)
					if expanded {
						chevTone = p.Accent
					}
					ui.Box(ctx).Width(10).Height(12).Center().Shrink(0).Children(func() {
						if expanded {
							kit.WSChevronDownIcon.View(ctx, 10, chevTone)
						} else {
							kit.WSChevronRightIcon.View(ctx, 10, chevTone)
						}
					})
					ui.Box(ctx).Size(6, 6).Radius(3).Background(kindTone).Shrink(0)
					ui.Text(ctx, kindLbl).Font(mono).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(kindTone).Width(36).Shrink(0).SingleLine()

					title := kit.FirstNonEmptyString(entry.Title, entry.Kind)
					if entry.Kind == "user" || entry.Kind == "assistant" || entry.Kind == "reasoning" {
						if entry.Preview != "" {
							title = entry.Preview
						}
					}
					ui.Text(ctx, title).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

					ui.Row(ctx).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						if entry.DeltaInputTokens != 0 {
							ui.Text(ctx, formatDeltaSigned(entry.DeltaInputTokens)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").
								TextColor(deltaColor(entry.DeltaInputTokens, p)).SingleLine()
						}
						if entry.HasCacheRate {
							ui.Text(ctx, fmt.Sprintf("%.0f%%", entry.CacheHitRate*100.0)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").
								FontWeight(kit.WeightStrong).TextColor(CacheColor(entry.CacheHitRate, p)).SingleLine()
						}
						if entry.CostUSD >= 0.0001 {
							ui.Text(ctx, formatUSD(entry.CostUSD)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
						}
						if entry.RawBytes > 0 && showBytes {
							ui.Text(ctx, formatBytesCompact(entry.RawBytes)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
						}
						if ts := formatShortTime(entry.Timestamp, true); ts != "" && showTime {
							ui.Text(ctx, ts).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.38)).SingleLine()
						}
					})
				})

				if !expanded && entry.Preview != "" && (entry.Kind == "developer" || entry.Kind == "rpc" || entry.Kind == "compaction") {
					ui.Text(ctx, entry.Preview).Font(mono).FontSize(kit.FontMicro).TextColor(p.Text.Alpha(0.48)).
						Padding(0, 0, 0, 73).SingleLine().Ellipsis("…").FillWidth()
				}
			})
		})
		hdr.OnClick(func() {
			if st.ExpandedEntries[entry.ID] {
				delete(st.ExpandedEntries, entry.ID)
			} else {
				st.ExpandedEntries[entry.ID] = true
				if entry.Truncated {
					if _, hasFull := st.loadedTurns[turnIndex]; !hasFull {
						sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
						c.fetchTraceTurn(sessID, turnIndex)
					}
				}
			}
			ctx.Services().Invalidate()
		})

		if expanded {
			ui.Column(ctx.Key("wire-card-body-"+blk.ID+"-"+entry.ID)).FillWidth().Padding(4, 2, 8, 22).Gap(8).Children(func() {
				if entry.Kind == "compaction" && len(entry.CompactionSummary) > 0 {
					c.renderCompactionEntryBody(ctx, wd, entry)
					return
				}
				c.renderRawSection(ctx, wd, entry.ID, "", entry, true)
			})
		}
	})
}

func (c *Controller) renderCompactionEntryBody(
	ctx *ui.Context, wd rowDrawCtx, entry agentproto.CodexWireTraceEntry,
) {
	dark, p, hairline, tx, blk, st, mono, paneW := wd.dark, wd.p, wd.hairline, wd.tx, wd.blk, wd.st, wd.mono, wd.paneW
	codeBg := p.Canvas
	if dark {
		codeBg = p.Pane
	}
	compact := paneW > 0 && paneW < 470
	ui.Column(ctx.Key("wire-cmp-breakdown-"+blk.ID+"-"+entry.ID)).FillWidth().
		Padding(9, 11).Radius(8).Gap(6).Background(codeBg).Border(0.5, hairline).Children(func() {
		ui.Row(ctx).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(ctx, tx.WireInspectorCompactionBreakdownTitle()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text).
				SingleLine().Grow(1).MinWidth(0)
			if entry.Content != "" {
				now := ctx.Now()
				recentlyCopied := st.copiedKey == entry.ID && now.Sub(st.copiedAt) < copyFeedbackTTL
				if recentlyCopied {
					ctx.After(copyFeedbackTTL - now.Sub(st.copiedAt))
				}
				cpLabel := tx.WireInspectorCopyRaw()
				if entry.Truncated {
					cpLabel = tx.WireInspectorCopyPreview()
				}
				cpTone := p.Text.Alpha(0.55)
				if recentlyCopied {
					cpLabel = tx.WireInspectorCopied()
					cpTone = p.Success
				}
				cpBtn := ui.ButtonBase(ctx.Key("wire-copy-cmp-"+blk.ID+"-"+entry.ID)).
					Height(20).MinWidth(56).Padding(0, 6).Radius(4).Center().Shrink(0).Label(cpLabel)
				if cpBtn.Pressed() {
					cpBtn.Background(p.Pressed)
					cpTone = p.Text
				} else if cpBtn.Hovered() {
					cpBtn.Background(p.Hover)
					cpTone = p.Text
				}
				cpBtn.Children(func() {
					ui.Text(ctx, cpLabel).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(cpTone).SingleLine()
				})
				rawText := entry.Content
				eid := entry.ID
				cpBtn.OnClick(func() {
					ctx.Services().WriteClipboard(rawText)
					st.copiedKey = eid
					st.copiedAt = ctx.Now()
					ctx.After(copyFeedbackTTL)
					ctx.Services().Invalidate()
				})
			}
		})
		for bi, bk := range entry.CompactionSummary {
			share := bk.SharePct / 100.0
			if share < 0 {
				share = 0
			}
			if share > 1 {
				share = 1
			}
			barTone := p.Accent.Alpha(float32(0.35 + 0.55*share))
			ui.Column(ctx.Key(fmt.Sprintf("wire-cmp-bk-%s-%s-%d", blk.ID, entry.ID, bi))).FillWidth().Gap(5).Children(func() {
				if compact {
					ui.Row(ctx).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Text(ctx, bk.Label).Font(mono).FontSize(kit.FontCaption).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						ui.Text(ctx, fmt.Sprintf("%.1f%%", bk.SharePct)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(p.Text).
							SingleLine().Shrink(0)
					})
					ui.Row(ctx).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(ctx, fmt.Sprintf("%dx", bk.Count)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.48)).SingleLine()
						ui.Text(ctx, formatBytesCompact(bk.Bytes)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.55)).SingleLine()
						if bk.EstTokens > 0 {
							ui.Text(ctx, "~"+formatTokensCompact(bk.EstTokens)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Warning).SingleLine()
						}
					})
				} else {
					ui.Row(ctx).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Text(ctx, bk.Label).Font(mono).FontSize(kit.FontCaption).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						ui.Text(ctx, fmt.Sprintf("%dx", bk.Count)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.48)).
							SingleLine().Width(24).TextAlign(ui.End)
						ui.Text(ctx, formatBytesCompact(bk.Bytes)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Text.Alpha(0.55)).
							SingleLine().Width(46).TextAlign(ui.End)
						if bk.EstTokens > 0 {
							ui.Text(ctx, "~"+formatTokensCompact(bk.EstTokens)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(p.Warning).
								SingleLine().Width(44).TextAlign(ui.End)
						}
						ui.Text(ctx, fmt.Sprintf("%.1f%%", bk.SharePct)).Font(mono).FontSize(kit.FontMicro).FontFeatures("tnum").FontWeight(kit.WeightStrong).TextColor(p.Text).
							SingleLine().Width(38).TextAlign(ui.End)
					})
				}
				ui.Box(ctx).FillWidth().Height(2.5).Radius(1.25).Background(p.Text.Alpha(0.08)).Children(func() {
					fillPct := bk.SharePct / 100.0
					if fillPct < 0.02 {
						fillPct = 0.02
					}
					if fillPct > 1.0 {
						fillPct = 1.0
					}
					ui.Row(ctx).FillWidth().Height(2.5).Children(func() {
						ui.Box(ctx).Basis(0).Grow(float32(fillPct)).Shrink(1).Height(2.5).Radius(1.25).Background(barTone)
						ui.Box(ctx).Basis(0).Grow(float32(1 - fillPct)).Shrink(1).Height(2.5)
					})
				})
			})
		}
	})
	rawKey := entry.ID + "::raw"
	rawExpanded := st.ExpandedEntries[rawKey]
	rawBtn := ui.ButtonBase(ctx.Key("wire-cmp-raw-toggle-"+blk.ID+"-"+entry.ID)).
		FillWidth().Padding(5, 4).Radius(5).Label(tx.WireInspectorRawPayload())
	if rawBtn.Pressed() {
		rawBtn.Background(p.Pressed)
	} else if rawBtn.Hovered() {
		rawBtn.Background(p.Hover)
	}
	rawBtn.Children(func() {
		ui.Row(ctx).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.Start).Children(func() {
			chevTone := p.Text.Alpha(0.40)
			if rawExpanded {
				chevTone = p.Accent
			}
			ui.Box(ctx).Width(10).Height(12).Center().Shrink(0).Children(func() {
				if rawExpanded {
					kit.WSChevronDownIcon.View(ctx, 10, chevTone)
				} else {
					kit.WSChevronRightIcon.View(ctx, 10, chevTone)
				}
			})
			ui.Text(ctx, tx.WireInspectorRawPayload()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
				TextColor(p.Text.Alpha(0.72)).SingleLine()
		})
	})
	rawBtn.OnClick(func() {
		if st.ExpandedEntries[rawKey] {
			delete(st.ExpandedEntries, rawKey)
		} else {
			st.ExpandedEntries[rawKey] = true
		}
		ctx.Services().Invalidate()
	})
	if rawExpanded {
		c.renderRawSection(ctx, wd, entry.ID+"-raw", "", entry, false)
	}
}

func (c *Controller) renderRawSection(
	ctx *ui.Context, wd rowDrawCtx, sectionKey, heading string, entry agentproto.CodexWireTraceEntry, showCopy bool,
) {
	dark, p, hairline, tx, blk, st, mono := wd.dark, wd.p, wd.hairline, wd.tx, wd.blk, wd.st, wd.mono
	codeBg := p.Canvas
	if dark {
		codeBg = p.Pane
	}
	ui.Column(ctx.Key("wire-sec-"+blk.ID+"-"+sectionKey)).FillWidth().Radius(8).
		Background(codeBg).Border(0.5, hairline).Children(func() {
		ui.Row(ctx).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			if heading != "" {
				ui.Text(ctx, heading).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Shrink(0)
			}
			var metaParts []string
			if entry.Model != "" {
				metaParts = append(metaParts, formatModelShort(entry.Model))
			}
			if entry.Effort != "" {
				metaParts = append(metaParts, entry.Effort)
			}
			if entry.Line > 0 {
				metaParts = append(metaParts, fmt.Sprintf("L%d", entry.Line))
			}
			if entry.RawBytes > 0 {
				metaParts = append(metaParts, formatBytesCompact(entry.RawBytes))
			}
			if entry.InputTokens > 0 || entry.OutputTokens > 0 {
				metaParts = append(metaParts, tx.WireInspectorTokenUsageFmt(
					formatTokensCompact(entry.InputTokens),
					formatTokensCompact(entry.CachedInputTokens),
					formatTokensCompact(entry.OutputTokens),
				))
			}
			ui.Text(ctx, strings.Join(metaParts, " · ")).Font(mono).FontSize(kit.FontMicro).TextColor(p.Text.Alpha(0.45)).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

			if showCopy && entry.Content != "" {
				now := ctx.Now()
				recentlyCopied := st.copiedKey == sectionKey && now.Sub(st.copiedAt) < copyFeedbackTTL
				if recentlyCopied {
					ctx.After(copyFeedbackTTL - now.Sub(st.copiedAt))
				}
				cpLabel := tx.WireInspectorCopyRaw()
				if entry.Truncated {
					cpLabel = tx.WireInspectorCopyPreview()
				}
				cpTone := p.Text.Alpha(0.55)
				if recentlyCopied {
					cpLabel = tx.WireInspectorCopied()
					cpTone = p.Success
				}
				cpBtn := ui.ButtonBase(ctx.Key("wire-copy-"+blk.ID+"-"+sectionKey)).
					Height(20).MinWidth(56).Padding(0, 6).Radius(4).Center().Shrink(0).Label(cpLabel)
				if cpBtn.Pressed() {
					cpBtn.Background(p.Pressed)
					cpTone = p.Text
				} else if cpBtn.Hovered() {
					cpBtn.Background(p.Hover)
					cpTone = p.Text
				}
				cpBtn.Children(func() {
					ui.Text(ctx, cpLabel).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(cpTone).SingleLine()
				})
				rawText := entry.Content
				sKey := sectionKey
				cpBtn.OnClick(func() {
					ctx.Services().WriteClipboard(rawText)
					st.copiedKey = sKey
					st.copiedAt = ctx.Now()
					ctx.After(copyFeedbackTTL)
					ctx.Services().Invalidate()
				})
			}
		})

		if entry.Truncated {
			ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
			ui.Box(ctx).FillWidth().Padding(4, 10).Children(func() {
				ui.Text(ctx, tx.WireInspectorTruncatedFmt(fmt.Sprintf("%d", len(entry.Content)), fmt.Sprintf("%d", entry.RawBytes))).
					FontSize(kit.FontMicro).TextColor(p.Warning).SingleLine()
			})
		}

		if entry.Content != "" {
			ui.Box(ctx).FillWidth().Height(0.5).Background(hairline)
			ui.Box(ctx.Key("wire-raw-box-"+blk.ID+"-"+sectionKey)).FillWidth().Padding(8, 10).Children(func() {
				ui.Text(ctx, entry.Content).Font(mono).FontSize(kit.FontCaption).TextColor(p.Text.Alpha(0.92)).FillWidth()
			})
		}
	})
}
