package sidebar

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func (s *Controller) RenderBody(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, topPadding float32) {
	tx := s.h.Tx(c)
	tones := kit.AgentChatTones(s.h.Material(), t, p)
	sideTones := kit.AgentSidebarTextTones(t, p)
	activeSessionID := s.h.ActiveSidebarSessionID()

	s.shelves.HoveredSessionID = ""
	s.shelves.HoveredProjectID = ""

	phoneRoot := s.h.UsesPhoneSessionRoot()
	bodyPadLeft, bodyPadRight, bodyPadBottom := float32(8), float32(8), float32(6)
	bodyGap := float32(2)
	listGap := float32(1)
	if phoneRoot {
		vp := s.h.Viewport()
		bodyPadLeft = 14 + vp.SafeLeft
		bodyPadRight = 14 + vp.SafeRight
		bodyPadBottom = 0
		bodyGap = 6
		listGap = 4
	}
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).Padding(topPadding, bodyPadRight, bodyPadBottom, bodyPadLeft).Gap(bodyGap).Children(func() {
		s.renderAgentSidebarHeader(c, t, p, m, tx)
		s.renderMobileStatusFilterPills(c, t, p, tx)

		if !s.h.HasRemoteHosts() && len(s.h.IndexProjects()) == 0 {
			ui.Column(c.Key("sidebar-no-projects")).Grow(1).Padding(6, 10).Children(func() {
				ui.Text(c, tx.AgentNoProjectsHint()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Section)
			})
			if !s.h.PhoneBottomDockActive() {
				s.renderSidebarRemoteDesktopStrip(c, t, p, m, tx)
				s.renderAgentSidebarFooter(c, t, p, tones, tx)
			}
			return
		}

		if strings.TrimSpace(*s.searchQuery) != "" {
			s.renderAgentSidebarSearchResults(c, t, p, m, tx, activeSessionID)
			if !s.h.PhoneBottomDockActive() {
				s.renderSidebarRemoteDesktopStrip(c, t, p, m, tx)
				s.renderAgentSidebarFooter(c, t, p, tones, tx)
			}
			return
		}

		working, pinned, recents, scheduled, older, settled, _ := s.Buckets(c.Now())
		recents = s.KeepActiveSidebarRecent(activeSessionID, recents)
		statusFiltered := phoneRoot && s.search.PhoneStatusFilter != kit.PhoneFilterAll
		if statusFiltered {
			pinned, recents, working, scheduled, older, settled = s.filterPhoneSessionBuckets(
				s.search.PhoneStatusFilter, pinned, recents, working, scheduled, older, settled,
			)
		}
		listWrap := ui.Box(c.Key("sidebar-projects-wrap")).Grow(1).MinHeight(0).MinWidth(0)
		listWrap.Children(func() {
			list := agentSidebarScroll(c, "sidebar-projects-scroll", &s.shelves.SidebarListScroll)
			previews := sidebarPreviewRequests{}
			if s.h.UseTouchUI(c) && list.PullToRefresh(&s.shelves.SidebarRefresh) {
				s.h.TriggerSidebarPullRefresh()
			}
			lastSidebarH := ui.Local(c.Root(), "sidebar-last-viewport-h", func() float32 { return 0 })
			viewportH := list.LayoutBounds().H
			if viewportH > 0 {
				*lastSidebarH = viewportH
			} else if *lastSidebarH > 0 {
				viewportH = *lastSidebarH
			} else if _, winH := c.Size(); winH > topPadding+110 {
				hdrOffset := float32(110)
				if phoneRoot {
					hdrOffset = 148
					if s.h.PhoneBottomDockActive() {
						hdrOffset += kit.PhoneTopSafeInset(s.h.Viewport(), s.h.IsDesktopPlatform())
					}
				}
				if winH > topPadding+hdrOffset {
					viewportH = winH - topPadding - hdrOffset
				}
			}
			scrollY := s.shelves.SidebarListScroll.Y
			listPadBottom := float32(0)
			if kit.UsesTouchControls(c) {
				listPadBottom = 10
			}
			if s.h.PhoneBottomDockActive() {
				vp := s.h.Viewport()
				listPadBottom = kit.PhoneDockScrollPadBottom(vp.HWBottom, vp.KeyboardOpen)
			}
			list.Children(func() {
				ui.Column(c.Key("sidebar-session-lists")).MinHeight(viewportH).MinWidth(0).Padding(0, 0, listPadBottom, 0).Gap(listGap).Shrink(0).Children(func() {
					curY := float32(0)
					rowH := s.sidebarSessionRowHeight(c, m, false)
					hdrH := s.sidebarShelfHeaderHeight()
					shelfGap := float32(2)
					if phoneRoot {
						shelfGap = 6
					}
					baseSec := sidebarSectionArgs{
						t: t, p: p, sideTones: sideTones, m: m, tx: tx,
						activeSessionID: activeSessionID, previews: &previews,
						scrollY: scrollY, viewH: viewportH,
					}
					if len(pinned) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = pinned, curY
						s.renderAgentPinnedShelf(c, sec)
						curY += hdrH + float32(len(pinned))*(rowH+shelfGap) + listGap
					}
					recSec := baseSec
					recSec.sessions, recSec.sectionY = recents, curY
					recSec.showEmptyHint = len(pinned)+len(working)+len(scheduled)+len(older)+len(settled) == 0
					s.renderAgentRecentsShelf(c, recSec)
					if len(recents) > 0 {
						curY += hdrH + float32(len(recents))*(rowH+shelfGap) + listGap
					}
					ui.Spacer(c)
					if statusFiltered {
						s.renderPhoneFilteredShelves(c, phoneFilteredShelvesArgs{
							baseSec:   baseSec,
							working:   working,
							scheduled: scheduled,
							older:     older,
							settled:   settled,
							curY:      curY,
							listGap:   listGap,
						})
						return
					}
					drawerHdrH := s.h.TouchControlSize(c, RowHeight)
					if len(working) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = working, curY
						s.renderAgentWorkingDrawer(c, sec)
						curY += 4 + drawerHdrH + listGap
						if s.shelves.WorkingExpanded {
							curY += 1 + float32(len(working))*rowH + float32(max(0, len(working)-1))*2
						}
					}
					if len(scheduled) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = scheduled, curY
						s.renderAgentScheduledDrawer(c, sec)
						curY += 4 + drawerHdrH + listGap
						if s.shelves.ScheduledExpanded {
							curY += 1 + float32(len(scheduled))*rowH + float32(max(0, len(scheduled)-1))*2
						}
					} else {
						s.shelves.ScheduledExpanded = false
					}
					if len(older) > 0 {
						sec := baseSec
						sec.sessions, sec.sectionY = older, curY
						s.renderAgentOlderDrawer(c, sec)
						curY += 4 + drawerHdrH + listGap
						if s.shelves.OlderExpanded {
							curY += 1 + float32(len(older))*rowH + float32(max(0, len(older)-1))*2
						}
					} else {
						s.shelves.OlderExpanded = false
					}
					if len(settled) > 0 || s.shelves.SettledExpanded {
						sec := baseSec
						sec.sessions, sec.sectionY = settled, curY
						s.renderAgentSettledDrawer(c, sec)
					}
				})
			})
			if phoneRoot {
				kit.RenderMobileTopScrollEdge(c, "sidebar-top-edge", p.Canvas, 16, s.h.IsDesktopPlatform(), s.h.Material() == 0)
			}
			s.renderAgentSidebarHoverCard(c, t, p, tx, previews.hover)
		})
		if !s.h.PhoneBottomDockActive() {
			s.renderSidebarRemoteDesktopStrip(c, t, p, m, tx)
			s.renderAgentSidebarFooter(c, t, p, tones, tx)
		}
	})
}


func (s *Controller) sidebarSessionRowHeight(c *ui.Context, m kit.UIMetrics, compact bool) float32 {
	phoneRoot := s.h.UsesPhoneSessionRoot()
	if compact {
		h := agentSettledRowHeight(c, m)
		if phoneRoot {
			h = max(48, h)
		}
		return h
	}
	if phoneRoot {
		return max(58, m.FontSize*2+28)
	}
	return SessionCardHeight(m)
}

func (s *Controller) sidebarShelfHeaderHeight() float32 {
	if s.h.UsesPhoneSessionRoot() {
		return 28
	}
	return 20
}

func (s *Controller) BucketsSignature() uint64 {
	var h uint64 = 14695981039346656037
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	mixStr := func(s string) {
		mix(uint64(len(s)))
		for i := 0; i < len(s); i++ {
			h ^= uint64(s[i])
			h *= 1099511628211
		}
	}
	mix(uint64(s.h.IndexRevision()))
	mix(uint64(len(s.h.IndexSessions())))
	mix(uint64(len(s.search.ProjectFilterIDs)))
	mix(uint64(len(s.search.MachineFilterIDs)))
	// Order-independent hash for projectFilterIDs and machineFilterIDs maps.
	var filterXOR uint64
	for pid := range s.search.ProjectFilterIDs {
		var ph uint64 = 14695981039346656037
		for i := 0; i < len(pid); i++ {
			ph ^= uint64(pid[i])
			ph *= 1099511628211
		}
		filterXOR ^= ph
	}
	mix(filterXOR)
	var machineXOR uint64
	for sid := range s.search.MachineFilterIDs {
		var sh uint64 = 14695981039346656037
		for i := 0; i < len(sid); i++ {
			sh ^= uint64(sid[i])
			sh *= 1099511628211
		}
		machineXOR ^= sh
	}
	mix(machineXOR)
	mix(s.h.ConfirmedOfflineRemoteHostsHash())
	sessions := s.h.IndexSessions()
	for i := range sessions {
		sess := &sessions[i]
		mixStr(sess.ID)
		mixStr(sess.ProjectID)
		mixStr(sess.Status)
		mixStr(sess.Title)
		mixStr(sess.Branch)
		mixStr(sess.PinOrderKey)
		mixStr(sess.ScheduledTaskID)
		mix(uint64(sess.UpdatedAt))
		mix(uint64(sess.CreatedAt))
		mix(uint64(sess.PendingCount))
		mix(uint64(sess.BackgroundTaskCount))
		mix(uint64(sess.BackgroundTaskStalledSinceMs))
		var flags uint64
		if sess.HasUnread {
			flags |= 1
		}
		if sess.BackgroundWakeupPending {
			flags |= 2
		}
		if sess.PinnedAt != nil {
			flags |= 4
			mix(uint64(*sess.PinnedAt))
		}
		if sess.TitlePending {
			flags |= 8
		}
		if sess.SettledAt != nil {
			flags |= 16
			mix(uint64(*sess.SettledAt))
		}
		if sess.IsHiddenChild() {
			flags |= 32
		}
		if sess.TurnStartedAt != nil {
			flags |= 64
			mix(uint64(*sess.TurnStartedAt))
		}
		if sess.TurnStall != nil {
			flags |= 128
			mixStr(sess.TurnStall.Kind)
			mix(uint64(sess.TurnStall.SinceMs))
			mix(uint64(sess.TurnStall.ProcessPID))
			mix(uint64(int(sess.TurnStall.CPUPercent)))
			mixStr(sess.TurnStall.Command)
		}
		mix(flags)
		if info := s.h.SessionViewInfo(sess.ID); info.PendingRequests > 0 {
			mix(uint64(info.PendingRequests))
		}
	}
	return h
}

func (s *Controller) Buckets(now time.Time) (working, pinned, recents, scheduled, older, settled []agentproto.Session, anyRunning bool) {
	sig := s.BucketsSignature()
	ageMin := now.Unix() / 60
	cache := &s.shelves.SidebarBucketsCache
	if cache.Valid && cache.Sig == sig {
		if cache.AgeMinute != ageMin {
			cache.Recents, cache.Older = s.SplitRecentsByAge(now, cache.RecentsAll)
			cache.AgeMinute = ageMin
		}
		return cache.Working, cache.Pinned, cache.Recents, cache.Scheduled, cache.Older, cache.Settled, cache.AnyRunning
	}
	working, pinned, recentsAll, scheduled, settled, anyRunning := s.ShelfBucketsFull()
	recents, older = s.SplitRecentsByAge(now, recentsAll)
	*cache = BucketsCacheState{
		Valid:      true,
		Sig:        sig,
		AgeMinute:  ageMin,
		Working:    working,
		Pinned:     pinned,
		RecentsAll: recentsAll,
		Recents:    recents,
		Scheduled:  scheduled,
		Older:      older,
		Settled:    settled,
		AnyRunning: anyRunning,
	}
	return working, pinned, recents, scheduled, older, settled, anyRunning
}
