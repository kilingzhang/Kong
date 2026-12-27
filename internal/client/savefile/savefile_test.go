package savefile

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/kongrpc"
)

func bytesOf(s string) Source {
	return FromBytes(func() ([]byte, error) { return []byte(s), nil })
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestACopyNeverTakesTheNameOfAnotherFile(t *testing.T) {
	dir := t.TempDir()
	for i, want := range []string{"photo.png", "photo 2.png", "photo 3.png"} {
		path, err := Copy{Source: bytesOf(want), Dir: dir, Name: "photo.png"}.Make(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(path) != want {
			t.Fatalf("copy %d is called %q, want %q", i+1, filepath.Base(path), want)
		}
	}
	for _, name := range []string{"photo.png", "photo 2.png", "photo 3.png"} {
		if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != name {
			t.Fatalf("%s holds %q", name, got)
		}
	}
}

func TestNothingIsLeftOfACopyThatFails(t *testing.T) {
	broken := errors.New("the road broke")
	stop, cancel := context.WithCancel(context.Background())
	for name, c := range map[string]struct {
		ctx  context.Context
		from Source
		want error
	}{
		"broken": {context.Background(), func(_ context.Context, begin func(int64) error, dst io.Writer) error {
			_ = begin(10)
			_, _ = dst.Write([]byte("half"))
			return broken
		}, broken},
		"canceled": {stop, func(_ context.Context, begin func(int64) error, dst io.Writer) error {
			_ = begin(10)
			_, _ = dst.Write([]byte("half"))
			cancel()
			_, err := dst.Write([]byte("more"))
			return err
		}, context.Canceled},
		"short": {context.Background(), FromComputer(func(_ context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
			sent := kongrpc.FileSent{Size: 10}
			if err := ask.Begin(sent); err != nil {
				return sent, err
			}
			_, _ = dst.Write([]byte("half"))
			sent.Written = 4
			return sent, nil
		}, "/a"), io.ErrUnexpectedEOF},
	} {
		dir := t.TempDir()
		if _, err := (Copy{Source: c.from, Dir: dir, Name: "a.txt"}).Make(c.ctx); !errors.Is(err, c.want) {
			t.Fatalf("%s: err = %v, want %v", name, err, c.want)
		}
		if left := filesIn(t, dir); len(left) != 0 {
			t.Fatalf("%s: left behind %v", name, left)
		}
	}
}

func TestAFileThatChangesOnItsWayIsReadAgain(t *testing.T) {
	asked := 0
	from := FromComputer(func(_ context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
		asked++
		text := "the old and longer text"
		if asked == 2 {
			text = "new text"
		}
		sent := kongrpc.FileSent{Size: int64(len(text)), Written: int64(len(text))}
		if err := ask.Begin(sent); err != nil {
			return sent, err
		}
		_, _ = io.WriteString(dst, text)
		if asked == 1 {
			return sent, kongrpc.ErrFileChanged
		}
		return sent, nil
	}, "/a")
	var done, size int64
	path, err := Copy{Source: from, Dir: t.TempDir(), Name: "a.txt", Arrived: func(d, s int64) { done, size = d, s }}.Make(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new text" || done != 8 || size != 8 {
		t.Fatalf("got %q, told %d of %d", got, done, size)
	}
}

func TestNamesThatEverySystemTakes(t *testing.T) {
	for in, want := range map[string]string{
		"photo.png":          "photo.png",
		"../../etc/passwd":   "passwd",
		`C:\Users\a\b.txt`:   "b.txt",
		"10:30 <draft>?.md":  "10_30 _draft__.md",
		"..":                 "file",
		"":                   "file",
		"notes. ":            "notes",
		"con.txt":            "_con.txt",
		".gitignore":         ".gitignore",
		"\u622a\u56fe 1.png": "\u622a\u56fe 1.png",
	} {
		if got := Name(in); got != want {
			t.Errorf("Name(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPassingFoldersGoAfterADay(t *testing.T) {
	root := filepath.Join(t.TempDir(), "saves")
	first, err := Passing(root, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Passing(root, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := len(filesIn(t, root)); n != 2 {
		t.Fatalf("%d folders, want both", n)
	}
	if _, err := Passing(root, time.Now().Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("the folder of the day before is still there")
	}
}
