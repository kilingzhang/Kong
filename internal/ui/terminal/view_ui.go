package terminal

import (
	"context"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
				return kit.RemotePathBase(dir)
			}
			if dir := strings.TrimSpace(info.InitialCwd); dir != "" {
				return kit.RemotePathBase(dir)
			}
			if base := kit.RemotePathBase(cwd); base != "" {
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
		return kit.RemotePathBase(cwd)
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
func (ctrl *Controller) RenderBlock(p kit.Palette, meta func() BlockMeta) {
	live.View(func() {
		id := live.Read(func() string { return meta().BlockID })
		v := live.Read(func() *BlockView { return ctrl.EnsureView(id) })
		ctrl.noteShown(v, 1)
		ui.OnCleanup(func() { ctrl.noteShown(v, -1) })
		live.Sync(func() {
			if v.Term == nil && !v.Attaching && v.ErrMsg == "" {
				ctrl.AttachClient(meta(), v)
			}
			if ctrl.host.IsBlockFocusedAndActive(id) {
				v.UnreadBell = false
			}
		})

		tx := ctrl.host.Tx()
		root := ui.Column().Key("term-root-"+id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
		kit.DimPane(root, 0.68)
		root.Children(func() {
			ui.Box().Key("term-area-"+id).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
				live.View(func() {
					switch {
					case live.Read(func() *PaneTerminal { return v.Term }) != nil:
						ctrl.renderSurface(p, v).OnClick(v.RequestKeyboardFocus)
						c := ui.Current()
						live.Sync(func() { v.step(c.Now()) })
						live.Show(func() bool { return v.Staging.FindOpen }, func() { ctrl.renderFindOverlay(p, tx, id, v) })
					case live.Read(func() bool { return v.ErrMsg != "" }):
						ui.Column().Key("term-err-"+id).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(10)).Selectable().Children(func() {
							kit.TerminalIcon.StandardView(p.Muted)
							ui.Text(tx.TerminalErrorTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
							ui.Text(live.Of(func() string { return pathfmt.ShortenHomeInText(v.ErrMsg) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.TextAlign(s.Center))
							kit.SettingsButton("term-retry-"+id, p, tx.TerminalRestartButton()).OnClick(func() {
								v.ErrMsg = ""
								ctrl.ReattachView(id, v)
							})
						})
					default:
						ui.Column().Key("term-loading-"+id).Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
							kit.TerminalIcon.StandardView(p.Muted)
							ui.Text(tx.TerminalConnecting()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
						})
					}
				})
			})

			live.Show(v.exited, func() { ctrl.renderExitedStrip(p, tx, id, live.Read(func() int { return v.Info.ExitCode })) })
			live.Show(func() bool {
				return kit.PlatformDesktop && (!ctrl.host.DesktopPlatform() || kit.UsesTouchControls()) && v.Term != nil
			}, func() { ctrl.renderSimulatedMobileTouchBar(p, v) })
		})
	})
}

func (v *BlockView) exited() bool { return v.HasInfo && v.Info.Exited }

// step does what waits for the terminal to be on the screen: it takes the
// keyboard, and the command staged for it once its shell is ready.
func (v *BlockView) step(now time.Time) {
	st := &v.Staging
	if !st.SurfaceSized {
		st.SurfaceSized, st.surfaceSizedAt = true, now
	}
	if v.PendingFocus {
		v.RequestKeyboardFocus()
	}
	if st.PendingInput == "" || v.exited() {
		return
	}
	waited := now.Sub(st.surfaceSizedAt)
	if waited < 25*time.Millisecond || !readyForStagedInput(v.Term, v.Info.Shell, st.pendingStale, waited) {
		live.Again(30 * time.Millisecond)
		return
	}
	cmd, submit := st.PendingInput, st.PendingSubmit
	st.PendingInput, st.PendingSubmit, st.pendingStale = "", false, ""
	v.Term.Paste(cmd)
	if submit {
		v.Term.Send([]byte("\r"))
	}
	v.view.Focus()
}

func (ctrl *Controller) renderFindOverlay(p kit.Palette, tx locales.Messages, blockID string, v *BlockView) {
	status := live.Of(func() SearchStatus {
		if v.Term == nil {
			return SearchStatus{}
		}
		return v.Term.SearchStatus()
	})
	next := func() {
		if v.Term != nil {
			v.Term.SearchNext()
		}
	}
	previous := func() {
		if v.Term != nil {
			v.Term.SearchPrevious()
		}
	}

	ui.Row().Key("term-find-bar-"+blockID).Style(s.Position(s.Absolute), s.Top(10), s.Right(12), s.Height(34), s.Padding(0, 8, 0, 10), s.Gap(6), s.Align(s.Center),
		s.Radius(9), s.Background(p.SurfaceRaised), s.BorderWidth(1), s.BorderColor(p.BorderStrong)).Children(func() {
		kit.SearchIcon.StandardView(p.Muted).Style(s.NoShrink(true))
		in := ui.TextInputBase(live.Field(func() *string { return &v.Staging.FindQuery })).
			Placeholder(tx.TerminalFindPlaceholder()).
			OnChange(func() {
				if v.Term != nil {
					v.Term.Search(v.Staging.FindQuery)
				}
			}).
			OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEscape:
					ctrl.CloseFind(blockID)
				case k.Key == ui.KeyEnter && k.Mods&ui.Shift != 0:
					previous()
				case k.Key == ui.KeyEnter:
					next()
				default:
					return false
				}
				return true
			}).
			Key("term-find-input-"+blockID).Label(tx.TerminalFindPlaceholder()).
			Style(s.Width(170), s.FontSize(kit.FontBody), s.TextColor(p.Text), s.PlaceholderColor(p.Muted))
		live.Sync(func() {
			if v.Staging.findPendingFocus {
				v.Staging.findPendingFocus = false
				in.Focus()
			}
		})

		count := live.Of(func() string {
			switch st := status(); {
			case strings.TrimSpace(v.Staging.FindQuery) == "":
				return ""
			case st.Total > 0:
				return tx.TerminalFindMatches(strconv.Itoa(st.Selected), strconv.Itoa(st.Total))
			case !st.Searching:
				return tx.TerminalFindNoMatches()
			}
			return ""
		})
		ui.Show(func() bool { return count() != "" }, func() {
			ui.Text(count).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
		})

		button := func(key string, glyph kit.IconRef, tip string, off func() bool, fn func()) {
			btn := ui.ButtonBase().Key(key).Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)), s.Disabled(s.Background(s.Transparent))).
				KeepFocus().Label(tip).Tooltip(tip).Disabled(off).OnClick(fn)
			over, down := kit.Over(btn), kit.Down(btn)
			btn.Children(func() {
				glyph.StandardView(func() s.Color {
					switch {
					case off():
						return p.Tertiary
					case over() || down():
						return p.Text
					}
					return p.Muted
				})
			})
		}
		noMatches := func() bool { return status().Total == 0 }
		button("term-find-prev-"+blockID, upChevronIcon(), tx.ShortcutActionClientFindPrevious(), noMatches, previous)
		button("term-find-next-"+blockID, downChevronIcon(), tx.ShortcutActionClientFindNext(), noMatches, next)
		button("term-find-close-"+blockID, kit.CloseIcon, tx.TerminalFindClose(), live.Just(false), func() { ctrl.CloseFind(blockID) })
	})
}

func upChevronIcon() kit.IconRef { return kit.IconRef{Symbol: "chevron.up"} }

func downChevronIcon() kit.IconRef { return kit.IconRef{Symbol: "chevron.down"} }

func (ctrl *Controller) renderExitedStrip(p kit.Palette, tx locales.Messages, blockID string, exitCode int) {
	statusText := tx.TerminalExitedClean()
	if exitCode != 0 {
		statusText = tx.TerminalExitedWithCode(strconv.Itoa(exitCode))
	}

	bar := ui.Row().Key("term-exited-"+blockID).
		Style(s.Width(s.Fill), s.MinHeight(36), s.NoShrink(true), s.Padding(4, 12), s.Gap(8), s.Align(s.Center), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border))

	bar.Children(func() {
		kit.RenderStatusDot(7, p.Muted)
		ui.Text(statusText).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		kit.SettingsButton("term-restart-"+blockID, p, tx.TerminalRestartButton()).
			OnClick(func() { ctrl.RestartBlock(blockID) })
		live.Show(func() bool { return ctrl.host.CanCloseAnyBlock() }, func() {
			kit.SettingsButton("term-exit-close-"+blockID, p, tx.LayoutClosePane()).
				OnClick(func() {
					ctrl.host.CloseBlock(blockID)
					ctrl.host.RecordWorkspaceNav()
				})
		})
	})
}

// BindAgentSession persists the link between a backend terminal session and an
// owning agent session.
func (ctrl *Controller) BindAgentSession(terminalID, agentSessionID string, remote bool) {
	if ctrl == nil || ctrl.host == nil || terminalID == "" {
		return
	}
	termSID, rawTermID := kit.SplitServerEntityID(terminalID)
	if remote || termSID != kit.LocalServerID {
		if !ctrl.host.HasControlBackendFor(termSID) {
			return
		}
		params := kongproto.BindSessionParams{TerminalID: rawTermID}
		params.AgentSessionID, params.AgentSessionHost = ctrl.chatOfTerminal(termSID, agentSessionID)
		go func() {
			_ = ctrl.host.CallServerNode(context.Background(), termSID, "terminal.bind_session", params, nil)
		}()
	}
}

// chatOfTerminal names a chat for the server that has its terminal: by its raw
// ID, with the device that keeps it when that is another one.
func (ctrl *Controller) chatOfTerminal(serverID, sessionID string) (rawID, device string) {
	sid, rawID := kit.SplitServerEntityID(sessionID)
	if rawID != "" && kit.NormalizeServerID(sid) != kit.NormalizeServerID(serverID) {
		device = ctrl.host.DeviceForServer(sid)
	}
	return rawID, device
}
