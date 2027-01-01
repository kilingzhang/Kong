package chat

import (
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
	"net/url"
	"slices"
	"strings"
	"time"
)

func AgentImageDetailShortLabel(tx locales.Messages, detail string) string {
	switch detail {
	case agentproto.ImageDetailLow:
		return tx.AgentImageDetailLow()
	case agentproto.ImageDetailHigh:
		return tx.AgentImageDetailHigh()
	case agentproto.ImageDetailOriginal:
		return tx.AgentImageDetailOriginal()
	default:
		return tx.AgentImageDetailAuto()
	}
}

func AgentMediaItemSource(m agentproto.MediaInput) string {
	return kit.FirstNonEmptyString(strings.TrimSpace(m.Path), strings.TrimSpace(m.URL))
}

func AgentMediaIsHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// agentMediaNamed reports whether Kong gave m a name that begins with one of
// prefixes. An uploaded file has it as its name alone: its path begins with the
// upload's own ID.
func agentMediaNamed(m agentproto.MediaInput, prefixes ...string) bool {
	base, name := kit.RemotePathBase(m.Path), strings.TrimSpace(m.Name)
	return slices.ContainsFunc(prefixes, func(prefix string) bool {
		return strings.HasPrefix(base, prefix) || strings.HasPrefix(name, prefix)
	})
}

func AgentMediaDisplayName(tx locales.Messages, m agentproto.MediaInput) string {
	switch m.Kind {
	case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
		if m.Path != "" {
			base := kit.RemotePathBase(m.Path)
			if agentMediaNamed(m, "paste-", "pasted-") {
				return tx.AgentPastedImageLabel()
			}
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), base)
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:") {
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentPastedImageLabel())
		}
		if name := agentMediaURLDisplayName(m.URL); name != "" && name != "media" {
			return name
		}
		return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentRemoteImageLabel())

	case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
		if m.Path != "" {
			base := kit.RemotePathBase(m.Path)
			if agentMediaNamed(m, "voice-") {
				return tx.AgentVoiceNoteLabel()
			}
			if agentMediaNamed(m, "pasted-") {
				return tx.AgentPastedAudioLabel()
			}
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), base)
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:") {
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentPastedAudioLabel())
		}
		if name := agentMediaURLDisplayName(m.URL); name != "" && name != "media" {
			return name
		}
		return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentRemoteAudioLabel())

	default:
		src := AgentMediaItemSource(m)
		return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), kit.RemotePathBase(src), src)
	}
}

type UserMessageLocation struct {
	BlockID     string
	ProjectRoot string
	ServerID    string
}

func (a *Controller) AgentMessageLocation(blockID, projectRoot string) UserMessageLocation {
	return UserMessageLocation{blockID, projectRoot, a.Host.BlockWorkspaceServerIDByID(blockID)}
}

func (a *Controller) AgentOpenMediaSource(location UserMessageLocation, m agentproto.MediaInput) {
	if m.Path != "" {
		serverID := location.ServerID
		if a != nil && a.Host != nil && pathfmt.IsClientLocalAttachmentPath(a.AgentStateDir(), m.Path) {
			serverID = gateway.LocalServerID
		}
		a.Host.OpenFilePreviewFromBlock(location.BlockID, location.ProjectRoot, kit.FilePreviewTarget{Path: m.Path, ServerID: serverID, Attached: true})
		return
	}
	if AgentMediaIsHTTPURL(m.URL) {
		a.AgentOpenInternalURL(location.BlockID, location.ServerID, m.URL)
	}
}

func (a *Controller) agentMediaDuration(m agentproto.MediaInput) time.Duration {
	if m.DurationMs > 0 {
		return time.Duration(m.DurationMs) * time.Millisecond
	}
	if m.Path != "" && a != nil && a.Host != nil {
		if voiceCtrl := a.Host.Voice(); voiceCtrl != nil {
			if meta := voiceCtrl.ProbeAudioMeta(m.Path); meta.Duration > 0 {
				return meta.Duration
			}
		}
	}
	return 0
}

func (a *Controller) AgentAttachTransferData(blkID string, d transfer.Data) (attached bool, textURLs []string, urlSet map[string]bool) {
	hasFiles := false
	if files, err := d.Files(); err == nil && len(files) > 0 {
		hasFiles = true
		a.AgentAttachFiles(blkID, files...)
		attached = true
	}
	if urls, err := d.URLs(); err == nil && len(urls) > 0 {
		filtered := urls
		if hasFiles {
			filtered = make([]string, 0, len(urls))
			for _, raw := range urls {
				if parsed, perr := url.Parse(strings.TrimSpace(raw)); perr == nil && strings.EqualFold(parsed.Scheme, "file") {
					continue
				}
				filtered = append(filtered, raw)
			}
		}
		if len(filtered) > 0 {
			n, leftover := a.agentAttachDroppedURLs(blkID, filtered)
			if n > 0 {
				attached = true
				urlSet = make(map[string]bool, len(filtered))
				for _, u := range filtered {
					urlSet[strings.TrimSpace(u)] = true
				}
				for _, u := range leftover {
					delete(urlSet, strings.TrimSpace(u))
				}
			}
			textURLs = leftover
		}
	}
	return attached, textURLs, urlSet
}

// pastes has the message take what the clipboard holds as files, and reports
// whether nothing of text is left for the box.
func (b composer) pastes(text string) bool {
	id := b.Blk.ID
	d := ui.Current().Clipboard().Data(transfer.PNG, transfer.FileList, transfer.URIList, transfer.Text)
	if attached, left, taken := b.AgentAttachTransferData(id, d); attached {
		// What is only the addresses of files that were attached is no text.
		return len(left) == 0 && !slices.ContainsFunc(strings.Fields(text), func(word string) bool { return !taken[word] })
	}
	if png, err := d.Read(transfer.PNG); err == nil && len(png) > 0 {
		if path, err := b.agentSavePastedImage(b.Host.VoiceHostOwnerKey(id), png); err == nil && path != "" {
			b.AgentAttachFiles(id, path)
			return true
		}
	}
	if strings.TrimSpace(text) == "" {
		if raw, err := d.Read(transfer.Text); err == nil {
			text = string(raw)
		}
	}
	text = strings.TrimSpace(text)
	for _, kind := range []string{"data:image/", "data:audio/"} {
		if len(text) >= len(kind) && strings.EqualFold(text[:len(kind)], kind) {
			return b.agentAttachDataURI(id, text)
		}
	}
	return false
}
