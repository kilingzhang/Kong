package room

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OpenSheet opens a room (docs/specs/hive.md 7.1), or adds members to one.
type OpenSheet struct {
	open bool
	busy bool
	err  string
	// invite is the room the members join; "" opens a new room.
	invite    string
	projectID string
	// sessionID is the chat the room opens from: it joins as the opener.
	sessionID string
	goal      string
	members   []*memberDraft
	// filled marks rows Kong filled in: they follow what the computer says it
	// has until the person changes one.
	filled bool
	// mode is 0 for Split the work, 1 for Each on their own; files is 0 for
	// Kong's choice, 1 for own copies, 2 for one shared folder.
	mode, files int
	scroll      ui.ScrollState
}

// serverOf is the computer a project or session id lives on.
func (ctrl *Controller) serverOf(id string) string {
	sid, _ := kit.SplitServerEntityID(id)
	return kit.NormalizeServerID(sid)
}

// OpenNew shows the sheet that opens a room in a project, from a chat when
// sessionID is set, with goal written in already.
func (ctrl *Controller) OpenNew(projectID, sessionID, goal string) {
	// A chat that is a group already goes back to its group, with what the
	// person wrote waiting in the composer.
	if e, ok := ctrl.host.Rooms().ForHome(sessionID); ok {
		if goal = strings.TrimSpace(goal); goal != "" {
			if ctrl.drafts == nil {
				ctrl.drafts = map[string]string{}
			}
			ctrl.drafts[e.Key] = goal
		}
		ctrl.host.OpenRoom(e.Key)
		return
	}
	ctrl.sheet = OpenSheet{open: true, projectID: projectID, sessionID: sessionID, goal: strings.TrimSpace(goal), filled: true}
	ctrl.fillMembers()
	ctrl.host.LoadAgents(ctrl.roomServer())
}

// OpenInvite shows the sheet that adds members to a room.
func (ctrl *Controller) OpenInvite(roomKey string) {
	e, ok := ctrl.host.Rooms().Room(roomKey)
	if !ok {
		return
	}
	ctrl.sheet = OpenSheet{open: true, invite: roomKey, projectID: e.ProjectID, filled: true}
	ctrl.fillMembers()
	ctrl.host.LoadAgents(e.ServerID)
}

// SheetOpen reports whether the open sheet shows.
func (ctrl *Controller) SheetOpen() bool { return ctrl.sheet.open }

func (ctrl *Controller) submitSheet(tx locales.Messages) {
	s := &ctrl.sheet
	if s.busy {
		return
	}
	for _, d := range s.members {
		d.picker.Close()
	}
	s.busy, s.err = true, ""
	rooms := ctrl.host.Rooms()
	if s.invite != "" {
		if _, ok := rooms.Room(s.invite); !ok {
			s.busy, s.err = false, tx.RoomMissingDesc()
			return
		}
		rooms.Invite(s.invite, ctrl.with(tx), func(err error) {
			s.busy = false
			if err != nil {
				s.err = ctrl.host.FormatError(err)
				return
			}
			ctrl.sheet = OpenSheet{}
		})
		return
	}
	req := agentchat.RoomOpenRequest{ProjectID: s.projectID, SessionID: s.sessionID, Goal: strings.TrimSpace(s.goal), With: ctrl.with(tx)}
	if s.mode == 1 {
		req.Mode = agentproto.RoomModeEach
	}
	switch s.files {
	case 1:
		req.Files = agentproto.RoomFilesOwn
	case 2:
		req.Files = agentproto.RoomFilesShared
	}
	rooms.Open(req, func(e *agentchat.RoomEntry, err error) {
		s.busy = false
		if err != nil {
			s.err = ctrl.host.FormatError(err)
			return
		}
		ctrl.sheet = OpenSheet{}
		ctrl.host.OpenRoom(e.Key)
	})
}

func (ctrl *Controller) closeSheet() {
	s := &ctrl.sheet
	if s.busy {
		return
	}
	for _, d := range s.members {
		if d.picker.Open {
			d.picker.Close()
			return
		}
	}
	ctrl.sheet = OpenSheet{}
}

// RenderOverlays draws the open sheet when it shows.
func (ctrl *Controller) RenderOverlays(c *ui.Context, p kit.Palette, tx locales.Messages) {
	if !ctrl.sheet.open {
		return
	}
	s := &ctrl.sheet
	ctrl.settleMembers()
	title, desc, ok := tx.RoomOpenTitle(), tx.RoomOpenDesc(), tx.RoomOpenOK()
	switch {
	case s.invite != "":
		title, desc, ok = tx.RoomAddMembers(), tx.RoomInviteDesc(), tx.RoomInviteOK()
	case s.sessionID != "":
		// The chat becomes the group (docs/specs/hive.md 3).
		title, desc, ok = tx.RoomMakeGroupTitle(), tx.RoomMakeGroupDesc(), tx.RoomMakeGroupOK()
	}
	ctrl.dialog(c, dialogSpec{key: "room-open-sheet", open: &s.open, width: 520, close: ctrl.closeSheet, body: func(maxH float32) {
		dialogTitle(c, p, title, desc)
		ui.Scroll(c.Key("room-open-scroll")).TrackScroll(&s.scroll).MaxHeight(max(200, maxH-120)).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(16).Padding(0, 2).Children(func() {
				if s.invite == "" {
					formField(c, p, tx.RoomGoalLabel(), func() {
						kit.SettingsTextArea(c, "room-open-goal", &s.goal, tx.RoomGoalLabel(), 72, 180).Placeholder(tx.RoomGoalPlaceholder()).AutoFocus()
					})
				}
				ctrl.sheetMembers(c, p, tx)
				if s.invite == "" {
					ctrl.sheetHow(c, p, tx)
				}
			})
		})
		dialogError(c, p, "room-open-err", s.err)
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			h := ctrl.host.TouchControlSize(c, 30)
			kit.SettingsButton(c, "room-open-cancel", p, tx.RoomCancel()).Grow(1).Basis(0).MinHeight(h).Disabled(s.busy).OnClick(ctrl.closeSheet)
			ready := len(s.members) > 0 || s.sessionID != ""
			if s.invite == "" {
				ready = ready && strings.TrimSpace(s.goal) != ""
			} else {
				ready = len(s.members) > 0
			}
			ready = ready && ctrl.membersCanStart(tx)
			label := ok
			if s.busy {
				label = tx.RoomOpening()
			}
			kit.SettingsPrimaryButton(c, "room-open-ok", p, label).Grow(1).Basis(0).MinHeight(h).Disabled(s.busy || !ready).OnClick(func() { ctrl.submitSheet(tx) })
		})
	}})
}

// sheetHow is Split the work or Each on their own, and how the members share
// files, with Kong's choice first and why.
func (ctrl *Controller) sheetHow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	s := &ctrl.sheet
	mm := kit.MotionContextMode(c)
	formField(c, p, tx.RoomHowLabel(), func() {
		kit.SettingsSegmented(c, "room-open-mode", mm, &s.mode, tx.RoomModeSplit(), tx.RoomModeEach())
		desc := tx.RoomModeSplitDesc()
		if s.mode == 1 {
			desc = tx.RoomModeEachDesc()
		}
		ui.Text(c, desc).FontSize(12).LineHeight(1.4).TextColor(p.Muted)
	})
	if s.mode == 1 {
		return
	}
	formField(c, p, tx.RoomFilesLabel(), func() {
		kit.SettingsSegmented(c, "room-open-files", mm, &s.files, tx.RoomFilesKong(), tx.RoomFilesOwn(), tx.RoomFilesShared())
		desc := tx.RoomFilesKongDesc()
		switch s.files {
		case 1:
			desc = tx.RoomFilesOwnDesc()
		case 2:
			desc = tx.RoomFilesSharedDesc()
		}
		ui.Text(c, desc).FontSize(12).LineHeight(1.4).TextColor(p.Muted)
	})
}

// ---- Dialogs ----

// dialogSpec is one room dialog: a centered panel on the desktop, a bottom
// sheet on the phone. Escape, a click outside, and a swipe down close it.
type dialogSpec struct {
	key   string
	open  *bool
	width float32
	close func()
	body  func(maxH float32)
}

func (ctrl *Controller) dialog(c *ui.Context, spec dialogSpec) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	ui.DialogBase(c.Key(spec.key), spec.open, func(backdrop, panel ui.Element) {
		scrim := kit.AdaptiveDialogScrimAlpha(t.Dark)
		shadow, border := float32(.24), float32(.12)
		if t.Dark {
			shadow, border = .52, .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrim))
		sheet, maxH := ctrl.host.ConfigureAdaptiveDialog(c, backdrop, panel, spec.width)
		panel.Column().Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadow)).Gap(16).Clip()
		ctrl.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(border), DesktopRadius: 12, TopPad: 20, HorizPad: 20, BottomPad: 18,
		})
		if ctrl.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
			Key: spec.key, Sheet: sheet, Open: spec.open, OnDismiss: spec.close, BaseAlpha: scrim, BorderColor: t.Text.Alpha(border),
		}) {
			return
		}
		if !sheet {
			_, winH := c.Size()
			maxH = max(220, winH-160)
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, spec.close)
			spec.body(maxH)
		})
	})
}

func dialogTitle(c *ui.Context, p kit.Palette, title, desc string) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(p.Text)
		if desc != "" {
			ui.Text(c, desc).FontSize(12.5).LineHeight(1.4).TextColor(p.Muted)
		}
	})
}

func dialogError(c *ui.Context, p kit.Palette, key, text string) {
	if text == "" {
		return
	}
	ui.Box(c.Key(key)).FillWidth().Padding(8, 10).Radius(8).Background(p.Danger.Alpha(.10)).Border(1, p.Danger.Alpha(.30)).Children(func() {
		ui.Text(c, text).FontSize(12).TextColor(p.Danger).Selectable()
	})
}

func formField(c *ui.Context, p kit.Palette, label string, content func()) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(p.Text)
		content()
	})
}

// confirmSpec is a question asked before something that is hard to undo.
type confirmSpec struct {
	key         string
	open        *bool
	title, desc string
	ok          string
	danger      bool
	busy        bool
	run         func()
}

func (ctrl *Controller) confirm(c *ui.Context, p kit.Palette, tx locales.Messages, spec confirmSpec) {
	cancel := func() {
		if !spec.busy {
			*spec.open = false
		}
	}
	ctrl.dialog(c, dialogSpec{key: spec.key, open: spec.open, width: 380, close: cancel, body: func(float32) {
		dialogTitle(c, p, spec.title, spec.desc)
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			h := ctrl.host.TouchControlSize(c, 30)
			button := kit.SettingsPrimaryButton
			if spec.danger {
				button = kit.SettingsDangerButton
			}
			kit.SettingsButton(c, spec.key+"-cancel", p, tx.RoomCancel()).Grow(1).Basis(0).MinHeight(h).Disabled(spec.busy).OnClick(cancel)
			button(c, spec.key+"-ok", p, spec.ok).Grow(1).Basis(0).MinHeight(h).Disabled(spec.busy).OnClick(spec.run)
		})
	}})
}
