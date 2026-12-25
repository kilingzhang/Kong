package filestore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"kong/internal/kongrpc"
)

// far is the computer that has a file.
type far struct {
	content []byte
	tag     string
	sent    int64
	asked   []kongrpc.FileAsk
	limit   int64 // the road breaks after so many bytes, 0 for never
}

func (f *far) fetch(_ context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
	f.asked = append(f.asked, ask)
	sent := kongrpc.FileSent{Tag: f.tag, Size: int64(len(f.content))}
	switch {
	case ask.Known == f.tag:
		sent.Unchanged = true
		return sent, nil
	case ask.Version != "" && ask.Version != f.tag:
		return sent, kongrpc.ErrFileChanged
	}
	if err := ask.Begin(sent); err != nil {
		return sent, err
	}
	part := f.content[min(ask.From, sent.Size):]
	if ask.First > 0 {
		part = part[:min(ask.First, int64(len(part)))]
	}
	var broke error
	if f.limit > 0 && int64(len(part)) > f.limit {
		part, broke = part[:f.limit], errors.New("the road broke")
	}
	n, err := dst.Write(part)
	sent.Written = int64(n)
	f.sent += sent.Written
	return sent, errors.Join(err, broke)
}

func some(n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(r.Uint32())
	}
	return out
}

func testStore(t *testing.T, dir string) *Store {
	s := New(dir, Limits{Bytes: 1 << 30, Files: 1000})
	s.after = func(time.Duration, func()) {} // Flush writes
	return s
}

func read(t *testing.T, s *Store, f *far, ask kongrpc.FileAsk) []byte {
	t.Helper()
	var got bytes.Buffer
	sent, err := s.Read(t.Context(), Key{Node: "n", Path: "/film.mp4"}, ask, &got, f.fetch)
	if err != nil {
		t.Fatalf("%+v: %v", ask, err)
	}
	if sent.Written != int64(got.Len()) || sent.Tag != f.tag || sent.Size != int64(len(f.content)) {
		t.Fatalf("%+v: %d bytes came, and it says %+v", ask, got.Len(), sent)
	}
	return got.Bytes()
}

func TestAnyOrderOfPartsIsTheFile(t *testing.T) {
	const size = 1 << 20
	f, dir := &far{content: some(size, 1), tag: "v1"}, t.TempDir()
	s, r := testStore(t, dir), rand.New(rand.NewPCG(2, 2))
	for i := range 300 {
		if i%40 == 0 { // the app starts anew
			s.Flush()
			s = testStore(t, dir)
		}
		if i == 150 {
			f.content, f.tag = some(size-5000, 3), "v2"
		}
		ask := kongrpc.FileAsk{From: r.Int64N(size), First: r.Int64N(50_000)}
		if i%50 == 49 {
			ask.First = 0
		}
		from := min(ask.From, int64(len(f.content)))
		want := f.content[from:]
		if ask.First > 0 {
			want = want[:min(ask.First, int64(len(want)))]
		}
		if got := read(t, s, f, ask); !bytes.Equal(got, want) {
			t.Fatalf("read %d: %+v brings the wrong bytes", i, ask)
		}
	}
	read(t, s, f, kongrpc.FileAsk{})
	before := f.sent
	if got := read(t, s, f, kongrpc.FileAsk{}); !bytes.Equal(got, f.content) || f.sent != before {
		t.Fatalf("%d bytes came again", f.sent-before)
	}
}

func TestWhatArrivedBeforeTheRoadBrokeIsKept(t *testing.T) {
	f, dir := &far{content: some(500_000, 1), tag: "v1", limit: 200_000}, t.TempDir()
	s := testStore(t, dir)
	if _, err := s.Read(t.Context(), Key{Node: "n", Path: "/film.mp4"}, kongrpc.FileAsk{}, io.Discard, f.fetch); err == nil {
		t.Fatal("no error")
	}
	s.Flush()
	f.limit, f.sent = 0, 0
	s = testStore(t, dir)
	if got := read(t, s, f, kongrpc.FileAsk{}); !bytes.Equal(got, f.content) || f.sent != 300_000 {
		t.Fatalf("%d bytes came, want the 300000 missing", f.sent)
	}
	if parts := s.Held(Key{Node: "n", Path: "/film.mp4"}); !slices.Equal(parts, []Part{{0, 500_000}}) {
		t.Fatalf("held %v", parts)
	}
}

func TestWholeFileOfAKnownVersionNeedsNobody(t *testing.T) {
	f := &far{content: some(100_000, 1), tag: "v1"}
	s := testStore(t, t.TempDir())
	read(t, s, f, kongrpc.FileAsk{})
	asked := len(f.asked)
	if got := read(t, s, f, kongrpc.FileAsk{From: 500, First: 100, Version: "v1"}); !bytes.Equal(got, f.content[500:600]) || len(f.asked) != asked {
		t.Fatal("a part that is here was asked for")
	}
	f.tag = "v2"
	if _, err := s.Read(t.Context(), Key{Node: "n", Path: "/film.mp4"}, kongrpc.FileAsk{Version: "v0"}, io.Discard, f.fetch); !errors.Is(err, kongrpc.ErrFileChanged) {
		t.Fatalf("err = %v", err)
	}
}

// The system may empty the folder of an app whenever it needs room.
func TestContentThatWasDeletedComesAgain(t *testing.T) {
	f, dir := &far{content: some(300_000, 1), tag: "v1"}, t.TempDir()
	s := testStore(t, dir)
	for _, ask := range []kongrpc.FileAsk{{}, {From: 250_000}} {
		read(t, s, f, kongrpc.FileAsk{First: 100_000})
		s.Flush()
		data, _ := filepath.Glob(filepath.Join(dir, "*.mp4"))
		if len(data) != 1 {
			t.Fatalf("%v", data)
		}
		if err := os.Remove(data[0]); err != nil {
			t.Fatal(err)
		}
		read(t, s, f, ask)
		if got := read(t, s, f, kongrpc.FileAsk{}); !bytes.Equal(got, f.content) {
			t.Fatal("the file has holes")
		}
	}
}

func TestLongestUnusedGoesFirst(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	s.limits = Limits{Bytes: 250_000, Files: 100}
	key := func(i int) Key { return Key{Node: "n", Path: "/" + string(rune('a'+i)), Form: "picture"} }
	for i := range 4 {
		s.Keep(key(i), "v1", nil, some(80_000, uint64(i)))
		s.Flush()
		old := time.Now().Add(time.Duration(i-10) * time.Hour)
		_ = os.Chtimes(filepath.Join(dir, key(i).name()+noteExt), old, old)
	}
	stray := filepath.Join(dir, "left.data")
	_ = os.WriteFile(stray, []byte("x"), 0o600)
	_ = os.Chtimes(stray, time.Unix(1, 0), time.Unix(1, 0))
	s.Tidy()
	s = testStore(t, dir)
	for i := range 4 {
		if tag, content := s.Kept(key(i), nil); (tag != "") != (i > 0) || i > 0 && !bytes.Equal(content, some(80_000, uint64(i))) {
			t.Errorf("file %d: %q, %d bytes", i, tag, len(content))
		}
	}
	if _, err := os.Stat(stray); err == nil {
		t.Error("what nobody knows of stays")
	}
}

func TestLessRoomAndClearing(t *testing.T) {
	const size = 100_000
	s := testStore(t, t.TempDir())
	want := func(bytes int64, names ...string) {
		t.Helper()
		if got := s.Used(); got != bytes {
			t.Fatalf("%d bytes are kept, want %d", got, bytes)
		}
		for _, name := range names {
			if len(s.Held(Key{Path: name})) == 0 {
				t.Fatalf("%s is gone", name)
			}
		}
	}
	keep := func(name string, ago time.Duration) {
		key := Key{Path: name}
		s.Keep(key, "v1", nil, some(size, 1))
		s.Flush()
		used := time.Now().Add(-ago)
		if err := os.Chtimes(filepath.Join(s.dir, key.name()+noteExt), used, used); err != nil {
			t.Fatal(err)
		}
	}
	keep("/old", 3*time.Hour)
	keep("/mid", 2*time.Hour)
	keep("/new", time.Hour)
	want(3 * size)

	s.SetLimits(Limits{Bytes: 2 * size, Files: 100})
	s.Tidy()
	want(2*size, "/mid", "/new")

	// Not even one file may stay that is more than there is room for.
	s.SetLimits(Limits{Bytes: size / 2, Files: 100})
	s.Tidy()
	want(0)

	s.SetLimits(Limits{Bytes: 1 << 30, Files: 100})
	keep("/a", 0)
	// A file that is arriving goes too, and does not come back by half.
	w := s.writer(Key{Path: "/b"}, "v1", size, 0)
	_, _ = w.Write(some(1000, 2))
	s.Clear()
	_, _ = w.Write(some(1000, 2))
	w.close()
	s.Flush()
	want(0)
	if left, _ := os.ReadDir(s.dir); len(left) != 0 {
		t.Fatalf("%d files are left", len(left))
	}
	keep("/a", 0)
	want(size, "/a")
}
