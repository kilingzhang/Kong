//go:build darwin && !ios

package wsfsmount

import (
	"encoding/base64"
	"testing"
)

// companionRequests sends requests the way the extension does.
type companionRequests struct {
	t *testing.T
	fskitCompanions
}

func (c *companionRequests) send(req fskitBridgeReq, data string) (resp fskitBridgeResp, held bool, passed fskitBridgeReq) {
	req.DataB64 = base64.StdEncoding.EncodeToString([]byte(data))
	resp, held = c.answer(&req)
	return resp, held, req
}

func (c *companionRequests) must(req fskitBridgeReq, data string) fskitBridgeResp {
	c.t.Helper()
	resp, held, _ := c.send(req, data)
	if !held || !resp.OK {
		c.t.Fatalf("%s %s: kept back %v, answer %+v", req.Op, req.Path, held, resp)
	}
	return resp
}

func (c *companionRequests) content(path string) string {
	c.t.Helper()
	raw, err := base64.StdEncoding.DecodeString(c.must(fskitBridgeReq{Op: "read", Path: path, Length: 1 << 20}, "").DataB64)
	if err != nil {
		c.t.Fatal(err)
	}
	return string(raw)
}

func TestFSKitCompanionsStayInMemory(t *testing.T) {
	c := &companionRequests{t: t}
	attributes := string(fskitCompanionMagic) + "attributes"
	c.must(fskitBridgeReq{Op: "write", Path: "src/._a.txt", Create: true, Exclusive: true}, "")
	if resp, held, _ := c.send(fskitBridgeReq{Op: "write", Path: "src/._a.txt", Create: true, Exclusive: true}, ""); !held || resp.Errno != "EEXIST" {
		t.Fatalf("creating it twice: kept back %v, answer %+v", held, resp)
	}
	c.must(fskitBridgeReq{Op: "write", Path: "src/._a.txt"}, attributes)
	c.must(fskitBridgeReq{Op: "write", Path: "src/._a.txt", Offset: 20}, "end\x00\x00")
	want := attributes + string(make([]byte, 20-len(attributes))) + "end\x00\x00"
	if got := c.content("src/._a.txt"); got != want {
		t.Fatalf("reads %q, want %q", got, want)
	}
	if st := c.must(fskitBridgeReq{Op: "stat", Path: "src/._a.txt"}, "").Stat; st.Size != int64(len(want)) {
		t.Fatalf("shows %d bytes, want %d", st.Size, len(want))
	}
	c.must(fskitBridgeReq{Op: "truncate", Path: "src/._a.txt", Size: 4}, "")
	if got := c.content("src/._a.txt"); got != string(fskitCompanionMagic) {
		t.Fatalf("reads %q after it was cut short", got)
	}

	// It goes along with its file and with the folder of that file.
	c.must(fskitBridgeReq{Op: "rename", Path: "src/._a.txt", NewPath: "src/._b.txt"}, "")
	c.follow(fskitBridgeReq{Op: "rename", Path: "src", NewPath: "lib"})
	if got := c.content("lib/._b.txt"); got != string(fskitCompanionMagic) {
		t.Fatalf("reads %q after it was moved", got)
	}
	if _, held, _ := c.send(fskitBridgeReq{Op: "stat", Path: "src/._b.txt"}, ""); held {
		t.Fatal("the old name is still kept back")
	}
	c.follow(fskitBridgeReq{Op: "remove", Path: "lib"})
	if len(c.byPath) != 0 || c.bytes != 0 {
		t.Fatalf("%d companions with %d bytes are left over", len(c.byPath), c.bytes)
	}
}

func TestFSKitCompanionsLeaveOtherFilesToTheHost(t *testing.T) {
	c := &companionRequests{t: t}
	for _, req := range []fskitBridgeReq{
		{Op: "write", Path: "a.txt", Create: true},
		{Op: "write", Path: "._", Create: true},
		{Op: "stat", Path: "._on-the-host"},
		{Op: "read", Path: "._on-the-host", Length: 10},
		{Op: "remove", Path: "._on-the-host"},
	} {
		if _, held, _ := c.send(req, ""); held {
			t.Fatalf("%s %s was kept back", req.Op, req.Path)
		}
	}
	// A program may choose such a name for a file of its own.
	mode := uint32(0o600)
	c.must(fskitBridgeReq{Op: "write", Path: "._own", Create: true, Mode: &mode}, "")
	_, held, passed := c.send(fskitBridgeReq{Op: "write", Path: "._own"}, "plain text")
	if held || !passed.Create || passed.Mode == nil || *passed.Mode != mode {
		t.Fatalf("kept back %v, request for the host %+v, want it to create the file with its mode", held, passed)
	}
	if len(c.byPath) != 0 || c.bytes != 0 {
		t.Fatalf("%d companions with %d bytes are left over", len(c.byPath), c.bytes)
	}
}

func TestFSKitCompanionsAreBounded(t *testing.T) {
	c := &companionRequests{t: t}
	c.must(fskitBridgeReq{Op: "write", Path: "._a", Create: true}, "")
	if resp, held, _ := c.send(fskitBridgeReq{Op: "write", Path: "._a", Offset: fskitCompanionMaxSize}, "x"); !held || resp.Errno != "EFBIG" {
		t.Fatalf("writing past the largest size: kept back %v, answer %+v", held, resp)
	}
	if resp, held, _ := c.send(fskitBridgeReq{Op: "truncate", Path: "._a", Size: fskitCompanionMaxSize + 1}, ""); !held || resp.Errno != "EFBIG" {
		t.Fatalf("growing past the largest size: kept back %v, answer %+v", held, resp)
	}
	c.bytes = fskitCompanionMaxBytes
	if resp, held, _ := c.send(fskitBridgeReq{Op: "write", Path: "._b", Create: true}, ""); !held || resp.Errno != "ENOSPC" {
		t.Fatalf("creating one without room: kept back %v, answer %+v", held, resp)
	}
}
