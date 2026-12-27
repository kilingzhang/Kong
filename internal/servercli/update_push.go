//go:build !ios && !android

package servercli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

const meshUpdatePartBytes = 24 << 20 // 24 MiB per uploaded part

type meshBundleArchive struct {
	Data         []byte
	SHA256       string
	SourceSHA256 string
	ServerDomain string
	Version      string
	BundleBase   string
}

type meshHostPushResult struct {
	HostLabel          string               `json:"host_label"`
	HostID             string               `json:"host_id,omitempty"`
	Endpoint           string               `json:"endpoint,omitempty"`
	Status             string               `json:"status"` // "updated" | "up_to_date" | "skipped" | "error"
	BytesUploaded      int64                `json:"bytes_uploaded,omitempty"`
	DurationMs         int64                `json:"duration_ms,omitempty"`
	Install            *updateInstallResult `json:"install,omitempty"`
	RemoteSourceSHA256 string               `json:"remote_source_sha256,omitempty"`
	RemoteServerDomain string               `json:"remote_server_domain,omitempty"`
	RemoteActiveTurns  int                  `json:"remote_active_turns,omitempty"`
	WaitedSec          int                  `json:"waited_sec,omitempty"`
	Error              string               `json:"error,omitempty"`
	Note               string               `json:"note,omitempty"`
}

type meshPushReport struct {
	Bundle       string               `json:"bundle,omitempty"`
	Version      string               `json:"version,omitempty"`
	SourceSHA256 string               `json:"source_sha256,omitempty"`
	ServerDomain string               `json:"server_domain,omitempty"`
	ArchiveBytes int64                `json:"archive_bytes,omitempty"`
	Results      []meshHostPushResult `json:"results"`
	IOS          *iosMeshPushReport   `json:"ios,omitempty"`
}

type macMeshPushSpec struct {
	LocalHostID string
	BundlePath  string
	TargetPath  string
	Force       bool
	NoRelaunch  bool
	Now         bool
}

func updatePushCommand(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("update push", flag.ContinueOnError)
	bundle := fs.String("bundle", "/Applications/Kong.app", "path to the signed Kong.app bundle to push")
	targetPath := fs.String("target", "/Applications/Kong.app", "remote target app bundle path")
	stateDir := fs.String("state-dir", target.stateDir, "local persistent state directory (hosts.json)")
	var hosts stringSliceFlag
	fs.Var(&hosts, "host", "target host label or id (repeatable; defaults to all enabled mesh hosts)")
	iosApp := fs.String("ios-app", "", "path to a signed development iOS .app or .ipa to install via reachable local/mesh Macs")
	iosOnly := fs.Bool("ios-only", false, "skip pushing macOS Kong.app and only push --ios-app to reachable iOS devices")
	var iosDevices stringSliceFlag
	fs.Var(&iosDevices, "ios-device", "target specific iOS device UDID or name (repeatable; defaults to all reachable paired iOS devices)")
	force := fs.Bool("force", false, "push even when remote KongSourceSHA256 already matches")
	noRelaunch := fs.Bool("no-relaunch", false, "replace the remote bundle without relaunching the remote UI")
	now := fs.Bool("now", false, "do not wait for chats there that work in a folder of another computer")
	jsonOut := fs.Bool("json", false, "output JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if sel := strings.TrimSpace(target.serverSelector); sel != "" && len(hosts) == 0 {
		hosts = append(hosts, sel)
	}
	if *iosOnly && strings.TrimSpace(*iosApp) == "" {
		fmt.Fprintln(os.Stderr, "update push: --ios-only requires --ios-app <Kong.app|kong.ipa>")
		return 2
	}

	resolvedLocal, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: strings.TrimSpace(*stateDir)})
	if err != nil {
		fmt.Fprintf(os.Stderr, "update push: resolve local config: %v\n", err)
		return 1
	}

	// Determine local host ID so we never accidentally push back to ourselves.
	localHostID := ""
	if st, c, pErr := probeLocalServer(resolvedLocal); pErr == nil {
		localHostID = strings.TrimSpace(st.HostID)
		c.Close(context.Background())
	}

	selectors, err := resolvePushTargetSelectors(resolvedLocal.StateDir, hosts, localHostID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update push: %v\n", err)
		return 1
	}

	report := meshPushReport{
		Results: []meshHostPushResult{},
	}
	hasError := false

	if !*iosOnly {
		pushErr, exitCode := pushMacBundleAcrossMesh(resolvedLocal.StateDir, selectors, macMeshPushSpec{
			LocalHostID: localHostID,
			BundlePath:  strings.TrimSpace(*bundle),
			TargetPath:  strings.TrimSpace(*targetPath),
			Force:       *force,
			NoRelaunch:  *noRelaunch,
			Now:         *now,
		}, &report)
		if exitCode != 0 {
			return exitCode
		}
		if pushErr {
			hasError = true
		}
	}

	if strings.TrimSpace(*iosApp) != "" {
		iosReport, iosErr := pushIOSAcrossMesh(
			resolvedLocal.StateDir,
			localHostID,
			selectors,
			len(hosts) > 0,
			strings.TrimSpace(*iosApp),
			iosDevices,
		)
		if iosErr != nil {
			fmt.Fprintf(os.Stderr, "update push: ios: %v\n", iosErr)
			return 1
		}
		report.IOS = &iosReport
		for _, r := range iosReport.Results {
			if r.Status == "error" {
				hasError = true
			}
		}
	}

	if *jsonOut {
		_ = json.NewEncoder(os.Stdout).Encode(report)
	} else {
		printUpdatePushReport(report, *iosOnly)
	}
	if hasError {
		return 1
	}
	return 0
}

func pushMacBundleAcrossMesh(stateDir string, selectors []string, spec macMeshPushSpec, report *meshPushReport) (bool, int) {
	src, err := filepath.Abs(spec.BundlePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update push: resolve bundle: %v\n", err)
		return true, 1
	}
	appDomain, err := inspectAppBundle(src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update push: %v\n", err)
		return true, 1
	}
	infoPlist := filepath.Join(src, "Contents", "Info.plist")
	sourceSHA := plistValue(infoPlist, "KongSourceSHA256")
	version := plistValue(infoPlist, "CFBundleShortVersionString")
	report.Bundle = src
	report.Version = version
	report.SourceSHA256 = sourceSHA
	report.ServerDomain = appDomain

	hasError := false
	if len(selectors) > 0 {
		// Pack the signed bundle once for all targets.
		archive, err := packMeshBundleArchive(src, version, sourceSHA, appDomain)
		if err != nil {
			fmt.Fprintf(os.Stderr, "update push: pack bundle: %v\n", err)
			return true, 1
		}
		report.ArchiveBytes = int64(len(archive.Data))

		results := make([]meshHostPushResult, len(selectors))
		var wg sync.WaitGroup
		for i, sel := range selectors {
			wg.Add(1)
			go func(idx int, selector string) {
				defer wg.Done()
				results[idx] = pushBundleToMeshHost(meshPushTargetOptions{
					StateDir:    stateDir,
					Selector:    selector,
					LocalHostID: spec.LocalHostID,
					TargetPath:  spec.TargetPath,
					Force:       spec.Force,
					NoRelaunch:  spec.NoRelaunch,
					Now:         spec.Now,
					Archive:     archive,
				})
			}(i, sel)
		}
		wg.Wait()
		report.Results = results
		for _, r := range results {
			if r.Status == "error" {
				hasError = true
			}
		}
	}
	return hasError, 0
}

func printUpdatePushReport(report meshPushReport, iosOnly bool) {
	if !iosOnly {
		if len(report.Results) == 0 {
			fmt.Println("No other devices to push to.")
		} else {
			fmt.Printf("Mesh push complete for Kong %s (archive %.1f MiB, source %s):\n",
				report.Version, float64(report.ArchiveBytes)/(1024*1024), shortSHA(report.SourceSHA256))
			for _, r := range report.Results {
				hostLabel := pathfmt.DisplayHostLabel(r.HostLabel)
				if hostLabel == "" {
					hostLabel = r.HostLabel
				}
				switch r.Status {
				case "updated":
					note := r.Note
					if r.Install != nil && r.Install.Note != "" {
						note = r.Install.Note
					}
					fmt.Printf("  ✓ %-20s updated in %.1fs (%s) — %s\n",
						hostLabel, float64(r.DurationMs)/1000.0, r.Endpoint, note)
				case "up_to_date":
					fmt.Printf("  • %-20s already up to date (%s)\n", hostLabel, shortSHA(r.RemoteSourceSHA256))
				case "skipped":
					fmt.Printf("  - %-20s skipped — %s\n", hostLabel, r.Note)
				default:
					fmt.Printf("  ✗ %-20s failed — %s\n", hostLabel, r.Error)
				}
			}
		}
	}
	if report.IOS != nil {
		iosR := report.IOS
		probed := make([]string, len(iosR.HostsProbed))
		for i, host := range iosR.HostsProbed {
			probed[i] = pathfmt.DisplayHostLabel(host)
			if probed[i] == "" {
				probed[i] = host
			}
		}
		if len(iosR.Results) == 0 {
			fmt.Printf("No reachable paired physical iOS devices found across probed Macs (%s).\n",
				strings.Join(probed, ", "))
		} else {
			fmt.Printf("iOS mesh push complete for %s %s (%s) (%.1f MiB, probed: %s):\n",
				iosR.BundleID, iosR.Version, iosR.BuildVersion, float64(iosR.ArchiveBytes)/(1024*1024),
				strings.Join(probed, ", "))
			for _, r := range iosR.Results {
				routeDesc := pathfmt.DisplayHostLabel(r.ViaHost)
				if routeDesc == "" {
					routeDesc = r.ViaHost
				}
				if r.TransportType != "" {
					routeDesc += "/" + r.TransportType
				}
				if r.Status == "installed" {
					fmt.Printf("  ✓ %-20s installed via %-24s in %.1fs (%s)\n",
						r.DeviceName, routeDesc, float64(r.DurationMs)/1000.0, r.UDID)
				} else {
					fmt.Printf("  ✗ %-20s failed via %-24s — %s\n", r.DeviceName, routeDesc, r.Error)
				}
			}
		}
	}
}

func resolvePushTargetSelectors(stateDir string, explicit []string, localHostID string) ([]string, error) {
	if len(explicit) > 0 {
		out := make([]string, 0, len(explicit))
		seen := map[string]bool{}
		for _, raw := range explicit {
			sel := strings.TrimSpace(raw)
			if sel == "" || seen[sel] {
				continue
			}
			seen[sel] = true
			out = append(out, sel)
		}
		return out, nil
	}
	records, err := kongd.LoadEffectiveHostRecords(stateDir)
	if err != nil {
		return nil, fmt.Errorf("load host records: %w", err)
	}
	var out []string
	for _, rec := range records {
		if rec.Disabled {
			continue
		}
		if localHostID != "" && strings.TrimSpace(rec.HostID) == localHostID {
			continue
		}
		sel := strings.TrimSpace(rec.Label)
		if sel == "" {
			sel = strings.TrimSpace(rec.ID)
		}
		if sel != "" {
			out = append(out, sel)
		}
	}
	return out, nil
}

func packMeshBundleArchive(bundlePath, version, sourceSHA, serverDomain string) (meshBundleArchive, error) {
	parent := filepath.Dir(bundlePath)
	base := filepath.Base(bundlePath)
	var out bytes.Buffer
	var stderr bytes.Buffer
	// Use standard tar + gzip -1 so every macOS host can unpack with /usr/bin/tar -xzf
	// without requiring Homebrew zstd.
	cmd := exec.Command("/usr/bin/tar", "-C", parent, "-czf", "-", base)
	cmd.Env = append(os.Environ(), "COPYFILE_DISABLE=1", "GZIP=-1")
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return meshBundleArchive{}, fmt.Errorf("tar bundle: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	raw := out.Bytes()
	sum := sha256.Sum256(raw)
	return meshBundleArchive{
		Data:         raw,
		SHA256:       hex.EncodeToString(sum[:]),
		SourceSHA256: sourceSHA,
		ServerDomain: serverDomain,
		Version:      version,
		BundleBase:   base,
	}, nil
}

type meshPushTargetOptions struct {
	StateDir    string
	Selector    string
	LocalHostID string
	TargetPath  string
	Force       bool
	NoRelaunch  bool
	Now         bool
	Archive     meshBundleArchive
}

func pushBundleToMeshHost(opts meshPushTargetOptions) meshHostPushResult {
	started := time.Now()
	res := meshHostPushResult{HostLabel: opts.Selector}
	finish := func(r meshHostPushResult) meshHostPushResult {
		r.DurationMs = time.Since(started).Milliseconds()
		return r
	}

	candidates, err := resolveClientCandidates(opts.StateDir, opts.Selector)
	if err != nil {
		res.Status = "error"
		res.Error = fmt.Sprintf("resolve host: %v", err)
		return finish(res)
	}
	var (
		client *kongrpc.Client
		chosen kongrpc.ClientOptions
	)
	for attempt := 0; attempt < 2; attempt++ {
		dialCtx, cancelDial := context.WithTimeout(context.Background(), 20*time.Second)
		client, chosen, err = connectControlCandidates(dialCtx, candidates)
		cancelDial()
		if err == nil {
			break
		}
		if attempt == 0 {
			time.Sleep(1500 * time.Millisecond)
		}
	}
	if err != nil {
		res.Status = "error"
		res.Error = fmt.Sprintf("connect: %v", err)
		return finish(res)
	}
	defer client.Close(context.Background())
	res.Endpoint = chosen.Endpoint

	statusCtx, cancelStatus := context.WithTimeout(context.Background(), 12*time.Second)
	status, err := client.ServerStatus(statusCtx)
	cancelStatus()
	if err != nil {
		res.Status = "error"
		res.Error = fmt.Sprintf("server status: %v", err)
		return finish(res)
	}
	if strings.TrimSpace(status.HostLabel) != "" {
		res.HostLabel = strings.TrimSpace(status.HostLabel)
	}
	res.HostID = strings.TrimSpace(status.HostID)
	res.RemoteServerDomain = strings.TrimSpace(status.ServerDomain)
	res.RemoteActiveTurns = status.ActiveTurns

	if opts.LocalHostID != "" && res.HostID == opts.LocalHostID {
		res.Status = "skipped"
		res.Note = "local host"
		return finish(res)
	}
	if !looksLikeMacOSHost(status) {
		res.Status = "skipped"
		res.Note = "non-macOS host (Kong.app bundle push only targets macOS hosts)"
		return finish(res)
	}

	targetApp := opts.TargetPath
	if targetApp == "" {
		targetApp = "/Applications/Kong.app"
	}

	// Idempotent pre-check: inspect remote Info.plist KongSourceSHA256 before uploading ~70 MiB.
	if !opts.Force && opts.Archive.SourceSHA256 != "" {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 8*time.Second)
		plistOut, rErr := client.FSRead(readCtx, kongrpc.FSReadInput{
			Path:  filepath.Join(targetApp, "Contents", "Info.plist"),
			Limit: 128 << 10,
		})
		cancelRead()
		if rErr == nil && plistOut.Content != "" {
			if remoteSHA := extractPlistXMLString(plistOut.Content, "KongSourceSHA256"); remoteSHA != "" {
				res.RemoteSourceSHA256 = remoteSHA
				if remoteSHA == opts.Archive.SourceSHA256 {
					res.Status = "up_to_date"
					res.Note = "installed Kong.app already matches KongSourceSHA256"
					return finish(res)
				}
			}
		}
	}

	// The wait is here and not in the install on the other computer, whose run
	// has two minutes: that install is told --now.
	if !opts.Now {
		waited := waitForFoldersFree(os.Stderr, "update push to "+res.HostLabel, status.FoldersInUse, folderWaitPoll, func() (int, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			st, err := client.ServerStatus(ctx)
			return st.FoldersInUse, err
		})
		res.WaitedSec = int(waited.Seconds())
	}

	// Stream compressed archive in <=24 MiB parts (works over LAN, Tailscale, Iroh P2P).
	parts := splitArchiveParts(opts.Archive.Data, meshUpdatePartBytes)
	tag := randomShortTag()
	remoteParts := make([]string, 0, len(parts))
	var uploaded int64
	for i, part := range parts {
		partName := fmt.Sprintf("kong-mesh-update-%s.part%02d", tag, i)
		remotePath, upErr := client.UploadAttachmentBytes(context.Background(), partName, "application/octet-stream", part)
		if upErr != nil {
			res.Status = "error"
			res.Error = fmt.Sprintf("upload part %d/%d: %v", i+1, len(parts), upErr)
			return finish(res)
		}
		remoteParts = append(remoteParts, remotePath)
		uploaded += int64(len(part))
	}
	res.BytesUploaded = uploaded

	resultPath := filepath.Join(filepath.Dir(remoteParts[0]), fmt.Sprintf("kong-mesh-result-%s.json", tag))
	errPath := filepath.Join(filepath.Dir(remoteParts[0]), fmt.Sprintf("kong-mesh-err-%s.log", tag))
	script := buildRemoteMeshInstallScript(remoteMeshInstallParams{
		Parts:          remoteParts,
		ExpectedSHA256: opts.Archive.SHA256,
		BundleBase:     opts.Archive.BundleBase,
		TargetApp:      targetApp,
		StateDir:       status.StateDir,
		ResultPath:     resultPath,
		ErrPath:        errPath,
		NoRelaunch:     opts.NoRelaunch,
	})

	exitCode, runErr := runRemoteEphemeralCommand(client, script, 2*time.Minute)
	if runErr != nil {
		res.Status = "error"
		res.Error = fmt.Sprintf("remote install execution: %v", runErr)
		return finish(res)
	}

	// Read structured result or error log from remote host.
	readCtx, cancelRead := context.WithTimeout(context.Background(), 10*time.Second)
	resFile, resErr := client.FSRead(readCtx, kongrpc.FSReadInput{Path: resultPath, Limit: 64 << 10})
	errFile, _ := client.FSRead(readCtx, kongrpc.FSReadInput{Path: errPath, Limit: 64 << 10})
	cancelRead()

	// Best-effort remove tiny result/err files asynchronously.
	cleanupScript := fmt.Sprintf("rm -f %s %s", shellQuote(resultPath), shellQuote(errPath))
	_, _ = runRemoteEphemeralCommand(client, cleanupScript, 10*time.Second)

	if exitCode != 0 {
		msg := strings.TrimSpace(errFile.Content)
		if msg == "" {
			msg = strings.TrimSpace(resFile.Content)
		}
		if msg == "" {
			msg = fmt.Sprintf("remote installer exited with code %d", exitCode)
		}
		res.Status = "error"
		res.Error = msg
		return finish(res)
	}

	var installRes updateInstallResult
	if resErr == nil && strings.TrimSpace(resFile.Content) != "" {
		if jErr := json.Unmarshal([]byte(strings.TrimSpace(resFile.Content)), &installRes); jErr == nil {
			res.Install = &installRes
			res.Note = installRes.Note
		}
	}
	res.Status = "updated"
	res.RemoteSourceSHA256 = opts.Archive.SourceSHA256
	return finish(res)
}

func looksLikeMacOSHost(st kongproto.ServerStatus) bool {
	if strings.Contains(st.ResponsiblePath, ".app/") {
		return true
	}
	if strings.HasPrefix(st.StateDir, "/Users/") || strings.Contains(st.StateDir, "/Library/Application Support/") {
		return true
	}
	return false
}

func splitArchiveParts(data []byte, partSize int) [][]byte {
	if partSize <= 0 {
		partSize = meshUpdatePartBytes
	}
	if len(data) == 0 {
		return [][]byte{nil}
	}
	var parts [][]byte
	for off := 0; off < len(data); off += partSize {
		end := off + partSize
		if end > len(data) {
			end = len(data)
		}
		parts = append(parts, data[off:end])
	}
	return parts
}

type remoteMeshInstallParams struct {
	Parts          []string
	ExpectedSHA256 string
	BundleBase     string
	TargetApp      string
	StateDir       string
	ResultPath     string
	ErrPath        string
	NoRelaunch     bool
}

func buildRemoteMeshInstallScript(p remoteMeshInstallParams) string {
	quotedParts := make([]string, len(p.Parts))
	for i, part := range p.Parts {
		quotedParts[i] = shellQuote(part)
	}
	partsArg := strings.Join(quotedParts, " ")
	bundleBase := p.BundleBase
	if bundleBase == "" {
		bundleBase = "Kong.app"
	}
	installFlags := fmt.Sprintf("--bundle \"$WORK/%s\" --target %s --now --json", bundleBase, shellQuote(p.TargetApp))
	if strings.TrimSpace(p.StateDir) != "" {
		installFlags += " --state-dir " + shellQuote(p.StateDir)
	}
	if p.NoRelaunch {
		installFlags += " --no-relaunch"
	}

	return fmt.Sprintf(`set -eu
exec 2>%s
WORK=$(mktemp -d /tmp/kong-mesh-update.XXXXXX)
cleanup() {
  rm -rf "$WORK" %s
}
trap cleanup EXIT
cat %s > "$WORK/bundle.tar.gz"
GOT_SHA=$(/usr/bin/shasum -a 256 "$WORK/bundle.tar.gz" | awk '{print $1}')
if [ "$GOT_SHA" != %s ]; then
  echo "archive sha256 mismatch: got $GOT_SHA want %s" >&2
  exit 11
fi
/usr/bin/tar -xzf "$WORK/bundle.tar.gz" -C "$WORK"
NEW_APP="$WORK/%s"
/usr/bin/codesign --verify --strict "$NEW_APP"
HELPER="$NEW_APP/Contents/Helpers/kong"
if [ ! -x "$HELPER" ]; then
  HELPER="%s/Contents/Helpers/kong"
fi
"$HELPER" update install %s > %s
`,
		shellQuote(p.ErrPath),
		partsArg,
		partsArg,
		shellQuote(p.ExpectedSHA256),
		p.ExpectedSHA256,
		bundleBase,
		p.TargetApp,
		installFlags,
		shellQuote(p.ResultPath),
	)
}

func runRemoteEphemeralCommand(client *kongrpc.Client, shellScript string, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var created kongproto.SessionInfo
	if err := client.Call(ctx, "terminal.create", kongproto.CreateParams{
		Command: []string{"/bin/sh", "-c", shellScript},
		Cols:    120,
		Rows:    30,
	}, &created); err != nil {
		return -1, fmt.Errorf("terminal.create: %w", err)
	}
	termID := created.ID
	defer func() {
		cCtx := context.Background()
		_ = client.Call(cCtx, "terminal.close", map[string]any{"terminal_id": termID}, nil)
	}()

	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		var info kongproto.SessionInfo
		if err := client.Call(ctx, "terminal.get", map[string]any{"terminal_id": termID}, &info); err != nil {
			return -1, fmt.Errorf("terminal.get: %w", err)
		}
		if info.Exited {
			return info.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return -1, ctx.Err()
		case <-ticker.C:
		}
	}
}

func extractPlistXMLString(content, key string) string {
	dec := xml.NewDecoder(strings.NewReader(content))
	matchedKey := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "key":
			var name string
			if err := dec.DecodeElement(&name, &se); err == nil {
				matchedKey = strings.TrimSpace(name) == key
			}
		case "string":
			if matchedKey {
				var val string
				if err := dec.DecodeElement(&val, &se); err == nil {
					return strings.TrimSpace(val)
				}
				return ""
			}
		default:
			if matchedKey {
				matchedKey = false
			}
		}
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func randomShortTag() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
