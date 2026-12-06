//go:build !ios && !android

package servercli

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

type dockTileMeta struct {
	bundleID    string
	fileURL     string
	fileModDate int64
}

type rawDockTile struct {
	raw  []byte
	meta dockTileMeta
}

// pruneDockRecentAppsXML inspects an XML export of com.apple.dock and removes
// duplicate (or pinned-redundant) recent-apps entries for bundleID/appPath.
// When changed is true, the returned bytes are an XML plist <array> suitable
// for `defaults write com.apple.dock recent-apps`.
func pruneDockRecentAppsXML(plistXML []byte, bundleID, appPath string) ([]byte, bool, error) {
	persistent, recent, err := extractDockTileArrays(plistXML)
	if err != nil {
		return nil, false, err
	}
	if len(recent) == 0 {
		return nil, false, nil
	}

	cleanTarget := ""
	if strings.TrimSpace(appPath) != "" {
		cleanTarget = filepath.Clean(appPath)
	}
	matches := func(m dockTileMeta) bool {
		if bundleID != "" && strings.TrimSpace(m.bundleID) == bundleID {
			return true
		}
		if cleanTarget != "" {
			if p := fileURLPath(m.fileURL); p != "" && strings.EqualFold(p, cleanTarget) {
				return true
			}
		}
		return false
	}

	pinned := false
	for _, tile := range persistent {
		if matches(tile.meta) {
			pinned = true
			break
		}
	}

	var matchedIdx []int
	for i, tile := range recent {
		if matches(tile.meta) {
			matchedIdx = append(matchedIdx, i)
		}
	}
	if len(matchedIdx) == 0 || (!pinned && len(matchedIdx) <= 1) {
		return nil, false, nil
	}

	keepIdx := -1
	if !pinned {
		keepIdx = matchedIdx[0]
		for _, idx := range matchedIdx[1:] {
			if preferDockTile(recent[idx].meta, idx, recent[keepIdx].meta, keepIdx, cleanTarget) {
				keepIdx = idx
			}
		}
	}

	var buf bytes.Buffer
	buf.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	buf.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	buf.WriteString("<plist version=\"1.0\">\n<array>\n")
	for i, tile := range recent {
		if matches(tile.meta) && i != keepIdx {
			continue
		}
		buf.Write(tile.raw)
		buf.WriteByte('\n')
	}
	buf.WriteString("</array>\n</plist>\n")
	return buf.Bytes(), true, nil
}

func preferDockTile(cand dockTileMeta, candIdx int, cur dockTileMeta, curIdx int, cleanTarget string) bool {
	if cleanTarget != "" {
		candPathMatch := strings.EqualFold(fileURLPath(cand.fileURL), cleanTarget)
		curPathMatch := strings.EqualFold(fileURLPath(cur.fileURL), cleanTarget)
		if candPathMatch != curPathMatch {
			return candPathMatch
		}
	}
	if cand.fileModDate != cur.fileModDate {
		return cand.fileModDate > cur.fileModDate
	}
	return candIdx > curIdx
}

func fileURLPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "file") || u.Path == "" {
		return ""
	}
	return filepath.Clean(u.Path)
}

func extractDockTileArrays(data []byte) (persistent []rawDockTile, recent []rawDockTile, err error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	// Advance to top-level <dict> inside <plist>.
	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			return nil, nil, nil
		}
		if tErr != nil {
			return nil, nil, tErr
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "dict" {
			break
		}
	}

	var currentKey string
	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			break
		}
		if tErr != nil {
			return nil, nil, tErr
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == "dict" {
				return persistent, recent, nil
			}
		case xml.StartElement:
			if t.Name.Local == "key" {
				var k string
				if err := dec.DecodeElement(&k, &t); err != nil {
					return nil, nil, err
				}
				currentKey = k
				continue
			}
			if (currentKey == "persistent-apps" || currentKey == "recent-apps") && t.Name.Local == "array" {
				tiles, aErr := readDockTileArray(dec, data)
				if aErr != nil {
					return nil, nil, aErr
				}
				if currentKey == "persistent-apps" {
					persistent = tiles
				} else {
					recent = tiles
				}
			} else {
				if err := dec.Skip(); err != nil {
					return nil, nil, err
				}
			}
			currentKey = ""
		}
	}
	return persistent, recent, nil
}

func readDockTileArray(dec *xml.Decoder, data []byte) ([]rawDockTile, error) {
	var tiles []rawDockTile
	for {
		before := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == "array" {
				return tiles, nil
			}
		case xml.StartElement:
			if err := dec.Skip(); err != nil {
				return nil, err
			}
			after := dec.InputOffset()
			if t.Name.Local != "dict" {
				continue
			}
			rel := bytes.IndexByte(data[before:after], '<')
			if rel < 0 {
				return nil, fmt.Errorf("malformed dock tile dict")
			}
			raw := bytes.TrimSpace(data[before+int64(rel) : after])
			meta := parseDockTileMeta(raw)
			tiles = append(tiles, rawDockTile{raw: raw, meta: meta})
		}
	}
}

func parseDockTileMeta(rawDict []byte) dockTileMeta {
	dec := xml.NewDecoder(bytes.NewReader(rawDict))
	// Enter outer <dict>.
	for {
		tok, err := dec.Token()
		if err != nil {
			return dockTileMeta{}
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "dict" {
			break
		}
	}
	var currentKey string
	for {
		tok, err := dec.Token()
		if err != nil {
			return dockTileMeta{}
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == "dict" {
				return dockTileMeta{}
			}
		case xml.StartElement:
			if t.Name.Local == "key" {
				var k string
				if dec.DecodeElement(&k, &t) == nil {
					currentKey = k
				}
				continue
			}
			if currentKey == "tile-data" && t.Name.Local == "dict" {
				return parseTileDataDict(dec)
			}
			_ = dec.Skip()
			currentKey = ""
		}
	}
}

func parseTileDataDict(dec *xml.Decoder) dockTileMeta {
	var meta dockTileMeta
	var currentKey string
	for {
		tok, err := dec.Token()
		if err != nil {
			return meta
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == "dict" {
				return meta
			}
		case xml.StartElement:
			if t.Name.Local == "key" {
				var k string
				if dec.DecodeElement(&k, &t) == nil {
					currentKey = k
				}
				continue
			}
			switch currentKey {
			case "bundle-identifier":
				if t.Name.Local == "string" {
					var s string
					if dec.DecodeElement(&s, &t) == nil {
						meta.bundleID = strings.TrimSpace(s)
					}
				} else {
					_ = dec.Skip()
				}
			case "file-mod-date":
				if t.Name.Local == "integer" {
					var s string
					if dec.DecodeElement(&s, &t) == nil {
						if n, nErr := strconv.ParseInt(strings.TrimSpace(s), 10, 64); nErr == nil {
							meta.fileModDate = n
						}
					}
				} else {
					_ = dec.Skip()
				}
			case "file-data":
				if t.Name.Local == "dict" {
					meta.fileURL = parseFileDataURL(dec)
				} else {
					_ = dec.Skip()
				}
			default:
				_ = dec.Skip()
			}
			currentKey = ""
		}
	}
}

func parseFileDataURL(dec *xml.Decoder) string {
	var currentKey, urlStr string
	for {
		tok, err := dec.Token()
		if err != nil {
			return urlStr
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == "dict" {
				return urlStr
			}
		case xml.StartElement:
			if t.Name.Local == "key" {
				var k string
				if dec.DecodeElement(&k, &t) == nil {
					currentKey = k
				}
				continue
			}
			if currentKey == "_CFURLString" && t.Name.Local == "string" {
				var s string
				if dec.DecodeElement(&s, &t) == nil {
					urlStr = strings.TrimSpace(s)
				}
			} else {
				_ = dec.Skip()
			}
			currentKey = ""
		}
	}
}
