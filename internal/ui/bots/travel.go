package bots

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// Where a Bot is and was, and the photos of itself that were liked.

const (
	albumGap  = float32(6)
	albumTile = float32(82) // at least
)

// renderTrip says where the Bot is, and lets the user bring it home.
func (v *profile) renderTrip(t agentproto.BotTrip) {
	p, tx := v.p, v.tx
	quietCard("bot-life-trip").Style(s.Padding(cardPad), s.Gap(10)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			ui.Text(tx.BotsTripAway()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Tertiary), s.SingleLine(true))
			ui.Text(t.Destination).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.LineHeight(1.3), s.TextColor(p.Text))
			when := tx.BotsTripDay(t.Days, t.MoneyLeft, agentproto.BotTripMoney)
			if t.Days == 0 {
				when = tx.BotsTripPacking(t.MoneyLeft, agentproto.BotTripMoney)
			}
			ui.Text(when).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true))
		})
		if t.Line != "" {
			ui.Text(t.Line).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted))
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
			if t.File != "" {
				press(kit.ChatButton("bot-trip-journal", tx.BotsDiary(), false).Disabled(live.Of(v.away)), func() { v.openFile(t.File) })
			}
			v.restButton("home", tx.BotsTripHome(), agentproto.BotRestHome)
		})
	})
}

// renderPastTrips lists where the Bot was. A click opens the journal.
func (v *profile) renderPastTrips(trips []agentproto.BotTrip) {
	if len(trips) == 0 {
		return
	}
	c, p, tx := ui.Current(), v.p, v.tx
	pagePart{key: "bot-life-trips", title: tx.BotsTrips(), rows: true}.render(p, func() {
		for _, t := range trips {
			at := time.UnixMilli(t.DepartedAtMs)
			when := live.Of(func() string { return kit.ChatDay(tx, at, c.Now()) + " · " + tx.BotsTripDays(t.Days) })
			row := memoryRow(p, "bot-trip-"+at.String(), kit.GlobeIcon, t.Destination, t.Line, when).Disabled(live.Of(func() bool { return v.away() || t.File == "" }))
			if t.File != "" {
				press(row, func() { v.openFile(t.File) })
			}
		}
	})
}

// renderAlbum shows the photos the Bot's next ones go by. Their menu takes one out.
func (v *profile) renderAlbum(album []agentproto.BotPhoto) {
	c, ctl, p, tx, l := ui.Current(), v.ctl, v.p, v.tx, &v.st.life
	live.From(func() string { return v.bot().Folder }, func(folder string) {
		if len(album) == 0 || folder == "" {
			return
		}
		server := v.last.ServerID
		paths := make([]string, len(album))
		for i, a := range album {
			paths[i] = kit.JoinRemoteOrLocalPath(folder, a.File)
		}
		pagePart{key: "bot-life-album", title: tx.BotsAlbum()}.render(p, func() {
			grid := ui.Row().Key("bot-album").Style(s.Width(s.Fill), s.Gap(albumGap), s.Wrap(true))
			side := func() float32 {
				width := grid.Size().Get().Width
				if width <= 0 {
					width = ProfileWidth - 2*pageEdge
				}
				n := max(float32(int((width+albumGap)/(albumTile+albumGap))), 1)
				return float32(int((width - albumGap*(n-1)) / n))
			}
			grid.Children(func() {
				for i, a := range album {
					tile := ui.ButtonBase().Key("bot-photo-"+a.File).
						Label(live.Of(func() string { return tx.BotsPhoto() + ", " + kit.ChatDay(tx, time.UnixMilli(a.AtMs), c.Now()) })).Disabled(live.Of(v.away)).
						Style(s.Width(side), s.Height(side), s.Radius(9), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center), s.Background(p.Text.Alpha(.05)))
					tile.Children(func() {
						live.Show(func() bool { return ctl.host.Photo(server, paths[i]) != nil }, func() {
							ui.Image(live.Of(func() ui.ImageSource { return ctl.host.Photo(server, paths[i]) })).Fit(ui.Cover).
								Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(side), s.Height(side), s.Radius(9))
						}, func() { kit.RDCameraIcon.DrawView(16, p.Tertiary, 0, true) })
					})
					press(tile, func() { ctl.host.OpenPhotos(server, paths, i) })
					ctl.host.AttachAdaptiveContextMenuLazy(p, tile, "bot-album-menu-"+a.File, tx.BotsPhoto(), func() []kit.ActionSheetItem {
						return []kit.ActionSheetItem{{Label: tx.BotsAlbumDrop(), Destructive: true, Run: func() {
							e := v.bot()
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
	})
}
