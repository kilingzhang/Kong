package main

import (
	"crypto/sha256"
	"path/filepath"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/chat"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
)

// The pictures in the comments of tasks, such as those a run of a Workflow
// leaves with its result. The home of a task keeps them.

const (
	// issuePictureMost is how many of them stay in memory, and issuePictureAgain
	// when one that could not be read is asked for again.
	issuePictureMost  = 24
	issuePictureAgain = time.Minute
)

type issuePicture struct {
	chat.AgentThumbEntry
	data []byte
}

// picture reads a picture of a task; it is nil while that is on its way.
func (h *issuesUIHost) picture(e *agentchat.IssueEntry, f agentproto.IssueFile) *issuePicture {
	key, now := e.ID+"/"+f.Path, time.Now()
	if p := h.pictures[key]; p != nil && (p.Loading || p.OK || now.Sub(p.CheckedAt) < issuePictureAgain) {
		p.LastUsedAt = now
		return p
	}
	if f.Size > kit.FilePreviewMaxImageSize || !h.a.issues().Reachable(e) {
		return nil
	}
	if h.pictures == nil {
		h.pictures = map[string]*issuePicture{}
	}
	for len(h.pictures) >= issuePictureMost {
		oldest := ""
		for k, p := range h.pictures {
			if oldest == "" || p.LastUsedAt.Before(h.pictures[oldest].LastUsedAt) {
				oldest = k
			}
		}
		delete(h.pictures, oldest)
	}
	p := &issuePicture{AgentThumbEntry: chat.AgentThumbEntry{Loading: true, LastUsedAt: now}}
	h.pictures[key] = p
	h.a.issues().ReadFile(e, f.Path, func(data []byte, err error) {
		if err != nil {
			p.AgentThumbEntry = chat.AgentThumbEntry{Loaded: true, CheckedAt: time.Now(), LastUsedAt: p.LastUsedAt}
			return
		}
		go func() {
			read := toolcards.DecodeThumbBytes(filepath.Ext(f.Name), data, int64(len(data)), sha256.Sum256(data))
			h.a.agentRunOnMain(func() {
				read.LastUsedAt = p.LastUsedAt
				p.AgentThumbEntry, p.data = read, data
				h.a.invalidateAllWindows()
			})
		}()
	})
	return p
}

func (h *issuesUIHost) IssuePicture(e *agentchat.IssueEntry, f agentproto.IssueFile) kit.Picture {
	switch p := h.picture(e, f); {
	case p == nil:
		return kit.Picture{Gone: true}
	case p.Loading:
		return kit.Picture{}
	case !p.OK || p.Src == nil:
		return kit.Picture{Gone: true}
	default:
		return kit.Picture{Src: p.Src, W: float32(p.W), H: float32(p.H)}
	}
}

func (h *issuesUIHost) OpenIssuePictures(e *agentchat.IssueEntry, files []agentproto.IssueFile, index int) {
	if index < 0 || index >= len(files) {
		return
	}
	h.a.openImagePreviewSet(len(files), index, func(i int) (mediaui.ImagePreviewOpenOpts, mediaui.PictureState) {
		p := h.picture(e, files[i])
		if p == nil {
			return mediaui.ImagePreviewOpenOpts{}, mediaui.PictureUnavailable
		}
		opts, state := h.a.imagePreviewOfThumb(files[i].Name, &p.AgentThumbEntry, nil)
		if data := p.data; data != nil {
			opts.File = kit.FileToSave{Name: files[i].Name, Read: func() ([]byte, error) { return data, nil }}
		}
		return opts, state
	})
}
