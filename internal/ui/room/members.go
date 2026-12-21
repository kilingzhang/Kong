package room

import (
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// memberActions are what the person can do with a member from the room:
// write to it, or open its chat.
func (v *view) memberActions(m agentproto.RoomMember) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	if !m.Left && v.e.State != agentproto.RoomStateEnded {
		items = append(items, kit.ActionSheetItem{Label: v.tx.RoomTalkTo(), Run: func() { v.talkTo(m) }})
	}
	return append(items, kit.ActionSheetItem{Label: v.tx.RoomOpenSession(), Run: func() { v.ctrl.host.OpenSession(m.SessionID) }})
}

// talkTo starts a message to m in the composer, over whoever it was for.
func (v *view) talkTo(m agentproto.RoomMember) {
	st := v.st
	st.composer.put = "@" + m.Name + " " + strings.TrimLeft(dropMention(v, st.composer.draft), " ")
	if !v.beside {
		st.shown.details = false
	}
}

// memberButton wraps a member's logo or name in the menu of what to do with it.
func (v *view) memberButton(c *ui.Context, key string, m agentproto.RoomMember, body func()) ui.Element {
	label := v.tx.RoomMemberOptionsFmt(m.Name)
	btn := ui.ButtonBase(c.Key(key)).Shrink(0).Radius(7).AlignItems(ui.Center).Label(label)
	if kit.TouchHover(c, btn) {
		btn.Background(v.p.Hover)
	}
	btn.Children(body)
	v.ctrl.host.AttachMenu(c, v.p, btn, "room-member-is-"+key+"-"+v.args.BlockID, m.Name, func() []kit.ActionSheetItem {
		return v.memberActions(m)
	})
	return btn
}

// mentionMatches are the members a leading @name being typed can mean: the
// room's messages name one member, at their start.
func (v *view) mentionMatches(draft string) []agentproto.RoomMember {
	rest, ok := strings.CutPrefix(draft, "@")
	if !ok || strings.ContainsAny(rest, " \n\t") {
		return nil
	}
	rest = strings.ToLower(rest)
	var out []agentproto.RoomMember
	for _, m := range v.activeMembers() {
		if strings.HasPrefix(strings.ToLower(m.Name), rest) {
			out = append(out, m)
		}
	}
	return out
}

// mentionKey moves through the suggested members and picks one, while they
// show.
func (v *view) mentionKey(k ui.TextKey) bool {
	st := v.st
	text := k.Text()
	matches := v.mentionMatches(text)
	if len(matches) == 0 || text == st.composer.dismissed || k.Mods != 0 {
		return false
	}
	i := min(st.composer.pick, len(matches)-1)
	switch k.Key {
	case ui.KeyUp:
		st.composer.pick = (i - 1 + len(matches)) % len(matches)
	case ui.KeyDown:
		st.composer.pick = (i + 1) % len(matches)
	case ui.KeyTab, ui.KeyEnter:
		draft := "@" + matches[i].Name + " "
		k.SetText(draft)
		end := utf8.RuneCountInString(draft)
		k.SetSelection(end, end)
		st.composer.draft, st.composer.pick = draft, 0
	case ui.KeyEscape:
		st.composer.dismissed = text
	default:
		return false
	}
	return true
}

// mentionList suggests members above the message while the person types a
// leading @name.
func (v *view) mentionList(c *ui.Context) {
	p, st := v.p, v.st
	matches := v.mentionMatches(st.composer.draft)
	if len(matches) == 0 || st.composer.draft == st.composer.dismissed {
		return
	}
	pick := min(st.composer.pick, len(matches)-1)
	ui.Column(c.Key("room-mentions-" + v.args.BlockID)).FillWidth().Gap(1).Children(func() {
		for i, m := range matches {
			side := v.ctrl.host.TouchControlSize(c, 30)
			row := ui.ButtonBase(c.Key("mention-"+m.ID)).FillWidth().Height(side).Padding(0, 6).Radius(8).Gap(8).AlignItems(ui.Center).
				Label(v.tx.RoomToFmt(m.Name)).AccessSelected(i == pick)
			row.KeepFocus()
			if i == pick || kit.TouchHover(c, row) {
				row.Background(p.Hover)
			}
			row.Children(func() {
				v.avatar(c, m, 18, false)
				ui.Text(c, m.Name).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Text(c, v.activityOf(m).text).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			})
			row.OnClick(func() {
				st.composer.put, st.composer.pick = "@"+m.Name+" ", 0
			})
		}
		ui.Box(c).FillWidth().Height(1).Margin(4, 0, 0, 0).Background(p.Border)
	})
}
