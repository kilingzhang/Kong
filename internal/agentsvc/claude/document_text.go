//go:build !ios && !android

package claude

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	maxDocumentSourceBytes  = 25 * 1024 * 1024
	maxDocumentSidecarBytes = 512 * 1024
)

// ExtractDocumentTextSidecar extracts readable text from Office/Notebook/EPUB/RTF attachments
// (.docx, .xlsx, .pptx, .odt, .ods, .odp, .epub, .ipynb, .rtf) into a `.txt` sidecar file
// (matching T3 Code DocumentText.ts + attachmentPrompt.ts). Returns "" when unsupported or empty.
func ExtractDocumentTextSidecar(srcPath string) string {
	clean := strings.TrimSpace(srcPath)
	if clean == "" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(clean))
	switch ext {
	case ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp", ".epub", ".ipynb", ".rtf":
	default:
		return ""
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxDocumentSourceBytes {
		return ""
	}

	var text string
	switch ext {
	case ".ipynb":
		text = extractNotebookText(clean)
	case ".rtf":
		text = extractRTFText(clean)
	case ".docx":
		text = extractDOCXText(clean)
	case ".pptx":
		text = extractPPTXText(clean)
	case ".xlsx":
		text = extractXLSXText(clean)
	case ".odt", ".ods", ".odp":
		text = extractOpenDocText(clean)
	case ".epub":
		text = extractEPUBText(clean)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if len(text) > maxDocumentSidecarBytes {
		text = truncateUTF8Runes(text, maxDocumentSidecarBytes/2) + "\n\n[Truncated]"
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", clean, info.Size(), info.ModTime().UnixNano())))
	sidecarDir := filepath.Join(os.TempDir(), "kong-claude-doc-sidecars")
	if err := os.MkdirAll(sidecarDir, 0o700); err != nil {
		return ""
	}
	base := strings.TrimSuffix(filepath.Base(clean), filepath.Ext(clean))
	sidecarPath := filepath.Join(sidecarDir, fmt.Sprintf("%s-%s.txt", base, hex.EncodeToString(sum[:6])))
	if _, err := os.Stat(sidecarPath); err == nil {
		return sidecarPath
	}
	if err := os.WriteFile(sidecarPath, []byte(text), 0o600); err != nil {
		return ""
	}
	return sidecarPath
}

func extractNotebookText(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var nb struct {
		Cells []struct {
			CellType string          `json:"cell_type"`
			Source   json.RawMessage `json:"source"`
			Outputs  []struct {
				Text json.RawMessage `json:"text"`
				Data map[string]json.RawMessage `json:"data"`
			} `json:"outputs"`
		} `json:"cells"`
	}
	if json.Unmarshal(raw, &nb) != nil || len(nb.Cells) == 0 {
		return ""
	}
	readLines := func(r json.RawMessage) string {
		if len(r) == 0 {
			return ""
		}
		var s string
		if json.Unmarshal(r, &s) == nil {
			return s
		}
		var arr []string
		if json.Unmarshal(r, &arr) == nil {
			return strings.Join(arr, "")
		}
		return ""
	}
	var b strings.Builder
	for i, c := range nb.Cells {
		src := strings.TrimSpace(readLines(c.Source))
		if src == "" {
			continue
		}
		fmt.Fprintf(&b, "--- Cell %d (%s) ---\n%s\n", i+1, c.CellType, src)
		for _, out := range c.Outputs {
			if t := strings.TrimSpace(readLines(out.Text)); t != "" {
				fmt.Fprintf(&b, "[Output]\n%s\n", truncateUTF8Runes(t, 4000))
			} else if plain, ok := out.Data["text/plain"]; ok {
				if t := strings.TrimSpace(readLines(plain)); t != "" {
					fmt.Fprintf(&b, "[Output]\n%s\n", truncateUTF8Runes(t, 4000))
				}
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func extractRTFText(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var out strings.Builder
	depth := 0
	skipDepth := -1
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '{' {
			depth++
			continue
		}
		if c == '}' {
			if skipDepth == depth {
				skipDepth = -1
			}
			if depth > 0 {
				depth--
			}
			continue
		}
		if skipDepth >= 0 && depth >= skipDepth {
			continue
		}
		if c == '\\' {
			if i+1 >= len(raw) {
				break
			}
			next := raw[i+1]
			if next == '\\' || next == '{' || next == '}' {
				out.WriteByte(next)
				i++
				continue
			}
			if next == '\'' && i+3 < len(raw) {
				if v, err := strconv.ParseUint(string(raw[i+2:i+4]), 16, 8); err == nil {
					out.WriteByte(byte(v))
				}
				i += 3
				continue
			}
			j := i + 1
			for j < len(raw) && ((raw[j] >= 'a' && raw[j] <= 'z') || (raw[j] >= 'A' && raw[j] <= 'Z')) {
				j++
			}
			word := string(raw[i+1 : j])
			for j < len(raw) && ((raw[j] >= '0' && raw[j] <= '9') || raw[j] == '-') {
				j++
			}
			if j < len(raw) && raw[j] == ' ' {
				j++
			}
			switch word {
			case "par", "line":
				out.WriteByte('\n')
			case "tab":
				out.WriteByte('\t')
			case "fonttbl", "colortbl", "stylesheet", "info", "pict", "object":
				skipDepth = depth
			}
			i = j - 1
			continue
		}
		if c == '\r' || c == '\n' {
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

func extractXMLTextFromZip(r *zip.ReadCloser, entryName string, paraTags map[string]bool) string {
	for _, f := range r.File {
		if f.Name != entryName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return ""
		}
		data, err := io.ReadAll(io.LimitReader(rc, 8*1024*1024))
		_ = rc.Close()
		if err != nil {
			return ""
		}
		return extractXMLTextBytes(data, paraTags)
	}
	return ""
}

func extractXMLTextBytes(data []byte, paraTags map[string]bool) string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.EndElement:
			if paraTags[t.Name.Local] {
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func extractDOCXText(path string) string {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ""
	}
	defer zr.Close()
	return extractXMLTextFromZip(zr, "word/document.xml", map[string]bool{"p": true, "tr": true, "br": true})
}

func extractOpenDocText(path string) string {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ""
	}
	defer zr.Close()
	return extractXMLTextFromZip(zr, "content.xml", map[string]bool{"p": true, "h": true, "table-row": true})
}

func extractPPTXText(path string) string {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ""
	}
	defer zr.Close()
	var slides []*zip.File
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") {
			slides = append(slides, f)
		}
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].Name < slides[j].Name })
	var b strings.Builder
	for idx, f := range slides {
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(rc, 4*1024*1024))
		_ = rc.Close()
		if err != nil {
			continue
		}
		txt := strings.TrimSpace(extractXMLTextBytes(data, map[string]bool{"p": true, "br": true}))
		if txt != "" {
			fmt.Fprintf(&b, "--- Slide %d ---\n%s\n\n", idx+1, txt)
		}
	}
	return b.String()
}

func extractXLSXText(path string) string {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ""
	}
	defer zr.Close()

	// Locate sharedStrings.xml even if relocated (matching T3 Code #41441).
	var sharedStrings []string
	for _, f := range zr.File {
		if strings.HasSuffix(strings.ToLower(f.Name), "sharedstrings.xml") {
			if rc, err := f.Open(); err == nil {
				data, _ := io.ReadAll(io.LimitReader(rc, 8*1024*1024))
				_ = rc.Close()
				dec := xml.NewDecoder(bytes.NewReader(data))
				inSI := false
				var cur strings.Builder
				for {
					tok, err := dec.Token()
					if err != nil {
						break
					}
					switch t := tok.(type) {
					case xml.StartElement:
						if t.Name.Local == "si" {
							inSI = true
							cur.Reset()
						}
					case xml.CharData:
						if inSI {
							cur.Write(t)
						}
					case xml.EndElement:
						if t.Name.Local == "si" && inSI {
							sharedStrings = append(sharedStrings, cur.String())
							inSI = false
						}
					}
				}
			}
			break
		}
	}

	var sheets []*zip.File
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "xl/worksheets/") && strings.HasSuffix(f.Name, ".xml") {
			sheets = append(sheets, f)
		}
	}
	sort.Slice(sheets, func(i, j int) bool { return sheets[i].Name < sheets[j].Name })
	var b strings.Builder
	for idx, f := range sheets {
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(rc, 8*1024*1024))
		_ = rc.Close()
		dec := xml.NewDecoder(bytes.NewReader(data))
		var rowVals []string
		cellType := ""
		inVal := false
		var valBuf strings.Builder
		fmt.Fprintf(&b, "--- Sheet %d (%s) ---\n", idx+1, filepath.Base(f.Name))
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "row":
					rowVals = rowVals[:0]
				case "c":
					cellType = ""
					for _, a := range t.Attr {
						if a.Name.Local == "t" {
							cellType = a.Value
						}
					}
				case "v", "t":
					inVal = true
					valBuf.Reset()
				}
			case xml.CharData:
				if inVal {
					valBuf.Write(t)
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "v", "t":
					if inVal {
						val := strings.TrimSpace(valBuf.String())
						if cellType == "s" {
							if si, err := strconv.Atoi(val); err == nil && si >= 0 && si < len(sharedStrings) {
								val = sharedStrings[si]
							}
						}
						if val != "" {
							rowVals = append(rowVals, val)
						}
						inVal = false
					}
				case "row":
					if len(rowVals) > 0 {
						b.WriteString(strings.Join(rowVals, "\t"))
						b.WriteByte('\n')
					}
				}
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func extractEPUBText(path string) string {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return ""
	}
	defer zr.Close()
	var docs []*zip.File
	for _, f := range zr.File {
		ext := strings.ToLower(filepath.Ext(f.Name))
		if ext == ".xhtml" || ext == ".html" || ext == ".htm" {
			docs = append(docs, f)
		}
	}
	sort.Slice(docs, func(i, j int) bool { return docs[i].Name < docs[j].Name })
	var b strings.Builder
	for _, f := range docs {
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(rc, 4*1024*1024))
		_ = rc.Close()
		txt := strings.TrimSpace(extractXMLTextBytes(data, map[string]bool{"p": true, "div": true, "li": true, "br": true, "h1": true, "h2": true, "h3": true}))
		if txt != "" {
			b.WriteString(txt)
			b.WriteString("\n\n")
		}
		if b.Len() > maxDocumentSidecarBytes {
			break
		}
	}
	return b.String()
}
