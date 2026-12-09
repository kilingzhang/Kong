package shell

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/redact"
)

type DetectCrashOpts struct {
	StateDir          string
	CrashDir          string
	Home              string
	Projects          []ProjectRedaction
	LastReportedKey   string
	CurrentAppVersion string
	Now               time.Time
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

// isKongCrashFileName reports whether name follows the macOS crash-report
// naming convention for the Kong process. Modern reports are named
// "<process>-<timestamp>.ips"; legacy reports use a "<process>*.crash" name.
// Requiring a boundary after "kong" keeps unrelated tools such as kong_wsbench
// out of crash detection and diagnostic uploads.
func isKongCrashFileName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.HasSuffix(lower, ".ips"):
		return strings.HasPrefix(lower, "kong-")
	case strings.HasSuffix(lower, ".crash"):
		return strings.HasPrefix(lower, "kong")
	}
	return false
}

const kongAppBundleID = "app.kong"

type ipsProcessIdentity struct {
	bundleID string
	procName string
	procPath string
}

func ipsProcPathBelongsToKong(procPath string) bool {
	normalized := strings.ToLower(filepath.ToSlash(strings.TrimSpace(procPath)))
	return strings.HasSuffix(normalized, "/kong.app/contents/macos/kong")
}

func ipsIdentityBelongsToKong(identity ipsProcessIdentity) bool {
	return strings.EqualFold(strings.TrimSpace(identity.bundleID), kongAppBundleID) &&
		strings.EqualFold(strings.TrimSpace(identity.procName), "Kong") &&
		ipsProcPathBelongsToKong(identity.procPath)
}

// parseIPSProcessIdentity extracts the fields that prove the report came from
// Kong. The decoder stops as soon as those fields are known, so large tail
// sections such as vmSummary do not make a valid report unreadable.
func parseIPSProcessIdentity(raw []byte) (ipsProcessIdentity, bool) {
	hdr, bodyRaw, ok := splitIPSCrashParts(raw)
	if !ok {
		return ipsProcessIdentity{}, false
	}
	identity := ipsProcessIdentity{bundleID: strings.TrimSpace(hdr.BundleID)}
	if bodyRaw[0] != '{' {
		return ipsProcessIdentity{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(bodyRaw))
	tok, err := dec.Token()
	if err != nil {
		return ipsProcessIdentity{}, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return ipsProcessIdentity{}, false
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return ipsProcessIdentity{}, false
		}
		key, _ := keyTok.(string)
		switch key {
		case "procName":
			if err := dec.Decode(&identity.procName); err != nil {
				return ipsProcessIdentity{}, false
			}
		case "procPath":
			if err := dec.Decode(&identity.procPath); err != nil {
				return ipsProcessIdentity{}, false
			}
		case "bundleInfo":
			var bundleInfo struct {
				Identifier string `json:"CFBundleIdentifier"`
			}
			if err := dec.Decode(&bundleInfo); err != nil {
				return ipsProcessIdentity{}, false
			}
			if strings.TrimSpace(identity.bundleID) == "" {
				identity.bundleID = strings.TrimSpace(bundleInfo.Identifier)
			}
		default:
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return ipsProcessIdentity{}, false
			}
		}
		if identity.bundleID != "" && identity.procName != "" && identity.procPath != "" {
			break
		}
	}
	return identity, true
}

func summarizeIncompleteIPSCrash(hdr ipsHeaderJSON, identity ipsProcessIdentity) string {
	var b strings.Builder
	b.WriteString("=== macOS Crash Report (.ips, incomplete) ===\n")
	fmt.Fprintf(&b, "App: %s", ipsFirstNonEmpty(hdr.AppName, identity.procName, "Kong"))
	if v := strings.TrimSpace(hdr.AppVersion); v != "" {
		fmt.Fprintf(&b, " %s", v)
	}
	if v := strings.TrimSpace(hdr.BuildVersion); v != "" {
		fmt.Fprintf(&b, " (%s)", v)
	}
	if v := strings.TrimSpace(identity.bundleID); v != "" {
		fmt.Fprintf(&b, " [%s]", v)
	}
	b.WriteByte('\n')
	if identity.procName != "" {
		fmt.Fprintf(&b, "Process: %s\n", identity.procName)
	}
	if identity.procPath != "" {
		fmt.Fprintf(&b, "Path: %s\n", identity.procPath)
	}
	if v := strings.TrimSpace(hdr.Timestamp); v != "" {
		fmt.Fprintf(&b, "Captured: %s\n", v)
	}
	if v := strings.TrimSpace(hdr.OSVersion); v != "" {
		fmt.Fprintf(&b, "OS: %s\n", v)
	}
	if v := strings.TrimSpace(hdr.IncidentID); v != "" {
		fmt.Fprintf(&b, "Incident: %s\n", v)
	}
	fmt.Fprintf(
		&b,
		"Note: crash report exceeded the %d-byte read limit; stack details were truncated.\n",
		maxIPSReadBytes,
	)
	return b.String()
}

// isKongIPSCrashFile verifies both the report header and the process identity
// in the body. A Kong-looking filename or bundle identifier alone is not enough
// to attribute a report to the installed Kong app.
func isKongIPSCrashFile(path string) bool {
	raw, err := readRegularHeadNoFollow(path, maxIPSReadBytes)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	identity, ok := parseIPSProcessIdentity(raw)
	return ok && ipsIdentityBelongsToKong(identity)
}

// detectPendingCrashReport inspects the rotated Go crash log (<stateDir>/diagnostics/go-crash.log.1)
// and, on macOS, recent Kong crash reports in crashDir. Returns nil if no newer crash
// exists than lastReportedKey (or if only stale .ips reports from an older app version exist).
func detectPendingCrashReport(opts DetectCrashOpts) *PendingCrashReport {
	type cand struct {
		path   string
		source string
		size   int64
		mtime  time.Time
		key    string
	}
	cutoff := opts.Now.Add(-maxDiagCrashAge)
	var candidates []cand

	if strings.TrimSpace(opts.StateDir) != "" {
		goCrash := filepath.Join(opts.StateDir, "diagnostics", "go-crash.log.1")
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

	if strings.TrimSpace(opts.CrashDir) != "" {
		if entries, err := os.ReadDir(opts.CrashDir); err == nil {
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				name := ent.Name()
				if !isKongCrashFileName(name) {
					continue
				}
				info, iErr := ent.Info()
				if iErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.ModTime().Before(cutoff) {
					continue
				}
				candidates = append(candidates, cand{
					path:   filepath.Join(opts.CrashDir, name),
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

	lastKey := strings.TrimSpace(opts.LastReportedKey)
	curVer := strings.TrimSpace(opts.CurrentAppVersion)
	for _, c := range candidates {
		if c.key == lastKey {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(c.source), ".ips") {
			rawIPS, err := readRegularHeadNoFollow(c.path, maxIPSReadBytes)
			if err != nil || len(bytes.TrimSpace(rawIPS)) == 0 {
				continue
			}
			hdr, _, ok := splitIPSCrashParts(rawIPS)
			if !ok {
				continue
			}
			if ipsCrashOlderThan(hdr.AppVersion, curVer) {
				continue
			}
			identity, identityOK := parseIPSProcessIdentity(rawIPS)
			if !identityOK || !ipsIdentityBelongsToKong(identity) {
				continue
			}
			if parsed, ok := parseAndSummarizeIPSCrash(rawIPS); ok {
				if ipsCrashOlderThan(parsed.appVersion, curVer) {
					continue
				}
				redacted := redact.Secrets(RedactDiagnosticPaths(parsed.summary, opts.Home, opts.Projects))
				redacted = truncateUTF8Bytes(strings.TrimSpace(redacted), maxFeedbackCrashTraceBytes)
				sig := parsed.signature
				if sig == "" {
					sig = computeCrashSignature(redacted)
				}
				return &PendingCrashReport{
					Key:        c.key,
					Source:     c.source,
					SizeBytes:  c.size,
					ModTime:    c.mtime,
					IncidentID: parsed.incidentID,
					Signature:  sig,
					Trace:      redacted,
				}
			}
			// The identity is verified, but the report is larger than the read
			// cap. Preserve a useful incomplete summary instead of dropping the
			// crash or reinterpreting its JSON tail as a Go crash log.
			redacted := redact.Secrets(RedactDiagnosticPaths(
				summarizeIncompleteIPSCrash(hdr, identity),
				opts.Home,
				opts.Projects,
			))
			redacted = truncateUTF8Bytes(strings.TrimSpace(redacted), maxFeedbackCrashTraceBytes)
			return &PendingCrashReport{
				Key:        c.key,
				Source:     c.source,
				SizeBytes:  c.size,
				ModTime:    c.mtime,
				IncidentID: strings.TrimSpace(hdr.IncidentID),
				Signature:  computeCrashSignature(redacted),
				Trace:      redacted,
			}
		}
		raw, err := readRegularTailNoFollow(c.path, maxFeedbackCrashTraceBytes)
		if err != nil || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		redacted := redact.Secrets(RedactDiagnosticPaths(string(raw), opts.Home, opts.Projects))
		return &PendingCrashReport{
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
	incidentID string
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

func appendIPSCrashHeaderMetadata(b *strings.Builder, hdr ipsHeaderJSON, body ipsBodyJSON) (string, string) {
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

	b.WriteString("=== macOS Crash Report (.ips) ===\n")
	appName := ipsFirstNonEmpty(hdr.AppName, body.ProcName, "Kong")
	fmt.Fprintf(b, "App: %s", appName)
	if appVer != "" {
		fmt.Fprintf(b, " %s", appVer)
	}
	if bv := ipsFirstNonEmpty(hdr.BuildVersion, body.BundleInfo.Version); bv != "" && bv != appVer {
		fmt.Fprintf(b, " (%s)", bv)
	}
	if bundleID != "" {
		fmt.Fprintf(b, " [%s]", bundleID)
	}
	b.WriteByte('\n')
	if body.ProcName != "" || body.PID > 0 {
		fmt.Fprintf(b, "Process: %s (pid %d", ipsFirstNonEmpty(body.ProcName, appName), body.PID)
		if body.ParentProc != "" {
			fmt.Fprintf(b, ", parent %s", body.ParentProc)
		}
		if body.CoalitionName != "" {
			fmt.Fprintf(b, ", coalition %s", body.CoalitionName)
		}
		b.WriteString(")\n")
	}
	if ts := ipsFirstNonEmpty(body.CaptureTime, hdr.Timestamp); ts != "" {
		fmt.Fprintf(b, "Captured: %s\n", ts)
	}
	if hdr.OSVersion != "" {
		fmt.Fprintf(b, "OS: %s\n", hdr.OSVersion)
	}
	if hdr.IncidentID != "" {
		fmt.Fprintf(b, "Incident: %s\n", hdr.IncidentID)
	}
	if body.ProcPath != "" {
		fmt.Fprintf(b, "Path: %s\n", body.ProcPath)
	}
	if body.CodeSigningID != "" || body.CodeSigningTeamID != "" || body.CodeSigningFlags != 0 {
		fmt.Fprintf(b, "CodeSigning: id=%q team=%q flags=0x%x\n", body.CodeSigningID, body.CodeSigningTeamID, body.CodeSigningFlags)
	}
	if body.Exception.Type != "" || body.Exception.Signal != "" {
		fmt.Fprintf(b, "Exception: %s", ipsFirstNonEmpty(body.Exception.Type, "UNKNOWN"))
		if body.Exception.Signal != "" {
			fmt.Fprintf(b, " / %s", body.Exception.Signal)
		}
		if body.Exception.Codes != "" {
			fmt.Fprintf(b, " [%s]", body.Exception.Codes)
		}
		b.WriteByte('\n')
	}
	if body.Termination.Namespace != "" || body.Termination.Indicator != "" || body.Termination.ByProc != "" {
		fmt.Fprintf(b, "Termination: %s %d (%s)", body.Termination.Namespace, body.Termination.Code, body.Termination.Indicator)
		if body.Termination.ByProc != "" {
			fmt.Fprintf(b, " by %s", body.Termination.ByProc)
		}
		if len(body.Termination.Reasons) > 0 {
			fmt.Fprintf(b, " — %s", strings.Join(body.Termination.Reasons, "; "))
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
				fmt.Fprintf(b, "ASI[%s]: %s\n", k, strings.Join(vals, " | "))
			}
		}
	}
	return appVer, bundleID
}

func ipsUsedImageName(body ipsBodyJSON, idx int) string {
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

func appendIPSCrashThread(b *strings.Builder, body ipsBodyJSON, title string, idx, maxFrames int, referencedImages map[int]bool, collectSig bool) []string {
	if idx < 0 || idx >= len(body.Threads) {
		return nil
	}
	th := body.Threads[idx]
	fmt.Fprintf(b, "\n--- %s (thread %d", title, idx)
	if th.Name != "" {
		fmt.Fprintf(b, ", %s", th.Name)
	} else if th.Queue != "" {
		fmt.Fprintf(b, ", queue=%s", th.Queue)
	}
	b.WriteString(") ---\n")
	if len(th.Frames) == 0 {
		b.WriteString("(no stack frames)\n")
		return nil
	}
	var sig []string
	limit := min(len(th.Frames), maxFrames)
	for fi := 0; fi < limit; fi++ {
		fr := th.Frames[fi]
		referencedImages[fr.ImageIndex] = true
		img := ipsUsedImageName(body, fr.ImageIndex)
		if fr.Symbol != "" {
			fmt.Fprintf(b, "%2d  %-28s %s + %d (offset 0x%x)\n", fi, img, fr.Symbol, fr.SymbolLocation, fr.ImageOffset)
			if collectSig && len(sig) < 6 {
				sig = append(sig, img+":"+fr.Symbol)
			}
		} else {
			fmt.Fprintf(b, "%2d  %-28s +0x%x\n", fi, img, fr.ImageOffset)
			if collectSig && len(sig) < 6 {
				sig = append(sig, fmt.Sprintf("%s:+0x%x", img, fr.ImageOffset))
			}
		}
	}
	if len(th.Frames) > limit {
		fmt.Fprintf(b, "... (%d more frames omitted)\n", len(th.Frames)-limit)
	}
	return sig
}

func appendIPSCrashImagesAndNotes(b *strings.Builder, body ipsBodyJSON, referencedImages map[int]bool) {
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
			fmt.Fprintf(b, "[%d] %s", idx, ipsFirstNonEmpty(img.Name, "<unnamed>"))
			if img.ShortVersion != "" {
				fmt.Fprintf(b, " %s", img.ShortVersion)
			}
			if img.UUID != "" {
				fmt.Fprintf(b, " <%s>", img.UUID)
			}
			if img.Path != "" {
				fmt.Fprintf(b, " %s", img.Path)
			}
			b.WriteByte('\n')
		}
	}
	if len(body.ReportNotes) > 0 {
		b.WriteString("\n--- Report Notes ---\n")
		for _, note := range body.ReportNotes {
			if s := strings.TrimSpace(note); s != "" {
				fmt.Fprintf(b, "- %s\n", s)
			}
		}
	}
}

func parseAndSummarizeIPSCrash(raw []byte) (parsedIPSCrash, bool) {
	hdr, bodyRaw, ok := splitIPSCrashParts(raw)
	if !ok {
		return parsedIPSCrash{}, false
	}
	var body ipsBodyJSON
	if err := json.Unmarshal(bodyRaw, &body); err != nil {
		return parsedIPSCrash{}, false
	}

	var b strings.Builder
	appVer, bundleID := appendIPSCrashHeaderMetadata(&b, hdr, body)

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

	if faultIdx >= 0 {
		sigParts = append(sigParts, appendIPSCrashThread(&b, body, "Faulting Thread", faultIdx, 40, referencedImages, true)...)
	}
	if faultIdx != 0 && len(body.Threads) > 0 {
		appendIPSCrashThread(&b, body, "Main Thread", 0, 25, referencedImages, false)
	}
	appendIPSCrashImagesAndNotes(&b, body, referencedImages)

	sig := ""
	if len(sigParts) > 0 {
		sum := sha256.Sum256([]byte(strings.Join(sigParts, "\n")))
		sig = hex.EncodeToString(sum[:6])
	}
	return parsedIPSCrash{
		appVersion: appVer,
		bundleID:   bundleID,
		incidentID: strings.TrimSpace(hdr.IncidentID),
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

func readRegularHeadNoFollow(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}
