package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/redact"
)

// DefaultFeedbackURL and DefaultFeedbackToken may be overridden at build time
// via -ldflags "-X main.DefaultFeedbackURL=https://<worker>.workers.dev" or at
// runtime via KONG_FEEDBACK_URL / KONG_FEEDBACK_TOKEN.
var (
	DefaultFeedbackURL   = "https://kong-feedback-worker.kylecianchi.workers.dev"
	DefaultFeedbackToken = ""
)

const (
	feedbackKindFeedback = 0
	feedbackKindBug      = 1
	feedbackKindCrash    = 2

	maxFeedbackCrashTraceBytes  = 40 << 10 // 40 KiB redacted trace
	maxIPSReadBytes             = 2 << 20  // 2 MiB safety cap for reading full macOS .ips JSON reports
	maxFeedbackClientLogBytes   = 16 << 10 // 16 KiB redacted client.log tail
	feedbackThumbDecodeMaxBytes = 32 << 20 // decode UI thumbnails for images <= 32 MiB; larger images still upload intact
	feedbackTextRedactMaxBytes  = 4 << 20  // redact secrets/paths in text/log attachments <= 4 MiB before upload
	feedbackHTTPTimeout         = 45 * time.Second
	feedbackUploadTimeout       = 10 * time.Minute // generous per-attachment streaming timeout for large recordings
	mobileCapturePromptTTL      = 6 * time.Second
)

type feedbackAttachment struct {
	ID        string
	Path      string
	Name      string
	MimeType  string
	SizeBytes int64
	IsImage   bool
	Data      []byte // populated only for in-memory pasted or edited images; file-backed attachments stream from Path
	Thumb     ui.ImageSource
}

type pendingCrashReport struct {
	Key       string
	Source    string
	SizeBytes int64
	ModTime   time.Time
	Signature string
	Trace     string
}

type feedbackReportState struct {
	open               bool
	openInSettings     bool
	kind               int // 0=feedback, 1=bug, 2=crash
	message            string
	contact            string
	includeDiagnostics bool
	includeCrashTrace  bool
	attachments        []feedbackAttachment
	nextAttachmentSeq  int
	sending            bool
	uploadIndex        int
	uploadTotal        int
	capturingMedia     bool
	errKind            string // "", "message_required", "not_configured", "send_failed", "attachment_read_failed"
	errDetail          string
	lastReportID       string
	pendingCrash       *pendingCrashReport
	crashBannerVisible bool
	startupChecked     bool

	// Mobile (iPhone/iPad) screenshot & screen-recording prompt state:
	captureTrigger         string // "", "screenshot", "screen_recording"
	capturePromptVisible   bool
	capturePromptExpiresAt time.Time
	screenRecordingActive  bool
	submitTrigger          string // "manual", "sidebar", "tray", "screenshot", "screen_recording", "crash_prompt"

	// Optional test hooks:
	endpointOverride string
	tokenOverride    string
	httpClient       *http.Client
}

type feedbackUploadedAttachment struct {
	Name      string `json:"name"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	IsImage   bool   `json:"is_image,omitempty"`
	URL       string `json:"url"`
	RawURL    string `json:"raw_url,omitempty"`
}

type feedbackAttachmentUploadResponse struct {
	OK        bool   `json:"ok"`
	Name      string `json:"name,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	IsImage   bool   `json:"is_image,omitempty"`
	URL       string `json:"url,omitempty"`
	RawURL    string `json:"raw_url,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type feedbackReportPayload struct {
	Kind                string                       `json:"kind"`
	Trigger             string                       `json:"trigger,omitempty"`
	Title               string                       `json:"title,omitempty"`
	Message             string                       `json:"message,omitempty"`
	Contact             string                       `json:"contact,omitempty"`
	Platform            string                       `json:"platform"`
	AppVersion          string                       `json:"app_version,omitempty"`
	CoreBuildID         string                       `json:"core_build_id,omitempty"`
	OSVersion           string                       `json:"os_version,omitempty"`
	Arch                string                       `json:"arch,omitempty"`
	Locale              string                       `json:"locale,omitempty"`
	DeviceModel         string                       `json:"device_model,omitempty"`
	CrashSignature      string                       `json:"crash_signature,omitempty"`
	CrashSource         string                       `json:"crash_source,omitempty"`
	CrashTrace          string                       `json:"crash_trace,omitempty"`
	DiagnosticsSummary  string                       `json:"diagnostics_summary,omitempty"`
	UploadedAttachments []feedbackUploadedAttachment `json:"uploaded_attachments,omitempty"`
}

type feedbackSubmitResponse struct {
	OK                  bool   `json:"ok"`
	ID                  string `json:"id,omitempty"`
	IssueNumber         int    `json:"issueNumber,omitempty"`
	Deduplicated        bool   `json:"deduplicated,omitempty"`
	UploadedAttachments int    `json:"uploadedAttachments,omitempty"`
	Reason              string `json:"reason,omitempty"`
}

func (a *app) feedbackEndpointURL() string {
	if s := strings.TrimSpace(a.feedback.endpointOverride); s != "" {
		return strings.TrimRight(s, "/")
	}
	if s := strings.TrimSpace(os.Getenv("KONG_FEEDBACK_URL")); s != "" {
		return strings.TrimRight(s, "/")
	}
	return strings.TrimRight(strings.TrimSpace(DefaultFeedbackURL), "/")
}

func (a *app) feedbackAuthToken() string {
	if s := strings.TrimSpace(a.feedback.tokenOverride); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv("KONG_FEEDBACK_TOKEN")); s != "" {
		return s
	}
	return strings.TrimSpace(DefaultFeedbackToken)
}

func (a *app) feedbackPlatformName() string {
	switch runtime.GOOS {
	case "darwin":
		if !a.isDesktopPlatform() {
			if a.viewport.WindowW >= 740 {
				return "ipados"
			}
			return "ios"
		}
		return "macos"
	case "ios":
		if a.viewport.WindowW >= 740 {
			return "ipados"
		}
		return "ios"
	case "android":
		return "android"
	case "windows":
		return "windows"
	default:
		return "linux"
	}
}

func feedbackKindString(kind int) string {
	switch kind {
	case feedbackKindBug:
		return "bug"
	case feedbackKindCrash:
		return "crash"
	default:
		return "feedback"
	}
}

// computeCrashSignature hashes the panic/exception headline and top stack frames
// (stripping volatile hex addresses and goroutine IDs) so repeated occurrences of
// the same crash collapse cleanly into one issue on the relay worker.
func computeCrashSignature(trace string) string {
	lines := strings.Split(strings.ReplaceAll(trace, "\r\n", "\n"), "\n")
	var sigLines []string
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "goroutine ") || strings.HasPrefix(line, "created by ") {
			continue
		}
		// Strip trailing hex/offset noise such as +0x123 or (0x14000...)
		norm := stripVolatileHex(line)
		if norm == "" {
			continue
		}
		sigLines = append(sigLines, norm)
		if len(sigLines) >= 8 {
			break
		}
	}
	if len(sigLines) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(sigLines, "\n")))
	return hex.EncodeToString(sum[:6])
}

func stripVolatileHex(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if i+2 < len(s) && s[i] == '0' && (s[i+1] == 'x' || s[i+1] == 'X') && isHexDigit(s[i+2]) {
			j := i + 2
			for j < len(s) && isHexDigit(s[j]) {
				j++
			}
			b.WriteString("0x*")
			i = j
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return strings.TrimSpace(b.String())
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// detectPendingCrashReport inspects the rotated Go crash log (<stateDir>/diagnostics/go-crash.log.1)
// and, on macOS, recent Kong*.ips/.crash files in crashDir. Returns nil if no newer crash
// exists than lastReportedKey (or if only stale .ips reports from an older app version exist).
func detectPendingCrashReport(stateDir, crashDir, home string, projects []diagProjectRedaction, lastReportedKey, currentAppVersion string, now time.Time) *pendingCrashReport {
	type cand struct {
		path   string
		source string
		size   int64
		mtime  time.Time
		key    string
	}
	cutoff := now.Add(-maxDiagCrashAge)
	var candidates []cand

	if strings.TrimSpace(stateDir) != "" {
		goCrash := filepath.Join(stateDir, "diagnostics", "go-crash.log.1")
		if info, err := os.Stat(goCrash); err == nil && info.Mode().IsRegular() && info.Size() > 0 && !info.ModTime().Before(cutoff) {
			candidates = append(candidates, cand{
				path:   goCrash,
				source: "go-crash.log.1",
				size:   info.Size(),
				mtime:  info.ModTime(),
				key:    fmt.Sprintf("go-crash.log.1|%d|%d", info.Size(), info.ModTime().Unix()),
			})
		}
	}

	if strings.TrimSpace(crashDir) != "" {
		if entries, err := os.ReadDir(crashDir); err == nil {
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				name := ent.Name()
				lower := strings.ToLower(name)
				if !strings.HasPrefix(lower, "kong") {
					continue
				}
				if !strings.HasSuffix(lower, ".ips") && !strings.HasSuffix(lower, ".crash") {
					continue
				}
				info, iErr := ent.Info()
				if iErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.ModTime().Before(cutoff) {
					continue
				}
				candidates = append(candidates, cand{
					path:   filepath.Join(crashDir, name),
					source: name,
					size:   info.Size(),
					mtime:  info.ModTime(),
					key:    fmt.Sprintf("%s|%d|%d", name, info.Size(), info.ModTime().Unix()),
				})
			}
		}
	}

	if len(candidates) == 0 {
		return nil
	}
	slices.SortFunc(candidates, func(a, b cand) int {
		// Prefer Go panic traces when timestamps are within 60s because they carry full Go stacks.
		diff := b.mtime.Sub(a.mtime)
		if diff > -time.Minute && diff < time.Minute {
			aGo := a.source == "go-crash.log.1"
			bGo := b.source == "go-crash.log.1"
			if aGo != bGo {
				if aGo {
					return -1
				}
				return 1
			}
		}
		return b.mtime.Compare(a.mtime)
	})

	lastKey := strings.TrimSpace(lastReportedKey)
	curVer := strings.TrimSpace(currentAppVersion)
	for _, c := range candidates {
		if c.key == lastKey {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(c.source), ".ips") {
			if rawIPS, err := readRegularHeadNoFollow(c.path, maxIPSReadBytes); err == nil && len(bytes.TrimSpace(rawIPS)) > 0 {
				// Check the header before parsing the body. Large .ips files can exceed
				// maxIPSReadBytes and fail the full JSON parse, but the header still
				// carries the version needed to reject a stale report.
				if hdr, _, ok := splitIPSCrashParts(rawIPS); ok && ipsCrashOlderThan(hdr.AppVersion, curVer) {
					continue
				}
				if parsed, ok := parseAndSummarizeIPSCrash(rawIPS); ok {
					// Skip stale .ips crash reports from an older app version after upgrading
					// so we never falsely attribute an old-version crash to the newly installed build.
					if ipsCrashOlderThan(parsed.appVersion, curVer) {
						continue
					}
					redacted := redact.Secrets(redactDiagnosticPaths(parsed.summary, home, projects))
					redacted = truncateUTF8Bytes(strings.TrimSpace(redacted), maxFeedbackCrashTraceBytes)
					sig := parsed.signature
					if sig == "" {
						sig = computeCrashSignature(redacted)
					}
					return &pendingCrashReport{
						Key:       c.key,
						Source:    c.source,
						SizeBytes: c.size,
						ModTime:   c.mtime,
						Signature: sig,
						Trace:     redacted,
					}
				}
			}
		}
		raw, err := readRegularTailNoFollow(c.path, maxFeedbackCrashTraceBytes)
		if err != nil || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		redacted := redact.Secrets(redactDiagnosticPaths(string(raw), home, projects))
		return &pendingCrashReport{
			Key:       c.key,
			Source:    c.source,
			SizeBytes: c.size,
			ModTime:   c.mtime,
			Signature: computeCrashSignature(redacted),
			Trace:     strings.TrimSpace(redacted),
		}
	}
	return nil
}

func splitIPSCrashParts(raw []byte) (ipsHeaderJSON, []byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ipsHeaderJSON{}, nil, false
	}
	nl := bytes.IndexByte(trimmed, '\n')
	if nl <= 0 || nl+1 >= len(trimmed) {
		return ipsHeaderJSON{}, nil, false
	}
	var hdr ipsHeaderJSON
	if err := json.Unmarshal(trimmed[:nl], &hdr); err != nil {
		return ipsHeaderJSON{}, nil, false
	}
	return hdr, bytes.TrimSpace(trimmed[nl+1:]), true
}

func ipsCrashOlderThan(reportVersion, currentVersion string) bool {
	reportVersion = strings.TrimSpace(reportVersion)
	currentVersion = strings.TrimSpace(currentVersion)
	if reportVersion == "" || currentVersion == "" {
		return false
	}
	cmp, valid := compareFeedbackSemver(reportVersion, currentVersion)
	return valid && cmp < 0
}

type parsedIPSCrash struct {
	appVersion string
	bundleID   string
	signature  string
	summary    string
}

type ipsHeaderJSON struct {
	AppName      string `json:"app_name"`
	AppVersion   string `json:"app_version"`
	BuildVersion string `json:"build_version"`
	BundleID     string `json:"bundleID"`
	Timestamp    string `json:"timestamp"`
	OSVersion    string `json:"os_version"`
	IncidentID   string `json:"incident_id"`
	BugType      string `json:"bug_type"`
}

type ipsBodyJSON struct {
	CaptureTime       string `json:"captureTime"`
	ProcName          string `json:"procName"`
	ProcPath          string `json:"procPath"`
	PID               int    `json:"pid"`
	ParentProc        string `json:"parentProc"`
	CoalitionName     string `json:"coalitionName"`
	CodeSigningID     string `json:"codeSigningID"`
	CodeSigningTeamID string `json:"codeSigningTeamID"`
	CodeSigningFlags  uint64 `json:"codeSigningFlags"`
	BundleInfo        struct {
		ShortVersion string `json:"CFBundleShortVersionString"`
		Version      string `json:"CFBundleVersion"`
		Identifier   string `json:"CFBundleIdentifier"`
	} `json:"bundleInfo"`
	Exception struct {
		Type   string `json:"type"`
		Signal string `json:"signal"`
		Codes  string `json:"codes"`
	} `json:"exception"`
	Termination struct {
		Flags     int      `json:"flags"`
		Code      int      `json:"code"`
		Namespace string   `json:"namespace"`
		Indicator string   `json:"indicator"`
		ByProc    string   `json:"byProc"`
		Reasons   []string `json:"reasons"`
	} `json:"termination"`
	ASI            map[string][]string `json:"asi"`
	FaultingThread *int                `json:"faultingThread"`
	Threads        []struct {
		Triggered bool   `json:"triggered"`
		ID        uint64 `json:"id"`
		Name      string `json:"name"`
		Queue     string `json:"queue"`
		Frames    []struct {
			ImageIndex     int    `json:"imageIndex"`
			ImageOffset    uint64 `json:"imageOffset"`
			Symbol         string `json:"symbol"`
			SymbolLocation uint64 `json:"symbolLocation"`
		} `json:"frames"`
	} `json:"threads"`
	UsedImages []struct {
		Name         string `json:"name"`
		Path         string `json:"path"`
		UUID         string `json:"uuid"`
		ShortVersion string `json:"CFBundleShortVersionString"`
		BundleID     string `json:"CFBundleIdentifier"`
	} `json:"usedImages"`
	ReportNotes []string `json:"reportNotes"`
}

// parseAndSummarizeIPSCrash parses macOS v2 JSON .ips crash files so large reports
// never lose their top-level version/exception/termination headers and always produce
// a deterministic crash signature from the exception + faulting thread frames.
func parseAndSummarizeIPSCrash(raw []byte) (parsedIPSCrash, bool) {
	hdr, bodyRaw, ok := splitIPSCrashParts(raw)
	if !ok {
		return parsedIPSCrash{}, false
	}
	var body ipsBodyJSON
	if err := json.Unmarshal(bodyRaw, &body); err != nil {
		return parsedIPSCrash{}, false
	}

	appVer := strings.TrimSpace(hdr.AppVersion)
	if appVer == "" {
		appVer = strings.TrimSpace(body.BundleInfo.ShortVersion)
	}
	if appVer == "" && len(body.UsedImages) > 0 {
		appVer = strings.TrimSpace(body.UsedImages[0].ShortVersion)
	}
	bundleID := strings.TrimSpace(hdr.BundleID)
	if bundleID == "" {
		bundleID = strings.TrimSpace(body.BundleInfo.Identifier)
	}
	if bundleID == "" && len(body.UsedImages) > 0 {
		bundleID = strings.TrimSpace(body.UsedImages[0].BundleID)
	}

	var b strings.Builder
	b.WriteString("=== macOS Crash Report (.ips) ===\n")
	appName := ipsFirstNonEmpty(hdr.AppName, body.ProcName, "Kong")
	fmt.Fprintf(&b, "App: %s", appName)
	if appVer != "" {
		fmt.Fprintf(&b, " %s", appVer)
	}
	if bv := ipsFirstNonEmpty(hdr.BuildVersion, body.BundleInfo.Version); bv != "" && bv != appVer {
		fmt.Fprintf(&b, " (%s)", bv)
	}
	if bundleID != "" {
		fmt.Fprintf(&b, " [%s]", bundleID)
	}
	b.WriteByte('\n')
	if body.ProcName != "" || body.PID > 0 {
		fmt.Fprintf(&b, "Process: %s (pid %d", ipsFirstNonEmpty(body.ProcName, appName), body.PID)
		if body.ParentProc != "" {
			fmt.Fprintf(&b, ", parent %s", body.ParentProc)
		}
		if body.CoalitionName != "" {
			fmt.Fprintf(&b, ", coalition %s", body.CoalitionName)
		}
		b.WriteString(")\n")
	}
	if ts := ipsFirstNonEmpty(body.CaptureTime, hdr.Timestamp); ts != "" {
		fmt.Fprintf(&b, "Captured: %s\n", ts)
	}
	if hdr.OSVersion != "" {
		fmt.Fprintf(&b, "OS: %s\n", hdr.OSVersion)
	}
	if hdr.IncidentID != "" {
		fmt.Fprintf(&b, "Incident: %s\n", hdr.IncidentID)
	}
	if body.ProcPath != "" {
		fmt.Fprintf(&b, "Path: %s\n", body.ProcPath)
	}
	if body.CodeSigningID != "" || body.CodeSigningTeamID != "" || body.CodeSigningFlags != 0 {
		fmt.Fprintf(&b, "CodeSigning: id=%q team=%q flags=0x%x\n", body.CodeSigningID, body.CodeSigningTeamID, body.CodeSigningFlags)
	}
	if body.Exception.Type != "" || body.Exception.Signal != "" {
		fmt.Fprintf(&b, "Exception: %s", ipsFirstNonEmpty(body.Exception.Type, "UNKNOWN"))
		if body.Exception.Signal != "" {
			fmt.Fprintf(&b, " / %s", body.Exception.Signal)
		}
		if body.Exception.Codes != "" {
			fmt.Fprintf(&b, " [%s]", body.Exception.Codes)
		}
		b.WriteByte('\n')
	}
	if body.Termination.Namespace != "" || body.Termination.Indicator != "" || body.Termination.ByProc != "" {
		fmt.Fprintf(&b, "Termination: %s %d (%s)", body.Termination.Namespace, body.Termination.Code, body.Termination.Indicator)
		if body.Termination.ByProc != "" {
			fmt.Fprintf(&b, " by %s", body.Termination.ByProc)
		}
		if len(body.Termination.Reasons) > 0 {
			fmt.Fprintf(&b, " — %s", strings.Join(body.Termination.Reasons, "; "))
		}
		b.WriteByte('\n')
	}
	if len(body.ASI) > 0 {
		keys := make([]string, 0, len(body.ASI))
		for k := range body.ASI {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if vals := body.ASI[k]; len(vals) > 0 {
				fmt.Fprintf(&b, "ASI[%s]: %s\n", k, strings.Join(vals, " | "))
			}
		}
	}

	faultIdx := -1
	if body.FaultingThread != nil && *body.FaultingThread >= 0 && *body.FaultingThread < len(body.Threads) {
		faultIdx = *body.FaultingThread
	} else {
		for i, th := range body.Threads {
			if th.Triggered {
				faultIdx = i
				break
			}
		}
	}

	referencedImages := map[int]bool{}
	if len(body.UsedImages) > 0 {
		referencedImages[0] = true
	}

	imageName := func(idx int) string {
		if idx >= 0 && idx < len(body.UsedImages) {
			if n := strings.TrimSpace(body.UsedImages[idx].Name); n != "" {
				return n
			}
			if p := strings.TrimSpace(body.UsedImages[idx].Path); p != "" {
				return filepath.Base(p)
			}
		}
		return fmt.Sprintf("image#%d", idx)
	}

	writeThread := func(title string, idx, maxFrames int, collectSig *[]string) {
		if idx < 0 || idx >= len(body.Threads) {
			return
		}
		th := body.Threads[idx]
		fmt.Fprintf(&b, "\n--- %s (thread %d", title, idx)
		if th.Name != "" {
			fmt.Fprintf(&b, ", %s", th.Name)
		} else if th.Queue != "" {
			fmt.Fprintf(&b, ", queue=%s", th.Queue)
		}
		b.WriteString(") ---\n")
		if len(th.Frames) == 0 {
			b.WriteString("(no stack frames)\n")
			return
		}
		limit := min(len(th.Frames), maxFrames)
		for fi := 0; fi < limit; fi++ {
			fr := th.Frames[fi]
			referencedImages[fr.ImageIndex] = true
			img := imageName(fr.ImageIndex)
			if fr.Symbol != "" {
				fmt.Fprintf(&b, "%2d  %-28s %s + %d (offset 0x%x)\n", fi, img, fr.Symbol, fr.SymbolLocation, fr.ImageOffset)
				if collectSig != nil && len(*collectSig) < 6 {
					*collectSig = append(*collectSig, img+":"+fr.Symbol)
				}
			} else {
				fmt.Fprintf(&b, "%2d  %-28s +0x%x\n", fi, img, fr.ImageOffset)
				if collectSig != nil && len(*collectSig) < 6 {
					*collectSig = append(*collectSig, fmt.Sprintf("%s:+0x%x", img, fr.ImageOffset))
				}
			}
		}
		if len(th.Frames) > limit {
			fmt.Fprintf(&b, "... (%d more frames omitted)\n", len(th.Frames)-limit)
		}
	}

	var sigParts []string
	if bundleID != "" {
		sigParts = append(sigParts, "bundle:"+bundleID)
	}
	if body.Exception.Type != "" || body.Exception.Signal != "" {
		sigParts = append(sigParts, "exc:"+body.Exception.Type+"/"+body.Exception.Signal)
	}
	if body.Termination.Namespace != "" || body.Termination.Indicator != "" {
		sigParts = append(sigParts, "term:"+body.Termination.Namespace+"/"+body.Termination.Indicator)
	}

	var frameSig []string
	if faultIdx >= 0 {
		writeThread("Faulting Thread", faultIdx, 40, &frameSig)
	}
	if faultIdx != 0 && len(body.Threads) > 0 {
		writeThread("Main Thread", 0, 25, nil)
	}
	sigParts = append(sigParts, frameSig...)

	if len(referencedImages) > 0 {
		imgIndices := make([]int, 0, len(referencedImages))
		for idx := range referencedImages {
			if idx >= 0 && idx < len(body.UsedImages) {
				imgIndices = append(imgIndices, idx)
			}
		}
		slices.Sort(imgIndices)
		b.WriteString("\n--- Referenced Binary Images ---\n")
		for _, idx := range imgIndices {
			img := body.UsedImages[idx]
			fmt.Fprintf(&b, "[%d] %s", idx, ipsFirstNonEmpty(img.Name, "<unnamed>"))
			if img.ShortVersion != "" {
				fmt.Fprintf(&b, " %s", img.ShortVersion)
			}
			if img.UUID != "" {
				fmt.Fprintf(&b, " <%s>", img.UUID)
			}
			if img.Path != "" {
				fmt.Fprintf(&b, " %s", img.Path)
			}
			b.WriteByte('\n')
		}
	}
	if len(body.ReportNotes) > 0 {
		b.WriteString("\n--- Report Notes ---\n")
		for _, note := range body.ReportNotes {
			if s := strings.TrimSpace(note); s != "" {
				fmt.Fprintf(&b, "- %s\n", s)
			}
		}
	}

	sig := ""
	if len(sigParts) > 0 {
		sum := sha256.Sum256([]byte(strings.Join(sigParts, "\n")))
		sig = hex.EncodeToString(sum[:6])
	}
	return parsedIPSCrash{
		appVersion: appVer,
		bundleID:   bundleID,
		signature:  sig,
		summary:    b.String(),
	}, true
}

func ipsFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

// compareFeedbackSemver compares dotted numeric versions (e.g. "0.2.25" vs "0.2.29").
// Pre-release suffixes after '-' are stripped for coarse ordering (e.g. "0.2.29-beta.1" -> 0.2.29).
func compareFeedbackSemver(a, b string) (int, bool) {
	pa, okA := parseFeedbackVersionTuple(a)
	pb, okB := parseFeedbackVersionTuple(b)
	if !okA || !okB {
		return 0, false
	}
	n := max(len(pa), len(pb))
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1, true
		}
		if va > vb {
			return 1, true
		}
	}
	return 0, true
}

func parseFeedbackVersionTuple(v string) ([]int, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if s == "" {
		return nil, false
	}
	if core, _, ok := strings.Cut(s, "-"); ok {
		s = core
	}
	if core, _, ok := strings.Cut(s, "+"); ok {
		s = core
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return nil, false
	}
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// checkPendingCrashOnStartup performs a single bounded check off the main thread
// for an unreported crash from the previous session. Zero timers or polling loops.
func (a *app) checkPendingCrashOnStartup() {
	if a == nil || a.launchOpts.Canary || a.feedback.startupChecked {
		return
	}
	a.feedback.startupChecked = true
	stateDir := a.diagnosticsStateDir()
	if stateDir == "" {
		return
	}
	home, _ := os.UserHomeDir()
	crashDir := a.diag.crashDir
	if crashDir == "" && platformDesktop && home != "" {
		crashDir = filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	}
	lastKey := a.prefs.Developer.LastReportedCrashKey
	currentVersion := a.appVersion()
	projects := a.diagProjectRedactionsSnapshot()

	go func() {
		found := detectPendingCrashReport(stateDir, crashDir, home, projects, lastKey, currentVersion, time.Now())
		if found == nil {
			return
		}
		mygo.RunOnMain(func() {
			if a.allowQuit || a.prefs.Developer.LastReportedCrashKey == found.Key {
				return
			}
			a.feedback.pendingCrash = found
			a.feedback.crashBannerVisible = true
			a.queueToast("warning", a.msg().FeedbackCrashDetectedTitle(), a.msg().FeedbackCrashDetectedDetail())
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) diagProjectRedactionsSnapshot() []diagProjectRedaction {
	var out []diagProjectRedaction
	for _, p := range a.agent.index.Projects {
		if strings.TrimSpace(p.RootPath) != "" {
			out = append(out, diagProjectRedaction{ID: p.ID, RootPath: p.RootPath})
		}
	}
	return out
}

func (a *app) openFeedbackDialog(crashMode bool, fromSettings bool) {
	trigger := "settings"
	if crashMode {
		trigger = "crash_prompt"
	} else if !fromSettings {
		trigger = "menu"
	}
	a.openFeedbackDialogWithTrigger(crashMode, fromSettings, trigger)
}

func (a *app) openFeedbackDialogWithTrigger(crashMode bool, fromSettings bool, trigger string) {
	f := &a.feedback
	f.open = true
	f.openInSettings = fromSettings
	f.capturePromptVisible = false
	f.submitTrigger = strings.TrimSpace(trigger)
	f.errKind = ""
	f.errDetail = ""
	f.sending = false
	if !f.includeDiagnostics && f.message == "" {
		f.includeDiagnostics = true
	}
	if crashMode && f.pendingCrash != nil {
		f.kind = feedbackKindCrash
		f.includeCrashTrace = true
		f.includeDiagnostics = true
	} else {
		if f.kind == feedbackKindCrash && f.pendingCrash == nil {
			f.kind = feedbackKindFeedback
		}
		f.includeCrashTrace = f.pendingCrash != nil && f.kind == feedbackKindCrash
	}
	a.invalidateAllWindows()
}

// onMobileCaptureEvent responds to native iOS/iPadOS screenshot and screen-recording
// notifications across every page and state (workspace, settings, onboarding,
// screensaver, modals, previews). While the feedback dialog itself is already open,
// the prompt card is omitted so it does not cover the active composer.
func (a *app) onMobileCaptureEvent(event string, now time.Time) {
	if a == nil || a.allowQuit || a.isDesktopPlatform() {
		return
	}
	f := &a.feedback
	switch event {
	case "screen_recording_started":
		f.screenRecordingActive = true
		return
	case "screen_recording_stopped":
		f.screenRecordingActive = false
		if f.open {
			return
		}
		f.captureTrigger = "screen_recording"
		f.capturePromptVisible = true
		f.capturePromptExpiresAt = now.Add(mobileCapturePromptTTL)
		a.invalidateAllWindows()
	case "user_screenshot":
		if f.open {
			return
		}
		f.captureTrigger = "screenshot"
		f.capturePromptVisible = true
		f.capturePromptExpiresAt = now.Add(mobileCapturePromptTTL)
		a.invalidateAllWindows()
	}
}

func (a *app) dismissCapturePrompt(_ time.Time) {
	f := &a.feedback
	f.capturePromptVisible = false
	f.capturePromptExpiresAt = time.Time{}
	a.invalidateAllWindows()
}

func (a *app) openFeedbackFromCapturePrompt() {
	f := &a.feedback
	trig := f.captureTrigger
	if trig == "" {
		trig = "screenshot"
	}
	f.capturePromptVisible = false
	f.capturePromptExpiresAt = time.Time{}
	f.kind = feedbackKindBug
	f.includeDiagnostics = true
	a.openFeedbackDialogWithTrigger(false, false, trig)
	a.attachRecentMobileCaptureAsync(trig)
}

// attachRecentMobileCaptureAsync exports the just-captured iOS/iPadOS screenshot
// or screen recording and automatically appends it to the open feedback dialog's
// images/attachments list without blocking the UI thread.
func (a *app) attachRecentMobileCaptureAsync(kind string) {
	if a == nil || a.isDesktopPlatform() {
		return
	}
	svc := a.ensureMobileKeepAliveBackend()
	if svc == nil {
		return
	}
	a.feedback.capturingMedia = true
	a.invalidateAllWindows()

	run := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// Request Photos read access just-in-time on this explicit user action so
		// full-res OS screenshots and ReplayKit screen recordings can be auto-imported.
		// If denied for a screenshot, ExportRecentCapture still falls back to the
		// zero-permission live window snapshot.
		_ = ensureMobilePhotosPermission(ctx)
		path, _ := svc.ExportRecentCapture(ctx, kind)
		a.runHubUIUpdate(func() {
			a.feedback.capturingMedia = false
			if strings.TrimSpace(path) != "" {
				a.addFeedbackAttachments(path)
			} else {
				a.invalidateAllWindows()
			}
		})
	}

	if !a.runtimeReady {
		run()
		return
	}
	go run()
}

func (a *app) closeFeedbackDialog() {
	a.feedback.open = false
	a.feedback.errKind = ""
	a.feedback.errDetail = ""
	a.invalidateAllWindows()
}

func (a *app) dismissPendingCrashReport() {
	if a.feedback.pendingCrash != nil {
		a.prefs.Developer.LastReportedCrashKey = a.feedback.pendingCrash.Key
		a.preferencesChanged()
	}
	a.feedback.pendingCrash = nil
	a.feedback.crashBannerVisible = false
	a.invalidateAllWindows()
}

func (a *app) buildFeedbackDiagnosticsText() string {
	home, _ := os.UserHomeDir()
	projects := a.diagProjectRedactionsSnapshot()
	var parts []string
	if summary := strings.TrimSpace(a.debugSummaryClipboardText()); summary != "" {
		parts = append(parts, summary)
	}
	if stateDir := a.diagnosticsStateDir(); stateDir != "" {
		clientLog := filepath.Join(stateDir, "diagnostics", "client.log")
		if raw, err := readRegularTailNoFollow(clientLog, maxFeedbackClientLogBytes); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			parts = append(parts, "--- recent client.log ---\n"+strings.TrimSpace(string(raw)))
		}
	}
	joined := strings.Join(parts, "\n\n")
	return strings.TrimSpace(redact.Secrets(redactDiagnosticPaths(joined, home, projects)))
}

func feedbackAttachmentMIME(ext string) (mimeType string, isImage bool) {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".webp":
		return "image/webp", true
	case ".gif":
		return "image/gif", true
	case ".heic", ".heif":
		return "image/heic", true
	case ".svg":
		return "image/svg+xml", true
	case ".mp4", ".m4v":
		return "video/mp4", false
	case ".mov":
		return "video/quicktime", false
	case ".webm":
		return "video/webm", false
	case ".pdf":
		return "application/pdf", false
	case ".zip":
		return "application/zip", false
	case ".json", ".jsonl":
		return "application/json", false
	case ".txt", ".log", ".md", ".ips", ".crash", ".diff", ".patch", ".yaml", ".yml", ".toml", ".csv", ".xml", ".ini", ".conf":
		return "text/plain", false
	default:
		return "application/octet-stream", false
	}
}

func isFeedbackTextAttachment(ext string) bool {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".txt", ".log", ".json", ".jsonl", ".md", ".ips", ".crash", ".diff", ".patch", ".yaml", ".yml", ".toml", ".csv", ".xml", ".ini", ".conf":
		return true
	default:
		return false
	}
}

func readFeedbackAttachmentBytes(att *feedbackAttachment) ([]byte, error) {
	if att == nil {
		return nil, os.ErrNotExist
	}
	if len(att.Data) > 0 {
		return append([]byte(nil), att.Data...), nil
	}
	if strings.TrimSpace(att.Path) == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(att.Path)
}

func decodeFeedbackThumbnail(ext string, data []byte) ui.ImageSource {
	if len(data) == 0 {
		return nil
	}
	if strings.EqualFold(ext, ".svg") {
		src, _ := ui.ParseSVG(data)
		return src
	}
	src, _ := ui.DecodeBitmap(data)
	return src
}

func (a *app) addFeedbackAttachments(paths ...string) int {
	if len(paths) == 0 {
		return 0
	}
	f := &a.feedback
	added := 0

	for _, rawPath := range paths {
		clean := strings.TrimSpace(rawPath)
		if clean == "" {
			continue
		}
		clean = filepath.Clean(clean)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = abs
		}
		dup := false
		for _, existing := range f.attachments {
			if existing.Path != "" && existing.Path == clean {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		info, err := os.Stat(clean)
		name := filepath.Base(clean)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			f.errKind = "attachment_read_failed"
			f.errDetail = name
			continue
		}
		ext := filepath.Ext(name)
		mimeType, isImage := feedbackAttachmentMIME(ext)

		// Decode a lightweight UI thumbnail for image attachments without retaining
		// arbitrarily large video/archive/photo payloads in RAM.
		var thumb ui.ImageSource
		if isImage && info.Size() <= feedbackThumbDecodeMaxBytes {
			if raw, rErr := os.ReadFile(clean); rErr == nil && len(raw) > 0 {
				thumb = decodeFeedbackThumbnail(ext, raw)
			}
		}

		f.nextAttachmentSeq++
		f.attachments = append(f.attachments, feedbackAttachment{
			ID:        fmt.Sprintf("att-%d", f.nextAttachmentSeq),
			Path:      clean,
			Name:      name,
			MimeType:  mimeType,
			SizeBytes: info.Size(),
			IsImage:   isImage,
			Thumb:     thumb,
		})
		added++
	}
	if added > 0 && f.errKind == "message_required" {
		f.errKind = ""
		f.errDetail = ""
	}
	a.invalidateAllWindows()
	return added
}

func (a *app) addFeedbackPastedImage(pngBytes []byte) bool {
	if len(pngBytes) == 0 {
		return false
	}
	f := &a.feedback
	data := append([]byte(nil), pngBytes...)
	name := fmt.Sprintf("screenshot-%s.png", time.Now().Format("150405"))
	thumb := decodeFeedbackThumbnail(".png", data)
	f.nextAttachmentSeq++
	f.attachments = append(f.attachments, feedbackAttachment{
		ID:        fmt.Sprintf("att-%d", f.nextAttachmentSeq),
		Name:      name,
		MimeType:  "image/png",
		SizeBytes: int64(len(data)),
		IsImage:   true,
		Data:      data,
		Thumb:     thumb,
	})
	if f.errKind == "message_required" {
		f.errKind = ""
		f.errDetail = ""
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) removeFeedbackAttachment(index int) {
	f := &a.feedback
	if index < 0 || index >= len(f.attachments) {
		return
	}
	f.attachments = append(f.attachments[:index], f.attachments[index+1:]...)
	if len(f.attachments) == 0 {
		f.attachments = nil
	}
	if f.errKind == "attachment_read_failed" {
		f.errKind = ""
		f.errDetail = ""
	}
	a.invalidateAllWindows()
}

func (a *app) findFeedbackAttachmentByID(attID string) (int, *feedbackAttachment) {
	if attID == "" {
		return -1, nil
	}
	for i := range a.feedback.attachments {
		if a.feedback.attachments[i].ID == attID {
			return i, &a.feedback.attachments[i]
		}
	}
	return -1, nil
}

func (a *app) previewFeedbackAttachment(attID string) {
	_, att := a.findFeedbackAttachmentByID(attID)
	if att == nil || !att.IsImage {
		return
	}
	raw, err := readFeedbackAttachmentBytes(att)
	if err != nil && att.Thumb == nil {
		return
	}
	src := att.Thumb
	if src == nil {
		src = decodeFeedbackThumbnail(filepath.Ext(att.Name), raw)
	}
	if src == nil {
		return
	}
	w, h := ui.ImageSize(src)
	var gifData []byte
	if att.MimeType == "image/gif" && len(raw) > 0 {
		gifData = raw
	}
	target := &agentImageEditTarget{feedbackAttID: att.ID}
	a.openImagePreviewWithEditTarget(att.Name, src, int(w), int(h), att.SizeBytes, gifData, target)
	a.agent.imagePreview.inSettingsWindow = a.feedback.openInSettings
}

func (a *app) replaceFeedbackAttachmentImage(attID string, pngBytes []byte, previewBmp *ui.Bitmap) bool {
	if len(pngBytes) == 0 {
		return false
	}
	idx, att := a.findFeedbackAttachmentByID(attID)
	if idx < 0 || att == nil {
		return false
	}
	baseName := att.Name
	if ext := filepath.Ext(baseName); !strings.EqualFold(ext, ".png") {
		stem := strings.TrimSuffix(baseName, ext)
		if stem == "" {
			stem = "image"
		}
		baseName = stem + ".png"
	}
	data := append([]byte(nil), pngBytes...)
	var thumb ui.ImageSource
	if decoded, err := ui.DecodeBitmap(data); err == nil && decoded != nil {
		thumb = decoded
	} else if previewBmp != nil {
		thumb = previewBmp
	}
	att.Name = baseName
	att.Path = "" // edited bytes now supersede the original on-disk file
	att.MimeType = "image/png"
	att.SizeBytes = int64(len(data))
	att.Data = data
	att.Thumb = thumb
	att.IsImage = true
	a.invalidateAllWindows()
	return true
}

func (a *app) openFeedbackFilePicker() {
	tx := a.msg()
	parentWin := a.win
	if a.feedback.openInSettings && a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		parentWin = a.settingsWin
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   parentWin,
			Title:    tx.FeedbackAddAttachmentsAction(),
			Multiple: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.agentRunOnMain(func() {
			a.addFeedbackAttachments(paths...)
		})
	}()
}

func (a *app) buildFeedbackPayload() feedbackReportPayload {
	f := &a.feedback
	a.diag.mu.Lock()
	osVer := a.diag.osVersion
	a.diag.mu.Unlock()
	if osVer == "" && platformDesktop {
		osVer = probeMacOSVersion()
	}

	p := feedbackReportPayload{
		Kind:        feedbackKindString(f.kind),
		Trigger:     strings.TrimSpace(f.submitTrigger),
		Message:     strings.TrimSpace(f.message),
		Contact:     strings.TrimSpace(f.contact),
		Platform:    a.feedbackPlatformName(),
		AppVersion:  a.appVersion(),
		CoreBuildID: CoreBuildID,
		OSVersion:   osVer,
		Arch:        runtime.GOARCH,
		Locale:      a.currentLocale(),
	}
	if f.includeCrashTrace && f.pendingCrash != nil {
		p.CrashSignature = f.pendingCrash.Signature
		p.CrashSource = f.pendingCrash.Source
		p.CrashTrace = f.pendingCrash.Trace
	}
	if f.includeDiagnostics {
		p.DiagnosticsSummary = a.buildFeedbackDiagnosticsText()
	}
	return p
}

func uploadFeedbackAttachment(
	ctx context.Context,
	client *http.Client,
	endpointBase, authToken, appVersion string,
	att feedbackAttachment,
	home string,
	projects []diagProjectRedaction,
) (feedbackUploadedAttachment, error) {
	base := strings.TrimRight(strings.TrimSpace(endpointBase), "/")
	if base == "" {
		return feedbackUploadedAttachment{}, errors.New("feedback endpoint not configured")
	}

	var bodyReader io.Reader
	var closer io.Closer
	var contentLength int64

	if len(att.Data) > 0 {
		bodyReader = bytes.NewReader(att.Data)
		contentLength = int64(len(att.Data))
	} else {
		ext := filepath.Ext(att.Name)
		if isFeedbackTextAttachment(ext) && att.SizeBytes > 0 && att.SizeBytes <= feedbackTextRedactMaxBytes {
			raw, err := os.ReadFile(att.Path)
			if err != nil {
				return feedbackUploadedAttachment{}, err
			}
			redacted := []byte(redact.Secrets(redactDiagnosticPaths(string(raw), home, projects)))
			bodyReader = bytes.NewReader(redacted)
			contentLength = int64(len(redacted))
		} else {
			f, err := os.Open(att.Path)
			if err != nil {
				return feedbackUploadedAttachment{}, err
			}
			closer = f
			if info, sErr := f.Stat(); sErr == nil && info.Mode().IsRegular() {
				contentLength = info.Size()
			}
			bodyReader = f
		}
	}
	if closer != nil {
		defer closer.Close()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/attachments", bodyReader)
	if err != nil {
		return feedbackUploadedAttachment{}, err
	}
	if contentLength > 0 {
		req.ContentLength = contentLength
	}
	mimeType := strings.TrimSpace(att.MimeType)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", mimeType)
	req.Header.Set("X-Kong-Filename", url.PathEscape(att.Name))
	req.Header.Set("User-Agent", "Kong/"+appVersion)
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("X-Kong-Feedback-Token", tok)
	}
	if client == nil {
		client = &http.Client{Timeout: feedbackUploadTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return feedbackUploadedAttachment{}, err
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out feedbackAttachmentUploadResponse
	_ = json.Unmarshal(bodyBytes, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !out.OK || strings.TrimSpace(out.URL) == "" {
		reason := strings.TrimSpace(out.Reason)
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return feedbackUploadedAttachment{}, fmt.Errorf("%s: %s", att.Name, reason)
	}
	return feedbackUploadedAttachment{
		Name:      firstNonEmptyString(out.Name, att.Name),
		MimeType:  firstNonEmptyString(out.MimeType, mimeType),
		SizeBytes: out.SizeBytes,
		IsImage:   out.IsImage,
		URL:       out.URL,
		RawURL:    out.RawURL,
	}, nil
}

func (a *app) formatFeedbackClipboardText() string {
	p := a.buildFeedbackPayload()
	var b strings.Builder
	fmt.Fprintf(&b, "Kong Report (%s / %s)\n", p.Kind, p.Platform)
	fmt.Fprintf(&b, "Version: %s (core=%s, arch=%s, os=%s, locale=%s)\n",
		p.AppVersion, p.CoreBuildID, p.Arch, p.OSVersion, p.Locale)
	if p.Contact != "" {
		fmt.Fprintf(&b, "Contact: %s\n", p.Contact)
	}
	if len(a.feedback.attachments) > 0 {
		var names []string
		for _, att := range a.feedback.attachments {
			names = append(names, fmt.Sprintf("%s (%s)", att.Name, formatDiagnosticSize(att.SizeBytes)))
		}
		fmt.Fprintf(&b, "Attachments: %s\n", strings.Join(names, ", "))
	}
	if p.Message != "" {
		fmt.Fprintf(&b, "\n%s\n", p.Message)
	}
	if p.CrashTrace != "" {
		fmt.Fprintf(&b, "\n--- Crash Trace (%s, sig=%s) ---\n%s\n", p.CrashSource, p.CrashSignature, p.CrashTrace)
	}
	if p.DiagnosticsSummary != "" {
		fmt.Fprintf(&b, "\n--- Diagnostics ---\n%s\n", p.DiagnosticsSummary)
	}
	return b.String()
}

func sendFeedbackPayload(ctx context.Context, client *http.Client, endpointBase, authToken string, payload feedbackReportPayload) (feedbackSubmitResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(endpointBase), "/")
	if base == "" {
		return feedbackSubmitResponse{}, errors.New("feedback endpoint not configured")
	}
	path := "/v1/feedback"
	if payload.Kind == "crash" {
		path = "/v1/crash"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return feedbackSubmitResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return feedbackSubmitResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Kong/"+payload.AppVersion)
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("X-Kong-Feedback-Token", tok)
	}
	if client == nil {
		client = &http.Client{Timeout: feedbackHTTPTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return feedbackSubmitResponse{}, err
	}
	defer resp.Body.Close()
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	var out feedbackSubmitResponse
	_ = json.Unmarshal(bodyBytes, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !out.OK {
		reason := strings.TrimSpace(out.Reason)
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return out, errors.New(reason)
	}
	if strings.TrimSpace(out.ID) == "" && out.IssueNumber > 0 {
		out.ID = fmt.Sprintf("GH-%d", out.IssueNumber)
	}
	return out, nil
}

func (a *app) submitFeedbackReportAsync() {
	f := &a.feedback
	if f.sending {
		return
	}
	hasCrash := f.includeCrashTrace && f.pendingCrash != nil && strings.TrimSpace(f.pendingCrash.Trace) != ""
	if strings.TrimSpace(f.message) == "" && len(f.attachments) == 0 && !(f.kind == feedbackKindCrash && hasCrash) {
		f.errKind = "message_required"
		f.errDetail = ""
		a.invalidateAllWindows()
		return
	}
	endpoint := a.feedbackEndpointURL()
	if endpoint == "" {
		f.errKind = "not_configured"
		f.errDetail = ""
		a.invalidateAllWindows()
		return
	}

	payload := a.buildFeedbackPayload()
	attachmentsSnap := slices.Clone(f.attachments)
	home, _ := os.UserHomeDir()
	projects := a.diagProjectRedactionsSnapshot()
	token := a.feedbackAuthToken()
	client := f.httpClient
	var crashKey string
	if hasCrash && f.pendingCrash != nil {
		crashKey = f.pendingCrash.Key
	}

	f.sending = true
	f.uploadIndex = 0
	f.uploadTotal = len(attachmentsSnap)
	f.errKind = ""
	f.errDetail = ""
	a.invalidateAllWindows()

	finish := func(res feedbackSubmitResponse, err error) {
		a.feedback.sending = false
		a.feedback.uploadIndex = 0
		a.feedback.uploadTotal = 0
		if err != nil {
			a.feedback.errKind = "send_failed"
			a.feedback.errDetail = err.Error()
			a.invalidateAllWindows()
			return
		}
		a.feedback.lastReportID = res.ID
		a.feedback.message = ""
		a.feedback.attachments = nil
		a.feedback.open = false
		a.feedback.errKind = ""
		a.feedback.errDetail = ""
		if crashKey != "" {
			a.prefs.Developer.LastReportedCrashKey = crashKey
			a.preferencesChanged()
			if a.feedback.pendingCrash != nil && a.feedback.pendingCrash.Key == crashKey {
				a.feedback.pendingCrash = nil
				a.feedback.crashBannerVisible = false
			}
		}
		idLabel := res.ID
		if idLabel == "" {
			idLabel = "ok"
		}
		a.pushFeedbackToast(a.msg().FeedbackSentToastFmt(idLabel))
		a.invalidateAllWindows()
	}

	runSubmit := func() (feedbackSubmitResponse, error) {
		if len(attachmentsSnap) > 0 {
			uploaded := make([]feedbackUploadedAttachment, 0, len(attachmentsSnap))
			for i, att := range attachmentsSnap {
				idx := i + 1
				a.runHubUIUpdate(func() {
					a.feedback.uploadIndex = idx
					a.invalidateAllWindows()
				})
				upCtx, upCancel := context.WithTimeout(context.Background(), feedbackUploadTimeout)
				meta, upErr := uploadFeedbackAttachment(upCtx, client, endpoint, token, payload.AppVersion, att, home, projects)
				upCancel()
				if upErr != nil {
					return feedbackSubmitResponse{}, upErr
				}
				uploaded = append(uploaded, meta)
			}
			payload.UploadedAttachments = uploaded
		}
		ctx, cancel := context.WithTimeout(context.Background(), feedbackHTTPTimeout)
		defer cancel()
		return sendFeedbackPayload(ctx, client, endpoint, token, payload)
	}

	if !a.runtimeReady {
		res, err := runSubmit()
		finish(res, err)
		return
	}

	go func() {
		res, err := runSubmit()
		mygo.RunOnMain(func() { finish(res, err) })
	}()
}

func (a *app) pushFeedbackToast(title string) {
	a.queueToast("success", title, "")
}
