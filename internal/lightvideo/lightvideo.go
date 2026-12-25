// Package lightvideo serves a video in pieces that are lighter than the file,
// for a device whose line is too slow to play the file as it is. Each piece is
// made when a player asks for it, from its part of the file alone, so that a
// jump to any place costs one piece.
// Active spec: docs/specs/files-and-git.md
package lightvideo

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Look is what a video file holds, its size that of the picture held upright.
type Look struct {
	Duration      time.Duration
	Width, Height int
	FPS           float64
	Audio         bool
}

// Piece names a piece of a video and how to encode it: the pictures from From
// up to To, and the sound from sample AudioFrom up to AudioTo, at 48 kHz.
type Piece struct {
	From, To           time.Duration
	Width, Height, FPS int
	VideoBps           int
	AudioFrom, AudioTo int64
	AudioBps           int
}

// Made is an encoded piece: an MP4 file of H.264 without reordered pictures and
// AAC in stereo at 48 kHz.
type Made struct {
	MP4 []byte
	// First is when the first picture shows, in the video.
	First time.Duration
	// AudioDelay is how many samples the encoder put before the sound.
	AudioDelay int
}

// Maker decodes and encodes videos.
type Maker interface {
	Look(ctx context.Context, path string) (Look, error)
	Make(ctx context.Context, path string, piece Piece) (Made, error)
}

// Size is a lighter size a video is offered in.
type Size struct {
	Name          string
	Width, Height int
	VideoBps      int
}

const (
	// pieceTime is how much of a video a piece holds. Every picture rate up to
	// 30 divides it, so that pieces meet without a gap.
	pieceTime = 4 * time.Second
	maxFPS    = 30
	// audioBps is the least that the encoders of both systems offer.
	audioBps = 96_000
)

// Bps is what the line has to carry for a video of this size, with sound and
// packing.
func (s Size) Bps() int { return (s.VideoBps + audioBps) * 107 / 100 }

// Sizes returns the sizes worth offering for a video of bytes, the best first:
// none for one that is light already.
func (l Look) Sizes(bytes int64) []Size {
	if l.Duration <= 0 || l.Width <= 0 || l.Height <= 0 {
		return nil
	}
	own := float64(bytes) * 8 / l.Duration.Seconds()
	var sizes []Size
	for _, s := range []Size{
		{Name: "720p", Width: 1280, Height: 720, VideoBps: 900_000},
		{Name: "360p", Width: 640, Height: 360, VideoBps: 300_000},
	} {
		if own < 1.3*float64(s.Bps()) {
			continue
		}
		s.Width, s.Height = fit(l.Width, l.Height, s.Width, s.Height)
		sizes = append(sizes, s)
	}
	return sizes
}

// fit returns the size of a w by h picture within a box that turns with it.
// Encoders take even sizes only, and nothing is made larger.
func fit(w, h, long, short int) (int, int) {
	scale := min(1, float64(long)/float64(max(w, h)), float64(short)/float64(min(w, h)))
	even := func(n int) int { return max(16, int(math.Round(float64(n)*scale/2))*2) }
	return even(w), even(h)
}

func (l Look) pieces() int {
	return int((l.Duration + pieceTime - 1) / pieceTime)
}

func (l Look) piece(s Size, i int) Piece {
	from := time.Duration(i) * pieceTime
	p := Piece{
		From: from, To: min(from+pieceTime, l.Duration),
		Width: s.Width, Height: s.Height, VideoBps: s.VideoBps,
		FPS: maxFPS,
	}
	if l.FPS > 0 {
		p.FPS = max(1, min(maxFPS, int(math.Round(l.FPS))))
	}
	if l.Audio {
		// The encoder starts a few packets early: what it makes of its first
		// ones is not the sound yet, and is left out.
		first := samples(p.From) / packetSamples
		p.AudioFrom = max(0, first-4) * packetSamples
		p.AudioTo = samples(p.To) + 4*packetSamples
		p.AudioBps = audioBps
	}
	return p
}

func samples(at time.Duration) int64 {
	return int64(at) * sampleRate / int64(time.Second)
}

// Master is the playlist of all sizes. A line known to carry less than the best
// size starts with the one below it; the player changes over by itself.
func Master(sizes []Size, lineBps int) string {
	first := 0
	for lineBps > 0 && first < len(sizes)-1 && sizes[first].Bps() > lineBps {
		first++
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	for i := range sizes {
		s := sizes[(first+i)%len(sizes)]
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d\n%s.m3u8\n", s.Bps(), s.Width, s.Height, s.Name)
	}
	return b.String()
}

// Playlist is the playlist of one size.
func (l Look) Playlist(s Size) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n",
		int(pieceTime/time.Second))
	for i := range l.pieces() {
		p := l.piece(s, i)
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%s-%d.ts\n", (p.To - p.From).Seconds(), s.Name, i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// ParsePart reads what a playlist names: size for a playlist, and with a piece
// number for a piece, else -1.
func ParsePart(part string) (size string, piece int, ok bool) {
	if size, ok = strings.CutSuffix(part, ".m3u8"); ok {
		return size, -1, true
	}
	name, ok := strings.CutSuffix(part, ".ts")
	if !ok {
		return "", 0, false
	}
	size, number, ok := strings.Cut(name, "-")
	piece, err := strconv.Atoi(number)
	return size, piece, ok && err == nil && piece >= 0
}
