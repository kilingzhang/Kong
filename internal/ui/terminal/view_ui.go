package terminal

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// BlockTitle resolves the best display title for one terminal block.
func (ctrl *Controller) BlockTitle(tx locales.Messages, meta BlockMeta) string {
	if meta.BlockID == "" {
		return tx.TerminalPaneTitle()
	}
	var term *PaneTerminal
	var info kongproto.SessionInfo
	var hasInfo bool
	ctrl.mu.Lock()
	if v := ctrl.views[meta.BlockID]; v != nil {
		term, info, hasInfo = v.Term, v.Info, v.HasInfo
	}
	sessionInfo, hasSessionInfo := ctrl.sessions[meta.TerminalID]
	ctrl.mu.Unlock()

	if term != nil {
		if title := strings.TrimSpace(term.Title()); title != "" {
			return title
		}
	}
	if hasInfo {
		if title := strings.TrimSpace(info.Title); title != "" {
			return title
		}
		if cwd := FormatShortCwd(ctrl.LiveCwd(meta.BlockID, meta.Cwd)); cwd != "" {
			if dir := strings.TrimSpace(info.Cwd); dir != "" {
				return filepath.Base(dir)
			}
			if dir := strings.TrimSpace(info.InitialCwd); dir != "" {
				return filepath.Base(dir)
			}
			if base := filepath.Base(cwd); base != "" {
				return base
			}
		}
	}
	if meta.TerminalID != "" && hasSessionInfo {
		if title := strings.TrimSpace(sessionInfo.Title); title != "" {
			return title
		}
	}
	if cwd := strings.TrimSpace(meta.Cwd); cwd != "" {
		return filepath.Base(cwd)
	}
	return tx.TerminalPaneTitle()
}

// OpenFind shows and focuses the in-terminal search overlay for blockID.
func (ctrl *Controller) OpenFind(blockID string) bool {
	if ctrl == nil || ctrl.host == nil {
		return false
	}
	if _, parked, ok := ctrl.host.FindTerminalBlock(blockID); !ok || parked {
		return false
	}
	v := ctrl.EnsureView(blockID)
	v.Staging.FindOpen = true
	v.Staging.findPendingFocus = true
	if v.Term != nil && v.Staging.FindQuery != "" {
		v.Term.Search(v.Staging.FindQuery)
	}
	ctrl.host.InvalidateAllWindows()
	return true
}

// CloseFind hides the search overlay on blockID and returns focus to the PTY.
func (ctrl *Controller) CloseFind(blockID string) {
	v := ctrl.View(blockID)
	if v == nil {
		return
	}
	v.Staging.FindOpen = false
	v.Staging.findPendingFocus = false
	if v.Term != nil {
		v.Term.EndSearch()
	}
	v.Staging.FindStatus = SearchStatus{}
	v.PendingFocus = true
	ctrl.host.InvalidateAllWindows()
}

// HandleFindShortcut routes open/next/prev find commands for a terminal block.
func (ctrl *Controller) HandleFindShortcut(blockID, op string) bool {
	switch op {
	case "open":
		return ctrl.OpenFind(blockID)
	case "next":
		if v := ctrl.View(blockID); v != nil && v.Term != nil && v.Staging.FindOpen {
			v.Term.SearchNext()
			return true
		}
	case "prev":
		if v := ctrl.View(blockID); v != nil && v.Term != nil && v.Staging.FindOpen {
			v.Term.SearchPrevious()
			return true
		}
	}
	return false
}

// RenderBlock renders the terminal viewport, staged input handshake, find
// overlay, exited action strip, and mobile touch bar.
func (ctrl *Controller) RenderBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, meta BlockMeta, fadeContent bool) {
	tx := ctrl.host.Tx(c)
	v := ctrl.EnsureView(meta.BlockID)
	ctrl.mu.Lock()
	termInfo, termHasInfo := v.Info, v.HasInfo
	ctrl.mu.Unlock()
	if v.Term == nil && !v.Attaching && v.ErrMsg == "" {
		ctrl.AttachClient(meta, v)
	}

	if ctrl.host.IsBlockFocusedAndActive(meta.BlockID) {
		v.UnreadBell = false
	}

	root := ui.Column(c.Key("term-root-" + meta.BlockID)).Grow(1).MinHeight(0).MinWidth(0)
	if fadeContent {
		root.Opacity(0.68)
	}

	root.Children(func() {
		area := ui.Box(c.Key("term-area-" + meta.BlockID)).Grow(1).MinHeight(0).FillWidth().Clip()
		if ctrl.ResolvedShellDark(t.Dark) != t.Dark {
			lightTh, darkTh := ctrl.ResolvedThemes()
			if ctrl.ResolvedShellDark(t.Dark) {
				area.Background(darkTh.Background)
			} else {
				area.Background(lightTh.Background)
			}
		}
		if ctrl.host.InterfacePrefs().FocusMouse && area.Hovered() && !v.hoverFocused {
			v.hoverFocused = true
			v.UnreadBell = false
			v.PendingFocus = true
			ctrl.host.FocusBlockOnHover(meta.BlockID)
		} else if !area.Hovered() {
			v.hoverFocused = false
		}

		area.Children(func() {
			switch {
			case v.Term != nil:
				termEl := ctrl.renderSurface(c.Key("term-view-"+meta.BlockID), p, v)
				wallNow := time.Now()
				if !v.Staging.SurfaceSized {
					v.Staging.SurfaceSized = true
					v.Staging.surfaceSizedAt = wallNow
				}
				if v.PendingFocus {
					v.PendingFocus = false
					v.viewHandle.Focus(c)
				}
				if v.Staging.PendingInput != "" && !(termHasInfo && termInfo.Exited) {
					waited := wallNow.Sub(v.Staging.surfaceSizedAt)
					if waited >= 25*time.Millisecond && readyForStagedInput(v.Term, termInfo.Shell, v.Staging.pendingStale, waited) {
						staged := v.Staging.PendingInput
						submit := v.Staging.PendingSubmit
						v.Staging.PendingInput = ""
						v.Staging.PendingSubmit = false
						v.Staging.pendingStale = ""
						v.Term.Paste(staged)
						if submit {
							v.Term.Send([]byte("\r"))
						}
						v.viewHandle.Focus(c)
					} else {
						c.After(30 * time.Millisecond)
					}
				}
				if termEl.Pressed() {
					v.UnreadBell = false
					v.viewHandle.Focus(c)
				}
				if v.Staging.FindOpen {
					ctrl.renderFindOverlay(c, p, m, tx, meta.BlockID, v)
				}
			case v.ErrMsg != "":
				ui.Column(c.Key("term-err-" + meta.BlockID)).Fill().Center().Padding(24).Gap(10).Selectable().Children(func() {
					kit.TerminalIcon.StandardView(c, p.Muted)
					ui.Text(c, tx.TerminalErrorTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
					ui.Text(c, pathfmt.ShortenHomeInText(v.ErrMsg)).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
					kit.SettingsButton(c, "term-retry-"+meta.BlockID, p, tx.TerminalRestartButton()).
						OnClick(func() {
							v.ErrMsg = ""
							ctrl.ReattachView(meta.BlockID, v)
						})
				})
			default:
				ui.Column(c.Key("term-loading-" + meta.BlockID)).Fill().Center().Gap(8).Children(func() {
					kit.TerminalIcon.StandardView(c, p.Muted)
					ui.Text(c, tx.TerminalConnecting()).FontSize(13).TextColor(p.Muted)
				})
			}
		})

		if termHasInfo && termInfo.Exited {
			ctrl.renderExitedStrip(c, p, tx, meta.BlockID, termInfo)
		}
		if kit.PlatformDesktop && (!ctrl.host.DesktopPlatform() || ctrl.host.UseTouchUI(c)) && v.Term != nil {
			ctrl.renderSimulatedMobileTouchBar(c, p, v)
		}
	})
}

func (ctrl *Controller) renderFindOverlay(c *ui.Context, p kit.Palette, _ kit.UIMetrics, tx locales.Messages, blockID string, v *BlockView) {
	status := v.Staging.FindStatus
	if v.Term != nil {
		status = v.Term.SearchStatus()
		v.Staging.FindStatus = status
	}

	bar := ui.Row(c.Key("term-find-bar-"+blockID)).
		Absolute().Top(10).Right(12).
		Height(34).Padding(0, 8, 0, 10).Gap(6).
		AlignItems(ui.Center).Radius(9).
		Background(p.SurfaceRaised).Border(1, p.BorderStrong)

	bar.Children(func() {
		kit.SearchIcon.StandardView(c, p.Muted).Shrink(0)
		in := ui.TextInputBase(c.Key("term-find-input-"+blockID), &v.Staging.FindQuery).
			Bind(&v.Staging.findHandle).
			Width(170).FontSize(12.5).
			TextColor(p.Text).PlaceholderColor(p.Muted).
			Placeholder(tx.TerminalFindPlaceholder()).
			Label(tx.TerminalFindPlaceholder())
		if v.Staging.findPendingFocus {
			v.Staging.findPendingFocus = false
			v.Staging.findHandle.Focus(c)
		}
		in.OnChange(func() {
			if v.Term != nil {
				v.Term.Search(v.Staging.FindQuery)
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				ctrl.CloseFind(blockID)
				return true
			case ui.KeyEnter:
				if v.Term != nil {
					if k.Mods&ui.Shift != 0 {
						v.Term.SearchPrevious()
					} else {
						v.Term.SearchNext()
					}
					return true
				}
			}
			return false
		})

		countText := ""
		if strings.TrimSpace(v.Staging.FindQuery) != "" {
			if status.Total > 0 {
				countText = tx.TerminalFindMatches(strconv.Itoa(status.Selected), strconv.Itoa(status.Total))
			} else if !status.Searching {
				countText = tx.TerminalFindNoMatches()
			}
		}
		if countText != "" {
			ui.Text(c, countText).FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
		}

		navBtn := func(key string, glyph kit.IconRef, tip string, disabled bool, fn func()) {
			btn := ui.ButtonBase(c.Key(key)).Size(22, 22).Radius(5).Center().KeepFocus().Label(tip).Tooltip(tip).Disabled(disabled)
			if !disabled {
				if btn.Pressed() {
					btn.Background(p.Pressed)
				} else if btn.Hovered() {
					btn.Background(p.Hover)
				}
			}
			tone := p.Muted
			if disabled {
				tone = p.Tertiary
			} else if btn.Hovered() || btn.Pressed() {
				tone = p.Text
			}
			btn.Children(func() { glyph.StandardView(c, tone) })
			btn.OnClick(fn)
		}

		noMatches := status.Total == 0
		navBtn("term-find-prev-"+blockID, upChevronIcon(), tx.ShortcutActionClientFindPrevious(), noMatches, func() {
			if v.Term != nil {
				v.Term.SearchPrevious()
			}
		})
		navBtn("term-find-next-"+blockID, downChevronIcon(), tx.ShortcutActionClientFindNext(), noMatches, func() {
			if v.Term != nil {
				v.Term.SearchNext()
			}
		})
		navBtn("term-find-close-"+blockID, kit.CloseIcon, tx.TerminalFindClose(), false, func() {
			ctrl.CloseFind(blockID)
		})
	})
}

func upChevronIcon() kit.IconRef { return kit.IconRef{Symbol: "chevron.up"} }

func downChevronIcon() kit.IconRef { return kit.IconRef{Symbol: "chevron.down"} }

func (ctrl *Controller) renderExitedStrip(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, info kongproto.SessionInfo) {
	statusText := tx.TerminalExitedClean()
	if info.ExitCode != 0 {
		statusText = tx.TerminalExitedWithCode(strconv.Itoa(info.ExitCode))
	}

	bar := ui.Row(c.Key("term-exited-"+blockID)).
		FillWidth().MinHeight(36).Shrink(0).
		Padding(4, 12).Gap(8).AlignItems(ui.Center).
		Background(p.SurfaceSubtle).Border(0.5, p.Border)

	bar.Children(func() {
		ui.Box(c).Size(7, 7).Radius(3.5).Background(p.Muted).Shrink(0)
		ui.Text(c, statusText).FontSize(12).TextColor(p.Muted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		kit.SettingsButton(c, "term-restart-"+blockID, p, tx.TerminalRestartButton()).
			OnClick(func() { ctrl.RestartBlock(blockID) })
		if ctrl.host.CanCloseAnyBlock() {
			kit.SettingsButton(c, "term-exit-close-"+blockID, p, tx.LayoutClosePane()).
				OnClick(func() {
					ctrl.host.CloseBlock(blockID)
					ctrl.host.RecordWorkspaceNav()
				})
		}
	})
}

// BindAgentSession persists the link between a backend terminal session and an
// owning agent session.
func (ctrl *Controller) BindAgentSession(terminalID, agentSessionID string, remote bool) {
	if ctrl == nil || ctrl.host == nil || terminalID == "" {
		return
	}
	termSID, rawTermID := kit.SplitServerEntityID(terminalID)
	sessSID, rawSessID := kit.SplitServerEntityID(agentSessionID)
	sid := termSID
	if sid == kit.LocalServerID && sessSID != kit.LocalServerID {
		sid = sessSID
	}
	if remote || sid != kit.LocalServerID {
		if !ctrl.host.HasControlBackendFor(sid) {
			return
		}
		go func(nodeID, tid, asid string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, _ = ctrl.host.CallServerNode(ctx, nodeID, "terminal.bind_session", kongproto.BindSessionParams{
				TerminalID:     tid,
				AgentSessionID: asid,
			}, nil)
		}(sid, rawTermID, rawSessID)
	}
}
