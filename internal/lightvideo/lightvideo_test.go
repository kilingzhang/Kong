package lightvideo

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func names(sizes []Size) string {
	var out []string
	for _, s := range sizes {
		out = append(out, s.Name)
	}
	return strings.Join(out, " ")
}

func TestSizesAreOfferedOnlyWhereTheySaveSomething(t *testing.T) {
	look := Look{Duration: 100 * time.Second, Width: 1920, Height: 1080, FPS: 30}
	rate := func(bps int64) int64 { return bps * 100 / 8 }
	for _, tc := range []struct {
		bps  int64
		want string
	}{{6_700_000, "720p 360p"}, {1_000_000, "360p"}, {400_000, ""}} {
		if got := names(look.Sizes(rate(tc.bps))); got != tc.want {
			t.Errorf("at %d bit/s: %q, want %q", tc.bps, got, tc.want)
		}
	}
	if got := (Look{Width: 1920, Height: 1080}).Sizes(1 << 30); got != nil {
		t.Errorf("a video of unknown length is offered in %v", got)
	}
	for _, tc := range []struct{ w, h, wantW, wantH int }{
		{1920, 1080, 1280, 720},
		{1080, 1920, 720, 1280}, // upright
		{3840, 1080, 1280, 360},
		{500, 301, 500, 302}, // never larger, and even
	} {
		look.Width, look.Height = tc.w, tc.h
		if s := look.Sizes(1 << 30)[0]; s.Width != tc.wantW || s.Height != tc.wantH {
			t.Errorf("%dx%d becomes %dx%d, want %dx%d", tc.w, tc.h, s.Width, s.Height, tc.wantW, tc.wantH)
		}
	}
}

func TestPlaylists(t *testing.T) {
	look := Look{Duration: 9500 * time.Millisecond, Width: 1920, Height: 1080, FPS: 30}
	sizes := look.Sizes(1 << 30)
	first := func(line int) string {
		for _, row := range strings.Split(Master(sizes, line), "\n") {
			if strings.HasSuffix(row, ".m3u8") {
				return row
			}
		}
		return ""
	}
	if got := first(0); got != "720p.m3u8" {
		t.Errorf("an unknown line starts with %q", got)
	}
	if got := first(600_000); got != "360p.m3u8" {
		t.Errorf("a line of 600 kbit/s starts with %q", got)
	}
	if got := first(50_000); got != "360p.m3u8" {
		t.Errorf("a line too slow for all starts with %q", got)
	}
	list := look.Playlist(sizes[0])
	for _, want := range []string{"#EXTINF:4.000,\n720p-0.ts", "#EXTINF:1.500,\n720p-2.ts", "#EXT-X-ENDLIST"} {
		if !strings.Contains(list, want) {
			t.Errorf("the playlist has no %q:\n%s", want, list)
		}
	}
	for _, tc := range []struct {
		part  string
		size  string
		piece int
		ok    bool
	}{{"720p.m3u8", "720p", -1, true}, {"720p-12.ts", "720p", 12, true}, {"720p.ts", "", 0, false}, {"720p--1.ts", "", 0, false}, {"x", "", 0, false}} {
		size, piece, ok := ParsePart(tc.part)
		if ok != tc.ok || ok && (size != tc.size || piece != tc.piece) {
			t.Errorf("ParsePart(%q) = %q, %d, %v", tc.part, size, piece, ok)
		}
	}
}

func box(kind string, parts ...[]byte) []byte {
	body := bytes.Join(parts, nil)
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(body)+8)), kind...), body...)
}

func u32s(v ...uint32) []byte {
	var b []byte
	for _, n := range v {
		b = binary.BigEndian.AppendUint32(b, n)
	}
	return b
}

// testMP4 is a file as an encoder writes it, with the samples of each track in
// one chunk.
func testMP4(video, audio [][]byte, fps int) []byte {
	data := box("mdat", bytes.Join(video, nil), bytes.Join(audio, nil))
	trak := func(kind string, scale, step uint32, at int, entry []byte, samples [][]byte) []byte {
		sizes := u32s(0, 0, uint32(len(samples)))
		for _, s := range samples {
			sizes = append(sizes, u32s(uint32(len(s)))...)
		}
		return box("trak", box("mdia",
			box("mdhd", u32s(0, 0, 0, scale, 0, 0)),
			box("hdlr", u32s(0, 0), []byte(kind), make([]byte, 13)),
			box("minf", box("stbl",
				box("stsd", u32s(0, 1), entry),
				box("stts", u32s(0, 1, uint32(len(samples)), step)),
				box("stsz", sizes),
				box("stsc", u32s(0, 1, 1, uint32(len(samples)), 1)),
				box("stco", u32s(0, 1, uint32(at))),
			))))
	}
	avcC := box("avcC", []byte{1, 66, 0, 31, 0xff, 0xe1, 0, 2, 0x67, 1, 1, 0, 2, 0x68, 2})
	moov := box("moov",
		trak("vide", uint32(fps), 1, 8, box("avc1", make([]byte, 78), avcC), video),
		trak("soun", sampleRate, packetSamples, 8+len(bytes.Join(video, nil)), box("mp4a", make([]byte, 28)), audio))
	return append(data, moov...)
}

// testMaker makes pieces whose sound packets are all the same.
type testMaker struct {
	mu     sync.Mutex
	made   []time.Duration
	fail   error
	delay  int
	sounds int // bytes of a sound packet
}

func (m *testMaker) Look(context.Context, string) (Look, error) {
	return Look{Duration: 30 * time.Second, Width: 1920, Height: 1080, FPS: 30, Audio: true}, m.fail
}

func (m *testMaker) Make(_ context.Context, _ string, p Piece) (Made, error) {
	m.mu.Lock()
	m.made = append(m.made, p.From)
	fail := m.fail
	m.mu.Unlock()
	if fail != nil {
		return Made{}, fail
	}
	var video, audio [][]byte
	for i := range int((p.To - p.From) * time.Duration(p.FPS) / time.Second) {
		kind := byte(0x41)
		if i == 0 {
			kind = 0x65
		}
		nal := append([]byte{kind}, bytes.Repeat([]byte{0xaa}, 300+i)...)
		video = append(video, append(u32s(uint32(len(nal))), nal...))
	}
	for at := p.AudioFrom - int64(m.delay); at < p.AudioTo; at += packetSamples {
		audio = append(audio, bytes.Repeat([]byte{0x55}, m.sounds))
	}
	return Made{MP4: testMP4(video, audio, p.FPS), First: p.From, AudioDelay: m.delay}, nil
}

// streamOf reads a transport stream: when each unit shows, and that no packet
// is missing, starting from the counters of the piece before.
func streamOf(t *testing.T, b []byte, next map[int]byte) (at map[int][]int64) {
	t.Helper()
	if len(b) == 0 || len(b)%tsPacket != 0 {
		t.Fatalf("%d bytes are no packets", len(b))
	}
	at = map[int][]int64{}
	for ; len(b) > 0; b = b[tsPacket:] {
		id := int(b[1]&31)<<8 | int(b[2])
		if b[0] != 0x47 || b[3]&15 != next[id] {
			t.Fatalf("packet of %#x counts %d, want %d", id, b[3]&15, next[id])
		}
		next[id] = (next[id] + 1) & 15
		body := b[4:tsPacket]
		if b[3]&0x20 != 0 {
			body = body[1+body[0]:]
		}
		if b[1]&0x40 != 0 && (id == videoID || id == audioID) {
			p := body[9:]
			at[id] = append(at[id], int64(p[0]&0x0e)<<29|int64(p[1])<<22|int64(p[2]&0xfe)<<14|int64(p[3])<<7|int64(p[4])>>1)
		}
	}
	return at
}

func TestPiecesJoinWithoutASeam(t *testing.T) {
	for _, sounds := range []int{3, 40, 256} {
		m := &testMaker{delay: 2112, sounds: sounds}
		s := New(func() (Maker, error) { return m, nil })
		f := File{Path: "a.mp4", Tag: "1", Bytes: 1 << 30}
		next := map[int]byte{}
		var pictures, sound []int64
		for i := range 8 {
			data, err := s.Piece(t.Context(), f, "360p", i)
			if err != nil {
				t.Fatal(err)
			}
			at := streamOf(t, data, next)
			pictures, sound = append(pictures, at[videoID]...), append(sound, at[audioID]...)
		}
		if len(pictures) != 900 || pictures[0] != clockStart {
			t.Fatalf("%d pictures from %d, want 900 from %d", len(pictures), pictures[0], clockStart)
		}
		for i := 1; i < len(pictures); i++ {
			if pictures[i]-pictures[i-1] != clock/30 {
				t.Fatalf("picture %d shows %d after the one before", i, pictures[i]-pictures[i-1])
			}
		}
		for i := 1; i < len(sound); i++ {
			// Units hold 6 to 11 packets of 1920 ticks.
			if d := sound[i] - sound[i-1]; d%1920 != 0 || d < 6*1920 || d > 11*1920 {
				t.Fatalf("sound unit %d starts %d after the one before", i, d)
			}
		}
	}
}

func TestServiceMakesAPieceOnceAndWorksAhead(t *testing.T) {
	m := &testMaker{sounds: 20}
	s := New(func() (Maker, error) { return m, nil })
	f := File{Path: "a.mp4", Tag: "1", Bytes: 1 << 30}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := s.Piece(t.Context(), f, "720p", 1); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for i := 2; i <= 4; i++ { // what it works ahead on
		s.mu.Lock()
		work := s.pieces[pieceKey{f, "720p", i}]
		s.mu.Unlock()
		if work == nil {
			t.Fatalf("nobody works on piece %d", i)
		}
		<-work.done
	}
	m.mu.Lock()
	slices.Sort(m.made)
	if want := []time.Duration{4e9, 8e9, 12e9, 16e9}; !slices.Equal(m.made, want) {
		t.Errorf("made the pieces at %v, want %v", m.made, want)
	}
	m.mu.Unlock()
	for _, bad := range []struct {
		size string
		i    int
	}{{"720p", 8}, {"720p", -1}, {"1080p", 0}} {
		if _, err := s.Piece(t.Context(), f, bad.size, bad.i); !errors.Is(err, ErrNoSuchPart) {
			t.Errorf("piece %d of %s: %v", bad.i, bad.size, err)
		}
	}
}

func TestAPieceThatFailedIsMadeAgain(t *testing.T) {
	m := &testMaker{sounds: 20}
	s := New(func() (Maker, error) { return m, nil })
	f := File{Path: "a.mp4", Tag: "1", Bytes: 1 << 30}
	if _, err := s.Look(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.fail = errors.New("busy")
	m.mu.Unlock()
	if _, err := s.Piece(t.Context(), f, "360p", 7); err == nil {
		t.Fatal("no error")
	}
	m.mu.Lock()
	m.fail = nil
	m.mu.Unlock()
	if _, err := s.Piece(t.Context(), f, "360p", 7); err != nil {
		t.Fatal(err)
	}
}

func TestABrokenFileIsAnError(t *testing.T) {
	good := testMP4([][]byte{{0, 0, 0, 1, 0x65}}, nil, 30)
	for n := range len(good) {
		_, _, _ = readMP4(good[:n]) // must not panic
	}
	if _, _, err := readMP4([]byte("no video at all")); err == nil {
		t.Error("no error")
	}
}
