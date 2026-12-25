package explorer

import (
	"context"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/filestore"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// videoQuality is which version of another computer's video plays.
type videoQuality uint8

const (
	// videoAuto plays the file as it is, unless the line is too slow for it.
	videoAuto videoQuality = iota
	videoOriginal
	videoLight
)

const (
	// videoWaitAllowed is how much waiting a video may cost, all in all, before
	// its lighter version is the better one to watch.
	videoWaitAllowed = 2 * time.Second
	// videoLinePoll is how often the line is looked at while a video plays from
	// another computer.
	videoLinePoll = 500 * time.Millisecond
)

// VideoProgress is how a video of another computer arrives.
type VideoProgress struct {
	Bps  int              // what the line carries, 0 while nobody knows
	Here []filestore.Part // what this device has of the file, in order
}

// behind is how much of the file is here from the byte from on.
func (v VideoProgress) behind(from int64) (n int64) {
	for _, part := range v.Here {
		n += max(part.To-max(part.From, from), 0)
	}
	return n
}

func (v VideoProgress) equal(other VideoProgress) bool {
	return v.Bps == other.Bps && slices.Equal(v.Here, other.Here)
}

// videoStream is the choice between a video and its lighter version, for a
// file that plays from another computer.
type videoStream struct {
	asked   bool
	look    kongproto.VideoLook
	quality videoQuality
	light   bool // what plays now
	// recheck has videoAuto choose anew, also back to the file as it is.
	recheck bool
	at      time.Duration // where the viewer is
	line    VideoProgress // as of the last look
	// resumeAt is where the version that opens now goes on, and resumePlays
	// whether it plays there.
	resumeAt    time.Duration
	resumePlays bool
}

// originalWait is how long a viewer who is at pos would wait, all in all, for
// the rest of a file of size bytes that lasts dur.
func originalWait(size int64, dur, pos time.Duration, line VideoProgress) time.Duration {
	if line.Bps <= 0 || dur <= 0 {
		return 0
	}
	from := byteAt(size, dur, pos)
	missing := max(size-from-line.behind(from), 0)
	load := time.Duration(float64(missing) * 8 / float64(line.Bps) * float64(time.Second))
	return load - max(dur-pos, 0)
}

// byteAt is about where in a file of size bytes pos is.
func byteAt(size int64, dur, pos time.Duration) int64 {
	return int64(float64(size) * min(float64(pos)/float64(max(dur, 1)), 1))
}

// wantsLight says which version to play.
func (s *videoStream) wantsLight(size int64, pos time.Duration, line VideoProgress) bool {
	if len(s.look.Light) == 0 {
		return false
	}
	switch s.quality {
	case videoOriginal:
		return false
	case videoLight:
		return true
	}
	// A change in the middle is one the viewer sees, so there is no way back
	// when the line gets better, unless the viewer chooses again.
	return s.light && !s.recheck || originalWait(size, s.length(), pos, line) > videoWaitAllowed
}

func (s *videoStream) length() time.Duration {
	return time.Duration(s.look.DurationMs) * time.Millisecond
}

func (fp *filePreviewPane) streamsVideo() bool {
	return fp.kind == fileKindVideo && fp.load.shown != nil && fp.load.shown.streamed
}

// followVideoLine keeps the version that plays in step with what the line
// carries and what the viewer chose. It runs with every frame that shows the
// video.
func (ex *Controller) followVideoLine(c *ui.Context, fp *filePreviewPane) {
	if !fp.streamsVideo() {
		return
	}
	s := &fp.mediaView.stream
	if !s.asked {
		s.asked = true
		ex.askVideoLook(fp)
	}
	pos, playing, ready, failed := fp.videoState()
	if failed && s.light {
		// The file as it is may still play.
		s.look.Light = nil
	}
	if ready && !failed {
		if s.resumeAt > 0 {
			fp.seekVideo(s.resumeAt)
			pos, s.resumeAt = s.resumeAt, 0
		}
		if s.resumePlays {
			s.resumePlays, playing = false, true
			fp.playVideo()
		}
		s.at = pos
	}
	line := ex.host.RemoteVideoProgress(fp.serverID, fp.path)
	moved := !line.equal(s.line)
	s.line = line
	want := s.wantsLight(fp.fileSize, s.at, line)
	s.recheck = false
	if want != s.light {
		s.light, s.resumeAt, s.resumePlays = want, s.at, playing || s.resumePlays
		ex.reopenVideo(fp)
		moved = true
	}
	// A paused player that has loaded enough needs no more looks.
	if !failed && (!ready || playing || moved) {
		c.After(videoLinePoll)
	}
}

func (ex *Controller) askVideoLook(fp *filePreviewPane) {
	path, server, shown := fp.path, fp.serverID, fp.load.shown
	go func() {
		look, ok, err := ex.host.RemoteVideoLook(context.Background(), server, path)
		ex.host.PostUIUpdate(func() {
			if fp.load.shown != shown {
				return
			}
			if err != nil {
				// The next time the file opens asks again. Until then the file
				// plays as it is.
				return
			}
			if ok {
				fp.mediaView.stream.look = look
				ex.host.InvalidateAllWindows()
			}
		})
	}()
}

// reopenVideo opens the other version in place of the one that plays, also in
// the viewer over the window.
func (ex *Controller) reopenVideo(fp *filePreviewPane) {
	old := fp.mediaView.videoPlayer
	fp.mediaView.localMediaPath = ex.mediaPath(fp, fp.load.shown)
	if old == nil {
		fp.closeVideoPlayer(ex)
		fp.ensureVideoPlayer(ex)
		return
	}
	fp.mediaView.videoPlayer = nil
	fp.ensureVideoPlayer(ex)
	if fp.mediaView.videoPlayer != nil {
		ex.host.SwapVideoLightboxPlayer(old, fp.mediaView.videoPlayer)
	} else {
		ex.host.ReleaseBorrowedVideoPlayer(old)
	}
	old.Close()
}

func (fp *filePreviewPane) videoState() (pos time.Duration, playing, ready, failed bool) {
	if player := fp.mediaView.videoPlayer; player != nil {
		return player.Position(), player.Playing(), player.Ready(), player.Err() != nil
	}
	return fp.platformVideoState()
}

func (fp *filePreviewPane) seekVideo(at time.Duration) {
	if player := fp.mediaView.videoPlayer; player != nil {
		player.Seek(at)
		return
	}
	fp.seekPlatformVideo(at)
}

func (fp *filePreviewPane) playVideo() {
	if player := fp.mediaView.videoPlayer; player != nil {
		player.Play()
		return
	}
	fp.playPlatformVideo()
}

// videoWaitDetail is what there is to say beside a wait for a video: how fast
// it comes, and of the file as it is how much is there.
func (ex *Controller) videoWaitDetail(fp *filePreviewPane, tx locales.Messages) string {
	if !fp.streamsVideo() {
		return ""
	}
	line := fp.mediaView.stream.line
	if line.Bps <= 0 {
		return ""
	}
	speed := kit.FormatByteSize(int64(line.Bps/8)) + "/s"
	if fp.mediaView.stream.light || fp.fileSize <= 0 {
		return speed
	}
	percent := min(100, line.behind(0)*100/fp.fileSize)
	return tx.FilePreviewVideoSpeedLoaded(speed, int(percent))
}

// loadedVideo is which parts of the file that plays are on this device. Bytes
// stand for time, which is close enough to see. The lighter version comes in
// pieces of its own, so there is nothing to tell of the file.
func (fp *filePreviewPane) loadedVideo() (parts []kit.LoadedPart) {
	if !fp.streamsVideo() || fp.mediaView.stream.light || fp.fileSize <= 0 {
		return nil
	}
	share := func(at int64) float32 { return float32(min(float64(at)/float64(fp.fileSize), 1)) }
	for _, part := range fp.mediaView.stream.line.Here {
		parts = append(parts, kit.LoadedPart{From: share(part.From), To: share(part.To)})
	}
	return parts
}

// renderVideoQuality is the control that names the version that plays and lets
// the viewer choose. It shows only where there are two.
func (ex *Controller) renderVideoQuality(c *ui.Context, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	s := &fp.mediaView.stream
	if !fp.streamsVideo() || len(s.look.Light) == 0 {
		return
	}
	label := tx.FilePreviewVideoOriginal()
	if s.light {
		label = tx.FilePreviewVideoLight()
	}
	height := ex.host.TouchControlSize(c, 28)
	button := ui.ButtonBase(c.Key("fp-video-quality-"+blockID)).Height(height).Padding(0, 8).Radius(6).Center().Shrink(0).
		Label(tx.FilePreviewVideoQuality() + ": " + label).Tooltip(tx.FilePreviewVideoQualityHint())
	if button.Pressed() {
		button.Background(p.Pressed)
	} else if kit.TouchHover(c, button) {
		button.Background(p.Hover)
	}
	button.Children(func() {
		ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
	})
	item := func(quality videoQuality, name string) filePreviewOverflowItem {
		return filePreviewOverflowItem{label: name, checked: s.quality == quality, run: func() {
			s.quality, s.recheck = quality, true
			ex.host.InvalidateAllWindows()
		}}
	}
	ex.attachPreviewMenu(c, p, button, "fp-video-quality-"+blockID, tx.FilePreviewVideoQuality(), []filePreviewOverflowItem{
		item(videoAuto, tx.FilePreviewVideoAuto()),
		item(videoLight, tx.FilePreviewVideoLight()),
		item(videoOriginal, tx.FilePreviewVideoOriginal()),
	})
}
