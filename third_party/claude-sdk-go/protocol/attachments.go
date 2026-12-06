package protocol

import (
	"bytes"
	"mime"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	// MaxPDFBytes caps an individual inline PDF attachment.
	MaxPDFBytes = 20 * 1024 * 1024
	// MaxAttachmentBase64Bytes caps total base64 + text bytes per turn with 4 MiB headroom under Anthropic's 32 MiB limit.
	MaxAttachmentBase64Bytes = 28 * 1024 * 1024
	// MaxSessionPDFPages caps cumulative inline PDF pages allowed per session context before compaction.
	MaxSessionPDFPages = 100
)

type pdfBudgetReservation struct {
	pages int
	bytes int64
}

// AttachmentBudgetSnapshot holds serializable session attachment budget usage for fork inheritance.
type AttachmentBudgetSnapshot struct {
	UsedPages int
	UsedBytes int64
}

// AttachmentBudget tracks session-wide PDF page (max 100) and base64/text byte (max 28 MiB) budgets
// with pending reservation, commit, refund (including committed rollback), compaction snapshot, and clone.
type AttachmentBudget struct {
	mu         sync.Mutex
	usedPages  int
	usedBytes  int64
	compacting *AttachmentBudgetSnapshot
	pending    map[string]pdfBudgetReservation
	committed  map[string]pdfBudgetReservation
}

// NewAttachmentBudget constructs an empty session AttachmentBudget tracker.
func NewAttachmentBudget() *AttachmentBudget {
	return &AttachmentBudget{
		pending:   make(map[string]pdfBudgetReservation),
		committed: make(map[string]pdfBudgetReservation),
	}
}

// Snapshot returns current committed page and byte usage.
func (b *AttachmentBudget) Snapshot() AttachmentBudgetSnapshot {
	if b == nil {
		return AttachmentBudgetSnapshot{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return AttachmentBudgetSnapshot{UsedPages: b.usedPages, UsedBytes: b.usedBytes}
}

// Clone creates a new AttachmentBudget initialized with b's committed usage.
func (b *AttachmentBudget) Clone() *AttachmentBudget {
	nb := NewAttachmentBudget()
	if b == nil {
		return nb
	}
	snap := b.Snapshot()
	nb.usedPages = snap.UsedPages
	nb.usedBytes = snap.UsedBytes
	return nb
}

// ReserveBytes checks and tentatively reserves payloadBytes against the 28 MiB ceiling.
func (b *AttachmentBudget) ReserveBytes(key string, payloadBytes int64) bool {
	if payloadBytes <= 0 {
		return true
	}
	if b == nil {
		return payloadBytes <= MaxAttachmentBase64Bytes
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var pendBytes int64
	for _, r := range b.pending {
		pendBytes += r.bytes
	}
	if b.usedBytes+pendBytes+payloadBytes > MaxAttachmentBase64Bytes {
		return false
	}
	if key != "" {
		cur := b.pending[key]
		cur.bytes += payloadBytes
		b.pending[key] = cur
	} else {
		b.usedBytes += payloadBytes
	}
	return true
}

// ReservePDF checks and tentatively reserves PDF pages and base64 bytes against session caps.
func (b *AttachmentBudget) ReservePDF(key string, pages int, base64Bytes int64) bool {
	if b == nil {
		return pages <= MaxSessionPDFPages && base64Bytes <= MaxAttachmentBase64Bytes
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	pendPages := 0
	var pendBytes int64
	for _, r := range b.pending {
		pendPages += r.pages
		pendBytes += r.bytes
	}
	if b.usedPages+pendPages+pages > MaxSessionPDFPages {
		return false
	}
	if b.usedBytes+pendBytes+base64Bytes > MaxAttachmentBase64Bytes {
		return false
	}
	if key != "" {
		cur := b.pending[key]
		cur.pages += pages
		cur.bytes += base64Bytes
		b.pending[key] = cur
	} else {
		b.usedPages += pages
		b.usedBytes += base64Bytes
	}
	return true
}

// Commit promotes any pending reservation for key into committed usage.
func (b *AttachmentBudget) Commit(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if r, ok := b.pending[key]; ok {
		b.usedPages += r.pages
		b.usedBytes += r.bytes
		if b.committed == nil {
			b.committed = make(map[string]pdfBudgetReservation)
		}
		prev := b.committed[key]
		prev.pages += r.pages
		prev.bytes += r.bytes
		b.committed[key] = prev
		delete(b.pending, key)
	}
}

// Refund releases both pending and committed reservations for key (e.g. cancelled steer or write error).
func (b *AttachmentBudget) Refund(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, key)
	if r, ok := b.committed[key]; ok {
		b.usedPages = max(0, b.usedPages-r.pages)
		b.usedBytes = max(0, b.usedBytes-r.bytes)
		delete(b.committed, key)
	}
}

// BeginCompaction snapshots currently committed usage so attachments sent during compaction
// remain accounted for when OnFullCompaction completes.
func (b *AttachmentBudget) BeginCompaction() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.compacting = &AttachmentBudgetSnapshot{UsedPages: b.usedPages, UsedBytes: b.usedBytes}
}

// CancelCompaction discards an aborted compaction snapshot.
func (b *AttachmentBudget) CancelCompaction() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.compacting = nil
}

// OnFullCompaction subtracts pre-compaction committed usage or resets totals to zero.
func (b *AttachmentBudget) OnFullCompaction() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.compacting != nil {
		b.usedPages = max(0, b.usedPages-b.compacting.UsedPages)
		b.usedBytes = max(0, b.usedBytes-b.compacting.UsedBytes)
		b.compacting = nil
	} else {
		b.usedPages = 0
		b.usedBytes = 0
	}
	b.committed = make(map[string]pdfBudgetReservation)
}

// DetectImageMimeFromBytes identifies supported Anthropic image MIME types from file magic bytes.
func DetectImageMimeFromBytes(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	if len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))) {
		return "image/gif"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return ""
}

// ResolveImageMime resolves an Anthropic image MIME type, preferring magic bytes sniffed from
// data and falling back to NormalizeImageMime(explicit, path) when the signature is unrecognized.
func ResolveImageMime(data []byte, explicit, path string) string {
	if sniffed := DetectImageMimeFromBytes(data); sniffed != "" {
		return sniffed
	}
	return NormalizeImageMime(explicit, path)
}

// NormalizeImageMime resolves and normalizes supported Anthropic base64 image MIME types.
func NormalizeImageMime(explicit, path string) string {
	mt := strings.ToLower(strings.TrimSpace(explicit))
	if mt == "" {
		mt = strings.ToLower(strings.TrimSpace(mime.TypeByExtension(filepath.Ext(path))))
	}
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mt
	case "image/jpg":
		return "image/jpeg"
	default:
		return ""
	}
}

// Base64EncodedBlockBytes returns the conservative base64-encoded JSON block size for rawLen bytes.
func Base64EncodedBlockBytes(rawLen int64) int64 {
	return 4*((rawLen+2)/3) + 128
}

func isPDFDelimiterByte(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\f', 0, '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func skipPDFWhitespaceAndComments(data []byte, i int) int {
	for i < len(data) {
		c := data[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == 0 {
			i++
			continue
		}
		if c == '%' {
			for i < len(data) && data[i] != '\n' && data[i] != '\r' {
				i++
			}
			continue
		}
		break
	}
	return i
}

func readPDFToken(data []byte, i int) (tok string, next int, ok bool) {
	i = skipPDFWhitespaceAndComments(data, i)
	if i >= len(data) {
		return "", i, false
	}
	c := data[i]
	if c == '(' {
		depth := 1
		i++
		for i < len(data) && depth > 0 {
			if data[i] == '\\' && i+1 < len(data) {
				i += 2
				continue
			}
			if data[i] == '(' {
				depth++
			} else if data[i] == ')' {
				depth--
			}
			i++
		}
		return "()", i, true
	}
	if c == '<' {
		if i+1 < len(data) && data[i+1] == '<' {
			return "<<", i + 2, true
		}
		i++
		for i < len(data) && data[i] != '>' {
			i++
		}
		if i < len(data) {
			i++
		}
		return "<>", i, true
	}
	if c == '>' && i+1 < len(data) && data[i+1] == '>' {
		return ">>", i + 2, true
	}
	if c == '[' || c == ']' || c == '{' || c == '}' {
		return string(c), i + 1, true
	}
	if c == '/' {
		start := i
		i++
		for i < len(data) && !isPDFDelimiterByte(data[i]) {
			i++
		}
		return string(data[start:i]), i, true
	}
	start := i
	for i < len(data) && !isPDFDelimiterByte(data[i]) {
		i++
	}
	return string(data[start:i]), i, true
}

// EstimatePDFPages validates uncompressed PDF structure (%%EOF, /Encrypt, /ObjStm, /XRef, /Prev,
// #-escaped names, /Catalog, /Pages, /Count) and returns the page count when deterministic.
func EstimatePDFPages(data []byte) (int, bool) {
	if len(data) < 8 || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return 0, false
	}
	tail := data
	if len(tail) > 2048 {
		tail = tail[len(tail)-2048:]
	}
	if !bytes.Contains(tail, []byte("%%EOF")) {
		return 0, false
	}

	pageCount := 0
	declaredRootCount := -1
	hasCatalog := false
	hasPages := false
	prevTok := ""
	i := 0
	for i < len(data) {
		tok, next, ok := readPDFToken(data, i)
		if !ok {
			break
		}
		i = next

		if tok == "stream" {
			if i < len(data) && data[i] == '\r' {
				i++
			}
			if i < len(data) && data[i] == '\n' {
				i++
			}
			endIdx := bytes.Index(data[i:], []byte("endstream"))
			if endIdx < 0 {
				return 0, false
			}
			i += endIdx + len("endstream")
			prevTok = "endstream"
			continue
		}

		if strings.HasPrefix(tok, "/") && strings.ContainsRune(tok, '#') {
			return 0, false
		}
		switch tok {
		case "/Encrypt", "/ObjStm", "/XRef", "/Prev":
			return 0, false
		}

		if prevTok == "/Type" {
			switch tok {
			case "/Page":
				pageCount++
				if pageCount > MaxSessionPDFPages+1 {
					return pageCount, true
				}
			case "/Pages":
				hasPages = true
			case "/Catalog":
				hasCatalog = true
			case "/ObjStm", "/XRef":
				return 0, false
			}
		}
		if prevTok == "/Count" {
			n, err := strconv.Atoi(tok)
			if err != nil || n < 0 {
				return 0, false
			}
			peek1, p1Next, ok1 := readPDFToken(data, i)
			if ok1 {
				if _, errGen := strconv.Atoi(peek1); errGen == nil {
					if peek2, _, ok2 := readPDFToken(data, p1Next); ok2 && peek2 == "R" {
						return 0, false
					}
				}
			}
			if n > declaredRootCount {
				declaredRootCount = n
			}
		}
		if prevTok == "/Kids" && tok != "[" {
			return 0, false
		}
		prevTok = tok
	}

	if pageCount <= 0 {
		return 0, false
	}
	if hasPages && declaredRootCount >= 0 && declaredRootCount != pageCount {
		return 0, false
	}
	if (hasCatalog && !hasPages) || (!hasCatalog && hasPages && declaredRootCount < 0) {
		return 0, false
	}
	return pageCount, true
}
