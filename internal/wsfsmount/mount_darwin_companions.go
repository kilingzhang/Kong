//go:build darwin && !ios

package wsfsmount

import (
	"bytes"
	"encoding/base64"
	"path"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// macOS keeps the extended attributes of a file on a volume without them in a
// companion file, named "._" and the name of the file. It writes one for
// nearly every file a program creates, to note which app made it. On the
// workspace host these would be stray files in the project, and each costs
// dozens of requests. They stay in memory here instead and go away with the
// mount, so a program that sets attributes works and the project stays clean.
//
// Only what macOS writes is kept back. A file with such a name that holds
// something else is the program's own and goes to the host, and so does every
// request for a companion the host already has.
type fskitCompanions struct {
	mu     sync.Mutex
	byPath map[string]*fskitCompanion
	bytes  int
}

type fskitCompanion struct {
	// data ends at the last byte that is not zero, because a companion is
	// mostly empty space; size is its length.
	data     []byte
	size     int64
	mode     uint32
	modified time.Time
	accessed time.Time
}

const (
	fskitCompanionPrefix = "._"
	// fskitCompanionMaxSize is the largest attribute data kept for one file.
	fskitCompanionMaxSize = 8 << 20
	// fskitCompanionMaxBytes bounds what all companions of a mount hold.
	fskitCompanionMaxBytes = 64 << 20
	// fskitCompanionOverhead is what an empty companion counts for.
	fskitCompanionOverhead = 256
)

// fskitCompanionMagic opens every companion macOS writes.
var fskitCompanionMagic = []byte{0x00, 0x05, 0x16, 0x07}

func isFSKitCompanion(virtualPath string) bool {
	base := path.Base(virtualPath)
	return strings.HasPrefix(base, fskitCompanionPrefix) && len(base) > len(fskitCompanionPrefix)
}

// answer replies to a request for a companion held in memory. It returns false
// for a request that belongs to the host. A program that fills a companion it
// created with something else than attributes gets a real file: the request is
// then changed to create it on the host.
func (c *fskitCompanions) answer(req *fskitBridgeReq) (fskitBridgeResp, bool) {
	if !isFSKitCompanion(req.Path) {
		return fskitBridgeResp{}, false
	}
	data, err := base64.StdEncoding.DecodeString(req.DataB64)
	if err != nil {
		return fskitBridgeResp{OK: false, Error: err.Error(), Errno: "EINVAL"}, true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	held := c.byPath[req.Path]
	if held == nil {
		if req.Op != "write" || !req.Create || len(data) > 0 {
			return fskitBridgeResp{}, false
		}
		if c.bytes+fskitCompanionOverhead > fskitCompanionMaxBytes {
			return fskitBridgeResp{OK: false, Error: "no room for more extended attributes", Errno: "ENOSPC"}, true
		}
		held = &fskitCompanion{mode: 0o644, modified: time.Now(), accessed: time.Now()}
		if req.Mode != nil && *req.Mode != 0 {
			held.mode = *req.Mode
		}
		if c.byPath == nil {
			c.byPath = make(map[string]*fskitCompanion)
		}
		c.byPath[req.Path] = held
		c.bytes += fskitCompanionOverhead
		return fskitBridgeResp{OK: true}, true
	}
	switch req.Op {
	case "stat":
		return fskitBridgeResp{OK: true, Stat: &kongproto.WSFSStat{
			Name: path.Base(req.Path), Kind: kongproto.WSFSKindFile, Size: held.size, Mode: held.mode,
			ModTimeUnixMs: held.modified.UnixMilli(), AccessTimeUnixMs: held.accessed.UnixMilli(),
		}}, true
	case "read":
		return fskitReadResp(held.read(req.Offset, req.Length)), true
	case "write":
		if req.Create && req.Exclusive {
			return fskitBridgeResp{OK: false, Error: "file exists", Errno: "EEXIST"}, true
		}
		if req.Truncate {
			c.resizeLocked(held, 0)
		}
		if held.size == 0 && req.Offset == 0 && len(data) > 0 && !bytes.HasPrefix(data, fskitCompanionMagic) {
			c.dropLocked(req.Path)
			req.Create, req.Mode = true, &held.mode
			return fskitBridgeResp{}, false
		}
		return c.writeLocked(held, req.Offset, data), true
	case "truncate":
		if req.Size > fskitCompanionMaxSize {
			return fskitBridgeResp{OK: false, Error: "extended attributes are too large", Errno: "EFBIG"}, true
		}
		c.resizeLocked(held, req.Size)
	case "setattr":
		if req.Mode != nil {
			held.mode = *req.Mode
		}
		if req.MtimeMs != nil {
			held.modified = time.UnixMilli(*req.MtimeMs)
		}
		if req.AtimeMs != nil {
			held.accessed = time.UnixMilli(*req.AtimeMs)
		}
	case "rename":
		if !isFSKitCompanion(req.NewPath) {
			// A program that moves one to an ordinary name copies it then.
			return fskitBridgeResp{OK: false, Error: "extended attributes have no file to rename", Errno: "EXDEV"}, true
		}
		c.dropLocked(req.NewPath)
		delete(c.byPath, req.Path)
		c.byPath[req.NewPath] = held
	case "remove":
		c.dropLocked(req.Path)
	default:
		return fskitBridgeResp{OK: false, Error: "not a directory", Errno: "ENOTDIR"}, true
	}
	return fskitBridgeResp{OK: true}, true
}

func (h *fskitCompanion) read(offset int64, length int) []byte {
	if offset < 0 || offset >= h.size || length <= 0 {
		return nil
	}
	out := make([]byte, min(int64(length), h.size-offset))
	if offset < int64(len(h.data)) {
		copy(out, h.data[offset:])
	}
	return out
}

func (c *fskitCompanions) writeLocked(held *fskitCompanion, offset int64, data []byte) fskitBridgeResp {
	end := offset + int64(len(data))
	if offset < 0 || end > fskitCompanionMaxSize {
		return fskitBridgeResp{OK: false, Error: "extended attributes are too large", Errno: "EFBIG"}
	}
	whole := make([]byte, max(int64(len(held.data)), end))
	copy(whole, held.data)
	copy(whole[offset:], data)
	whole = bytes.TrimRight(whole, "\x00")
	if c.bytes+len(whole)-len(held.data) > fskitCompanionMaxBytes {
		return fskitBridgeResp{OK: false, Error: "no room for more extended attributes", Errno: "ENOSPC"}
	}
	c.bytes += len(whole) - len(held.data)
	held.data = bytes.Clone(whole)
	held.size = max(held.size, end)
	held.modified = time.Now()
	return fskitBridgeResp{OK: true}
}

func (c *fskitCompanions) resizeLocked(held *fskitCompanion, size int64) {
	if size < int64(len(held.data)) {
		kept := bytes.Clone(bytes.TrimRight(held.data[:size], "\x00"))
		c.bytes += len(kept) - len(held.data)
		held.data = kept
	}
	held.size = size
	held.modified = time.Now()
}

func (c *fskitCompanions) dropLocked(virtualPath string) {
	if held := c.byPath[virtualPath]; held != nil {
		c.bytes -= len(held.data) + fskitCompanionOverhead
		delete(c.byPath, virtualPath)
	}
}

// follow keeps the companions below a folder with it, after the host renamed
// or removed the folder.
func (c *fskitCompanions) follow(req fskitBridgeReq) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var below []string
	for virtualPath := range c.byPath {
		if strings.HasPrefix(virtualPath, req.Path+"/") {
			below = append(below, virtualPath)
		}
	}
	for _, virtualPath := range below {
		if req.Op == "remove" {
			c.dropLocked(virtualPath)
			continue
		}
		c.byPath[req.NewPath+strings.TrimPrefix(virtualPath, req.Path)] = c.byPath[virtualPath]
		delete(c.byPath, virtualPath)
	}
}
