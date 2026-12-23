package room

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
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
	FontSize float32
	// Fade makes a card the bot has just made appear softly.
	Fade bool
}

// RenderBotCard is a room a bot opened for the person, as a card in the bot's
// chat, the only place such a room shows (docs/specs/hive.md 7.6): how it
// goes, what waits on the person, and a button that opens it.
func (ctrl *Controller) RenderBotCard(c *ui.Context, args BotCardArgs) {
	p, tx, tones := args.Palette, args.Tx, args.Tones
	size := args.FontSize
	if size <= 0 {
		size = kit.FontBody
	}
	card := kit.RenderBotCard(c, "bot-room-"+args.RoomKey).Padding(13, 15, 14, 15).Gap(10)
	kit.FadeIn(c, card, !args.Fade || kit.MotionDisabled(ctrl.host.Motion(), c))
	e, ok := ctrl.host.Rooms().Room(args.RoomKey)
	card.Children(func() {
		if !ok {
			ui.Row(c).FillWidth().MinWidth(0).Gap(11).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(30, 30).Radius(15).Center().Shrink(0).Background(p.Text.Alpha(.06)).Children(func() {
					kit.AgentCollabIcon.View(c, 16, tones.Tertiary)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, kit.FirstNonEmptyString(args.Title, tx.RoomOpenTitle())).FontSize(size + 1).FontWeight(600).TextColor(p.Text).MaxLines(2).Ellipsis("…")
					ui.Text(c, tx.RoomMissingDesc()).FontSize(size).LineHeight(1.4).TextColor(tones.Secondary)
				})
			})
			return
		}
		blockID := "bot-card-" + e.Key
		v := &view{ctrl: ctrl, p: p, tx: tx, tones: tones, e: e, now: ctrl.now(), names: names{e: e, tx: tx},
			args: Args{Theme: args.Theme, Palette: p, Tx: tx, BlockID: blockID, RoomKey: e.Key, PaneW: kit.BotCardWidth}}
		project := tx.AgentProjectFolder()
		if proj, found := ctrl.host.FindProject(e.ProjectID); found {
			project = kit.ProjectDisplayName(tx, proj)
		}
		ui.Row(c).FillWidth().MinWidth(0).Gap(11).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Children(func() {
				for i, m := range v.activeMembers() {
					if i == 3 {
						break
					}
					ui.Box(c).Margin(0, 0, 0, float32(min(i, 1))*-8).Children(func() { v.avatar(c, m, 28, true) })
				}
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.RoomBotCardOverFmt(project)).FontSize(size - 1).FontWeight(500).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
				ui.Text(c, kit.FirstNonEmptyString(e.Title, tx.RoomOpenTitle())).FontSize(size + 1).FontWeight(600).LineHeight(1.35).TextColor(p.Text).MaxLines(2).Ellipsis("…")
			})
			v.statePill(c)
		})
		waiting := len(v.overviewWaiting())
		ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
			if e.State == agentproto.RoomStateFinished && e.Conclusion != "" {
				// Four lines of the conclusion end in an ellipsis when it
				// says more; tapping it opens the room, where it is whole.
				more := ui.ButtonBase(c.Key("conclusion-" + blockID)).FillWidth().MinWidth(0)
				more.OnClick(func() { ctrl.host.OpenRoom(e.Key) })
				more.Children(func() {
					ui.Text(c, plainPreview(e.Conclusion)).FontSize(size).LineHeight(1.45).TextColor(tones.Secondary).
						MaxLines(4).Ellipsis("…").FillWidth().MinWidth(0)
				})
				return
			}
			v.glance(c, size-1, 3)
		})
		ui.Row(c.Key("buttons")).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
			open := kit.ChatButton(c, "open-"+blockID, tx.RoomOpenRoom(), waiting > 0)
			kit.BindTouchClick(c, open, func() { ctrl.host.OpenRoom(e.Key) })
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
