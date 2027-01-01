package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// A photo a bot took or showed stands in the chat as a bubble. It is read from
// the answer of the step, so nothing is stored for it.

// botPhotoSide is the longer side of a photo in the chat.
const botPhotoSide = float32(250)

// botPhotoPath is where the photo of a step is, "" for a step without one.
func botPhotoPath(it *AgentRenderItem) string {
	if it == nil || it.Kind != "mcp_tool" || !it.Completed || it.Status == "failed" || it.Status == "declined" {
		return ""
	}
	if name, kong := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); !kong || name != agentproto.CtrlMCPToolBotPhoto {
		return ""
	}
	return jsonMapString(parseControlMCPJSONMap(controlMCPResult(it)), "path")
}

// botPhoto draws the photo of a step.
func (cp chatPane) botPhoto(it *AgentRenderItem) {
	path, server, cards := botPhotoPath(it), kit.AgentSessionServerID(cp.Sess()), cp.Host.ToolCards()
	type photo struct {
		src      ui.ImageSource
		w, h     float32
		ok, gone bool
	}
	now := live.Memo(func() photo {
		img := cards.LoadImageThumbForServer(server, path)
		if img == nil || !img.OK || img.W <= 0 || img.H <= 0 {
			// Until it is there it holds the place of a photo as they usually are.
			return photo{w: botPhotoSide, h: botPhotoSide * 2 / 3, gone: img != nil && img.Loaded && !img.Loading && !img.Revalidating}
		}
		scale := botPhotoSide / float32(max(img.W, img.H))
		return photo{src: img.Src, w: float32(int(float32(img.W) * scale)), h: float32(int(float32(img.H) * scale)), ok: true}
	})
	wide, high := live.Of(func() float32 { return now().w }), live.Of(func() float32 { return now().h })
	tile := ui.ButtonBase().Style(s.Width(wide), s.Height(high), s.Radius(17), s.AlignSelf(s.Start), s.Overflow(s.Clip), s.Background(cp.P.Text.Alpha(.06))).Label(cp.Tx.BotsPhoto())
	kit.PopIn(tile, cp.justCame(), false)
	tile.Children(func() {
		live.Show(func() bool { return now().ok }, func() {
			ui.Image(func() ui.ImageSource { return now().src }).Fit(ui.Cover).Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(wide), s.Height(high), s.Radius(17))
		}, func() {
			live.Show(func() bool { return now().gone }, func() {
				ui.Text(cp.Tx.BotsPhotoGone()).Style(s.FontSize(kit.FontLabel), s.TextColor(cp.Tones.Tertiary))
			}, func() { kit.RDCameraIcon.DrawView(20, cp.Tones.Tertiary, 0, true) })
		})
	})
	kit.BindTouchClick(tile, func() {
		if now().ok {
			kit.PlayTouchHapticSelection()
			cards.OpenPictures(server, []string{path}, 0)
		}
	})
	// Only the bot itself is in its album.
	file := jsonMapString(parseControlMCPJSONMap(controlMCPResult(it)), "file")
	if !strings.Contains(file, "/selfie-") {
		return
	}
	cp.Host.AttachAdaptiveContextMenuLazy(cp.P, tile, "bot-photo-menu-"+agentchat.ItemKey(it), cp.Tx.BotsPhoto(), func() []kit.ActionSheetItem {
		e, known := cp.Host.Bots().FindByChat(cp.sid())
		if !known {
			return nil
		}
		return []kit.ActionSheetItem{{Label: cp.Tx.BotsAlbumKeep(), Run: func() {
			cp.Host.Bots().AlbumAsync(e.ServerID, e.ID, file, false, func(err error) {
				if err != nil {
					cp.Host.QueueToast("error", e.Name, err.Error())
					return
				}
				cp.Host.QueueToast("success", e.Name, cp.Tx.BotsAlbumKept())
			})
		}}}
	})
}
