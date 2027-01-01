package room

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// BotCardArgs place a room a bot opened in the bot's chat.
type BotCardArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	RoomKey string
	// Title is what the bot called the room, shown while the room is not
	// known here.
	Title string
	// FontSize is the size of the card's lines.
	FontSize func() float32
	// Fade makes a card the bot has just made appear softly.
	Fade bool
}

// RenderBotCard is a room a bot opened for the person, as a card in the bot's
// chat, the only place such a room shows (docs/specs/hive.md 7.6): how it
// goes, what waits on the person, and a button that opens it.
func (ctrl *Controller) RenderBotCard(args BotCardArgs) {
	card := kit.RenderBotCard("bot-room-"+args.RoomKey).Style(style.Padding(13, 15, 14, 15), style.Gap(10))
	kit.FadeIn(card, !args.Fade || kit.MotionDisabled(ctrl.host.Motion()))
	e, ok := live.Two(func() (*agentchat.RoomEntry, bool) { return ctrl.host.Rooms().Room(args.RoomKey) })
	card.Children(func() {
		live.From(func() float32 {
			if size := args.FontSize(); size > 0 {
				return size
			}
			return kit.FontBody
		}, func(size float32) {
			live.Show(ok, func() { ctrl.botCard(args, e, size) }, func() { args.unknown(size) })
		})
	})
}

// unknown is the card of a room that is not known here.
func (a BotCardArgs) unknown(size float32) {
	ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(11), style.Align(style.Center)).Children(func() {
		ui.Box().Style(style.Width(30), style.Height(30), style.Radius(15), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Background(a.Palette.Text.Alpha(.06))).Children(func() {
			kit.AgentCollabIcon.View(16, a.Tones.Tertiary)
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(kit.FirstNonEmptyString(a.Title, a.Tx.RoomOpenTitle())).Style(style.FontSize(kit.Larger(size)), style.FontWeight(kit.WeightStrong), style.TextColor(a.Palette.Text), style.MaxLines(2), style.Ellipsis("…"))
			ui.Text(a.Tx.RoomMissingDesc()).Style(style.FontSize(size), style.LineHeight(1.4), style.TextColor(a.Tones.Secondary))
		})
	})
}

func (ctrl *Controller) botCard(args BotCardArgs, e func() *agentchat.RoomEntry, size float32) {
	p, tx, tones, blockID := args.Palette, args.Tx, args.Tones, "bot-card-"+args.RoomKey
	v := &view{ctrl: ctrl, p: p, tx: tx, tones: tones, e: e, now: ctrl.now, names: names{e: e, tx: tx},
		args: Args{Theme: args.Theme, Palette: p, Tx: tx, BlockID: blockID, RoomKey: args.RoomKey, PaneW: live.Just(kit.BotCardWidth)}}
	open := func() { ctrl.host.OpenRoom(args.RoomKey) }
	ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(11), style.Align(style.Center)).Children(func() {
		live.From(func() []agentproto.BotAvatar { return Looks(e()) }, func(looks []agentproto.BotAvatar) { kit.RenderHivePicture(looks, 36) })
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(live.Of(func() string {
				if proj, found := ctrl.host.FindProject(e().ProjectID); found {
					return tx.RoomBotCardOverFmt(kit.ProjectDisplayName(tx, proj))
				}
				return tx.RoomBotCardOverFmt(tx.AgentProjectFolder())
			})).Style(style.FontSize(kit.Smaller(size)), style.FontWeight(kit.WeightMedium), style.TextColor(tones.Tertiary), style.SingleLine(true), style.Ellipsis("…"))
			ui.Text(live.Of(func() string { return kit.FirstNonEmptyString(e().Title, tx.RoomOpenTitle()) })).Style(style.FontSize(kit.Larger(size)), style.FontWeight(kit.WeightStrong), style.LineHeight(1.35), style.TextColor(p.Text), style.MaxLines(2), style.Ellipsis("…"))
		})
		v.statePill()
	})
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(2)).Children(func() {
		live.Show(func() bool { return e().State == agentproto.RoomStateFinished && e().Conclusion != "" }, func() {
			// Four lines of the conclusion end in an ellipsis when it
			// says more; tapping it opens the room, where it is whole.
			ui.ButtonBase().Key("conclusion-"+blockID).Style(style.Width(style.Fill), style.MinWidth(0)).OnClick(open).Children(func() {
				ui.Text(live.Of(func() string { return plainPreview(e().Conclusion) })).Style(style.FontSize(size), style.LineHeight(1.45), style.TextColor(tones.Secondary), style.MaxLines(4), style.Ellipsis("…"), style.Width(style.Fill), style.MinWidth(0))
			})
		}, func() { v.glance(size-1, 3) })
	})
	ui.Row().Key("buttons").Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
		live.From(func() bool { return len(v.overviewWaiting()) > 0 }, func(waiting bool) {
			kit.BindTouchClick(kit.ChatButton("open-"+blockID, tx.RoomOpenRoom(), waiting), open)
		})
	})
}

var markdownLink = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)

// plainPreview is Markdown as one run of plain text, for a preview cut to a
// few lines with an ellipsis: headings, marks, and link targets go, the
// words stay.
func plainPreview(s string) string {
	lines := strings.Split(markdownLink.ReplaceAllString(s, "$1"), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			kept = append(kept, line)
		}
	}
	if text := agentproto.CleanSubagentResultPreview(strings.Join(kept, "\n"), 0); text != "" {
		return text
	}
	return agentproto.CleanSubagentResultPreview(strings.Join(lines, "\n"), 0)
}
