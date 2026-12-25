//go:build !ios && !android

package wsfsclient

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/kongproto"
)

func fileAt(name string, size, at int64) kongproto.WSFSDirEntry {
	return kongproto.WSFSDirEntry{Name: name, Stat: kongproto.WSFSStat{Name: name, Kind: kongproto.WSFSKindFile, Size: size, ModTimeUnixMs: at}}
}

func folderAt(name string, at int64) kongproto.WSFSDirEntry {
	return kongproto.WSFSDirEntry{Name: name, Stat: kongproto.WSFSStat{Name: name, Kind: kongproto.WSFSKindDir, ModTimeUnixMs: at}}
}

// newKeptCache holds a project whose host reports every change of it.
func newKeptCache() *Cache {
	c := NewCache(0)
	c.SetTTLs(osMountCacheTTL, osMountCacheTTL)
	c.HeardReports()
	promised := answer{gen: 10, reported: true}
	c.PutDir("", ".", []kongproto.WSFSDirEntry{folderAt("node_modules", 1), folderAt("src", 1)}, promised)
	c.PutDir("", "src", []kongproto.WSFSDirEntry{fileAt("a.go", 1, 1), fileAt("b.go", 1, 1)}, promised)
	c.PutPage("", "src/a.go", 0, []byte("a"), fileAt("a.go", 1, 1).Stat, answer{gen: 10})
	return c
}

func (c *Cache) knows(p string) (exists, known bool) {
	_, missing, known := c.GetStat("", p)
	return known && !missing, known
}

func TestCopiesLastAsLongAsTheHostIsHeard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newKeptCache()
		for range 100 {
			time.Sleep(5 * time.Second)
			c.HeardReports()
		}
		if _, ok := c.GetDir("", "src"); !ok || !c.HasPage("", "src/a.go", 0) {
			t.Error("copies of a host that is heard were given up")
		}
		if exists, known := c.knows("src/none.go"); exists || !known {
			t.Error("the listing does not answer for a file that is not there")
		}
		if _, known := c.knows("node_modules"); known {
			t.Error("the date of a folder nobody reports on was kept")
		}
		time.Sleep(reportSilence + time.Second)
		if _, ok := c.GetDir("", "src"); ok || c.HasPage("", "src/a.go", 0) {
			t.Error("copies were used after the host fell silent")
		}
		if _, known := c.knows("src/a.go"); known {
			t.Error("a lookup was answered after the host fell silent")
		}
	})
}

func TestAHostThatPromisesNothingIsAskedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewCache(0)
		c.SetTTLs(osMountCacheTTL, osMountCacheTTL)
		c.PutDir("", "src", []kongproto.WSFSDirEntry{fileAt("a.go", 1, 1)}, answer{gen: 10})
		if _, known := c.knows("src/none.go"); known {
			t.Error("a listing without the promise answered for a missing file")
		}
		time.Sleep(osMountCacheTTL + time.Second)
		c.HeardReports()
		if _, known := c.knows("src/a.go"); known {
			t.Error("a copy without the promise outlived its time")
		}
	})
}

func TestReportsCorrectWhatIsKept(t *testing.T) {
	c := newKeptCache()
	stat := fileAt("a.go", 5, 2).Stat
	c.Reported([]string{"src/a.go", "src/c.go", "src/b.go"}, []kongproto.WSFSChangedStat{
		{Path: "src/a.go", Stat: &stat}, {Path: "src/b.go"}, {Path: "src/c.go", Stat: &stat},
		{Path: "src", Stat: &kongproto.WSFSStat{Kind: kongproto.WSFSKindDir, ModTimeUnixMs: 9}, Folder: true},
	}, 11)
	entries, ok := c.GetDir("", "src")
	if !ok || len(entries) != 2 || entries[0].Name != "a.go" || entries[0].Stat.Size != 5 || entries[1].Name != "c.go" {
		t.Fatalf("the listing is %+v, %v", entries, ok)
	}
	if c.HasPage("", "src/a.go", 0) {
		t.Error("the text of the changed file was kept")
	}
	if exists, known := c.knows("src/b.go"); exists || !known {
		t.Error("the deleted file is not known to be gone")
	}
	if st, _, ok := c.GetStat("", "src"); !ok || st.ModTimeUnixMs != 9 {
		t.Errorf("the folder is %+v, %v", st, ok)
	}
	// A path without its new state is asked for again.
	c.Reported([]string{"src/a.go"}, nil, 12)
	if _, known := c.knows("src/a.go"); known {
		t.Error("a file that changed in an unknown way is still answered from the copy")
	}
}

// Reports and replies come on streams of their own. Whichever arrives last, the
// later change counts.
func TestAnOlderReplyDoesNotUndoANewerReport(t *testing.T) {
	stat := fileAt("a.go", 5, 2).Stat
	c := newKeptCache()
	c.Reported([]string{"src/a.go"}, []kongproto.WSFSChangedStat{{Path: "src/a.go", Stat: &stat}}, 12)
	c.Removed("", "src/a.go", 11)
	if exists, known := c.knows("src/a.go"); known && !exists {
		t.Error("the reply to an earlier removal hid the file that was made after it")
	}
	c = newKeptCache()
	c.Removed("", "src/a.go", 12)
	c.Reported([]string{"src/a.go"}, []kongproto.WSFSChangedStat{{Path: "src/a.go", Stat: &stat}}, 11)
	if exists, _ := c.knows("src/a.go"); exists {
		t.Error("the report of an earlier change brought a removed file back")
	}
}

// The listing of a new folder can arrive before the report that there is one. When
// the folder is gone again by then, that is all the report says.
func TestNothingIsLeftOfAFolderThatCameAndWent(t *testing.T) {
	c := newKeptCache()
	c.PutDir("", "new", []kongproto.WSFSDirEntry{fileAt("a.go", 1, 1), folderAt("deep", 1)}, answer{asked: c.Clock(), gen: 11, reported: true})
	c.PutDir("", "new/deep", []kongproto.WSFSDirEntry{fileAt("b.go", 1, 1)}, answer{asked: c.Clock(), gen: 11, reported: true})
	c.Reported([]string{"new"}, []kongproto.WSFSChangedStat{{Path: "new"}}, 12)
	for _, p := range []string{"new", "new/a.go", "new/deep", "new/deep/b.go"} {
		if exists, _ := c.knows(p); exists {
			t.Errorf("%s is still there", p)
		}
	}
	checkCacheIndexes(t, c)
}

func TestAChangeElsewhereDoesNotSpoilAnAnswer(t *testing.T) {
	c := newKeptCache()
	asked := c.Clock()
	stat := fileAt("b.go", 7, 3).Stat
	c.Reported([]string{"src/b.go"}, []kongproto.WSFSChangedStat{{Path: "src/b.go", Stat: &stat}}, 11)
	c.PutPage("", "lib/x.go", 0, []byte("x"), fileAt("x.go", 1, 1).Stat, answer{asked: asked, gen: 10})
	if !c.HasPage("", "lib/x.go", 0) {
		t.Error("a change of another file kept the answer out")
	}
	c.PutPage("", "src/b.go", 0, []byte("b"), fileAt("b.go", 1, 1).Stat, answer{asked: asked, gen: 10})
	if c.HasPage("", "src/b.go", 0) {
		t.Error("an answer older than the change was kept")
	}
	c.PutDir("", "src", []kongproto.WSFSDirEntry{fileAt("b.go", 1, 1)}, answer{asked: asked, gen: 10, reported: true})
	if entries, _ := c.GetDir("", "src"); len(entries) != 2 {
		t.Error("a listing older than the change replaced the newer one")
	}
}

// Windows and macOS open a file under other spellings than its own.
func TestAnotherSpellingIsNotTakenForMissing(t *testing.T) {
	c := newKeptCache()
	for _, p := range []string{"src/A.GO", "src/a~1.go", "src/b.go.", "src/b.go:zone", "src/é.go"} {
		if _, known := c.knows(p); known {
			t.Errorf("%s was answered from the listing", p)
		}
	}
	c.SetExactNames(true)
	if exists, known := c.knows("src/A.GO"); exists || !known {
		t.Error("a host with exact names was not trusted")
	}
	// What the host answered under another spelling is not reported under it.
	c.SetExactNames(false)
	c.PutStat("", "src/A.GO", fileAt("a.go", 1, 1).Stat, false)
	if c.stats[normCacheKey("", "src/A.GO")].reported {
		t.Error("the other spelling is kept as if it was reported")
	}
}

// lostReply carries out a write and loses the answer.
type lostReply struct {
	*mockWSFSTransport
	lose bool
}

func (l *lostReply) Call(ctx context.Context, method string, in, out any) error {
	err := l.mockWSFSTransport.Call(ctx, method, in, out)
	if method == "wsfs.remove" && l.lose {
		return errors.New("the road broke")
	}
	return err
}

func TestAChangeWithoutAReplyIsLookedUp(t *testing.T) {
	host := &lostReply{mockWSFSTransport: newMockWSFSTransport(), lose: true}
	host.files["a.go"] = []byte("a")
	c := New(Options{Attachment: kongproto.WorkspaceAttachment{AttachmentID: "att-1"}, Transport: host})
	defer c.Close(false)
	c.TuneForOSMount()
	c.cache.PutDir("", ".", []kongproto.WSFSDirEntry{fileAt("a.go", 1, 1)}, answer{gen: 1, reported: true})
	c.cache.HeardReports()
	if err := c.Remove(t.Context(), "a.go", false); err == nil {
		t.Fatal("the reply was not lost")
	}
	if _, known := c.cache.knows("a.go"); known {
		t.Error("the file is answered from a copy after a change with an unknown end")
	}
	// The host may carry it out later still, and reports it as our own.
	c.cache.PutDir("", ".", []kongproto.WSFSDirEntry{fileAt("a.go", 1, 1)}, answer{gen: 1, reported: true})
	c.handleChangeEvent(kongproto.WSFSChangeEvent{Type: "changes", WorkspaceGen: 5, ChangedPaths: []string{"a.go"}, OriginAttachmentID: "att-1", OriginWriteSeq: 3})
	if _, known := c.cache.knows("a.go"); known {
		t.Error("the late change was taken for one whose reply arrived")
	}
}
