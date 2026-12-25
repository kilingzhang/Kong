//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botlife"
)

// The photos of a companion: selfies, and what it sees on a trip. Kong has them
// drawn by Codex beside the conversation, whatever engine the bot runs on, and
// goes by the pictures in its album, so its face stays the same
// (docs/specs/bot-companion.md 4.6).

const (
	botPhotoLimit    = 5 * time.Minute
	botPhotoLook     = 6 * time.Hour // how often it is asked whether pictures can be made
	botPhotoLikes    = 5             // album pictures a new one goes by
	maxBotPhotosKept = 200           // the oldest go
	maxBotAlbumSent  = 60
	botPhotoQuality  = 90
)

// Files in photos/: selfie-20261225-140302.jpg, and view- for one it is not in.
var botPhotoName = regexp.MustCompile(`^(selfie|view)-\d{8}-\d{6}(-\d+)?\.jpg$`)

// botPictureMaker is what draws for a bot: its own engine, or else Codex.
func (s *Service) botPictureMaker(b agentproto.Bot) (PictureMaker, bool) {
	if chat, _, ok := s.store.FindSession(b.ChatSessionID); ok {
		if drv, ok := s.DriverForProfile(chat.EffectiveUserSelection()); ok {
			if maker, ok := drv.(PictureMaker); ok {
				return maker, true
			}
		}
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok {
		return nil, false
	}
	maker, ok := drv.(PictureMaker)
	return maker, ok
}

// botTakesPhotos reports whether a companion can take photos. Without a tool to
// draw with it is never told about them.
func (s *Service) botTakesPhotos(b agentproto.Bot) bool {
	if !b.HasLife() {
		return false
	}
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	return s.bots.engine.draws[b.ID].can
}

// botDraws is whether pictures can be made for a bot, as of at.
type botDraws struct {
	can bool
	at  time.Time
}

// lookForPictureTools finds out now and then which companions can have pictures
// made. Asking may start Codex, so nothing waits for it.
func (s *Service) lookForPictureTools(now time.Time) {
	m := s.bots
	m.mu.Lock()
	var due []agentproto.Bot
	if !m.closed && !m.engine.lookingForDraws {
		for id, b := range m.bots {
			if have := m.engine.draws[id]; b.HasLife() && (have.at.IsZero() || now.Sub(have.at) >= botPhotoLook) {
				due = append(due, *b)
			}
		}
	}
	if len(due) == 0 {
		m.mu.Unlock()
		return
	}
	m.engine.lookingForDraws = true
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		found := map[string]botDraws{}
		for _, b := range due {
			maker, can := s.botPictureMaker(b)
			if can {
				ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
				can = maker.CanMakePictures(ctx)
				cancel()
			}
			found[b.ID] = botDraws{can: can, at: now}
		}
		var changed []string // chats that have another set of tools now
		m.mu.Lock()
		m.engine.lookingForDraws = false
		if m.engine.draws == nil {
			m.engine.draws = map[string]botDraws{}
		}
		for _, b := range due {
			if m.engine.draws[b.ID].can != found[b.ID].can {
				changed = append(changed, b.ChatSessionID)
			}
			m.engine.draws[b.ID] = found[b.ID]
		}
		m.mu.Unlock()
		for _, chat := range changed {
			s.NotifyToolsChanged(chat)
		}
	}()
}

// BotTakesPhotos reports whether a chat is that of a companion that can take
// photos, which has the tool bot_photo.
func (s *Service) BotTakesPhotos(sess *agentproto.Session) bool {
	if !s.BotHasLife(sess) {
		return false
	}
	b, ok := s.Bot(sess.BotID)
	return ok && s.botTakesPhotos(b)
}

var (
	errNoPhotos  = errors.New("you cannot take photos right now: nothing here can draw")
	errNotThis   = errors.New("this is no photo you take; ordinary everyday ones only")
	errNoSuchPic = errors.New("there is no such photo; action list has the ones there are")
)

// takeBotPhoto makes a photo and returns its file in the bot's folder.
func (s *Service) takeBotPhoto(b agentproto.Bot, scene string, me bool) (string, error) {
	maker, ok := s.botPictureMaker(b)
	if !ok {
		return "", errNoPhotos
	}
	dir, err := s.bots.files.dir(b.ID)
	if err != nil {
		return "", err
	}
	look, err := s.botLook(b)
	if err != nil {
		return "", err
	}
	var like []string
	if me {
		for _, f := range s.photosToGoBy(b.ID) {
			like = append(like, filepath.Join(dir, filepath.FromSlash(f)))
		}
	}
	prompt, ok := botlife.PhotoPrompt(look, scene, me, len(like))
	if !ok {
		return "", errNotThis
	}
	ctx, cancel := context.WithTimeout(s.bots.ctx, botPhotoLimit)
	defer cancel()
	data, err := maker.MakePicture(ctx, prompt, like)
	if err != nil {
		return "", err
	}
	if data, err = asPhoto(data); err != nil {
		return "", err
	}
	kind := "view-"
	if me {
		kind = "selfie-"
	}
	return s.keepBotPhoto(b.ID, kind+s.botNow().Format("20060102-150405"), data)
}

// botLook is the bot's "My Appearance", which it gets with its first photo when
// it has none.
func (s *Service) botLook(b agentproto.Bot) (string, error) {
	soul, _ := s.bots.files.read(b.ID, agentproto.BotFileSoul)
	if look := botlife.Look(soul); look != "" {
		return look, nil
	}
	look := botlife.FirstLook(b.Avatar.Shape, b.Avatar.Color)
	return look, s.bots.files.write(b.ID, agentproto.BotFileSoul, botlife.WithLook(soul, look))
}

// relookBot keeps the look of a bot that is still the one of its character in
// step with a new character.
func (s *Service) relookBot(botID string, was, is agentproto.BotAvatar) {
	soul, ok := s.bots.files.read(botID, agentproto.BotFileSoul)
	if !ok || was.Shape == is.Shape && was.Color == is.Color || botlife.Look(soul) != botlife.FirstLook(was.Shape, was.Color) {
		return
	}
	if err := s.bots.files.write(botID, agentproto.BotFileSoul, botlife.WithLook(soul, botlife.FirstLook(is.Shape, is.Color))); err != nil {
		s.lifeFailed(botID, "look", err)
	}
}

// photosToGoBy are pictures that show a bot's face: some of its album, or its
// last selfie while nobody has liked one yet.
func (s *Service) photosToGoBy(botID string) []string {
	album := s.botAlbum(botID)
	rand.Shuffle(len(album), func(i, j int) { album[i], album[j] = album[j], album[i] })
	var out []string
	for _, p := range album[:min(len(album), botPhotoLikes)] {
		out = append(out, p.File)
	}
	if len(out) == 0 {
		for _, f := range slices.Backward(s.botPictures(botID, agentproto.BotPhotosDir)) {
			if strings.HasPrefix(filepath.Base(f), "selfie-") {
				return []string{f}
			}
		}
	}
	return out
}

// asPhoto turns what was drawn into a JPEG file, a tenth of the size.
func asPhoto(data []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	flat := image.NewRGBA(img.Bounds())
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, img.Bounds().Min, draw.Over)
	var out bytes.Buffer
	err = jpeg.Encode(&out, flat, &jpeg.Options{Quality: botPhotoQuality})
	return out.Bytes(), err
}

// keepBotPhoto writes a new photo and lets the oldest go.
func (s *Service) keepBotPhoto(botID, name string, data []byte) (string, error) {
	m := s.bots
	m.files.mu.Lock()
	defer m.files.mu.Unlock()
	file := agentproto.BotPhotosDir + "/" + name + ".jpg"
	if m.files.has(botID, file) { // two in one second
		file = agentproto.BotPhotosDir + "/" + name + "-2.jpg"
	}
	if err := m.files.write(botID, file, string(data)); err != nil {
		return "", err
	}
	all := s.botPictures(botID, agentproto.BotPhotosDir)
	for _, old := range all[:max(0, len(all)-maxBotPhotosKept)] {
		if path, err := m.files.path(botID, old); err == nil {
			_ = os.Remove(path)
		}
	}
	return file, nil
}

// botPictures lists the photos in one of a bot's folders, oldest first.
func (s *Service) botPictures(botID, folder string) []string {
	dir, err := s.bots.files.path(botID, folder)
	if err != nil {
		return nil
	}
	entries, _ := os.ReadDir(dir)
	type photo struct{ at, file string }
	var found []photo
	for _, e := range entries {
		if e.Type().IsRegular() && botPhotoName.MatchString(e.Name()) {
			_, at, _ := strings.Cut(e.Name(), "-")
			found = append(found, photo{at, folder + "/" + e.Name()})
		}
	}
	slices.SortFunc(found, func(a, b photo) int { return strings.Compare(a.at, b.at) })
	out := make([]string, len(found))
	for i, p := range found {
		out[i] = p.file
	}
	return out
}

// botAlbum lists a bot's album, newest first.
func (s *Service) botAlbum(botID string) []agentproto.BotPhoto {
	var out []agentproto.BotPhoto
	loc := s.botNow().Location()
	for _, f := range slices.Backward(s.botPictures(botID, agentproto.BotAlbumDir)) {
		if len(out) == maxBotAlbumSent {
			break
		}
		_, at, _ := strings.Cut(filepath.Base(f), "-")
		taken, _ := time.ParseInLocation("20060102-150405", at[:15], loc)
		out = append(out, agentproto.BotPhoto{File: f, AtMs: taken.UnixMilli()})
	}
	return out
}

// botPhotoFile checks the name of a photo of a bot.
func (s *Service) botPhotoFile(botID, file string) (string, error) {
	folder, name, _ := strings.Cut(strings.TrimSpace(file), "/")
	if folder != agentproto.BotPhotosDir && folder != agentproto.BotAlbumDir || !botPhotoName.MatchString(name) || !s.bots.files.has(botID, folder+"/"+name) {
		return "", errNoSuchPic
	}
	return folder + "/" + name, nil
}

// SetBotAlbum puts a photo into a bot's album, or takes one out of it.
func (s *Service) SetBotAlbum(in agentproto.BotAlbumInput) error {
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	if !ok {
		return agentproto.ErrBotNotFound
	}
	file, err := s.botPhotoFile(b.ID, in.File)
	if err != nil {
		return &agentproto.BotInvalidError{Field: "file", Reason: err.Error()}
	}
	name := filepath.Base(file)
	kept := agentproto.BotAlbumDir + "/" + name
	switch {
	case in.Out:
		path, err := s.bots.files.path(b.ID, kept)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	case strings.HasPrefix(name, "view-"):
		return &agentproto.BotInvalidError{Field: "file", Reason: "the album is for photos of the bot itself"}
	case file != kept:
		path, err := s.bots.files.path(b.ID, file)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := s.bots.files.write(b.ID, kept, string(data)); err != nil {
			return err
		}
	}
	s.notifyBotsChanged()
	return nil
}

// HandleBotPhoto runs a bot_photo tool call. The chat shows the photo from the
// answer of take and show.
func (s *Service) HandleBotPhoto(sessionID string, args json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, agentproto.CtrlMCPToolBotPhoto)
	if err != nil {
		return nil, err
	}
	if !s.botTakesPhotos(b) {
		return nil, errNoPhotos
	}
	var in struct {
		Action string `json:"action"`
		Scene  string `json:"scene"`
		Me     *bool  `json:"me"`
		File   string `json:"file"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: err.Error()}
	}
	type shown struct {
		File  string `json:"file"`
		Path  string `json:"path"`
		Shown bool   `json:"shown"`
	}
	show := func(file string) (json.RawMessage, error) {
		path, err := s.bots.files.path(b.ID, file)
		if err != nil {
			return nil, err
		}
		return json.Marshal(shown{File: file, Path: path, Shown: true})
	}
	switch in.Action {
	case "take":
		file, err := s.takeBotPhoto(b, in.Scene, in.Me == nil || *in.Me)
		if err != nil {
			return nil, err
		}
		return show(file)
	case "show":
		file, err := s.botPhotoFile(b.ID, in.File)
		if err != nil {
			return nil, err
		}
		if err := s.changeTrip(b.ID, func(t *botlife.Trip, _ botlife.Travels) (bool, error) {
			seen := t.Photo != nil && t.Photo.File == file
			if seen {
				t.Photo = nil
			}
			return seen, nil
		}); err != nil {
			return nil, err
		}
		return show(file)
	case "keep", "drop":
		if err := s.SetBotAlbum(agentproto.BotAlbumInput{ID: b.ID, File: in.File, Out: in.Action == "drop"}); err != nil {
			return nil, err
		}
	case "list":
	default:
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: "it is take, show, keep, drop, or list"}
	}
	taken := s.botPictures(b.ID, agentproto.BotPhotosDir)
	return json.Marshal(map[string]any{"album": s.botPictures(b.ID, agentproto.BotAlbumDir), "last_photos": taken[max(0, len(taken)-10):]})
}
