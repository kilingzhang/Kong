package bots

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Where a Bot is and was, and the photos of itself that were liked.

const (
	albumGap  = float32(6)
	albumTile = float32(82) // at least
)

// renderTrip says where the Bot is, and lets the user bring it home.
func (ctl *Controller) renderTrip(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, l *lifeState, t agentproto.BotTrip) {
	card := ui.Column(c.Key("bot-life-trip")).FillWidth().Radius(13).Background(p.Text.Alpha(.03)).Border(1, p.Text.Alpha(.07)).Padding(12, 14).Gap(10)
	card.Children(func() {
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Text(c, tx.BotsTripAway()).FontSize(kit.FontLabel).TextColor(p.Tertiary).SingleLine()
			ui.Text(c, t.Destination).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).LineHeight(1.3).TextColor(p.Text)
			when := tx.BotsTripDay(t.Days, t.MoneyLeft, agentproto.BotTripMoney)
			if t.Days == 0 {
				when = tx.BotsTripPacking(t.MoneyLeft, agentproto.BotTripMoney)
			}
			ui.Text(c, when).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
		})
		if t.Line != "" {
			ui.Text(c, t.Line).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
		}
		ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
			if t.File != "" {
				kit.ChatButton(c, "bot-trip-journal", tx.BotsDiary(), false).Disabled(e.Offline).OnClick(func() {
					ctl.host.TouchHapticSelection(c)
					ctl.openBotFile(kit.IsPhoneWorkspace(c), e, t.File)
				})
			}
			ctl.restButton(c, e, l, "home", tx.BotsTripHome(), agentproto.BotRestHome)
		})
	})
}

// renderPastTrips lists where the Bot was. A click opens the journal.
func (ctl *Controller) renderPastTrips(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, trips []agentproto.BotTrip) {
	if len(trips) == 0 {
		return
	}
	phone := kit.IsPhoneWorkspace(c)
	ui.Column(c.Key("bot-life-trips")).FillWidth().Gap(1).Children(func() {
		sectionTitle(c, p, tx.BotsTrips(), "")
		for _, t := range trips {
			at := time.UnixMilli(t.DepartedAtMs)
			when := kit.ChatDay(tx, at, c.Now()) + " · " + tx.BotsTripDays(t.Days)
			row := ctl.memoryRow(c, p, "bot-trip-"+at.String(), kit.GlobeIcon, t.Destination, t.Line, when).Disabled(e.Offline || t.File == "")
			if t.File != "" {
				kit.BindTouchClick(c, row, func() {
					ctl.host.TouchHapticSelection(c)
					ctl.openBotFile(phone, e, t.File)
				})
			}
		}
	})
}

// renderAlbum shows the photos the Bot's next ones go by. Their menu takes one out.
func (ctl *Controller) renderAlbum(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, l *lifeState) {
	album := l.data.Album
	if len(album) == 0 || e.Folder == "" {
		return
	}
	paths := make([]string, len(album))
	for i, a := range album {
		paths[i] = kit.JoinRemoteOrLocalPath(e.Folder, a.File)
	}
	ui.Column(c.Key("bot-life-album")).FillWidth().Gap(6).Children(func() {
		sectionTitle(c, p, tx.BotsAlbum(), "")
		grid := ui.Row(c.Key("bot-album")).FillWidth().Gap(albumGap).Wrap()
		width := grid.LayoutBounds().W
		if width <= 0 {
			width = ProfileWidth - 32
		}
		n := max(float32(int((width+albumGap)/(albumTile+albumGap))), 1)
		side := float32(int((width - albumGap*(n-1)) / n))
		grid.Children(func() {
			for i, a := range album {
				tile := ui.ButtonBase(c.Key("bot-photo-"+a.File)).Size(side, side).Radius(9).Clip().Center().Background(p.Text.Alpha(.05)).
					Label(tx.BotsPhoto() + ", " + kit.ChatDay(tx, time.UnixMilli(a.AtMs), c.Now())).Disabled(e.Offline)
				tile.Children(func() {
					if img := ctl.host.Photo(e.ServerID, paths[i]); img != nil {
						ui.Image(c, img).Absolute().Left(0).Top(0).Size(side, side).Radius(9).Fit(ui.Cover)
					} else {
						kit.RDCameraIcon.DrawView(c, 16, p.Tertiary, 0, true)
					}
				})
				kit.BindTouchClick(c, tile, func() {
					ctl.host.TouchHapticSelection(c)
					ctl.host.OpenPhotos(e.ServerID, paths, i)
				})
				ctl.host.AttachAdaptiveContextMenuLazy(c, p, tile, "bot-album-menu-"+a.File, tx.BotsPhoto(), func() []kit.ActionSheetItem {
					return []kit.ActionSheetItem{{Label: tx.BotsAlbumDrop(), Destructive: true, Run: func() {
						ctl.host.Bots().AlbumAsync(e.ServerID, e.ID, a.File, true, func(err error) {
							l.have = ""
							if err != nil {
								ctl.toastError(e.Name, err)
							}
						})
					}}}
				})
			}
		})
	})
}
