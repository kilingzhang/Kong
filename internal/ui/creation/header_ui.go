package creation

import (
	"math"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var creationMoreChevDn = kit.IconRef{
	Symbol: "chevron.down",
	Weight: sfsymbols.Medium,
	SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="M3.8 6L8 10.2 12.2 6"/>` +
			`</svg>`,
	)),
}

func shortCreationBuildID(id string) string {
	trimmed := strings.TrimSpace(id)
	if strings.HasPrefix(trimmed, "sd-") && len(trimmed) > 16 {
		if idx := strings.LastIndexByte(trimmed, '-'); idx > 3 && idx+1 < len(trimmed) {
			return "sd-" + trimmed[idx+1:]
		}
	}
	return trimmed
}

func creationSlotLabel(tx locales.Messages, st kongproto.StatusSnapshot) string {
	if st.ActiveSlot == "" || st.ActiveSlot == kongproto.SlotFactory {
		return tx.CreationSlotFactory()
	}
	if name := strings.TrimSpace(st.ActiveVersionName); name != "" {
		return name
	}
	build := shortCreationBuildID(st.CoreBuildID)
	if build == "" {
		build = st.ActiveSlot
	}
	return tx.CreationSlotCustom(build)
}

func creationWorkingBaseText(tx locales.Messages, st kongproto.StatusSnapshot) string {
	baseName := strings.TrimSpace(st.WorkingVersionName)
	if baseName == "" {
		baseName = tx.CreationSlotFactory()
	}
	if st.WorktreeDirty {
		return tx.CreationWorkingBaseModified(baseName)
	}
	return tx.CreationWorkingBaseLabel(baseName)
}

func creationSetupPromptAndAction(tx locales.Messages, st kongproto.StatusSnapshot) (prompt, action string, sourceOnly bool) {
	needSource := !st.RepoReady || st.SourceUpdateNeeded
	switch {
	case !st.ToolchainReady && needSource:
		return tx.CreationSetupAllNeeded(), tx.CreationSetupAllBtn(), false
	case st.ToolchainReady && needSource:
		if !st.RepoReady {
			return tx.CreationSourceNeeded(), tx.CreationDownloadSourceBtn(), true
		}
		return tx.CreationSourceUpgradeNeeded(), tx.CreationDownloadSourceBtn(), true
	case !st.ToolchainReady:
		return tx.CreationToolchainMissing(), tx.CreationToolchainSetupAction(), false
	default:
		return "", "", false
	}
}

func (u *Controller) activeError(st kongproto.StatusSnapshot) string {
	for _, msg := range []string{
		u.ApplyErr,
		u.LastErr,
		st.BuildError,
		st.SourceError,
		st.ToolchainError,
	} {
		if trimmed := strings.TrimSpace(msg); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// capsule is the look of a small button of the header at rest, and the color of
// its ground there.
func capsule(p kit.Palette) (look s.Attr, ground s.Color) {
	ground, crest := kit.Theme().Text.Alpha(0.055), float32(0.55)
	if kit.IsDark() {
		ground, crest = kit.Theme().Text.Alpha(0.08), 0.14
	}
	return s.Of(s.Background(ground), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.75)),
		s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, crest), Inset: true})), ground
}

type creationHeaderBtnOpts struct {
	p     kit.Palette
	surf  kit.AgentSurfaceSpec
	key   string
	label func() string
	// accentTint gives it the accent color while it holds (nil: never).
	accentTint func() bool
	disabled   func() bool // nil: never
	onClick    func()
}

func creationHeaderActionButton(o creationHeaderBtnOpts) {
	never := live.Just(false)
	tinted, disabled := o.accentTint, o.disabled
	if tinted == nil {
		tinted = never
	}
	if disabled == nil {
		disabled = never
	}
	p, label := o.p, live.Of(o.label)
	live.From(tinted, func(tinted bool) {
		btn := ui.ButtonBase().Key(o.key).
			Style(s.Height(22), s.Padding(0, 9), s.Radius(11), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
			Label(label).Disabled(live.Of(disabled)).OnClick(o.onClick)
		textCol := p.Text
		if tinted {
			textCol = p.AccentOnContainer
			kit.StylePillControl(btn, p.Accent)
			btn.Style(s.BorderWidth(0.5), s.BorderColor(p.Accent.Alpha(0.28)))
		} else {
			look, ground := capsule(p)
			btn.Style(look, kit.Hovered(s.Background(o.surf.RowHover)), s.Pressed(s.Background(p.Pressed)),
				s.Disabled(s.Background(ground), s.Opacity(0.225), s.Shadow(s.BoxShadow{})))
			kit.PillPress(btn, 0.95)
		}
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(textCol), s.SingleLine(true))
		})
	})
}

func creationHeaderApplyButton(key string, p kit.Palette, label func() string, disabled func() bool, onClick func()) {
	label = live.Of(label)
	btn := ui.ButtonBase().Key(key).
		Style(s.Height(22), s.Padding(0, 10), s.Radius(11), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Background(p.Accent), kit.Hovered(s.Background(p.Accent.Mix(s.Hex("#ffffff"), 0.10))), s.Pressed(s.Background(p.Accent.Mix(s.Hex("#000000"), 0.14))),
			s.Disabled(s.Background(p.Accent.Alpha(0.45)), s.Shadow(s.BoxShadow{})),
			s.BorderWidth(0.5), s.BorderColor(p.Accent.Mix(s.Hex("#ffffff"), 0.18)),
			s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.28), Inset: true})).
		Label(label).Disabled(live.Of(disabled)).OnClick(onClick)
	kit.PillPress(btn, 0.95)
	textCol := p.AccentOnSolid
	if textCol == (s.Color{}) {
		textCol = s.Hex("#ffffff")
	}
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(textCol), s.SingleLine(true))
	})
}

// burstLasts is how long the wave of a build that was just started goes on.
const burstLasts = 360 * time.Millisecond

// showBurst has the wave of a build that was just started go out from row, at x
// of its width.
func (u *Controller) showBurst(row ui.Element, x float32, p kit.Palette) {
	ui.Watch(live.Of(func() time.Time { return u.RitualBurstAt }), func(_, _ time.Time) { row.Repaint() })
	dark, scale := kit.IsDark(), max(1, u.host.HD2DEnergyScale()*0.95)
	row.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if since := pt.Now().Sub(u.RitualBurstAt); since >= 0 && since < burstLasts {
			kit.DrawHD2DShockwaveBurst(pt, r.X+r.W*x, r.Y+r.H*0.5, float32(since)/float32(burstLasts), scale, dark, p)
			pt.RepaintNext()
		}
	})
}

// startsBurst has the wave go out, as a build is started.
func (u *Controller) startsBurst() {
	if !u.host.PillMotionDisabled() {
		u.RitualBurstAt = ui.Current().Now()
	}
}

// ComputeHeaderLayout computes which Creation controls fit in leafW.
func ComputeHeaderLayout(leafW float32, showHeaderActions, isSingleInLayer, pendingReady bool) kit.CreationHeader {
	if leafW <= 0 {
		return kit.CreationHeader{
			ShowStatusPill:      true,
			ShowStatusText:      true,
			ShowInlineActions:   true,
			ShowInlineSecondary: true,
			ShowInlineTimeline:  true,
		}
	}
	budget := leafW - 22
	if showHeaderActions {
		if isSingleInLayer {
			budget -= 114
		} else {
			budget -= 204
		}
	}
	showInlineActions := budget >= 330
	showInlineSecondary := showInlineActions && (!pendingReady || budget >= 430)
	return kit.CreationHeader{
		ShowStatusPill:      leafW >= 120,
		ShowStatusText:      budget >= 240,
		ShowInlineActions:   showInlineActions,
		ShowInlineSecondary: showInlineSecondary,
		ShowInlineTimeline:  budget >= 460,
	}
}

func (u *Controller) RenderHeaderActions(t *ui.Theme, p kit.Palette, _ kit.UIMetrics, tx locales.Messages, blockID string, layout kit.CreationHeader) {
	if !layout.ShowInlineActions && !layout.ShowInlineTimeline {
		return
	}
	st := live.Of(func() kongproto.StatusSnapshot { return u.EffectiveStatus() })
	surf := u.host.AgentSurfaces(t, p)
	setupPrompt, setupBtn, sourceOnly := live.Three(func() (string, string, bool) { return creationSetupPromptAndAction(tx, st()) })
	hasSetupCTA := live.Of(func() bool {
		return layout.ShowInlineSecondary && setupPrompt() != "" && !st().SourceInstalling && !st().ToolchainInstalling
	})
	hasBuildCTA := live.Of(func() bool {
		return layout.ShowInlineSecondary && st().ToolchainReady && st().RepoReady && !st().SourceUpdateNeeded
	})
	hasApplyCTA := live.Of(func() bool { return layout.ShowInlineActions && st().PendingReady })
	live.Show(func() bool { return layout.ShowInlineTimeline || hasSetupCTA() || hasBuildCTA() || hasApplyCTA() }, func() {
		actionsRow := ui.Row().Key("creation-hdr-actions-"+blockID).Style(s.NoShrink(true), s.Gap(5), s.Align(s.Center))
		u.showBurst(actionsRow, 0.72, p)
		actionsRow.Children(func() {
			if layout.ShowInlineTimeline {
				creationHeaderActionButton(creationHeaderBtnOpts{
					p: p, surf: surf, key: "creation-hdr-workshop-" + blockID,
					label:   live.Just(tx.CreationOpenWorkshop()),
					onClick: func() { u.OpenWorkshop() },
				})
			}
			live.Show(hasSetupCTA, func() {
				creationHeaderActionButton(creationHeaderBtnOpts{
					p: p, surf: surf, key: "creation-hdr-setup-" + blockID,
					label: setupBtn, accentTint: live.Just(true),
					onClick: func() {
						if sourceOnly() {
							u.SetupSource()
						} else {
							u.SetupToolchain()
						}
					},
				})
			})
			live.Show(hasBuildCTA, func() {
				creationHeaderActionButton(creationHeaderBtnOpts{
					p: p, surf: surf, key: "creation-hdr-build-" + blockID,
					label: live.Just(tx.CreationBuildAction()), accentTint: live.Of(func() bool { return !st().PendingReady }),
					disabled: live.Of(func() bool { return st().BuildRunning || u.Applying }),
					onClick: func() {
						u.startsBurst()
						u.TriggerBuild("", "")
					},
				})
			})
			live.Show(hasApplyCTA, func() {
				applyLabel := live.Of(func() string {
					if st().PendingServerChanged {
						return tx.CreationApplyWithServerRestart()
					}
					return tx.CreationApplyHotSwap()
				})
				creationHeaderApplyButton("creation-hdr-apply-"+blockID, p, applyLabel, func() bool { return st().BuildRunning || u.Applying }, func() {
					u.startsBurst()
					u.applyPendingBuild()
				})
			})
		})
	})
}

func creationBuildStageLabel(tx locales.Messages, stage string) string {
	switch strings.TrimSpace(stage) {
	case "", "gate0_boundary":
		return tx.CreationStageBoundary()
	case "gate1_static":
		return tx.CreationStageStatic()
	case "gate1_tests":
		return tx.CreationStageTests()
	case "gate2_build":
		return tx.CreationStageCoreBuild()
	case "gate2_server":
		return tx.CreationStageServerBuild()
	default:
		return stage
	}
}

// pillState is what the pill in the header tells of.
type pillState uint8

const (
	pillRests pillState = iota
	pillFailed
	pillAdapts
	pillWorks
)

// statusPill is the state and its words, none for the usual ones.
type statusPill struct {
	state pillState
	text  string
}

func (u *Controller) statusPill(tx locales.Messages, st kongproto.StatusSnapshot, failed bool) statusPill {
	switch {
	case failed && strings.TrimSpace(u.ApplyErr) != "":
		return statusPill{pillFailed, tx.CreationHeaderApplyFailed()}
	case failed:
		return statusPill{pillFailed, tx.CreationHeaderFailed()}
	case st.NeedsAdaptationCount > 0:
		return statusPill{pillAdapts, tx.CreationHeaderNeedsAdapt(st.NeedsAdaptationCount)}
	case u.Applying:
		return statusPill{pillWorks, tx.CreationHeaderApplying()}
	case st.SourceInstalling:
		return statusPill{pillWorks, tx.CreationHeaderSourcePct(percent(st.SourceProgress))}
	case st.ToolchainInstalling:
		return statusPill{pillWorks, tx.CreationHeaderToolchainPct(percent(st.ToolchainProgress))}
	case st.BuildRunning && percent(st.BuildProgress) > 0:
		return statusPill{pillWorks, tx.CreationHeaderBuildingPct(percent(st.BuildProgress))}
	case st.BuildRunning:
		return statusPill{pillWorks, tx.CreationHeaderBuilding()}
	}
	return statusPill{}
}

func percent[F ~float32 | ~float64](part F) int {
	return int(math.Round(float64(clamp01(float32(part)) * 100)))
}

// pillTones are the colors of the pill. One that rests has no ground of its own.
type pillTones struct{ dot, text, arrow, ground, edge s.Color }

func (now pillState) tones(p kit.Palette, st kongproto.StatusSnapshot) pillTones {
	switch now {
	case pillFailed:
		return pillTones{p.Danger, p.DangerOnContainer, p.DangerOnContainer, p.Danger, p.Danger.Alpha(0.32)}
	case pillAdapts:
		return pillTones{p.Warning, p.WarningOnContainer, p.WarningOnContainer, p.Warning, p.Warning.Alpha(0.30)}
	case pillWorks:
		return pillTones{p.Accent, p.AccentOnContainer, p.AccentOnContainer, p.Accent, p.Accent.Alpha(0.28)}
	}
	rests := pillTones{dot: p.Muted.Alpha(0.55), text: p.Text, arrow: p.Muted}
	if st.ToolchainReady && st.RepoReady && !st.SourceUpdateNeeded {
		rests.dot = p.Success
	}
	return rests
}

type HeaderStatusPillArgs struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	Tx          locales.Messages
	BlockID     string
	PopoverOpen *bool
	Layout      func() kit.CreationHeader
}

func (u *Controller) RenderHeaderStatusPill(args HeaderStatusPillArgs) {
	c := ui.Current()
	t := args.Theme
	p := args.Palette
	tx := args.Tx
	blockID := args.BlockID
	popOpen := args.PopoverOpen
	hdrLayout := live.Of(args.Layout)
	live.Show(func() bool { return popOpen != nil && hdrLayout().ShowStatusPill }, func() {
		live.Sync(func() {
			u.ensureMaps()
		})
		st := live.Of(func() kongproto.StatusSnapshot { return u.EffectiveStatus() })
		now := live.Of(func() time.Time { return c.Now() })
		surf := u.host.AgentSurfaces(t, p)
		secTone, terTone, _ := u.host.ChatTones(t, p)
		disableMotion := u.host.PillMotionDisabled()
		errText := live.Of(func() string { return u.activeError(st()) })
		srcPct := live.Of(func() int { return percent(st().SourceProgress) })
		tcPct := live.Of(func() int { return percent(st().ToolchainProgress) })
		buildPct := live.Of(func() int { return percent(st().BuildProgress) })

		pill := live.Of(func() statusPill {
			out := u.statusPill(tx, st(), errText() != "")
			if out.text == "" {
				out.text = creationSlotLabel(tx, st())
			}
			return out
		})
		pillText := live.Of(func() string { return pill().text })
		look := live.Of(func() pillTones { return pill().state.tones(p, st()) })

		btn := ui.ButtonBase().Key("creation-hdr-status-"+blockID).
			Style(s.Height(22), s.Padding(0, 8), s.Radius(11), s.Gap(5), s.Margin(0, 0, 0, 3), s.Align(s.Center), s.NoShrink(true)).
			Label(pillText).Tooltip(tx.CreationBannerTitle()).
			AccessSelected(live.Of(func() bool { return *popOpen }))

		over, down := kit.Over(btn), kit.Down(btn)
		plain, _ := capsule(p)
		btn.Style(live.Style(func() s.Attr {
			switch tone := look().ground; {
			case tone.A > 0:
				ground := tone.Alpha(0.12)
				if down() {
					ground = tone.Alpha(0.24)
				} else if over() {
					ground = tone.Alpha(0.18)
				}
				if *popOpen {
					return s.Of(s.Background(ground), s.BorderWidth(1), s.BorderColor(tone.Alpha(0.48)))
				}
				return s.Of(s.Background(ground), s.BorderWidth(0.5), s.BorderColor(look().edge))
			case *popOpen:
				return s.Of(plain, s.Background(surf.RowSelected), s.BorderColor(p.Accent.Alpha(0.35)))
			case down():
				return s.Of(plain, s.Background(p.Pressed))
			case over():
				return s.Of(plain, s.Background(surf.RowHover))
			}
			return plain
		}))
		kit.PillPress(btn, 0.95)

		btn.Children(func() {
			busy := live.Of(func() bool {
				return u.Applying || st().SourceInstalling || st().ToolchainInstalling || st().BuildRunning
			})
			live.View(func() {
				tone, busy := live.Read(func() s.Color { return look().dot }), live.Read(busy)
				kit.RenderPixelStateDot(8, tone, tone.Mix(s.Hex("#ffffff"), 0.30), busy, disableMotion)
			})
			live.Show(func() bool { return hdrLayout().ShowStatusText }, func() {
				ui.Text(pillText).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(func() s.Color { return look().text }), s.MaxWidth(148), s.SingleLine(true), s.Ellipsis("…"))
			})
			creationMoreChevDn.StandardView(live.Of(func() s.Color { return look().arrow })).Style(s.NoShrink(true))
		})

		btn.OnClick(func() { *popOpen = !*popOpen })

		popoverBg := surf.PopoverBg
		popoverBg.A = 255
		setupPrompt, setupBtn, sourceOnly := live.Three(func() (string, string, bool) { return creationSetupPromptAndAction(tx, st()) })

		kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
			Key: "creation-popover-sheet-" + blockID, Open: live.Field(func() *bool { return popOpen }), Title: tx.CreationBannerTitle(),
			SheetBg: popoverBg, BorderCol: surf.PopoverBorder, Place: ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 6, EdgeMargin: 10},
		}, func(panel ui.Element, sheet bool) {
			body := func() {
				u.renderPopoverBody(&creationPopoverRenderCtx{
					t: t, p: p, secondaryTone: secTone, tertiaryTone: terTone, surf: surf, tx: tx,
					blockID: blockID, popoverOpen: popOpen, hdrLayout: hdrLayout,
					st: st, now: now, errText: errText,
					setupPrompt: setupPrompt, setupBtn: setupBtn,
					srcPct: srcPct, tcPct: tcPct, buildPct: buildPct,
					sourceOnly: sourceOnly, disableMotion: disableMotion,
				})
			}
			if sheet {
				ui.ScrollView().Key("creation-popover-sheet-scroll-"+blockID).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).ScrollbarAxes(false, true).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0, 8, 0), s.Gap(9)).Children(body)
				})
				return
			}
			panel.Style(s.Direction(s.Vertical), s.Width(404), s.Padding(12, 14), s.Gap(9), s.Radius(13), s.Background(popoverBg),
				s.BorderWidth(1), s.BorderColor(surf.PopoverBorder), s.Shadow(s.BoxShadow{Y: 10, Blur: 28, Color: s.RGBA(0, 0, 0, 0.26)}))
			body()
		})
	})
}

type creationVersionNameRowOpts struct {
	t            *ui.Theme
	p            kit.Palette
	tertiaryTone s.Color
	surf         kit.AgentSurfaceSpec
	host         Host
	key          string
	draft        *string
	handle       *ui.Element
	focusPending *bool
	placeholder  string
	saveLabel    string
	cancelLabel  string
	onSave       func()
	onCancel     func()
}

func renderCreationVersionNameInputRow(opts creationVersionNameRowOpts) {
	t, p, tertiaryTone, surf, host := opts.t, opts.p, opts.tertiaryTone, opts.surf, opts.host
	key, draft, handle, focusPending := opts.key, opts.draft, opts.handle, opts.focusPending
	placeholder, saveLabel, cancelLabel := opts.placeholder, opts.saveLabel, opts.cancelLabel
	onSave, onCancel := opts.onSave, opts.onCancel
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
		inBox := ui.Row().Key(key+"-box").Style(s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0, 9), s.Radius(8), s.Align(s.Center))
		host.StyleTrayFieldSurface(inBox, t.Dark, p)
		inBox.Children(func() {
			in := ui.TextInputBase(live.Field(func() *string { return draft }))
			in.
				Placeholder(placeholder).Key(key+"-in").
				Ref(handle).
				Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.PlaceholderColor(tertiaryTone)).
				Label(placeholder)
			inBox.Style(live.Style(func() s.Attr {
				if in.Focused() {
					return s.Of(s.BorderWidth(1), s.BorderColor(surf.ComposerFocusEdge))
				}
				return s.Of()
			}))
			if focusPending != nil {
				live.Sync(func() {
					if *focusPending {
						*focusPending = false
						in.Focus()
					}
				})
			}
			in.OnSubmit(onSave)
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape {
					onCancel()
					return true
				}
				return false
			})
		})
		creationHeaderActionButton(creationHeaderBtnOpts{
			p: p, surf: surf, key: key + "-save",
			label: live.Just(saveLabel), accentTint: live.Just(true), disabled: func() bool { return strings.TrimSpace(*draft) == "" },
			onClick: onSave,
		})
		creationHeaderActionButton(creationHeaderBtnOpts{
			p: p, surf: surf, key: key + "-cancel",
			label:   live.Just(cancelLabel),
			onClick: onCancel,
		})
	})
}

func (u *Controller) renderPendingSaveRow(pc *creationPopoverRenderCtx) {
	t, p, tertiaryTone, surf, tx := pc.t, pc.p, pc.tertiaryTone, pc.surf, pc.tx
	ui.Row().Key("creation-pending-name-row").Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
		inBox := ui.Row().Key("creation-pending-name-box").Style(s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0, 9), s.Radius(8), s.Align(s.Center))
		u.host.StyleTrayFieldSurface(inBox, t.Dark, p)
		inBox.Children(func() {
			in := ui.TextInputBase(live.Field(func() *string { return &u.Modals.PendingVersionName }))
			in.
				Placeholder(tx.CreationVersionNamePlaceholder()).Key("creation-pending-name-in").
				Ref(&u.Modals.PendingNameHandle).
				Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.PlaceholderColor(tertiaryTone)).
				Label(tx.CreationVersionNamePlaceholder())
			inBox.Style(live.Style(func() s.Attr {
				if in.Focused() {
					return s.Of(s.BorderWidth(1), s.BorderColor(surf.ComposerFocusEdge))
				}
				return s.Of()
			}))
			in.OnSubmit(func() {
				u.applyPendingBuild()
			})
		})
		creationHeaderActionButton(creationHeaderBtnOpts{
			p: p, surf: surf, key: "creation-save-only-btn",
			label: live.Just(tx.CreationSaveOnlyBtn()),
			onClick: func() {
				u.saveVersion(kongproto.SlotPending, u.Modals.PendingVersionName, false)
			},
		})
	})
}
