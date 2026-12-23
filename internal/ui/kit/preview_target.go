package kit

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/agentproto"
	"kong/internal/assetviewer"
	"kong/internal/pathfmt"
	"kong/internal/previewfmt"
	"kong/locales"
)

const (
	FilePreviewMaxBytes            = 2 * 1024 * 1024
	FilePreviewMaxLineBytes        = 8 * 1024 * 1024
	FilePreviewMaxImageSize        = 16 * 1024 * 1024
	FilePreviewMaxRemoteAudioSize  = 64 * 1024 * 1024
	FilePreviewMaxRemotePDFSize    = 64 * 1024 * 1024
	FilePreviewMaxRemoteSQLiteSize = 32 * 1024 * 1024
	FilePreviewMaxRemoteVideoSize  = pathfmt.FilePreviewMaxRemoteVideoSize
	FilePreviewMaxCacheSize        = pathfmt.FilePreviewMaxCacheSize
	RemoteMediaCacheMaxBytes       = pathfmt.RemoteMediaCacheMaxBytes
	RemoteMediaCacheMaxFiles       = pathfmt.RemoteMediaCacheMaxFiles
	DefaultProseLineHeight         = 1.62
	FilePreviewVideoPollDelay      = 120 * time.Millisecond
)

type FilePreviewTarget struct {
	ServerID      string // Explicit host for navigation replay.
	Path          string
	IsDir         bool // Path is a folder; it opens in the file tree.
	Line          int
	EndLine       int
	Col           int
	Diff          string
	DiffKind      string
	DiffMovePath  string
	DiffAdditions int
	DiffDeletions int
	PreferDiff    bool
	PreferSource  bool
	// TurnDiffSessionID marks a virtual preview of a session's current turn
	// diff. The path is only a placeholder; the title is localized at render
	// time and the diff payload follows turn_diff_updated events.
	TurnDiffSessionID string
}

func (t FilePreviewTarget) FormatPathWithLine() string {
	if t.Line <= 0 {
		return t.Path
	}
	if t.EndLine > t.Line {
		return fmt.Sprintf("%s:%d-%d", t.Path, t.Line, t.EndLine)
	}
	if t.Col > 0 {
		return fmt.Sprintf("%s:%d:%d", t.Path, t.Line, t.Col)
	}
	return fmt.Sprintf("%s:%d", t.Path, t.Line)
}

func EncodeFilePreviewURL(t FilePreviewTarget) string {
	u := &url.URL{
		Scheme: "file",
	}
	switch {
	case isWindowsDriveAbs(t.Path):
		u.Path = "/" + strings.ReplaceAll(t.Path, "\\", "/")
	case isWindowsUNCAbs(t.Path):
		u.Path = "/" + t.Path[:2] + strings.ReplaceAll(t.Path[2:], "\\", "/")
	default:
		u.Path = t.Path
	}
	if t.IsDir {
		u.Path = strings.TrimRight(u.Path, "/") + "/"
	}
	if t.Line > 0 {
		switch {
		case t.EndLine > t.Line:
			u.Fragment = fmt.Sprintf("L%d-L%d", t.Line, t.EndLine)
		case t.Col > 0:
			u.Fragment = fmt.Sprintf("L%dC%d", t.Line, t.Col)
		default:
			u.Fragment = fmt.Sprintf("L%d", t.Line)
		}
	}
	return u.String()
}

func ParseFilePreviewTarget(raw, projectRoot string) (FilePreviewTarget, bool) {
	return ParseFilePreviewTargetWithExists(raw, projectRoot, FileExistsOnDisk)
}

func ParseFilePreviewTargetWithExists(raw, projectRoot string, existsFn func(string) bool) (FilePreviewTarget, bool) {
	return parseFilePreviewTarget(raw, projectRoot, existsFn, false)
}

// ParseHostFilePreviewTarget parses a path written about the computer a
// session runs on. When that computer's files are read through its server
// (remote), "~" stays for the server to expand, as this computer's home says
// nothing about it.
func ParseHostFilePreviewTarget(raw, projectRoot string, remote bool) (FilePreviewTarget, bool) {
	existsFn := FileExistsOnDisk
	if remote {
		existsFn = nil
	}
	return parseFilePreviewTarget(raw, projectRoot, existsFn, remote)
}

func parseFilePreviewTarget(raw, projectRoot string, existsFn func(string) bool, keepHome bool) (FilePreviewTarget, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "//") {
		return FilePreviewTarget{}, false
	}

	var candidate string
	var line, endLine, col int

	if len(s) >= 5 && strings.EqualFold(s[:5], "file:") {
		parsed, l, el, c, ok := parseFilePreviewURL(s, projectRoot, existsFn)
		if !ok {
			return FilePreviewTarget{}, false
		}
		candidate, line, endLine, col = parsed, l, el, c
	} else {
		if HasNonFileURLScheme(s) {
			return FilePreviewTarget{}, false
		}
		candidate = s
		if hashIdx := strings.IndexByte(candidate, '#'); hashIdx >= 0 {
			frag := candidate[hashIdx+1:]
			candidate = candidate[:hashIdx]
			if l, el, c := parseLineFragment(frag); l > 0 {
				line, endLine, col = l, el, c
			}
		}
		candidate = unescapePreviewPathCandidate(candidate, projectRoot)
		if line == 0 {
			if stripped, sl, sel, sc, ok := splitPathLineSuffix(candidate); ok {
				if existsFn == nil || !existsFn(ExpandHomePath(candidate)) {
					candidate, line, endLine, col = stripped, sl, sel, sc
				}
			}
		}
	}

	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return FilePreviewTarget{}, false
	}

	resolved, ok := "", false
	if keepHome && isHomePath(candidate) {
		resolved, ok = path.Clean(strings.ReplaceAll(candidate, `\`, "/")), true
	} else {
		resolved, ok = resolvePreviewFSPath(candidate, projectRoot)
	}
	if !ok {
		return FilePreviewTarget{}, false
	}

	return FilePreviewTarget{
		IsDir:   strings.HasSuffix(candidate, "/") || strings.HasSuffix(candidate, `\`),
		Path:    resolved,
		Line:    line,
		EndLine: endLine,
		Col:     col,
	}, true
}

func parseFilePreviewURL(s, projectRoot string, existsFn func(string) bool) (candidate string, line, endLine, col int, ok bool) {
	u, err := url.Parse(s)
	if err != nil {
		normalized, okNorm := normalizeMalformedWindowsFileURL(s)
		if !okNorm {
			return "", 0, 0, 0, false
		}
		u, err = url.Parse(normalized)
		if err != nil {
			return "", 0, 0, 0, false
		}
	}
	if u.Host != "" {
		switch {
		case strings.EqualFold(u.Host, "localhost"):
		case isWindowsDriveRoot(u.Host):
			candidate = u.Host + u.Path
		case matchesUNCProjectHost(projectRoot, u.Host):
			candidate = "//" + u.Host + u.Path
		default:
			return "", 0, 0, 0, false
		}
	}
	if candidate == "" {
		candidate = u.Path
		if candidate == "" {
			candidate = u.Opaque
			if strings.Contains(candidate, "%") {
				if unescaped, uerr := url.PathUnescape(candidate); uerr == nil && unescaped != "" {
					candidate = unescaped
				}
			}
		}
		if len(candidate) >= 4 && candidate[0] == '/' && (isWindowsDriveAbs(candidate[1:]) || isWindowsUNCAbs(candidate[1:])) {
			candidate = candidate[1:]
		}
	}
	if candidate == "" {
		return "", 0, 0, 0, false
	}
	if u.Fragment != "" {
		line, endLine, col = parseLineFragment(u.Fragment)
	}
	if line == 0 && u.RawQuery != "" {
		q := u.Query()
		if l, ok := ParsePositiveInt(q.Get("line")); ok {
			line = l
			if el, ok := ParsePositiveInt(q.Get("end_line")); ok && el >= line {
				endLine = el
			}
			if c, ok := ParsePositiveInt(q.Get("col")); ok {
				col = c
			}
		}
	}
	if line == 0 {
		if stripped, sl, sel, sc, ok := splitPathLineSuffix(candidate); ok {
			if existsFn == nil || !existsFn(candidate) {
				candidate, line, endLine, col = stripped, sl, sel, sc
			}
		}
	}
	return candidate, line, endLine, col, true
}

// normalizeMalformedWindowsFileURL repairs legacy or unescaped Windows file://
// URLs such as "file://F:%5CGame%5Cshop/a.py" or "file://F:\Game\shop\a b.py"
// that url.Parse rejects because the drive colon sits in the authority slot.
func normalizeMalformedWindowsFileURL(s string) (string, bool) {
	if len(s) < 7 || !strings.EqualFold(s[:5], "file:") || !strings.HasPrefix(s[5:], "//") {
		return "", false
	}
	rest := s[7:]
	frag := ""
	if hash := strings.IndexByte(rest, '#'); hash >= 0 {
		frag = rest[hash:]
		rest = rest[:hash]
	}
	query := ""
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		query = rest[q:]
		rest = rest[:q]
	}
	body := strings.TrimPrefix(rest, "/")
	if len(body) < 3 || !isASCIIAlpha(body[0]) || body[1] != ':' {
		return "", false
	}
	afterColon := body[2:]
	if !(afterColon[0] == '/' || afterColon[0] == '\\' ||
		len(afterColon) >= 3 && (strings.EqualFold(afterColon[:3], "%5C") || strings.EqualFold(afterColon[:3], "%2F"))) {
		return "", false
	}
	replacer := strings.NewReplacer("%5C", "/", "%5c", "/", "\\", "/", " ", "%20")
	return "file:///" + replacer.Replace(body) + query + frag, true
}

func matchesUNCProjectHost(projectRoot, host string) bool {
	if host == "" || !isWindowsUNCAbs(strings.TrimSpace(projectRoot)) {
		return false
	}
	rest := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(projectRoot), "\\", "/"), "//")
	rootHost, _, _ := strings.Cut(rest, "/")
	return rootHost != "" && strings.EqualFold(rootHost, host)
}

func MakeFileChangePreviewTarget(ch agentproto.FileChangeMeta, projectRoot string) (FilePreviewTarget, bool) {
	rawPath := FirstNonEmptyString(ch.Path, ch.MovePath)
	tgt, ok := ParseFilePreviewTarget(rawPath, projectRoot)
	if !ok {
		return FilePreviewTarget{}, false
	}
	if tgt.Line == 0 {
		tgt.Line = FirstDiffNewLine(ch.Diff)
	}
	adds, dels := EffectiveFileChangeCounts(ch)
	tgt.Diff = ch.Diff
	tgt.DiffKind = strings.TrimSpace(ch.Kind)
	tgt.DiffMovePath = strings.TrimSpace(ch.MovePath)
	tgt.DiffAdditions = adds
	tgt.DiffDeletions = dels
	tgt.PreferDiff = ch.Diff != "" || tgt.DiffKind == "add" || tgt.DiffKind == "delete" || tgt.DiffMovePath != ""
	return tgt, true
}

// parseCodePath reads code that may name a file or folder. A path written
// from the root or home may hold spaces and parentheses, as
// "~/Library/Application Support" does; other code may not, so that commands
// and expressions stay code. Whether the path exists is for the caller.
func parseCodePath(code, projectRoot string, existsFn func(string) bool, keepHome bool) (FilePreviewTarget, bool) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" || len(trimmed) > 512 || strings.ContainsAny(trimmed, "\t\r\n\"'`<>|*?") {
		return FilePreviewTarget{}, false
	}
	anchored := isHomePath(trimmed) || isAnyOSAbsPath(trimmed)
	if !anchored && strings.ContainsAny(trimmed, " ()") {
		return FilePreviewTarget{}, false
	}
	if HasNonFileURLScheme(trimmed) || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return FilePreviewTarget{}, false
	}
	target, ok := parseFilePreviewTarget(trimmed, projectRoot, existsFn, keepHome)
	if !ok || target.Path == "/" {
		return FilePreviewTarget{}, false
	}
	base := RemotePathBase(target.Path)
	if !strings.ContainsAny(trimmed, "/\\") && !strings.Contains(base, ".") && !isKnownExtensionlessFilename(base) {
		return FilePreviewTarget{}, false
	}
	return target, true
}

func isKnownExtensionlessFilename(base string) bool {
	switch base {
	case "Makefile", "Dockerfile", "Containerfile", "Jenkinsfile", "Procfile", "LICENSE", "README", "CHANGELOG", "Vagrantfile":
		return true
	}
	return false
}

func HasNonFileURLScheme(s string) bool {
	if idx := strings.Index(s, "://"); idx > 0 {
		scheme := strings.ToLower(s[:idx])
		return scheme != "file"
	}
	lower := strings.ToLower(s)
	for _, prefix := range []string{"mailto:", "tel:", "javascript:", "data:", "about:", "sms:", "ssh:"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func parseLineFragment(frag string) (line, endLine, col int) {
	f := strings.TrimSpace(frag)
	if f == "" {
		return 0, 0, 0
	}
	if dash := strings.IndexByte(f, '-'); dash > 0 {
		left := strings.TrimSpace(f[:dash])
		right := strings.TrimSpace(f[dash+1:])
		if l, c, ok := parseSingleLineToken(left); ok {
			if el, _, ok := parseSingleLineToken(right); ok && el >= l {
				return l, el, c
			}
			return l, 0, c
		}
		return 0, 0, 0
	}
	if l, c, ok := parseSingleLineToken(f); ok {
		return l, 0, c
	}
	return 0, 0, 0
}

func parseSingleLineToken(tok string) (line, col int, ok bool) {
	s := strings.TrimSpace(tok)
	if s == "" {
		return 0, 0, false
	}
	if strings.HasPrefix(s, "L") || strings.HasPrefix(s, "l") {
		s = s[1:]
		if cIdx := strings.IndexAny(s, "Cc:"); cIdx > 0 {
			l, lok := ParsePositiveInt(s[:cIdx])
			c, cok := ParsePositiveInt(s[cIdx+1:])
			if lok && cok {
				return l, c, true
			}
		}
	}
	if l, lok := ParsePositiveInt(s); lok {
		return l, 0, true
	}
	return 0, 0, false
}

func splitPathLineSuffix(s string) (path string, line, endLine, col int, ok bool) {
	lastColon := strings.LastIndexByte(s, ':')
	if lastColon <= 0 || lastColon == len(s)-1 {
		return "", 0, 0, 0, false
	}
	tail := s[lastColon+1:]
	head := s[:lastColon]

	if dash := strings.IndexByte(tail, '-'); dash > 0 {
		a, okA := ParsePositiveInt(tail[:dash])
		b, okB := ParsePositiveInt(tail[dash+1:])
		if okA && okB && b >= a {
			return head, a, b, 0, true
		}
		return "", 0, 0, 0, false
	}

	lastNum, okLast := ParsePositiveInt(tail)
	if !okLast {
		return "", 0, 0, 0, false
	}

	if prevColon := strings.LastIndexByte(head, ':'); prevColon > 0 {
		if prevNum, okPrev := ParsePositiveInt(head[prevColon+1:]); okPrev {
			return head[:prevColon], prevNum, 0, lastNum, true
		}
	}

	return head, lastNum, 0, 0, true
}

func ParsePositiveInt(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func unescapePreviewPathCandidate(candidate, projectRoot string) string {
	if !strings.Contains(candidate, "%") {
		return candidate
	}
	rawExists := func(raw string) bool {
		if resolved, ok := resolvePreviewFSPath(raw, projectRoot); ok && FileExistsOnDisk(resolved) {
			return true
		}
		if stripped, _, _, _, ok := splitPathLineSuffix(raw); ok {
			if resolved, ok := resolvePreviewFSPath(stripped, projectRoot); ok && FileExistsOnDisk(resolved) {
				return true
			}
		}
		return false
	}
	if rawExists(candidate) {
		return candidate
	}
	if unescaped, err := url.PathUnescape(candidate); err == nil && unescaped != "" && unescaped != candidate {
		return unescaped
	}
	return candidate
}

func resolvePreviewFSPath(candidate, projectRoot string) (string, bool) {
	p := strings.TrimSpace(candidate)
	if p == "" {
		return "", false
	}
	if isHomePath(p) {
		expanded := ExpandHomePath(p)
		if expanded != p || p == "~" {
			return CleanRemoteOrLocalPath(expanded), true
		}
		return "", false
	}
	if isAnyOSAbsPath(p) {
		return JoinRemoteOrLocalPath(projectRoot, p), true
	}
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return "", false
	}
	joined := JoinRemoteOrLocalPath(root, p)
	if isWindowsDriveAbs(root) || isWindowsUNCAbs(root) {
		cleanRoot := cleanWindowsPath(root)
		if rel, ok := windowsRelIfInside(cleanRoot, joined); !ok || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", false
		}
		return joined, true
	}
	if strings.HasPrefix(root, "/") && filepath.Separator != '/' {
		cleanRoot := CleanRemoteOrLocalPath(root)
		if rel, ok := posixRelIfInside(cleanRoot, joined); !ok || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", false
		}
		return joined, true
	}
	nativeRoot := filepath.Clean(root)
	rel, err := filepath.Rel(nativeRoot, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return joined, true
}

func FileExistsOnDisk(path string) bool {
	return pathfmt.FileExistsOnDisk(path)
}

func IsImageFileExt(path string) bool {
	switch strings.ToLower(RemotePathExt(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".svg":
		return true
	}
	return false
}

func IsMarkdownFileExt(path string) bool {
	switch strings.ToLower(RemotePathExt(path)) {
	case ".md", ".markdown", ".mdx":
		return true
	}
	return false
}

func IsVideoPreviewExt(path string) bool {
	switch strings.ToLower(RemotePathExt(path)) {
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi", ".mpg", ".mpeg", ".3gp", ".ogv", ".m2ts":
		return true
	default:
		return false
	}
}

func IsAudioPreviewExt(path string) bool {
	if IsVideoPreviewExt(path) {
		return false
	}
	switch strings.ToLower(RemotePathExt(path)) {
	case ".mp3", ".wav", ".m4a", ".aac", ".ogg", ".oga", ".flac", ".opus", ".aiff", ".aif", ".wma", ".mpga":
		return true
	}
	return agentproto.IsAudioAttachmentExt(path)
}

func IsCSVPreviewExt(path string) bool {
	switch strings.ToLower(RemotePathExt(path)) {
	case ".csv", ".tsv", ".tab":
		return true
	default:
		return false
	}
}

func IsHTMLPreviewExt(path string) bool {
	switch strings.ToLower(RemotePathExt(path)) {
	case ".html", ".htm", ".xhtml":
		return true
	default:
		return false
	}
}

func IsPDFPreviewExt(path string) bool {
	return strings.EqualFold(RemotePathExt(path), ".pdf")
}

func FilePreviewIconForPath(path string) IconRef {
	if path == "" {
		return FileDocIcon
	}
	base := RemotePathBase(path)
	if strings.EqualFold(base, "SKILL.md") {
		return SkillIcon
	}
	switch {
	case assetviewer.KindOf(path) == assetviewer.Model, assetviewer.KindOf(path) == assetviewer.Blend:
		return FileModelIcon
	case assetviewer.KindOf(path) == assetviewer.Texture:
		return FileImageIcon
	case IsVideoPreviewExt(path):
		return FileVideoIcon
	case IsAudioPreviewExt(path):
		return AudioWaveIcon
	case IsImageFileExt(path):
		return FileImageIcon
	case IsCSVPreviewExt(path):
		return FileTableIcon
	case IsHTMLPreviewExt(path):
		return FileHTMLIcon
	case IsPDFPreviewExt(path):
		return FilePDFIcon
	case previewfmt.IsJSONLExt(path):
		return JsonlIcon
	case previewfmt.IsNotebookExt(path):
		return NotebookIcon
	case previewfmt.IsPatchExt(path):
		return PatchIcon
	case previewfmt.IsSQLitePath(path):
		return SqliteIcon
	case previewfmt.IsEnvPath(path):
		return EnvIcon
	case previewfmt.IsConfigExt(path), previewfmt.IsPlistPath(path):
		return ConfigIcon
	case !IsMarkdownFileExt(path) && editor.LanguageFor(base) != nil:
		return FileCodeIcon
	}
	return FileDocIcon
}

func FormatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func FormatMediaClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds())
	h, m, s := total/3600, (total%3600)/60, total%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func FormatAudioClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func FormatRelativeAge(tx locales.Messages, now time.Time, tsMs int64) string {
	if tsMs <= 0 {
		return tx.SidebarRelativeNow()
	}
	d := now.Sub(time.UnixMilli(tsMs))
	if d < time.Minute {
		return tx.SidebarRelativeNow()
	}
	if d < time.Hour {
		return tx.SidebarRelativeMinutes(strconv.Itoa(int(d.Minutes())))
	}
	if d < 24*time.Hour {
		return tx.SidebarRelativeHours(strconv.Itoa(int(d.Hours())))
	}
	return tx.SidebarRelativeDays(strconv.Itoa(int(d.Hours() / 24)))
}

func FitMediaBoxSize(naturalW, naturalH, maxW, maxH float32) (float32, float32) {
	if naturalW <= 0 || naturalH <= 0 || maxW <= 0 || maxH <= 0 {
		return 0, 0
	}
	scale := min(float32(1), maxW/naturalW, maxH/naturalH)
	w := max(float32(1), float32(math.Round(float64(naturalW*scale))))
	h := max(float32(1), float32(math.Round(float64(naturalH*scale))))
	return w, h
}

func VirtualRowRange(scrollY, viewH, sectionY, rowH, gap float32, n int, overscan float32) (first, last int, topH, botH float32, active bool) {
	if n <= 16 || viewH <= 0 || rowH <= 0 {
		return 0, n, 0, 0, false
	}
	stride := rowH + gap
	if stride <= 0 {
		return 0, n, 0, 0, false
	}
	totalH := float32(n)*rowH + float32(max(0, n-1))*gap
	relTop := scrollY - sectionY - overscan
	relBot := scrollY + viewH - sectionY + overscan
	if relBot <= 0 || relTop >= totalH {
		return 0, 0, totalH, 0, true
	}
	first = int(relTop / stride)
	if first < 0 {
		first = 0
	}
	last = int(relBot/stride) + 1
	if last > n {
		last = n
	}
	if first >= last {
		return 0, 0, totalH, 0, true
	}
	if first == 0 && last == n {
		return 0, n, 0, 0, false
	}
	if first > 0 {
		topH = max(0, float32(first)*stride-gap)
	}
	if last < n {
		botH = max(0, float32(n-last)*stride-gap)
	}
	return first, last, topH, botH, true
}

type virtualChunkKey struct {
	key string
}

type virtualChunkCache struct {
	keySig  string
	total   int
	chunkSz int
	heights []float32
}

// VirtualChunkOpts configures variable-height chunked row virtualization inside a scroll container.
type VirtualChunkOpts struct {
	CacheKey  string
	KeySig    string
	Total     int
	ChunkSize int
	ScrollY   float32
	SectionY  float32
	ViewH     float32
	Gap       float32
	Overscan  float32
	FillWidth bool
	EstRowH   func(int) float32
	RenderRow func(int)
}

// RenderVirtualChunks renders variable-height rows in fixed-size chunks with cached measured heights.
func RenderVirtualChunks(c *ui.Context, o VirtualChunkOpts) {
	if o.ChunkSize <= 0 {
		o.ChunkSize = 16
	}
	if o.Total <= o.ChunkSize || o.ViewH <= 0 {
		for i := 0; i < o.Total; i++ {
			o.RenderRow(i)
		}
		return
	}
	numChunks := (o.Total + o.ChunkSize - 1) / o.ChunkSize
	ch := ui.Local(c.Root(), virtualChunkKey{key: o.CacheKey}, func() virtualChunkCache {
		return virtualChunkCache{}
	})
	if ch.keySig != o.KeySig || ch.total != o.Total || ch.chunkSz != o.ChunkSize || len(ch.heights) != numChunks {
		ch.keySig = o.KeySig
		ch.total = o.Total
		ch.chunkSz = o.ChunkSize
		ch.heights = make([]float32, numChunks)
	}
	overscan := o.Overscan
	if overscan <= 0 {
		overscan = max(float32(280), o.ViewH*0.8)
	}
	topBand := o.ScrollY - overscan
	botBand := o.ScrollY + o.ViewH + overscan
	curY := o.SectionY
	for b := 0; b < numChunks; b++ {
		start := b * o.ChunkSize
		end := min(o.Total, start+o.ChunkSize)
		h := ch.heights[b]
		if h <= 0 {
			var est float32
			for i := start; i < end; i++ {
				est += o.EstRowH(i)
				if i > start {
					est += o.Gap
				}
			}
			h = est
		}
		visible := !(curY+h < topBand || curY > botBand)
		if visible {
			blk := ui.Column(c.Key(o.CacheKey + "-vc-" + strconv.Itoa(b))).Gap(o.Gap)
			if o.FillWidth {
				blk.FillWidth().MinWidth(0)
			} else {
				blk.MinWidthPercent(100)
			}
			blk.Children(func() {
				for i := start; i < end; i++ {
					o.RenderRow(i)
				}
			})
			if lb := blk.LayoutBounds(); lb.H > 0 {
				ch.heights[b] = lb.H
				h = lb.H
			}
		} else {
			ui.Box(c.Key(o.CacheKey + "-vph-" + strconv.Itoa(b))).FillWidth().Height(h).Shrink(0)
		}
		curY += h + o.Gap
	}
}

func AppEditorTheme(t *ui.Theme, p Palette) *editor.Theme {
	def := editor.DefaultTheme(t)
	ct := *def
	ct.Background = ui.Color{R: 1, G: 1, B: 1, A: 0}
	ct.Text = p.Text
	ct.LineNumber = p.Tertiary
	ct.ActiveLineNumber = p.Text
	ct.ActiveLine = p.Text.Alpha(0.035)
	ct.Selection = p.Selection.Alpha(0.28)
	ct.InactiveSelection = p.Selection.Alpha(0.14)
	ct.Cursor = p.Accent
	ct.IndentGuide = p.Border.Alpha(0.65)
	ct.ActiveIndentGuide = p.Muted.Alpha(0.55)
	ct.WrapGuide = p.BorderStrong.Alpha(0.5)
	ct.Match = p.Warning.Alpha(0.28)
	ct.CurrentMatch = p.Accent.Alpha(0.36)
	ct.Error = p.Danger
	ct.Warning = p.Warning
	ct.Info = p.Info
	return &ct
}

func PreviewDemoRoot() string {
	if resources, err := mygo.App.Path(mygo.PathResources); err == nil {
		p := filepath.Join(resources, "preview-demos")
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p
		}
	}
	if wd, err := os.Getwd(); err == nil {
		p := filepath.Join(wd, "resources", "preview-demos")
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p
		}
	}
	return ""
}

func ImagePreviewGIFData(data []byte) []byte {
	if len(data) >= 6 && (string(data[:6]) == "GIF89a" || string(data[:6]) == "GIF87a") {
		return data
	}
	return nil
}

type CappedMediaWriter = pathfmt.CappedMediaWriter

func PruneRemoteMediaCache(cacheDir, keepPath string, maxBytes int64, maxFiles int) {
	pathfmt.PruneRemoteMediaCache(cacheDir, keepPath, maxBytes, maxFiles)
}
