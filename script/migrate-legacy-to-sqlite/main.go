//go:build !ios && !android

// Standalone one-shot migration tool that imports legacy per-file Kong server
// state (<StateDir>/*.json, <ServerDir>/*) into the unified <StateDir>/kong.db
// SQLite database. Keeps runtime kongd completely free of legacy file readers.
//
// Usage:
//
//	go run ./script/migrate-legacy-to-sqlite --state-dir "$HOME/Library/Application Support/Kong" --dry-run
//	go run ./script/migrate-legacy-to-sqlite --state-dir "$HOME/Library/Application Support/Kong"
package main

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"kong/internal/kongdb"
	"kong/internal/kongrpc"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type migrateOptions struct {
	StateDir      string
	ServerDir     string
	DryRun        bool
	ArchiveLegacy bool
	Force         bool
}

type migrateReport struct {
	StateDir            string         `json:"state_dir"`
	ServerDir           string         `json:"server_dir,omitempty"`
	DBPath              string         `json:"db_path"`
	BackupDBPath        string         `json:"backup_db_path,omitempty"`
	ArchiveDir          string         `json:"archive_dir,omitempty"`
	DryRun              bool           `json:"dry_run"`
	HostID              string         `json:"host_id"`
	TLSFingerprint      string         `json:"tls_fingerprint,omitempty"`
	HasIrohSecret       bool           `json:"has_iroh_secret"`
	ICloudAccountScope  string         `json:"icloud_account_scope,omitempty"`
	Projects            int            `json:"projects"`
	Sessions            int            `json:"sessions"`
	ExecutionProfiles   int            `json:"execution_profiles"`
	PeerNodes           int            `json:"peer_nodes"`
	PairedDevices       int            `json:"paired_devices"`
	ScheduledTasks      int            `json:"scheduled_tasks"`
	WorktreeLeases      int            `json:"worktree_leases"`
	Drafts              int            `json:"drafts"`
	LiveActivityDevices int            `json:"liveactivity_devices"`
	EngineSessionStates map[string]int `json:"engine_session_states"`
	ConfigKeys          []string       `json:"config_keys"`
	Warnings            []string       `json:"warnings,omitempty"`
	MigratedFiles       []string       `json:"migrated_files,omitempty"`
}

func defaultStateDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "Kong")
}

func main() {
	var opts migrateOptions
	flag.StringVar(&opts.StateDir, "state-dir", defaultStateDir(), "Kong StateDir containing legacy JSON files and target kong.db")
	flag.StringVar(&opts.ServerDir, "server-dir", "", "Optional explicit <StateDir>/servers/<hash> directory (auto-detected by default)")
	flag.BoolVar(&opts.DryRun, "dry-run", false, "Inspect legacy files and print migration summary without modifying kong.db")
	flag.BoolVar(&opts.ArchiveLegacy, "archive-legacy", false, "Move migrated legacy files into <StateDir>/backups/pre-sqlite-<ts>/ after verification")
	flag.BoolVar(&opts.Force, "force", false, "Overwrite kong.db even if it already contains projects or sessions")
	flag.Parse()

	report, err := runMigration(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "migration failed: %v\n", err)
		os.Exit(1)
	}
	enc, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(enc))
}

func resolveServerDir(stateDir, explicit string) string {
	if clean := strings.TrimSpace(explicit); clean != "" {
		return clean
	}
	// Primary candidate: deterministic endpoint hash for unix://<StateDir>/server.sock
	cfg, err := kongrpc.ResolveConfig(kongrpc.Config{StateDir: stateDir})
	if err == nil && cfg.ServerDir() != "" {
		if st, sErr := os.Stat(cfg.ServerDir()); sErr == nil && st.IsDir() {
			return cfg.ServerDir()
		}
	}
	// Secondary: scan <StateDir>/servers/* for a directory containing mesh-tls.crt or iroh-secret.key.
	serversRoot := filepath.Join(stateDir, "servers")
	entries, err := os.ReadDir(serversRoot)
	if err != nil {
		return ""
	}
	best := ""
	var bestMod time.Time
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		dir := filepath.Join(serversRoot, ent.Name())
		for _, marker := range []string{"mesh-tls.crt", "iroh-secret.key", "node_config.json", "paired-clients.json"} {
			if info, mErr := os.Stat(filepath.Join(dir, marker)); mErr == nil && !info.IsDir() {
				if best == "" || info.ModTime().After(bestMod) {
					best = dir
					bestMod = info.ModTime()
				}
			}
		}
	}
	return best
}

type legacyEngineStateItem struct {
	Engine      string
	SessionID   string
	DataJSON    string
	UpdatedAtMs int64
}

type legacyMigrationBundle struct {
	identity      kongdb.NodeIdentity
	peerRows      []kongdb.PeerNodeRow
	pairedRows    []kongdb.PairedDeviceRow
	agentFile     string
	agentState    kongdb.AgentStoreState
	schedRows     []kongdb.ScheduledTaskRow
	schedMeta     string
	schedFile     string
	leaseRows     []kongdb.WorktreeLeaseRow
	draftRows     []kongdb.DraftRow
	laRows        []kongdb.LiveActivityDeviceRow
	overlayRows   []kongdb.TurnOverlayRow
	engineStates  []legacyEngineStateItem
	configRows    []kongdb.ConfigRow
	migratedPaths []string
}

func loadLegacyEngineSessionStates(stateDir string, nowMs int64, rep *migrateReport, trackFile func(string)) []legacyEngineStateItem {
	var engineStates []legacyEngineStateItem
	for _, spec := range []struct {
		engine string
		dir    string
	}{
		{"antigravity", filepath.Join(stateDir, "antigravity_sessions")},
		{"claude", filepath.Join(stateDir, "claude_sessions")},
		{"acp", filepath.Join(stateDir, "acp_sessions")},
		{"scheduler_events", filepath.Join(stateDir, "scheduler_events")},
	} {
		entries, rErr := os.ReadDir(spec.dir)
		if rErr != nil {
			continue
		}
		count := 0
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			full := filepath.Join(spec.dir, ent.Name())
			raw, fErr := os.ReadFile(full)
			if fErr != nil || len(raw) == 0 || !json.Valid(raw) {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("skipped unreadable/invalid JSON %s", full))
				continue
			}
			sid := strings.TrimSuffix(ent.Name(), ".json")
			updMs := nowMs
			if info, iErr := ent.Info(); iErr == nil {
				updMs = info.ModTime().UnixMilli()
			}
			engineStates = append(engineStates, legacyEngineStateItem{
				Engine: spec.engine, SessionID: sid, DataJSON: string(raw), UpdatedAtMs: updMs,
			})
			count++
		}
		if count > 0 {
			rep.EngineSessionStates[spec.engine] = count
			trackFile(spec.dir)
		}
	}
	return engineStates
}

func loadLegacyMigrationBundle(
	stateDir, serverDir, preservedICloudTokenID string,
	preservedICloudRows []kongdb.PairedDeviceRow,
	nowMs int64,
	rep *migrateReport,
) (legacyMigrationBundle, error) {
	var b legacyMigrationBundle
	trackFile := func(p string) {
		if p != "" {
			b.migratedPaths = append(b.migratedPaths, p)
		}
	}

	identity, idFiles, idWarnings, err := loadLegacyIdentity(stateDir, serverDir, preservedICloudTokenID, nowMs)
	if err != nil {
		return b, fmt.Errorf("load node identity: %w", err)
	}
	b.identity = identity
	for _, f := range idFiles {
		trackFile(f)
	}
	rep.Warnings = append(rep.Warnings, idWarnings...)
	rep.HostID = identity.HostID
	rep.TLSFingerprint = identity.TLSFP
	rep.HasIrohSecret = len(identity.IrohSecretHex) == 64
	rep.ICloudAccountScope = identity.ICloudAccountScope

	peerRows, peerFile, peerWarn, err := loadLegacyPeerNodes(stateDir, nowMs)
	if err != nil {
		return b, fmt.Errorf("load peer nodes: %w", err)
	}
	b.peerRows = peerRows
	trackFile(peerFile)
	rep.Warnings = append(rep.Warnings, peerWarn...)
	rep.PeerNodes = len(peerRows)

	pairedRows, pairedFile, pairedWarn, err := loadLegacyPairedDevices(serverDir, preservedICloudRows, nowMs)
	if err != nil {
		return b, fmt.Errorf("load paired devices: %w", err)
	}
	b.pairedRows = pairedRows
	trackFile(pairedFile)
	rep.Warnings = append(rep.Warnings, pairedWarn...)
	rep.PairedDevices = len(pairedRows)

	agentState, agentFile, agentWarn, err := loadLegacyAgentStore(stateDir, nowMs)
	if err != nil {
		return b, fmt.Errorf("load agent_store.json: %w", err)
	}
	b.agentState, b.agentFile = agentState, agentFile
	trackFile(agentFile)
	rep.Warnings = append(rep.Warnings, agentWarn...)
	rep.Projects = len(agentState.Projects)
	rep.Sessions = len(agentState.Sessions)
	rep.ExecutionProfiles = len(agentState.Profiles)

	schedRows, schedMeta, schedFile, err := loadLegacyScheduledTasks(stateDir, nowMs)
	if err != nil {
		return b, fmt.Errorf("load scheduled_tasks.json: %w", err)
	}
	b.schedRows, b.schedMeta, b.schedFile = schedRows, schedMeta, schedFile
	trackFile(schedFile)
	rep.ScheduledTasks = len(schedRows)

	leaseRows, leaseFile, err := loadLegacyWorktreeLeases(stateDir, nowMs)
	if err != nil {
		return b, fmt.Errorf("load worktrees/leases.json: %w", err)
	}
	b.leaseRows = leaseRows
	trackFile(leaseFile)
	rep.WorktreeLeases = len(leaseRows)

	draftRows, draftFile, err := loadLegacyDrafts(stateDir, nowMs)
	if err != nil {
		return b, fmt.Errorf("load drafts: %w", err)
	}
	b.draftRows = draftRows
	trackFile(draftFile)
	rep.Drafts = len(draftRows)

	laRows, laFile, err := loadLegacyLiveActivity(stateDir, serverDir, nowMs)
	if err != nil {
		return b, fmt.Errorf("load liveactivity devices: %w", err)
	}
	b.laRows = laRows
	trackFile(laFile)
	rep.LiveActivityDevices = len(laRows)

	overlayRows, overlayFiles, overlayWarnings := loadLegacyTurnOverlays(stateDir, nowMs)
	b.overlayRows = overlayRows
	for _, f := range overlayFiles {
		trackFile(f)
	}
	rep.Warnings = append(rep.Warnings, overlayWarnings...)

	b.engineStates = loadLegacyEngineSessionStates(stateDir, nowMs, rep, trackFile)

	configRows, configFiles, configWarnings := loadLegacyConfigs(stateDir, serverDir, identity.HostID, nowMs)
	b.configRows = configRows
	for _, f := range configFiles {
		trackFile(f)
	}
	rep.Warnings = append(rep.Warnings, configWarnings...)
	for _, cfg := range configRows {
		rep.ConfigKeys = append(rep.ConfigKeys, cfg.Key)
	}
	sort.Strings(rep.ConfigKeys)
	rep.MigratedFiles = b.migratedPaths
	return b, nil
}

func writeAndVerifyStagingDB(stagePath string, b legacyMigrationBundle, rep migrateReport, nowMs int64) error {
	stageDB, err := kongdb.Open(stagePath)
	if err != nil {
		return fmt.Errorf("open staging kong.db: %w", err)
	}
	writeErr := func() error {
		if err := stageDB.UpsertNodeIdentity(b.identity); err != nil {
			return fmt.Errorf("write node_identity: %w", err)
		}
		if len(b.peerRows) > 0 {
			if err := stageDB.ReplacePeerNodes(b.peerRows); err != nil {
				return fmt.Errorf("write peer_nodes: %w", err)
			}
		}
		if len(b.pairedRows) > 0 {
			if err := stageDB.ReplacePairedDevices(b.pairedRows); err != nil {
				return fmt.Errorf("write paired_devices: %w", err)
			}
		}
		if b.agentFile != "" {
			if err := stageDB.SaveAgentStore(b.agentState); err != nil {
				return fmt.Errorf("write agent store: %w", err)
			}
		}
		if b.schedFile != "" {
			if err := stageDB.SaveScheduledTasksState(b.schedRows, b.schedMeta, nowMs); err != nil {
				return fmt.Errorf("write scheduled tasks: %w", err)
			}
		}
		if len(b.leaseRows) > 0 {
			if err := stageDB.ReplaceWorktreeLeases(b.leaseRows); err != nil {
				return fmt.Errorf("write worktree leases: %w", err)
			}
		}
		if len(b.draftRows) > 0 {
			if err := stageDB.ReplaceDrafts(b.draftRows); err != nil {
				return fmt.Errorf("write drafts: %w", err)
			}
		}
		if len(b.laRows) > 0 {
			if err := stageDB.ReplaceLiveActivityDevices(b.laRows); err != nil {
				return fmt.Errorf("write liveactivity devices: %w", err)
			}
		}
		for _, ov := range b.overlayRows {
			if err := stageDB.PutTurnOverlay(ov.ScopeID, ov.ItemID, ov.DataJSON, ov.UpdatedAtMs); err != nil {
				return fmt.Errorf("write turn_overlay %s/%s: %w", ov.ScopeID, ov.ItemID, err)
			}
		}
		for _, item := range b.engineStates {
			if err := stageDB.PutEngineSessionState(item.Engine, item.SessionID, item.DataJSON, item.UpdatedAtMs); err != nil {
				return fmt.Errorf("write engine_session_states %s/%s: %w", item.Engine, item.SessionID, err)
			}
		}
		for _, cfg := range b.configRows {
			if err := stageDB.PutConfig(cfg); err != nil {
				return fmt.Errorf("write config %s: %w", cfg.Key, err)
			}
		}
		return nil
	}()
	if writeErr != nil {
		_ = stageDB.Close()
		return writeErr
	}

	gotID, hasID, err := stageDB.GetNodeIdentity()
	if err != nil || !hasID || gotID.HostID != b.identity.HostID {
		_ = stageDB.Close()
		return fmt.Errorf("post-write node_identity verification failed: err=%v got=%q want=%q", err, gotID.HostID, b.identity.HostID)
	}
	gotAgent, err := stageDB.LoadAgentStore()
	if err != nil || len(gotAgent.Projects) != rep.Projects || len(gotAgent.Sessions) != rep.Sessions {
		_ = stageDB.Close()
		return fmt.Errorf("post-write agent store verification failed: err=%v projects=%d/%d sessions=%d/%d",
			err, len(gotAgent.Projects), rep.Projects, len(gotAgent.Sessions), rep.Sessions)
	}
	if err := stageDB.Close(); err != nil {
		return fmt.Errorf("close staging kong.db: %w", err)
	}
	return nil
}

func runMigration(opts migrateOptions) (migrateReport, error) {
	stateDir := strings.TrimSpace(opts.StateDir)
	if stateDir == "" {
		return migrateReport{}, errors.New("--state-dir is required")
	}
	absState, err := filepath.Abs(stateDir)
	if err != nil {
		return migrateReport{}, err
	}
	stateDir = absState
	serverDir := resolveServerDir(stateDir, opts.ServerDir)
	dbPath := filepath.Join(stateDir, kongdb.FileName)

	rep := migrateReport{
		StateDir:            stateDir,
		ServerDir:           serverDir,
		DBPath:              dbPath,
		DryRun:              opts.DryRun,
		EngineSessionStates: map[string]int{},
	}

	var preservedICloudRows []kongdb.PairedDeviceRow
	var preservedICloudTokenID string
	if existingDB, exists, oErr := kongdb.OpenExistingStateDir(stateDir); oErr == nil && exists {
		st, lErr := existingDB.LoadAgentStore()
		if lErr == nil && (len(st.Projects) > 0 || len(st.Sessions) > 0) && !opts.Force && !opts.DryRun {
			_ = existingDB.Close()
			return rep, fmt.Errorf("kong.db already contains %d projects and %d sessions (pass --force to replace)", len(st.Projects), len(st.Sessions))
		}
		if rows, pErr := existingDB.ListPairedDevices(); pErr == nil {
			for _, r := range rows {
				if r.Kind == "icloud" && r.TokenPlaintext != "" {
					preservedICloudRows = append(preservedICloudRows, r)
				}
			}
		}
		if idRow, hasID, idErr := existingDB.GetNodeIdentity(); idErr == nil && hasID {
			preservedICloudTokenID = strings.TrimSpace(idRow.ICloudTokenID)
		}
		_ = existingDB.Close()
	}

	nowMs := time.Now().UnixMilli()
	bundle, err := loadLegacyMigrationBundle(stateDir, serverDir, preservedICloudTokenID, preservedICloudRows, nowMs, &rep)
	if err != nil || opts.DryRun {
		return rep, err
	}

	stageDir := filepath.Join(stateDir, fmt.Sprintf(".kong-migrate-%d", os.Getpid()))
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return rep, fmt.Errorf("create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()
	stagePath := filepath.Join(stageDir, kongdb.FileName)

	if err := writeAndVerifyStagingDB(stagePath, bundle, rep, nowMs); err != nil {
		return rep, err
	}

	tsTag := time.Now().Format("20060102-150405")
	if _, sErr := os.Stat(dbPath); sErr == nil {
		backupPath := filepath.Join(stateDir, fmt.Sprintf("kong.db.pre-migrate.%s", tsTag))
		if rErr := os.Rename(dbPath, backupPath); rErr != nil {
			return rep, fmt.Errorf("backup existing kong.db: %w", rErr)
		}
		rep.BackupDBPath = backupPath
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	if err := os.Rename(stagePath, dbPath); err != nil {
		return rep, fmt.Errorf("install migrated kong.db: %w", err)
	}
	_ = os.Chmod(dbPath, 0o600)

	if opts.ArchiveLegacy && len(bundle.migratedPaths) > 0 {
		archiveDir := filepath.Join(stateDir, "backups", "pre-sqlite-"+tsTag)
		if err := os.MkdirAll(archiveDir, 0o700); err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("create archive dir failed: %v", err))
		} else {
			for _, src := range bundle.migratedPaths {
				rel, rErr := filepath.Rel(stateDir, src)
				if rErr != nil || strings.HasPrefix(rel, "..") {
					rel = filepath.Base(src)
				}
				dst := filepath.Join(archiveDir, rel)
				_ = os.MkdirAll(filepath.Dir(dst), 0o700)
				if mErr := os.Rename(src, dst); mErr != nil {
					rep.Warnings = append(rep.Warnings, fmt.Sprintf("archive %s: %v", src, mErr))
				}
			}
			rep.ArchiveDir = archiveDir
		}
	}

	return rep, nil
}

func loadLegacyIdentity(stateDir, serverDir, preservedICloudTokenID string, nowMs int64) (kongdb.NodeIdentity, []string, []string, error) {
	var files []string
	var warnings []string

	id := kongdb.NodeIdentity{
		ICloudTokenID: preservedICloudTokenID,
		CreatedAtMs:   nowMs,
		UpdatedAtMs:   nowMs,
	}

	// host_id
	hostIDPath := filepath.Join(stateDir, "host_id")
	if raw, err := os.ReadFile(hostIDPath); err == nil {
		if clean := strings.TrimSpace(string(raw)); clean != "" {
			id.HostID = clean
			files = append(files, hostIDPath)
			if info, iErr := os.Stat(hostIDPath); iErr == nil {
				id.CreatedAtMs = info.ModTime().UnixMilli()
			}
		}
	}
	if id.HostID == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		id.HostID = "hostid:" + hex.EncodeToString(b[:])
		warnings = append(warnings, "legacy host_id file not found; generated new host_id")
	}

	// iroh-secret.key (prefer serverDir/iroh-secret.key, fallback to stateDir/iroh-client-secret.key)
	for _, cand := range []string{
		filepath.Join(serverDir, "iroh-secret.key"),
		filepath.Join(stateDir, "iroh-client-secret.key"),
	} {
		if serverDir == "" && strings.HasPrefix(cand, "iroh-secret.key") {
			continue
		}
		raw, err := os.ReadFile(cand)
		if err != nil {
			continue
		}
		cleanHex := strings.ToLower(strings.TrimSpace(string(raw)))
		if decoded, dErr := hex.DecodeString(cleanHex); dErr == nil && len(decoded) == 32 {
			id.IrohSecretHex = cleanHex
			files = append(files, cand)
			break
		}
	}
	if id.IrohSecretHex == "" {
		var seed [32]byte
		_, _ = rand.Read(seed[:])
		id.IrohSecretHex = hex.EncodeToString(seed[:])
		warnings = append(warnings, "legacy iroh-secret.key not found; generated new Iroh secret")
	}

	// mesh-tls.crt + mesh-tls.key
	if serverDir != "" {
		certPath := filepath.Join(serverDir, "mesh-tls.crt")
		keyPath := filepath.Join(serverDir, "mesh-tls.key")
		certPEM, cErr := os.ReadFile(certPath)
		keyPEM, kErr := os.ReadFile(keyPath)
		if cErr == nil && kErr == nil {
			cert, pErr := tls.X509KeyPair(certPEM, keyPEM)
			if pErr == nil && len(cert.Certificate) > 0 {
				if leaf, xErr := x509.ParseCertificate(cert.Certificate[0]); xErr == nil {
					if fp := kongrpc.SPKIFingerprint(leaf); fp != "" {
						id.TLSCertPEM = string(certPEM)
						id.TLSKeyPEM = string(keyPEM)
						id.TLSFP = fp
						files = append(files, certPath, keyPath)
					}
				}
			}
		}
	}
	if id.TLSFP == "" {
		warnings = append(warnings, "legacy mesh-tls.crt/key not found or unreadable; kongd will generate TLS identity on startup")
	}

	// icloud-mesh-token.json -> account_scope
	icTokPath := filepath.Join(stateDir, "icloud-mesh-token.json")
	if raw, err := os.ReadFile(icTokPath); err == nil {
		var doc struct {
			AccountScope string `json:"account_scope"`
		}
		if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.AccountScope) != "" {
			id.ICloudAccountScope = strings.TrimSpace(doc.AccountScope)
			files = append(files, icTokPath)
		}
	}
	if id.ICloudAccountScope == "" {
		icRegPath := filepath.Join(stateDir, "icloud-registry.json")
		if raw, err := os.ReadFile(icRegPath); err == nil {
			var doc struct {
				AccountScope string `json:"account_scope"`
			}
			if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.AccountScope) != "" {
				id.ICloudAccountScope = strings.TrimSpace(doc.AccountScope)
				files = append(files, icRegPath)
			}
		}
	}

	return id, files, warnings, nil
}

func peerSourceForRecord(r kongrpc.HostRecord) string {
	if strings.EqualFold(strings.TrimSpace(r.Source), "icloud") {
		return "icloud"
	}
	for _, ep := range r.Endpoints {
		if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
			return "ssh"
		}
	}
	return "paired"
}

func sshEndpointFromRecord(r kongrpc.HostRecord) string {
	for _, ep := range r.Endpoints {
		if clean := strings.TrimSpace(ep); strings.HasPrefix(clean, "ssh://") {
			return clean
		}
	}
	return ""
}
