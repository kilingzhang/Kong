package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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

func (b *botTurn) photo(it *AgentRenderItem) {
	b.lines = append(b.lines, botLine{kind: botLineMade, draw: func(c *ui.Context, _, _ bool) { b.a.renderBotPhoto(c, b.rc, it) }})
}

func (a *Controller) renderBotPhoto(c *ui.Context, rc *chatPaneRenderCtx, it *AgentRenderItem) {
	path, key := botPhotoPath(it), agentchat.ItemKey(it)
	server := kit.AgentSessionServerID(rc.Sess)
	cards := a.Host.ToolCards()
	// Until it is there it holds the place of a photo as they usually are.
	w, h := botPhotoSide, botPhotoSide*2/3
	img := cards.LoadImageThumbForServer(server, path)
	ok := img != nil && img.OK && img.W > 0 && img.H > 0
	if ok {
		scale := botPhotoSide / float32(max(img.W, img.H))
		w, h = float32(int(float32(img.W)*scale)), float32(int(float32(img.H)*scale))
	}
	tile := ui.ButtonBase(c.Key("bot-photo-"+key)).Size(w, h).Radius(17).Clip().Center().Background(rc.P.Text.Alpha(.06)).Label(rc.Tx.BotsPhoto())
	kit.PopIn(c, tile, c.Now().Sub(rc.Pv.botBusyAt) < botPopsWithin, a.Host.AgentMotionDisabled(c))
	tile.Children(func() {
		switch {
		case ok:
			ui.Image(c, img.Src).Absolute().Left(0).Top(0).Size(w, h).Radius(17).Fit(ui.Cover)
		case img != nil && img.Loaded && !img.Loading && !img.Revalidating:
			ui.Text(c, rc.Tx.BotsPhotoGone()).FontSize(kit.FontLabel).TextColor(rc.Tones.Tertiary)
		default:
			kit.RDCameraIcon.DrawView(c, 20, rc.Tones.Tertiary, 0, true)
		}
	})
	if ok {
		kit.BindTouchClick(c, tile, func() {
			a.Host.TouchHapticSelection(c)
			cards.OpenPictures(server, []string{path}, 0)
		})
	}
	// Only the bot itself is in its album.
	file := jsonMapString(parseControlMCPJSONMap(controlMCPResult(it)), "file")
	e, known := a.Host.Bots().FindByChat(rc.Sess.ID)
	if !known || !strings.Contains(file, "/selfie-") {
		return
	}
	a.Host.AttachAdaptiveContextMenuLazy(c, rc.P, tile, "bot-photo-menu-"+key, rc.Tx.BotsPhoto(), func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{{Label: rc.Tx.BotsAlbumKeep(), Run: func() {
			a.Host.Bots().AlbumAsync(e.ServerID, e.ID, file, false, func(err error) {
				if err != nil {
					a.Host.QueueToast("error", e.Name, err.Error())
					return
				}
				a.Host.QueueToast("success", e.Name, rc.Tx.BotsAlbumKept())
			})
		}}}
	})
}
