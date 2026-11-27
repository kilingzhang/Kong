package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"sort"
	"strings"
	"time"
)

func (a *app) renderWireInspectorTurnStream(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages,
	blk *UIBlock, st *wireInspectorUIState, turns []agentsvc.CodexWireTurnSummary,
	mono string, paneW float32,
) {
	if st.loading && !st.loadedOnce {
		ui.Column(c.Key("wire-loading-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorLoading()).FontSize(12).TextColor(p.Muted)
		})
		return
	}
	if st.loadErr != "" && len(turns) == 0 {
		ui.Column(c.Key("wire-err-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, st.loadErr).FontSize(12).TextColor(p.Danger).Selectable()
		})
		return
	}
	if len(turns) == 0 {
		ui.Column(c.Key("wire-empty-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorEmptyNoThread()).FontSize(12).TextColor(p.Muted)
		})
		return
	}

	filtered := make([]agentsvc.CodexWireTurnSummary, 0, len(turns))
	for _, t := range turns {
		if wireTurnMatchesModel(t, st.modelFilter) && wireTurnMatchesFilter(t, st.filterMode) {
			filtered = append(filtered, t)
		}
	}
	if len(filtered) == 0 {
		ui.Column(c.Key("wire-empty-flt-" + blk.ID)).Grow(1).FillWidth().Center().Padding(24).Children(func() {
			ui.Text(c, tx.WireInspectorEmptyFiltered()).FontSize(12).TextColor(p.Muted)
		})
		return
	}

	sortMode := st.sortMode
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

	ui.Scroll(c.Key("wire-stream-scroll-" + blk.ID)).Grow(1).FillWidth().MinHeight(0).
		TrackScroll(&st.scroll).Children(func() {
		streamCol := ui.Column(c.Key("wire-stream-list-"+blk.ID)).FillWidth().Padding(4, 0, 20, 0).Gap(0).Selectable()
		a.attachPanelSelectable(c, blk.ID, textSelectionSource{Kind: "wire"}, streamCol)
		streamCol.Children(func() {
			n := len(filtered)
			for i := 0; i < n; i++ {
				a.renderWireInspectorTurnRow(c, dark, p, hairline, tx, blk, st, filtered[i], mono, paneW, i < n-1)
			}
		})
	})
}

func (a *app) renderWireInspectorTurnRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages,
	blk *UIBlock, st *wireInspectorUIState, turn agentsvc.CodexWireTurnSummary,
	mono string, paneW float32, showDivider bool,
) {
	tKey := wireTurnKey(turn)
	expanded := st.expandedTurns[tKey]
	compact := paneW > 0 && paneW < 460
	showTime := paneW <= 0 || paneW >= 490

	turnIdxLbl := fmt.Sprintf("#%d", turn.Index)
	if turn.Index == 0 {
		turnIdxLbl = "INIT"
	}

	modelText := formatWireModelTransition(turn.Models, turn.Model)

	promptLine := strings.TrimSpace(turn.PromptPreview)
	if promptLine == "" {
		if turn.Index == 0 {
			promptLine = tx.WireInspectorTurnInit()
		} else if turn.CompactionCount > 0 && turn.CompactionPostTok > 0 {
			promptLine = fmt.Sprintf("Compacted %s → %s", formatWireTokensCompact(turn.CompactionPreTok), formatWireTokensCompact(turn.CompactionPostTok))
		} else {
			promptLine = modelText
		}
	}

	// Use outer Padding wrapper (never FillWidth + horizontal Margin) so expanded cards stay strictly inside pane bounds!
	outer := ui.Box(c.Key("wire-turn-slot-" + blk.ID + "-" + tKey)).FillWidth()
	if expanded {
		outer.Padding(6, 12, 8, 12)
	}
	outer.Children(func() {
		wrap := ui.Column(c.Key("wire-turn-" + blk.ID + "-" + tKey)).FillWidth()
		if expanded {
			cardBorder := hairline
			if dark {
				cardBorder = p.Border
			}
			wrap.Radius(10).Background(p.SurfaceRaised).Border(0.5, cardBorder)
		}
		wrap.Children(func() {
			// Level 1: Swiss-watch Flat Turn Row (lifts into card header when expanded)
			padH := float32(14)
			padV := float32(9)
			rad := float32(0)
			if expanded {
				padH = 11
				padV = 10
				rad = 10
			}
			hdr := ui.ButtonBase(c.Key("wire-turn-hdr-"+blk.ID+"-"+tKey)).
				FillWidth().Padding(padV, padH).Radius(rad).Label(turnIdxLbl + " " + promptLine)
			if hdr.Pressed() {
				hdr.Background(p.Pressed)
			} else if hdr.Hovered() {
				hdr.Background(p.Hover)
			}
			hdr.Children(func() {
				ui.Column(c).FillWidth().Gap(3.5).Children(func() {
					// Line 1: Chevron + quiet #index + primary Prompt title + aligned right numeric columns
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						chev := "▸"
						chevTone := p.Text.Alpha(0.36)
						if expanded {
							chev = "▾"
							chevTone = p.Accent
						}
						ui.Text(c, chev).FontSize(9.5).TextColor(chevTone).Width(10).Shrink(0)

						ui.Text(c, turnIdxLbl).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(500).
							TextColor(p.Text.Alpha(0.42)).Width(34).Shrink(0).SingleLine()

						ui.Text(c, promptLine).FontSize(12).FontWeight(500).TextColor(p.Text).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

						// Strictly aligned fixed-width numeric columns (no pill soup!)
						ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
							deltaStr := ""
							deltaTone := p.Text.Alpha(0.32)
							if turn.NetDeltaTokens != 0 {
								deltaStr = formatWireDeltaSigned(turn.NetDeltaTokens)
								deltaTone = wireInspectorDeltaColor(turn.NetDeltaTokens, p)
							}
							if deltaStr != "" {
								w := 500
								if turn.NetDeltaTokens >= 30_000 || turn.NetDeltaTokens < 0 {
									w = 600
								}
								ui.Text(c, deltaStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(w).
									TextColor(deltaTone).Width(48).TextAlign(ui.End).SingleLine()
							} else {
								ui.Box(c).Width(48)
							}

							if turn.HasCacheRate {
								cTone := wireInspectorCacheColor(turn.CacheHitRate, p)
								ui.Text(c, fmt.Sprintf("%.0f%%", turn.CacheHitRate*100.0)).
									Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(600).
									TextColor(cTone).Width(32).TextAlign(ui.End).SingleLine()
							} else {
								ui.Text(c, "—").Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.28)).Width(32).TextAlign(ui.End).SingleLine()
							}

							costStr, isPriced := formatWireOptionalUSD(turn.CostUSD, turn.CostSource)
							costTone := p.Text.Alpha(0.88)
							if !isPriced {
								costTone = p.Text.Alpha(0.30)
							}
							ui.Text(c, costStr).Font(mono).FontSize(10.5).FontFeatures("tnum").FontWeight(500).
								TextColor(costTone).Width(44).TextAlign(ui.End).SingleLine()

							if showTime {
								ts := formatWireShortTime(firstNonEmptyString(turn.EndedAt, turn.StartedAt), false)
								ui.Text(c, ts).Font(mono).FontSize(10).FontFeatures("tnum").
									TextColor(p.Text.Alpha(0.40)).Width(34).TextAlign(ui.End).SingleLine()
							}
						})
					})

					// Line 2: Indented quiet metadata rail (aligned directly beneath prompt title!)
					ui.Row(c).FillWidth().Padding(0, 0, 0, 50).Gap(8).AlignItems(ui.Center).Children(func() {
						// Quiet model + signal metadata
						ui.Row(c).Gap(6).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
							if modelText != "" {
								ui.Text(c, modelText).Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.54)).
									SingleLine().Ellipsis("…").Shrink(1)
							}
							if turn.DeveloperCount > 0 {
								ui.Text(c, fmt.Sprintf("· DEV %d", turn.DeveloperCount)).Font(mono).FontSize(10).
									TextColor(p.Accent.Alpha(0.80)).SingleLine().Shrink(0)
							}
							if turn.RPCCount > 0 {
								ui.Text(c, fmt.Sprintf("· RPC %d", turn.RPCCount)).Font(mono).FontSize(10).
									TextColor(p.Accent.Alpha(0.80)).SingleLine().Shrink(0)
							}
							// Compaction is the ONE high-signal anomaly that merits a restrained soft capsule
							if turn.CompactionCount > 0 {
								cmpTxt := tx.WireInspectorCompactionsFmt(fmt.Sprintf("%d", turn.CompactionCount))
								if !compact && turn.CompactionPreTok > 0 && turn.CompactionPostTok > 0 {
									cmpTxt = fmt.Sprintf("%s → %s", formatWireTokensCompact(turn.CompactionPreTok), formatWireTokensCompact(turn.CompactionPostTok))
								}
								ui.Box(c).Padding(0.5, 5).Radius(4).Background(p.Danger.Alpha(0.11)).Shrink(0).Children(func() {
									ui.Text(c, cmpTxt).Font(mono).FontSize(9.5).FontWeight(600).TextColor(p.Danger).SingleLine()
								})
							}
						})

						// Quiet right-aligned request/tool summary
						if turn.Calls > 0 || turn.ToolCalls > 0 {
							meta := tx.WireInspectorTurnMetaFmt(fmt.Sprintf("%d", turn.Calls), fmt.Sprintf("%d", turn.ToolCalls))
							ui.Text(c, meta).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine().Shrink(0)
						}
					})
				})
			})
			hdr.OnClick(func() {
				if st.expandedTurns[tKey] {
					delete(st.expandedTurns, tKey)
				} else {
					st.expandedTurns[tKey] = true
					if _, hasFull := st.loadedTurns[turn.Index]; !hasFull && (turn.EntriesTrimmed || len(turn.Entries) == 0) {
						sessID := blk.OwnerSessionID
						if sessID == "" {
							sessID = blk.SessionID
						}
						a.fetchCodexWireTraceTurn(sessID, turn.Index)
					}
				}
				c.Services().Invalidate()
			})

			// Level 2: Expanded Turn Chronological Timeline (clean hairline-separated sub-rows, no nested card soup!)
			if expanded {
				ui.Box(c).FillWidth().Height(0.5).Background(hairline)
				ui.Column(c.Key("wire-turn-body-"+blk.ID+"-"+tKey)).FillWidth().Padding(4, 11, 8, 11).Gap(0).Children(func() {
					entries := turn.Entries
					if loaded, ok := st.loadedTurns[turn.Index]; ok {
						entries = loaded
					}
					if len(entries) == 0 {
						if st.loadingTurns[turn.Index] {
							ui.Box(c).FillWidth().Padding(10, 4).Children(func() {
								ui.Text(c, tx.WireInspectorLoading()).FontSize(11).TextColor(p.Text.Alpha(0.50))
							})
							return
						}
						if turn.EntriesTrimmed {
							ui.Box(c).FillWidth().Padding(10, 4).Children(func() {
								ui.Text(c, tx.WireInspectorTurnTrimmedNotice()).FontSize(11).TextColor(p.Text.Alpha(0.50))
							})
							return
						}
					}
					segs := buildWireTurnSegments(tKey, entries)
					if len(segs) == 0 {
						ui.Box(c).FillWidth().Padding(10, 4).Children(func() {
							ui.Text(c, tx.WireInspectorEmptyFiltered()).FontSize(11).TextColor(p.Text.Alpha(0.50))
						})
						return
					}
					subHairline := hairline.Alpha(0.65)
					for idx, seg := range segs {
						if idx > 0 {
							ui.Box(c).FillWidth().Padding(0, 0, 0, 22).Children(func() {
								ui.Box(c).FillWidth().Height(0.5).Background(subHairline)
							})
						}
						if seg.isExecRun {
							if len(seg.steps) == 1 && !seg.steps[0].isThinking {
								a.renderWirePairedToolRow(c, dark, p, hairline, tx, blk, st, turn.Index, seg.steps[0], mono)
							} else {
								a.renderWireExecGroupRow(c, dark, p, hairline, tx, blk, st, turn.Index, seg, mono, paneW)
							}
						} else if seg.single != nil {
							a.renderWireSingleEntryRow(c, dark, p, hairline, tx, blk, st, turn.Index, *seg.single, mono, paneW)
						}
					}
				})
			}
		})
	})

	if !expanded && showDivider {
		ui.Box(c).FillWidth().Padding(0, 14).Children(func() {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
		})
	}
}

// Level 2 -> Level 3: Borderless Collapsible Tool & Thinking Execution Row (collapsed by default).
func (a *app) renderWireExecGroupRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turnIndex int, seg wireTurnSegment, mono string, paneW float32,
) {
	expanded := st.expandedGroups[seg.id]
	var label string
	switch {
	case seg.toolCount > 0 && seg.thinkCount > 0:
		label = tx.WireInspectorToolGroupFmt(fmt.Sprintf("%d", seg.toolCount), fmt.Sprintf("%d", seg.thinkCount))
	case seg.toolCount > 0:
		label = tx.WireInspectorToolGroupToolsOnlyFmt(fmt.Sprintf("%d", seg.toolCount))
	default:
		label = tx.WireInspectorToolGroupThinkOnlyFmt(fmt.Sprintf("%d", seg.thinkCount))
	}

	ui.Column(c.Key("wire-grp-" + blk.ID + "-" + seg.id)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(c.Key("wire-grp-hdr-"+blk.ID+"-"+seg.id)).
			FillWidth().Padding(6, 4).Radius(6).Label(label)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				chev := "▸"
				if expanded {
					chev = "▾"
				}
				ui.Text(c, chev).FontSize(9).TextColor(p.Text.Alpha(0.38)).Width(10).Shrink(0)
				ui.Box(c).Size(6, 6).Radius(3).Background(p.Warning).Shrink(0)
				ui.Text(c, "EXEC").Font(mono).FontSize(9.5).FontWeight(700).TextColor(p.Warning).Width(36).Shrink(0).SingleLine()
				ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if seg.deltaSum != 0 {
						ui.Text(c, formatWireDeltaSigned(seg.deltaSum)).Font(mono).FontSize(10).FontFeatures("tnum").
							FontWeight(500).TextColor(wireInspectorDeltaColor(seg.deltaSum, p)).SingleLine()
					}
					if seg.cacheN > 0 {
						avgCache := seg.cacheSum / float64(seg.cacheN)
						ui.Text(c, fmt.Sprintf("%.0f%%", avgCache*100.0)).Font(mono).FontSize(10).FontFeatures("tnum").
							FontWeight(600).TextColor(wireInspectorCacheColor(avgCache, p)).SingleLine()
					}
					if seg.costSum >= 0.0001 {
						ui.Text(c, formatWireUSD(seg.costSum)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
					}
					if seg.bytesSum > 0 {
						ui.Text(c, formatWireBytesCompact(seg.bytesSum)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
					}
				})
			})
		})
		hdr.OnClick(func() {
			if st.expandedGroups[seg.id] {
				delete(st.expandedGroups, seg.id)
			} else {
				st.expandedGroups[seg.id] = true
			}
			c.Services().Invalidate()
		})

		// Level 3: Indented vertical guide rail listing chronological THINK and paired TOOL steps
		if expanded {
			ui.Row(c.Key("wire-grp-body-"+blk.ID+"-"+seg.id)).FillWidth().Padding(2, 0, 6, 12).Gap(10).AlignItems(ui.Stretch).Children(func() {
				ui.Box(c).Width(1.5).Radius(1).Background(hairline).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					for _, step := range seg.steps {
						if step.isThinking {
							a.renderWireSingleEntryRow(c, dark, p, hairline, tx, blk, st, turnIndex, step.thinking, mono, paneW)
						} else {
							a.renderWirePairedToolRow(c, dark, p, hairline, tx, blk, st, turnIndex, step, mono)
						}
					}
				})
			})
		}
	})
}

// Level 3 -> Level 4: Paired Tool Call + Tool Output row (matched by CallID).
func (a *app) renderWirePairedToolRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turnIndex int, step wirePairedStep, mono string,
) {
	expanded := st.expandedEntries[step.id]
	title := "tool"
	preview := ""
	if step.call != nil {
		title = firstNonEmptyString(step.call.ToolName, step.call.Title, "tool")
		preview = step.call.Preview
	} else if step.output != nil {
		title = firstNonEmptyString(step.output.Title, "tool_output")
		preview = step.output.Preview
	}
	sizeStr := ""
	switch {
	case step.call != nil && step.output != nil:
		sizeStr = formatWireBytesCompact(step.call.RawBytes) + " → " + formatWireBytesCompact(step.output.RawBytes)
	case step.call != nil:
		sizeStr = formatWireBytesCompact(step.call.RawBytes)
	case step.output != nil:
		sizeStr = formatWireBytesCompact(step.output.RawBytes)
	}

	ui.Column(c.Key("wire-tool-" + blk.ID + "-" + step.id)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(c.Key("wire-tool-hdr-"+blk.ID+"-"+step.id)).
			FillWidth().Padding(5, 4).Radius(6).Label(title)
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					chev := "▸"
					if expanded {
						chev = "▾"
					}
					ui.Text(c, chev).FontSize(9).TextColor(p.Text.Alpha(0.38)).Width(10).Shrink(0)
					ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Warning.Alpha(0.85)).Shrink(0)
					ui.Text(c, "TOOL").Font(mono).FontSize(9.5).FontWeight(700).TextColor(p.Warning).Width(36).Shrink(0).SingleLine()
					ui.Text(c, title).Font(mono).FontSize(11).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

					ui.Row(c).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						if d := step.deltaTokens(); d != 0 {
							ui.Text(c, formatWireDeltaSigned(d)).Font(mono).FontSize(10).FontFeatures("tnum").
								TextColor(wireInspectorDeltaColor(d, p)).SingleLine()
						}
						if cr, ok := step.cacheRate(); ok {
							ui.Text(c, fmt.Sprintf("%.0f%%", cr*100.0)).Font(mono).FontSize(10).FontFeatures("tnum").
								FontWeight(600).TextColor(wireInspectorCacheColor(cr, p)).SingleLine()
						}
						if cost := step.costUSD(); cost >= 0.0001 {
							ui.Text(c, formatWireUSD(cost)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
						}
						if sizeStr != "" {
							ui.Text(c, sizeStr).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
						}
					})
				})
				if !expanded && preview != "" {
					ui.Text(c, preview).Font(mono).FontSize(10).TextColor(p.Text.Alpha(0.48)).
						Padding(0, 0, 0, 65).SingleLine().Ellipsis("…").FillWidth()
				}
			})
		})
		hdr.OnClick(func() {
			if st.expandedEntries[step.id] {
				delete(st.expandedEntries, step.id)
			} else {
				st.expandedEntries[step.id] = true
				needUpgrade := (step.call != nil && step.call.Truncated) || (step.output != nil && step.output.Truncated)
				if needUpgrade {
					if _, hasFull := st.loadedTurns[turnIndex]; !hasFull {
						sessID := blk.OwnerSessionID
						if sessID == "" {
							sessID = blk.SessionID
						}
						a.fetchCodexWireTraceTurn(sessID, turnIndex)
					}
				}
			}
			c.Services().Invalidate()
		})

		// Level 4: Clean inset code panels for Tool Input + Tool Output
		if expanded {
			ui.Column(c.Key("wire-tool-body-"+blk.ID+"-"+step.id)).FillWidth().Padding(4, 2, 8, 22).Gap(8).Children(func() {
				if step.call != nil {
					a.renderWireRawSection(c, dark, p, hairline, tx, blk, st, step.id+"-in", tx.WireInspectorToolInputLabel(), *step.call, mono)
				}
				if step.output != nil {
					a.renderWireRawSection(c, dark, p, hairline, tx, blk, st, step.id+"-out", tx.WireInspectorToolOutputLabel(), *step.output, mono)
				}
			})
		}
	})
}

// Level 2 -> Level 4: Clean Timeline Signal Row (RPC, Developer, User, Compaction, Assistant, Reasoning).
func (a *app) renderWireSingleEntryRow(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, turnIndex int, entry agentsvc.CodexWireTraceEntry, mono string, paneW float32,
) {
	expanded := st.expandedEntries[entry.ID]
	kindLbl, kindTone := wireInspectorKindStyle(entry.Kind, p)

	ui.Column(c.Key("wire-card-" + blk.ID + "-" + entry.ID)).FillWidth().Children(func() {
		hdr := ui.ButtonBase(c.Key("wire-card-hdr-"+blk.ID+"-"+entry.ID)).
			FillWidth().Padding(6, 4).Radius(6).Label(firstNonEmptyString(entry.Title, entry.Kind))
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
		} else if hdr.Hovered() {
			hdr.Background(p.Hover)
		}
		hdr.Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					chev := "▸"
					if expanded {
						chev = "▾"
					}
					ui.Text(c, chev).FontSize(9).TextColor(p.Text.Alpha(0.38)).Width(10).Shrink(0)
					ui.Box(c).Size(6, 6).Radius(3).Background(kindTone).Shrink(0)
					ui.Text(c, kindLbl).Font(mono).FontSize(9.5).FontWeight(700).TextColor(kindTone).Width(36).Shrink(0).SingleLine()

					title := firstNonEmptyString(entry.Title, entry.Kind)
					if entry.Kind == "user" || entry.Kind == "assistant" || entry.Kind == "reasoning" {
						if entry.Preview != "" {
							title = entry.Preview
						}
					}
					ui.Text(c, title).FontSize(11.5).FontWeight(500).TextColor(p.Text).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

					ui.Row(c).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
						if entry.DeltaInputTokens != 0 {
							ui.Text(c, formatWireDeltaSigned(entry.DeltaInputTokens)).Font(mono).FontSize(10).FontFeatures("tnum").
								TextColor(wireInspectorDeltaColor(entry.DeltaInputTokens, p)).SingleLine()
						}
						if entry.HasCacheRate {
							ui.Text(c, fmt.Sprintf("%.0f%%", entry.CacheHitRate*100.0)).Font(mono).FontSize(10).FontFeatures("tnum").
								FontWeight(600).TextColor(wireInspectorCacheColor(entry.CacheHitRate, p)).SingleLine()
						}
						if entry.CostUSD >= 0.0001 {
							ui.Text(c, formatWireUSD(entry.CostUSD)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.60)).SingleLine()
						}
						if entry.RawBytes > 0 {
							ui.Text(c, formatWireBytesCompact(entry.RawBytes)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.42)).SingleLine()
						}
						if ts := formatWireShortTime(entry.Timestamp, true); ts != "" {
							ui.Text(c, ts).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.38)).SingleLine()
						}
					})
				})

				// Show preview second line for structured types whose title is a category label (RPC / DEV / COMPACT)
				if !expanded && entry.Preview != "" && (entry.Kind == "developer" || entry.Kind == "rpc" || entry.Kind == "compaction") {
					ui.Text(c, entry.Preview).Font(mono).FontSize(10).TextColor(p.Text.Alpha(0.48)).
						Padding(0, 0, 0, 66).SingleLine().Ellipsis("…").FillWidth()
				}
			})
		})
		hdr.OnClick(func() {
			if st.expandedEntries[entry.ID] {
				delete(st.expandedEntries, entry.ID)
			} else {
				st.expandedEntries[entry.ID] = true
				if entry.Truncated {
					if _, hasFull := st.loadedTurns[turnIndex]; !hasFull {
						sessID := blk.OwnerSessionID
						if sessID == "" {
							sessID = blk.SessionID
						}
						a.fetchCodexWireTraceTurn(sessID, turnIndex)
					}
				}
			}
			c.Services().Invalidate()
		})

		if expanded {
			ui.Column(c.Key("wire-card-body-"+blk.ID+"-"+entry.ID)).FillWidth().Padding(4, 2, 8, 22).Gap(8).Children(func() {
				if entry.Kind == "compaction" && len(entry.CompactionSummary) > 0 {
					codeBg := p.Canvas
					if dark {
						codeBg = p.Pane
					}
					trackW := max(float32(180), paneW-94)
					if paneW <= 0 {
						trackW = 360
					}
					ui.Column(c.Key("wire-cmp-breakdown-"+blk.ID+"-"+entry.ID)).FillWidth().
						Padding(9, 11).Radius(8).Gap(6).Background(codeBg).Border(0.5, hairline).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, tx.WireInspectorCompactionBreakdownTitle()).FontSize(10.5).FontWeight(600).TextColor(p.Text).
								SingleLine().Grow(1).MinWidth(0)
							recentlyCopied := st.copiedKey == entry.ID && time.Since(st.copiedAt) < 1500*time.Millisecond
							cpLabel := tx.WireInspectorCopyRaw()
							cpTone := p.Text.Alpha(0.55)
							if recentlyCopied {
								cpLabel = tx.WireInspectorCopied()
								cpTone = p.Success
							}
							cpBtn := ui.ButtonBase(c.Key("wire-copy-cmp-"+blk.ID+"-"+entry.ID)).
								Height(20).Padding(0, 6).Radius(4).Center().Shrink(0).Label(cpLabel)
							if cpBtn.Pressed() {
								cpBtn.Background(p.Pressed)
								cpTone = p.Text
							} else if cpBtn.Hovered() {
								cpBtn.Background(p.Hover)
								cpTone = p.Text
							}
							cpBtn.Children(func() {
								ui.Text(c, cpLabel).FontSize(10).FontWeight(500).TextColor(cpTone).SingleLine()
							})
							rawText := entry.Content
							eid := entry.ID
							cpBtn.OnClick(func() {
								c.Services().WriteClipboard(rawText)
								st.copiedKey = eid
								st.copiedAt = time.Now()
								c.Services().Invalidate()
							})
						})
						for bi, bk := range entry.CompactionSummary {
							barTone := p.Accent
							if bk.SharePct >= 60 {
								barTone = p.Danger
							} else if bk.SharePct >= 20 {
								barTone = p.Warning
							}
							ui.Column(c.Key(fmt.Sprintf("wire-cmp-bk-%s-%s-%d", blk.ID, entry.ID, bi))).FillWidth().Gap(3).Children(func() {
								ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
									ui.Text(c, bk.Label).Font(mono).FontSize(10.5).TextColor(p.Text).
										SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
									ui.Text(c, fmt.Sprintf("%dx", bk.Count)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.48)).
										SingleLine().Width(24).TextAlign(ui.End)
									ui.Text(c, formatWireBytesCompact(bk.Bytes)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Text.Alpha(0.55)).
										SingleLine().Width(46).TextAlign(ui.End)
									if bk.EstTokens > 0 {
										ui.Text(c, "~"+formatWireTokensCompact(bk.EstTokens)).Font(mono).FontSize(10).FontFeatures("tnum").TextColor(p.Warning).
											SingleLine().Width(44).TextAlign(ui.End)
									}
									ui.Text(c, fmt.Sprintf("%.1f%%", bk.SharePct)).Font(mono).FontSize(10).FontFeatures("tnum").FontWeight(600).TextColor(p.Text).
										SingleLine().Width(38).TextAlign(ui.End)
								})
								ui.Box(c).FillWidth().Height(2.5).Radius(1.25).Background(p.Text.Alpha(0.06)).Children(func() {
									fillPct := bk.SharePct / 100.0
									if fillPct < 0.02 {
										fillPct = 0.02
									}
									if fillPct > 1.0 {
										fillPct = 1.0
									}
									ui.Box(c).Size(trackW*float32(fillPct), 2.5).Radius(1.25).Background(barTone.Alpha(0.75))
								})
							})
						}
					})
					return
				}
				a.renderWireRawSection(c, dark, p, hairline, tx, blk, st, entry.ID, "", entry, mono)
			})
		}
	})
}

func (a *app) renderWireRawSection(
	c *ui.Context, dark bool, p uiPalette, hairline ui.Color, tx locales.Messages, blk *UIBlock,
	st *wireInspectorUIState, sectionKey, heading string, entry agentsvc.CodexWireTraceEntry, mono string,
) {
	codeBg := p.Canvas
	if dark {
		codeBg = p.Pane
	}
	ui.Column(c.Key("wire-sec-"+blk.ID+"-"+sectionKey)).FillWidth().Radius(8).
		Background(codeBg).Border(0.5, hairline).Children(func() {
		// Code container header
		ui.Row(c).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			if heading != "" {
				ui.Text(c, heading).FontSize(10.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
			}
			var metaParts []string
			if entry.Model != "" {
				metaParts = append(metaParts, formatWireModelShort(entry.Model))
			}
			if entry.Effort != "" {
				metaParts = append(metaParts, entry.Effort)
			}
			if entry.Line > 0 {
				metaParts = append(metaParts, fmt.Sprintf("L%d", entry.Line))
			}
			if entry.RawBytes > 0 {
				metaParts = append(metaParts, formatWireBytesCompact(entry.RawBytes))
			}
			if entry.InputTokens > 0 || entry.OutputTokens > 0 {
				metaParts = append(metaParts, fmt.Sprintf("in %s · cached %s · out %s",
					formatWireTokensCompact(entry.InputTokens),
					formatWireTokensCompact(entry.CachedInputTokens),
					formatWireTokensCompact(entry.OutputTokens)))
			}
			ui.Text(c, strings.Join(metaParts, " · ")).Font(mono).FontSize(10).TextColor(p.Text.Alpha(0.45)).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

			recentlyCopied := st.copiedKey == sectionKey && time.Since(st.copiedAt) < 1500*time.Millisecond
			cpLabel := tx.WireInspectorCopyRaw()
			cpTone := p.Text.Alpha(0.55)
			if recentlyCopied {
				cpLabel = tx.WireInspectorCopied()
				cpTone = p.Success
			}
			cpBtn := ui.ButtonBase(c.Key("wire-copy-"+blk.ID+"-"+sectionKey)).
				Height(20).Padding(0, 6).Radius(4).Center().Shrink(0).Label(cpLabel)
			if cpBtn.Pressed() {
				cpBtn.Background(p.Pressed)
				cpTone = p.Text
			} else if cpBtn.Hovered() {
				cpBtn.Background(p.Hover)
				cpTone = p.Text
			}
			cpBtn.Children(func() {
				ui.Text(c, cpLabel).FontSize(10).FontWeight(500).TextColor(cpTone).SingleLine()
			})
			rawText := entry.Content
			sKey := sectionKey
			cpBtn.OnClick(func() {
				c.Services().WriteClipboard(rawText)
				st.copiedKey = sKey
				st.copiedAt = time.Now()
				c.Services().Invalidate()
			})
		})

		if entry.Truncated {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
			ui.Box(c).FillWidth().Padding(4, 10).Children(func() {
				ui.Text(c, tx.WireInspectorTruncatedFmt(fmt.Sprintf("%d", len(entry.Content)), fmt.Sprintf("%d", entry.RawBytes))).
					FontSize(10).TextColor(p.Warning).SingleLine()
			})
		}

		if entry.Content != "" {
			ui.Box(c).FillWidth().Height(0.5).Background(hairline)
			ui.Box(c.Key("wire-raw-box-"+blk.ID+"-"+sectionKey)).FillWidth().Padding(8, 10).Children(func() {
				ui.Text(c, entry.Content).Font(mono).FontSize(10.5).TextColor(p.Text.Alpha(0.92)).FillWidth()
			})
		}
	})
}
