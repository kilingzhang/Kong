package wireinspector

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type rowDrawCtx struct {
	dark     bool
	p        kit.Palette
	hairline s.Color
	tx       locales.Messages
	blk      BlockRef
	st       func() *SessionState
	mono     func() string
	paneW    float32
}

func (c *Controller) renderTurnStream(
	wd rowDrawCtx, turns func() []agentproto.CodexWireTurnSummary,
) {
	p, tx, blk, st := wd.p, wd.tx, wd.blk, live.Of(wd.st)
	shown := live.Of(func() []agentproto.CodexWireTurnSummary { return shownTurns(turns(), st()) })
	state := live.Of(func() string {
		switch {
		case len(turns()) > 0:
			return "turns"
		case st().Loading:
			return "loading"
		case st().LoadErr != "":
			return "failed"
		}
		return "empty"
	})
	retry := func() {
		st().LoadErr = ""
		c.FetchTrace(kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID), true)
	}
	middle := func(key string, view func()) {
		ui.Column().Key(key+blk.ID).Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(view)
	}
	loadErr := live.Of(func() string { return st().LoadErr })
	live.View(func() {
		switch live.Read(state) {
		case "loading":
			middle("wire-loading-", func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					kit.RenderPixelOrbitSpinner(13, wd.dark, p, kit.MotionContextDisabled())
					ui.Text(tx.WireInspectorLoading()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
				})
			})
			return
		case "failed":
			middle("wire-err-", func() {
				ui.Text(tx.WireInspectorLoadFailed()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Text(loadErr).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.MaxLines(3), s.Ellipsis("…"), s.Width(s.Fill), s.MaxWidth(460), s.TextAlign(s.Center)).Tooltip(loadErr).Selectable()
				ui.ButtonBase().Key("wire-err-retry-empty-"+blk.ID).Style(s.Height(24), s.Padding(0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border),
					s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Label(tx.WireInspectorRetry()).OnClick(retry).Children(func() {
					ui.Text(tx.WireInspectorRetry()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
				})
			})
			return
		case "empty":
			middle("wire-empty-", func() {
				ui.Text(tx.WireInspectorEmptyNoThread()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
			return
		}
		live.Show(func() bool { return loadErr() != "" }, func() {
			ui.Row().Key("wire-err-banner-"+blk.ID).Style(s.Width(s.Fill), s.Padding(5, 12), s.Gap(8), s.Align(s.Center), s.Background(p.Danger.Alpha(0.08))).Children(func() {
				ui.Text(tx.WireInspectorLoadFailed()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Danger), s.SingleLine(true), s.NoShrink(true))
				ui.Text(loadErr).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Danger.Alpha(0.72)), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0)).Tooltip(loadErr)
				renderRetry(p, tx, "wire-err-retry-"+blk.ID, retry)
			})
		})
		live.Show(func() bool { return len(shown()) == 0 }, func() {
			middle("wire-empty-flt-", func() {
				ui.Text(tx.WireInspectorEmptyFiltered()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
		}, func() {
			list := live.List(shown, wireTurnKey, func(turn agentproto.CodexWireTurnSummary, r ui.ListRow) {
				c.renderTurnRow(wd, turn, live.Of(func() bool { return r.Index() < len(shown())-1 }))
			}).EstimatedRowHeight(52).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(4, 0, 20, 0))
			list.Key("wire-stream-scroll-" + blk.ID).TrackScroll(&live.Read(st).Scroll).Selectable()
			c.host.AttachSelectable(blk.ID, kit.TextSelectionSource{Kind: "wire"}, list.Element)
		})
	})
}

// shownTurns are the turns st's filters let through, in its order.
func shownTurns(turns []agentproto.CodexWireTurnSummary, st *SessionState) []agentproto.CodexWireTurnSummary {
	shown := make([]agentproto.CodexWireTurnSummary, 0, len(turns))
	for _, t := range turns {
		if turnMatchesModel(t, st.ModelFilter) && turnMatchesFilter(t, st.FilterMode) {
			shown = append(shown, t)
		}
	}
	switch st.sort() {
	case "cost":
		slices.SortStableFunc(shown, func(a, b agentproto.CodexWireTurnSummary) int {
			return cmp.Or(cmp.Compare(b.CostUSD, a.CostUSD), cmp.Compare(b.InputTokens, a.InputTokens))
		})
	case "low_cache":
		slices.SortStableFunc(shown, func(a, b agentproto.CodexWireTurnSummary) int {
			if a.HasCacheRate != b.HasCacheRate {
				if a.HasCacheRate {
					return -1
				}
				return 1
			}
			if a.HasCacheRate && a.CacheHitRate != b.CacheHitRate {
				return cmp.Compare(a.CacheHitRate, b.CacheHitRate)
			}
			return cmp.Compare(b.InputTokens, a.InputTokens)
		})
	case "newest":
		slices.Reverse(shown)
	}
	return shown
}

// renderRetry draws the small button that asks for what failed once more.
func renderRetry(p kit.Palette, tx locales.Messages, key string, retry func()) {
	ui.ButtonBase().Key(key).Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Label(tx.WireInspectorRetry()).OnClick(retry).Children(func() {
		ui.Text(tx.WireInspectorRetry()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Danger), s.SingleLine(true))
	})
}

func (c *Controller) renderTurnHeader(
	wd rowDrawCtx, turn agentproto.CodexWireTurnSummary,
	tKey, turnIdxLbl, promptLine, modelText string,
) {
	p := wd.p
	tx := wd.tx
	blk := wd.blk
	st := live.Of(wd.st)
	mono := live.Of(wd.mono)
	paneW := wd.paneW
	expanded := live.Of(func() bool { return st().ExpandedTurns[tKey] })
	narrow := paneW > 0 && paneW < 420
	showTime := paneW <= 0 || paneW >= 420
	showMeta := paneW <= 0 || paneW >= 400
	padH, padV, rad := live.Three(func() (float32, float32, float32) {
		padH, padV, rad := float32(14), float32(9), float32(0)
		if expanded() {
			padH, padV, rad = 11, 10, 10
		}
		return padH, padV, rad
	})
	hdr := ui.ButtonBase().Key("wire-turn-hdr-"+blk.ID+"-"+tKey).
		Style(s.Width(s.Fill), live.Style(func() s.Attr { return s.Padding(padV(), padH()) }), s.Radius(rad)).Label(turnIdxLbl + " " + promptLine).Tooltip(live.Of(func() string { return turnTooltip(tx, turn) }))
	hdr.Style(s.Hover(s.Background(p.Hover)))
	hdr.Style(s.Pressed(s.Background(p.Pressed)))
	hdr.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(3.5)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				chevTone := live.Of(func() s.Color {
					if expanded() {
						return p.Accent
					}
					return p.Text.Alpha(0.36)
				})
				ui.Box().Style(s.Width(10), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					live.Show(expanded, func() {
						kit.WSChevronDownIcon.View(10, chevTone)
					}, func() {
						kit.WSChevronRightIcon.View(10, chevTone)
					})
				})
				ui.Text(turnIdxLbl).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.42)), s.Width(34), s.NoShrink(true), s.SingleLine(true))
				ui.Text(promptLine).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))

				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					if turn.NetDeltaTokens != 0 {
						deltaStr := formatDeltaSigned(turn.NetDeltaTokens)
						deltaTone := deltaColor(turn.NetDeltaTokens, p)
						w := kit.WeightMedium
						if turn.NetDeltaTokens >= 30_000 || turn.NetDeltaTokens < 0 {
							w = kit.WeightStrong
						}
						ui.Text(deltaStr).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(s.Weight(w)), s.TextColor(deltaTone), s.Width(48), s.TextAlign(s.End), s.SingleLine(true))
					} else {
						ui.Box().Style(s.Width(48))
					}
					if turn.HasCacheRate {
						cTone := CacheColor(turn.CacheHitRate, p)
						ui.Textf("%.0f%%", turn.CacheHitRate*100.0).
							Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(cTone), s.Width(32), s.TextAlign(s.End), s.SingleLine(true))
					} else {
						ui.Text("—").Style(s.Font(mono), s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.28)), s.Width(32), s.TextAlign(s.End), s.SingleLine(true))
					}
					costStr, isPriced := formatOptionalUSD(turn.CostUSD, turn.CostSource)
					costTone := p.Text.Alpha(0.88)
					if !isPriced {
						costTone = p.Text.Alpha(0.30)
					}
					ui.Text(costStr).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.FontWeight(kit.WeightMedium), s.TextColor(costTone), s.Width(44), s.TextAlign(s.End), s.SingleLine(true))
					if showTime {
						ts := formatShortTime(kit.FirstNonEmptyString(turn.EndedAt, turn.StartedAt), false)
						ui.Text(ts).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.40)), s.Width(34), s.TextAlign(s.End), s.SingleLine(true))
					}
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 56), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					if modelText != "" {
						ui.Text(modelText).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.54)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
					}
					if turn.DeveloperCount > 0 {
						ui.Textf("· DEV %d", turn.DeveloperCount).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.TextColor(p.Accent.Alpha(0.80)), s.SingleLine(true), s.NoShrink(true))
					}
					if turn.RPCCount > 0 {
						ui.Textf("· RPC %d", turn.RPCCount).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.TextColor(p.Accent.Alpha(0.80)), s.SingleLine(true), s.NoShrink(true))
					}
					if turn.CompactionCount > 0 {
						cmpTxt := fmt.Sprintf("CMP %d", turn.CompactionCount)
						if !narrow {
							cmpTxt = fmt.Sprintf("%s → %s", formatTokensCompact(turn.CompactionPreTok), formatTokensCompact(turn.CompactionPostTok))
							if turn.CompactionPreTok <= 0 || turn.CompactionPostTok <= 0 {
								cmpTxt = fmt.Sprintf("CMP %d", turn.CompactionCount)
							}
						}
						ui.Box().Style(s.Padding(0.5, 5), s.Radius(4), s.Background(p.Danger.Alpha(0.11)), s.NoShrink(true)).Children(func() {
							ui.Text(cmpTxt).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Danger), s.SingleLine(true))
						})
					}
				})
				if showMeta && (turn.Calls > 0 || turn.ToolCalls > 0) {
					meta := tx.WireInspectorTurnMetaFmt(turn.Calls, turn.ToolCalls)
					ui.Text(meta).Style(s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				}
			})
		})
	})
	hdr.OnClick(func() {
		if st().ExpandedTurns[tKey] {
			delete(st().ExpandedTurns, tKey)
		} else {
			st().ExpandedTurns[tKey] = true
			if _, hasFull := st().loadedTurns[turn.Index]; !hasFull && turnNeedsDetail(turn) {
				sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
				c.fetchTraceTurn(sessID, turn.Index)
			}
		}
	})
}

func (c *Controller) renderTurnDetailError(
	wd rowDrawCtx, turn agentproto.CodexWireTurnSummary, tKey, errText string,
) {
	p := wd.p
	tx := wd.tx
	blk := wd.blk
	st := live.Of(wd.st)
	sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
	ui.Row().Key("wire-turn-err-"+blk.ID+"-"+tKey).Style(s.Width(s.Fill), s.Padding(6, 4), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(tx.WireInspectorTurnLoadFailed()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Danger), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(errText).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Danger.Alpha(0.72)), s.SingleLine(true), s.Ellipsis("…")).Tooltip(errText)
		})
		renderRetry(p, tx, "wire-turn-retry-"+blk.ID+"-"+tKey, func() {
			delete(st().turnErrs, turn.Index)
			c.fetchTraceTurn(sessID, turn.Index)
		})
	})
}

func (c *Controller) renderTurnBody(wd rowDrawCtx, turn agentproto.CodexWireTurnSummary, tKey string) {
	live.View(func() {
		p := wd.p
		hairline := wd.hairline
		tx := wd.tx
		blk := wd.blk
		st := live.Of(wd.st)
		ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
		ui.Column().Key("wire-turn-body-"+blk.ID+"-"+tKey).Style(s.Width(s.Fill), s.Padding(4, 11, 8, 11), s.Gap(0)).Children(func() {
			entries := live.Of(func() []agentproto.CodexWireTraceEntry {
				entries := turn.Entries
				if loaded, ok := st().loadedTurns[turn.Index]; ok {
					entries = loaded
				}
				return entries
			})
			if live.Read(func() bool { return len(entries()) == 0 }) {
				if live.Read(func() bool { return st().loadingTurns[turn.Index] }) {
					ui.Box().Style(s.Width(s.Fill), s.Padding(10, 4)).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							kit.RenderPixelOrbitSpinner(11, wd.dark, p, kit.MotionContextDisabled())
							ui.Text(tx.WireInspectorTurnLoading()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.50)))
						})
					})
					return
				}
				if errText := live.Read(func() string { return st().turnErrs[turn.Index] }); errText != "" {
					c.renderTurnDetailError(wd, turn, tKey, errText)
					return
				}
				if turn.EntriesTrimmed && live.Read(func() bool { _, loaded := st().loadedTurns[turn.Index]; return !loaded }) {
					ui.Box().Style(s.Width(s.Fill), s.Padding(10, 4)).Children(func() {
						ui.Text(tx.WireInspectorTurnTrimmedNotice()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.50)))
					})
					return
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(10, 4)).Children(func() {
					ui.Text(tx.WireInspectorTurnNoEntries()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.50)))
				})
				return
			}
			live.View(func() {
				if errText := live.Read(func() string { return st().turnErrs[turn.Index] }); errText != "" {
					c.renderTurnDetailError(wd, turn, tKey, errText)
				}
			})
			segs := live.Of(func() []turnSegment { return buildTurnSegments(tKey, entries()) })
			live.Show(func() bool { return len(segs()) == 0 }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(10, 4)).Children(func() {
					ui.Text(tx.WireInspectorTurnNoEntries()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.50)))
				})
			}, func() {
				subHairline := hairline.Alpha(0.65)
				for idx, seg := range live.Read(segs) {
					if idx > 0 {
						ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 22)).Children(func() {
							ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(subHairline))
						})
					}
					if seg.isExecRun {
						if len(seg.steps) == 1 && !seg.steps[0].isThinking {
							c.renderPairedToolRow(wd, turn.Index, seg.steps[0])
						} else {
							c.renderExecGroupRow(wd, turn.Index, seg)
						}
					} else if seg.single != nil {
						c.renderSingleEntryRow(wd, turn.Index, *seg.single)
					}
				}
			})
		})
	})
}

func (c *Controller) renderTurnRow(
	wd rowDrawCtx, turn agentproto.CodexWireTurnSummary, showDivider func() bool,
) {
	p := wd.p
	hairline := wd.hairline
	tx := wd.tx
	blk := wd.blk
	st := live.Of(wd.st)
	tKey := wireTurnKey(turn)
	expanded := live.Of(func() bool { return st().ExpandedTurns[tKey] })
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
	outer := ui.Box().Key("wire-turn-slot-" + blk.ID + "-" + tKey).Style(s.Width(s.Fill))
	outer.Style(live.Style(func() s.Attr {
		if expanded() {
			return s.Padding(6, 3, 8, 3)
		}
		return s.Of()
	}))
	outer.Children(func() {
		wrap := ui.Column().Key("wire-turn-" + blk.ID + "-" + tKey).Style(s.Width(s.Fill))
		wrap.Style(live.Style(func() s.Attr {
			if expanded() {
				return s.Of(s.Radius(10), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.Border))
			}
			return s.Of()
		}))
		wrap.Children(func() {
			c.renderTurnHeader(wd, turn, tKey, turnIdxLbl, promptLine, modelText)
			live.Show(expanded, func() {
				c.renderTurnBody(wd, turn, tKey)
			})
		})
	})
	live.Show(func() bool { return !expanded() && showDivider() }, func() {
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, 14)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
		})
	})
}

func (c *Controller) renderExecGroupRow(
	wd rowDrawCtx, turnIndex int, seg turnSegment,
) {
	p := wd.p
	hairline := wd.hairline
	tx := wd.tx
	blk := wd.blk
	st := live.Of(wd.st)
	mono := live.Of(wd.mono)
	expanded := live.Of(func() bool { return st().ExpandedGroups[seg.id] })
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

	ui.Column().Key("wire-grp-" + blk.ID + "-" + seg.id).Style(s.Width(s.Fill)).Children(func() {
		hdr := ui.ButtonBase().Key("wire-grp-hdr-"+blk.ID+"-"+seg.id).
			Style(s.Width(s.Fill), s.Padding(6, 4), s.Radius(6)).Label(label)
		hdr.Style(s.Hover(s.Background(p.Hover)))
		hdr.Style(s.Pressed(s.Background(p.Pressed)))
		hdr.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
				chevTone := live.Of(func() s.Color {
					if expanded() {
						return p.Accent
					}
					return p.Text.Alpha(0.38)
				})
				ui.Box().Style(s.Width(10), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					live.Show(expanded, func() {
						kit.WSChevronDownIcon.View(10, chevTone)
					}, func() {
						kit.WSChevronRightIcon.View(10, chevTone)
					})
				})
				kit.RenderStatusDot(6, groupTone)
				ui.Text(groupLbl).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(groupTone), s.Width(36), s.NoShrink(true), s.SingleLine(true))
				ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))

				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					if seg.deltaSum != 0 {
						ui.Text(formatDeltaSigned(seg.deltaSum)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightMedium), s.TextColor(deltaColor(seg.deltaSum, p)), s.SingleLine(true))
					}
					if seg.cacheWeight > 0 {
						avgCache := seg.cacheSum / float64(seg.cacheWeight)
						ui.Textf("%.0f%%", avgCache*100.0).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(CacheColor(avgCache, p)), s.SingleLine(true))
					}
					if seg.costSum >= 0.0001 {
						ui.Text(formatUSD(seg.costSum)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.60)), s.SingleLine(true))
					}
					if seg.bytesSum > 0 && showBytes {
						ui.Text(formatBytesCompact(seg.bytesSum)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true))
					}
				})
			})
		})
		hdr.OnClick(func() {
			if st().ExpandedGroups[seg.id] {
				delete(st().ExpandedGroups, seg.id)
			} else {
				st().ExpandedGroups[seg.id] = true
			}
		})

		live.Show(expanded, func() {
			ui.Row().Key("wire-grp-body-"+blk.ID+"-"+seg.id).Style(s.Width(s.Fill), s.Padding(2, 0, 6, 12), s.Gap(10), s.Align(s.Stretch)).Children(func() {
				ui.Box().Style(s.Width(1.5), s.Radius(1), s.Background(hairline), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					for _, step := range seg.steps {
						if step.isThinking {
							c.renderSingleEntryRow(wd, turnIndex, step.thinking)
						} else {
							c.renderPairedToolRow(wd, turnIndex, step)
						}
					}
				})
			})
		})
	})
}

func (c *Controller) renderPairedToolRow(
	wd rowDrawCtx, turnIndex int, step pairedStep,
) {
	live.View(func() {
		p := wd.p
		tx := wd.tx
		blk := wd.blk
		st := live.Of(wd.st)
		mono := live.Of(wd.mono)
		expanded := live.Of(func() bool { return st().ExpandedEntries[step.id] })
		showSize := wd.paneW <= 0 || wd.paneW >= 430
		title := live.Of(func() string {
			switch {
			case step.call != nil:
				return kit.FirstNonEmptyString(step.call.ToolName, step.call.Title, "tool")
			case step.output != nil:
				return kit.FirstNonEmptyString(step.output.ToolName, step.output.Title, "tool_output")
			}
			return "tool"
		})
		preview := live.Of(func() string {
			switch {
			case step.call != nil:
				return step.call.Preview
			case step.output != nil:
				return step.output.Preview
			}
			return ""
		})
		sizeStr := ""
		switch {
		case step.call != nil && step.output != nil:
			sizeStr = formatBytesCompact(step.call.RawBytes) + " → " + formatBytesCompact(step.output.RawBytes)
		case step.call != nil:
			sizeStr = formatBytesCompact(step.call.RawBytes)
		case step.output != nil:
			sizeStr = formatBytesCompact(step.output.RawBytes)
		}

		ui.Column().Key("wire-tool-" + blk.ID + "-" + step.id).Style(s.Width(s.Fill)).Children(func() {
			hdr := ui.ButtonBase().Key("wire-tool-hdr-"+blk.ID+"-"+step.id).
				Style(s.Width(s.Fill), s.Padding(5, 4), s.Radius(6)).Label(title)
			if live.Read(func() bool { return preview() != "" }) {
				hdr.Tooltip(preview)
			}
			hdr.Style(s.Hover(s.Background(p.Hover)))
			hdr.Style(s.Pressed(s.Background(p.Pressed)))
			hdr.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
						chevTone := live.Of(func() s.Color {
							if expanded() {
								return p.Accent
							}
							return p.Text.Alpha(0.38)
						})
						ui.Box().Style(s.Width(10), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
							live.Show(expanded, func() {
								kit.WSChevronDownIcon.View(10, chevTone)
							}, func() {
								kit.WSChevronRightIcon.View(10, chevTone)
							})
						})
						kit.RenderStatusDot(6, p.Warning.Alpha(0.85))
						ui.Text("TOOL").Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Warning), s.Width(36), s.NoShrink(true), s.SingleLine(true))
						ui.Text(title).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))

						ui.Row().Style(s.Gap(7), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							live.View(func() {
								if d := live.Read(func() int64 { return step.deltaTokens() }); d != 0 {
									ui.Text(formatDeltaSigned(d)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(deltaColor(d, p)), s.SingleLine(true))
								}
								if cr, ok := live.Pair(func() (float64, bool) { return step.cacheRate() }); ok {
									ui.Textf("%.0f%%", cr*100.0).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(CacheColor(cr, p)), s.SingleLine(true))
								}
								if cost := live.Read(func() float64 { return step.costUSD() }); cost >= 0.0001 {
									ui.Text(formatUSD(cost)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.60)), s.SingleLine(true))
								}
							})
							if sizeStr != "" && showSize {
								ui.Text(sizeStr).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true))
							}
						})
					})
					live.Show(func() bool { return !expanded() && preview() != "" }, func() {
						ui.Text(preview).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.TextColor(p.Text.Alpha(0.48)), s.Padding(0, 0, 0, 72), s.SingleLine(true), s.Ellipsis("…"), s.Width(s.Fill))
					})
				})
			})
			hdr.OnClick(func() {
				if st().ExpandedEntries[step.id] {
					delete(st().ExpandedEntries, step.id)
				} else {
					st().ExpandedEntries[step.id] = true
					needUpgrade := (step.call != nil && step.call.Truncated) || (step.output != nil && step.output.Truncated)
					if needUpgrade {
						if _, hasFull := st().loadedTurns[turnIndex]; !hasFull {
							sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
							c.fetchTraceTurn(sessID, turnIndex)
						}
					}
				}
			})

			live.Show(expanded, func() {
				ui.Column().Key("wire-tool-body-"+blk.ID+"-"+step.id).Style(s.Width(s.Fill), s.Padding(4, 2, 8, 22), s.Gap(8)).Children(func() {
					if step.call != nil {
						c.renderRawSection(wd, step.id+"-in", tx.WireInspectorToolInputLabel(), *step.call, true)
					}
					if step.output != nil {
						c.renderRawSection(wd, step.id+"-out", tx.WireInspectorToolOutputLabel(), *step.output, true)
					}
				})
			})
		})
	})
}

func (c *Controller) renderSingleEntryRow(
	wd rowDrawCtx, turnIndex int, entry agentproto.CodexWireTraceEntry,
) {
	p := wd.p
	blk := wd.blk
	st := live.Of(wd.st)
	mono := live.Of(wd.mono)
	paneW := wd.paneW
	expanded := live.Of(func() bool { return st().ExpandedEntries[entry.ID] })
	kindLbl, kindTone := kindStyle(entry.Kind, p)
	showBytes := paneW <= 0 || paneW >= 430
	showTime := paneW <= 0 || paneW >= 420

	ui.Column().Key("wire-card-" + blk.ID + "-" + entry.ID).Style(s.Width(s.Fill)).Children(func() {
		hdr := ui.ButtonBase().Key("wire-card-hdr-"+blk.ID+"-"+entry.ID).
			Style(s.Width(s.Fill), s.Padding(6, 4), s.Radius(6)).Label(kit.FirstNonEmptyString(entry.Title, entry.Kind))
		if entry.Preview != "" {
			hdr.Tooltip(entry.Preview)
		}
		hdr.Style(s.Hover(s.Background(p.Hover)))
		hdr.Style(s.Pressed(s.Background(p.Pressed)))
		hdr.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
					chevTone := live.Of(func() s.Color {
						if expanded() {
							return p.Accent
						}
						return p.Text.Alpha(0.38)
					})
					ui.Box().Style(s.Width(10), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						live.Show(expanded, func() {
							kit.WSChevronDownIcon.View(10, chevTone)
						}, func() {
							kit.WSChevronRightIcon.View(10, chevTone)
						})
					})
					kit.RenderStatusDot(6, kindTone)
					ui.Text(kindLbl).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(kindTone), s.Width(36), s.NoShrink(true), s.SingleLine(true))

					title := kit.FirstNonEmptyString(entry.Title, entry.Kind)
					if entry.Kind == "user" || entry.Kind == "assistant" || entry.Kind == "reasoning" {
						if entry.Preview != "" {
							title = entry.Preview
						}
					}
					ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))

					ui.Row().Style(s.Gap(7), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if entry.DeltaInputTokens != 0 {
							ui.Text(formatDeltaSigned(entry.DeltaInputTokens)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(deltaColor(entry.DeltaInputTokens, p)), s.SingleLine(true))
						}
						if entry.HasCacheRate {
							ui.Textf("%.0f%%", entry.CacheHitRate*100.0).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(CacheColor(entry.CacheHitRate, p)), s.SingleLine(true))
						}
						if entry.CostUSD >= 0.0001 {
							ui.Text(formatUSD(entry.CostUSD)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.60)), s.SingleLine(true))
						}
						if entry.RawBytes > 0 && showBytes {
							ui.Text(formatBytesCompact(entry.RawBytes)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.42)), s.SingleLine(true))
						}
						if ts := formatShortTime(entry.Timestamp, true); ts != "" && showTime {
							ui.Text(ts).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.38)), s.SingleLine(true))
						}
					})
				})

				live.Show(func() bool {
					return !expanded() && entry.Preview != "" && (entry.Kind == "developer" || entry.Kind == "rpc" || entry.Kind == "compaction")
				}, func() {
					ui.Text(entry.Preview).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.TextColor(p.Text.Alpha(0.48)), s.Padding(0, 0, 0, 73), s.SingleLine(true), s.Ellipsis("…"), s.Width(s.Fill))
				})
			})
		})
		hdr.OnClick(func() {
			if st().ExpandedEntries[entry.ID] {
				delete(st().ExpandedEntries, entry.ID)
			} else {
				st().ExpandedEntries[entry.ID] = true
				if entry.Truncated {
					if _, hasFull := st().loadedTurns[turnIndex]; !hasFull {
						sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID)
						c.fetchTraceTurn(sessID, turnIndex)
					}
				}
			}
		})

		live.Show(expanded, func() {
			ui.Column().Key("wire-card-body-"+blk.ID+"-"+entry.ID).Style(s.Width(s.Fill), s.Padding(4, 2, 8, 22), s.Gap(8)).Children(func() {
				if entry.Kind == "compaction" && len(entry.CompactionSummary) > 0 {
					c.renderCompactionEntryBody(wd, entry)
					return
				}
				c.renderRawSection(wd, entry.ID, "", entry, true)
			})
		})
	})
}

func (c *Controller) renderCompactionEntryBody(
	wd rowDrawCtx, entry agentproto.CodexWireTraceEntry,
) {
	ctx := ui.Current()
	dark := wd.dark
	p := wd.p
	hairline := wd.hairline
	tx := wd.tx
	blk := wd.blk
	st := live.Of(wd.st)
	mono := live.Of(wd.mono)
	paneW := wd.paneW
	codeBg := p.Canvas
	if dark {
		codeBg = p.Pane
	}
	compact := paneW > 0 && paneW < 470
	ui.Column().Key("wire-cmp-breakdown-"+blk.ID+"-"+entry.ID).Style(s.Width(s.Fill), s.Padding(9, 11), s.Radius(8), s.Gap(6), s.Background(codeBg), s.BorderWidth(0.5), s.BorderColor(hairline)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(tx.WireInspectorCompactionBreakdownTitle()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			if entry.Content != "" {
				recentlyCopied := live.Of(func() bool { return st().copiedKey == entry.ID && ctx.Now().Sub(st().copiedAt) < copyFeedbackTTL })
				live.Sync(func() {
					if recentlyCopied() {
						live.Again(copyFeedbackTTL - ctx.Now().Sub(st().copiedAt))
					}
				})
				cpLabel := live.Of(func() string {
					cpLabel := tx.WireInspectorCopyRaw()
					if entry.Truncated {
						cpLabel = tx.WireInspectorCopyPreview()
					}
					if recentlyCopied() {
						cpLabel = tx.WireInspectorCopied()
					}
					return cpLabel
				})
				cpBtn := ui.ButtonBase().Key("wire-copy-cmp-"+blk.ID+"-"+entry.ID).
					Style(s.Height(20), s.MinWidth(56), s.Padding(0, 6), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(cpLabel)
				cpBtn.Style(s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
				cpBtnOver := kit.Over(cpBtn)
				cpTone := live.Of(func() s.Color {
					switch {
					case cpBtnOver():
						return p.Text
					case recentlyCopied():
						return p.Success
					}
					return p.Text.Alpha(0.55)
				})
				cpBtn.Children(func() {
					ui.Text(cpLabel).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(cpTone), s.SingleLine(true))
				})
				rawText := entry.Content
				eid := entry.ID
				cpBtn.OnClick(func() {
					ctx.WriteClipboard(rawText)
					st().copiedKey = eid
					st().copiedAt = ctx.Now()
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
			ui.Column().Key(fmt.Sprintf("wire-cmp-bk-%s-%s-%d", blk.ID, entry.ID, bi)).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				if compact {
					ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
						ui.Text(bk.Label).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
						ui.Textf("%.1f%%", bk.SharePct).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
					})
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Textf("%dx", bk.Count).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.48)), s.SingleLine(true))
						ui.Text(formatBytesCompact(bk.Bytes)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.55)), s.SingleLine(true))
						if bk.EstTokens > 0 {
							ui.Text("~"+formatTokensCompact(bk.EstTokens)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Warning), s.SingleLine(true))
						}
					})
				} else {
					ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
						ui.Text(bk.Label).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
						ui.Textf("%dx", bk.Count).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.48)), s.SingleLine(true), s.Width(24), s.TextAlign(s.End))
						ui.Text(formatBytesCompact(bk.Bytes)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Text.Alpha(0.55)), s.SingleLine(true), s.Width(46), s.TextAlign(s.End))
						if bk.EstTokens > 0 {
							ui.Text("~"+formatTokensCompact(bk.EstTokens)).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(p.Warning), s.SingleLine(true), s.Width(44), s.TextAlign(s.End))
						}
						ui.Textf("%.1f%%", bk.SharePct).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Width(38), s.TextAlign(s.End))
					})
				}
				ui.Box().Style(s.Width(s.Fill), s.Height(2.5), s.Radius(1.25), s.Background(p.Text.Alpha(0.08))).Children(func() {
					fillPct := bk.SharePct / 100.0
					if fillPct < 0.02 {
						fillPct = 0.02
					}
					if fillPct > 1.0 {
						fillPct = 1.0
					}
					ui.Row().Style(s.Width(s.Fill), s.Height(2.5)).Children(func() {
						ui.Box().Style(s.Basis(0), s.Grow(float32(fillPct)), s.Shrink(1), s.Height(2.5), s.Radius(1.25), s.Background(barTone))
						ui.Box().Style(s.Basis(0), s.Grow(float32(1-fillPct)), s.Shrink(1), s.Height(2.5))
					})
				})
			})
		}
	})
	rawKey := entry.ID + "::raw"
	rawExpanded := live.Of(func() bool { return st().ExpandedEntries[rawKey] })
	rawBtn := ui.ButtonBase().Key("wire-cmp-raw-toggle-"+blk.ID+"-"+entry.ID).
		Style(s.Width(s.Fill), s.Padding(5, 4), s.Radius(5)).Label(tx.WireInspectorRawPayload())
	rawBtn.Style(s.Hover(s.Background(p.Hover)))
	rawBtn.Style(s.Pressed(s.Background(p.Pressed)))
	rawBtn.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.Start)).Children(func() {
			chevTone := live.Of(func() s.Color {
				if rawExpanded() {
					return p.Accent
				}
				return p.Text.Alpha(0.40)
			})
			ui.Box().Style(s.Width(10), s.Height(12), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				live.Show(rawExpanded, func() {
					kit.WSChevronDownIcon.View(10, chevTone)
				}, func() {
					kit.WSChevronRightIcon.View(10, chevTone)
				})
			})
			ui.Text(tx.WireInspectorRawPayload()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text.Alpha(0.72)), s.SingleLine(true))
		})
	})
	rawBtn.OnClick(func() {
		if st().ExpandedEntries[rawKey] {
			delete(st().ExpandedEntries, rawKey)
		} else {
			st().ExpandedEntries[rawKey] = true
		}
	})
	live.Show(rawExpanded, func() {
		c.renderRawSection(wd, entry.ID+"-raw", "", entry, false)
	})
}

func (c *Controller) renderRawSection(
	wd rowDrawCtx, sectionKey, heading string, entry agentproto.CodexWireTraceEntry, showCopy bool,
) {
	ctx := ui.Current()
	dark := wd.dark
	p := wd.p
	hairline := wd.hairline
	tx := wd.tx
	blk := wd.blk
	st := live.Of(wd.st)
	mono := live.Of(wd.mono)
	codeBg := p.Canvas
	if dark {
		codeBg = p.Pane
	}
	ui.Column().Key("wire-sec-"+blk.ID+"-"+sectionKey).Style(s.Width(s.Fill), s.Radius(8), s.Background(codeBg), s.BorderWidth(0.5), s.BorderColor(hairline)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
			if heading != "" {
				ui.Text(heading).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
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
			ui.Text(strings.Join(metaParts, " · ")).Style(s.Font(mono), s.FontSize(kit.FontMicro), s.TextColor(p.Text.Alpha(0.45)), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))

			if showCopy && entry.Content != "" {
				recentlyCopied := live.Of(func() bool { return st().copiedKey == sectionKey && ctx.Now().Sub(st().copiedAt) < copyFeedbackTTL })
				live.Sync(func() {
					if recentlyCopied() {
						live.Again(copyFeedbackTTL - ctx.Now().Sub(st().copiedAt))
					}
				})
				cpLabel := live.Of(func() string {
					cpLabel := tx.WireInspectorCopyRaw()
					if entry.Truncated {
						cpLabel = tx.WireInspectorCopyPreview()
					}
					if recentlyCopied() {
						cpLabel = tx.WireInspectorCopied()
					}
					return cpLabel
				})
				cpBtn := ui.ButtonBase().Key("wire-copy-"+blk.ID+"-"+sectionKey).
					Style(s.Height(20), s.MinWidth(56), s.Padding(0, 6), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(cpLabel)
				cpBtn.Style(s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
				cpBtnOver := kit.Over(cpBtn)
				cpTone := live.Of(func() s.Color {
					switch {
					case cpBtnOver():
						return p.Text
					case recentlyCopied():
						return p.Success
					}
					return p.Text.Alpha(0.55)
				})
				cpBtn.Children(func() {
					ui.Text(cpLabel).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(cpTone), s.SingleLine(true))
				})
				rawText := entry.Content
				sKey := sectionKey
				cpBtn.OnClick(func() {
					ctx.WriteClipboard(rawText)
					st().copiedKey = sKey
					st().copiedAt = ctx.Now()
				})
			}
		})

		if entry.Truncated {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
			ui.Box().Style(s.Width(s.Fill), s.Padding(4, 10)).Children(func() {
				ui.Text(tx.WireInspectorTruncatedFmt(fmt.Sprintf("%d", len(entry.Content)), fmt.Sprintf("%d", entry.RawBytes))).
					Style(s.FontSize(kit.FontMicro), s.TextColor(p.Warning), s.SingleLine(true))
			})
		}

		if entry.Content != "" {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(hairline))
			ui.Box().Key("wire-raw-box-"+blk.ID+"-"+sectionKey).Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
				ui.Text(entry.Content).Style(s.Font(mono), s.FontSize(kit.FontCaption), s.TextColor(p.Text.Alpha(0.92)), s.Width(s.Fill))
			})
		}
	})
}
