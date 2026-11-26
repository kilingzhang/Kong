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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/kongdb"
)

type migrateOptions struct {
	StateDir      string
	ServerDir     string
	DryRun        bool
	ArchiveLegacy bool
	Force         bool
}

type migrateReport struct {
	StateDir            string            `json:"state_dir"`
	ServerDir           string            `json:"server_dir,omitempty"`
	DBPath              string            `json:"db_path"`
	BackupDBPath        string            `json:"backup_db_path,omitempty"`
	ArchiveDir          string            `json:"archive_dir,omitempty"`
	DryRun              bool              `json:"dry_run"`
	HostID              string            `json:"host_id"`
	TLSFingerprint      string            `json:"tls_fingerprint,omitempty"`
	HasIrohSecret       bool              `json:"has_iroh_secret"`
	ICloudAccountScope  string            `json:"icloud_account_scope,omitempty"`
	Projects            int               `json:"projects"`
	Sessions            int               `json:"sessions"`
	ExecutionProfiles   int               `json:"execution_profiles"`
	PeerNodes           int               `json:"peer_nodes"`
	PairedDevices       int               `json:"paired_devices"`
	ScheduledTasks      int               `json:"scheduled_tasks"`
	WorktreeLeases      int               `json:"worktree_leases"`
	Drafts              int               `json:"drafts"`
	LiveActivityDevices int               `json:"liveactivity_devices"`
	EngineSessionStates map[string]int    `json:"engine_session_states"`
	ConfigKeys          []string          `json:"config_keys"`
	Warnings            []string          `json:"warnings,omitempty"`
	MigratedFiles       []string          `json:"migrated_files,omitempty"`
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
	cfg, err := kongd.ResolveConfig(kongd.Config{StateDir: stateDir})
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

	// Refuse accidental overwrite if kong.db already holds migrated projects/sessions unless --force.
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
	var migratedPaths []string
	trackFile := func(p string) {
		if p != "" {
			migratedPaths = append(migratedPaths, p)
		}
	}

	// 1. Node identity (host_id + iroh secret + mesh TLS cert/key + iCloud account scope).
	identity, idFiles, idWarnings, err := loadLegacyIdentity(stateDir, serverDir, preservedICloudTokenID, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load node identity: %w", err)
	}
	for _, f := range idFiles {
		trackFile(f)
	}
	rep.Warnings = append(rep.Warnings, idWarnings...)
	rep.HostID = identity.HostID
	rep.TLSFingerprint = identity.TLSFP
	rep.HasIrohSecret = len(identity.IrohSecretHex) == 64
	rep.ICloudAccountScope = identity.ICloudAccountScope

	// 2. Peer nodes (hosts.json).
	peerRows, peerFile, peerWarn, err := loadLegacyPeerNodes(stateDir, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load peer nodes: %w", err)
	}
	trackFile(peerFile)
	rep.Warnings = append(rep.Warnings, peerWarn...)
	rep.PeerNodes = len(peerRows)

	// 3. Paired devices (servers/<hash>/paired-clients.json + preserved kind='icloud' plaintext token).
	pairedRows, pairedFile, pairedWarn, err := loadLegacyPairedDevices(serverDir, preservedICloudRows, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load paired devices: %w", err)
	}
	trackFile(pairedFile)
	rep.Warnings = append(rep.Warnings, pairedWarn...)
	rep.PairedDevices = len(pairedRows)

	// 4. Agent store (agent_store.json -> projects, sessions, execution_profiles, agent_store_meta).
	agentState, agentFile, agentWarn, err := loadLegacyAgentStore(stateDir, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load agent_store.json: %w", err)
	}
	trackFile(agentFile)
	rep.Warnings = append(rep.Warnings, agentWarn...)
	rep.Projects = len(agentState.Projects)
	rep.Sessions = len(agentState.Sessions)
	rep.ExecutionProfiles = len(agentState.Profiles)

	// 5. Scheduled tasks (scheduled_tasks.json -> scheduled_tasks + scheduled_tasks_meta).
	schedRows, schedMeta, schedFile, err := loadLegacyScheduledTasks(stateDir, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load scheduled_tasks.json: %w", err)
	}
	trackFile(schedFile)
	rep.ScheduledTasks = len(schedRows)

	// 6. Worktree leases (worktrees/leases.json).
	leaseRows, leaseFile, err := loadLegacyWorktreeLeases(stateDir, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load worktrees/leases.json: %w", err)
	}
	trackFile(leaseFile)
	rep.WorktreeLeases = len(leaseRows)

	// 7. Drafts (drafts.json / agent_drafts.json if present).
	draftRows, draftFile, err := loadLegacyDrafts(stateDir, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load drafts: %w", err)
	}
	trackFile(draftFile)
	rep.Drafts = len(draftRows)

	// 8. LiveActivity devices (<ServerDir>/liveactivity-devices.json or <StateDir>/liveactivity_devices.json).
	laRows, laFile, err := loadLegacyLiveActivity(stateDir, serverDir, nowMs)
	if err != nil {
		return rep, fmt.Errorf("load liveactivity devices: %w", err)
	}
	trackFile(laFile)
	rep.LiveActivityDevices = len(laRows)

	// 8b. Turn overlays (extensions-data/overlays/*.json).
	overlayRows, overlayFiles, overlayWarnings := loadLegacyTurnOverlays(stateDir, nowMs)
	for _, f := range overlayFiles {
		trackFile(f)
	}
	rep.Warnings = append(rep.Warnings, overlayWarnings...)

	// 9. Engine session states (antigravity_sessions/, claude_sessions/, acp_sessions/, scheduler_events/).
	type engineStateItem struct {
		Engine      string
		SessionID   string
		DataJSON    string
		UpdatedAtMs int64
	}
	var engineStates []engineStateItem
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
			engineStates = append(engineStates, engineStateItem{
				Engine:      spec.engine,
				SessionID:   sid,
				DataJSON:    string(raw),
				UpdatedAtMs: updMs,
			})
			count++
		}
		if count > 0 {
			rep.EngineSessionStates[spec.engine] = count
			trackFile(spec.dir)
		}
	}

	// 10. Configs (all server & agent config JSON files).
	configRows, configFiles, configWarnings := loadLegacyConfigs(stateDir, serverDir, identity.HostID, nowMs)
	for _, f := range configFiles {
		trackFile(f)
	}
	rep.Warnings = append(rep.Warnings, configWarnings...)
	for _, cfg := range configRows {
		rep.ConfigKeys = append(rep.ConfigKeys, cfg.Key)
	}
	sort.Strings(rep.ConfigKeys)
	rep.MigratedFiles = migratedPaths

	if opts.DryRun {
		return rep, nil
	}

	// Stage into a brand-new SQLite database file inside a temporary directory
	// (ending with kong.db so kongdb.ResolveDBPath treats it as a file path),
	// verify everything, then atomically swap into <StateDir>/kong.db.
	stageDir := filepath.Join(stateDir, fmt.Sprintf(".kong-migrate-%d", os.Getpid()))
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return rep, fmt.Errorf("create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()
	stagePath := filepath.Join(stageDir, kongdb.FileName)

	stageDB, err := kongdb.Open(stagePath)
	if err != nil {
		return rep, fmt.Errorf("open staging kong.db: %w", err)
	}

	writeAll := func() error {
		if err := stageDB.UpsertNodeIdentity(identity); err != nil {
			return fmt.Errorf("write node_identity: %w", err)
		}
		if len(peerRows) > 0 {
			if err := stageDB.ReplacePeerNodes(peerRows); err != nil {
				return fmt.Errorf("write peer_nodes: %w", err)
			}
		}
		if len(pairedRows) > 0 {
			if err := stageDB.ReplacePairedDevices(pairedRows); err != nil {
				return fmt.Errorf("write paired_devices: %w", err)
			}
		}
		if agentFile != "" {
			if err := stageDB.SaveAgentStore(agentState); err != nil {
				return fmt.Errorf("write agent store: %w", err)
			}
		}
		if schedFile != "" {
			if err := stageDB.SaveScheduledTasksState(schedRows, schedMeta, nowMs); err != nil {
				return fmt.Errorf("write scheduled tasks: %w", err)
			}
		}
		if len(leaseRows) > 0 {
			if err := stageDB.ReplaceWorktreeLeases(leaseRows); err != nil {
				return fmt.Errorf("write worktree leases: %w", err)
			}
		}
		if len(draftRows) > 0 {
			if err := stageDB.ReplaceDrafts(draftRows); err != nil {
				return fmt.Errorf("write drafts: %w", err)
			}
		}
		if len(laRows) > 0 {
			if err := stageDB.ReplaceLiveActivityDevices(laRows); err != nil {
				return fmt.Errorf("write liveactivity devices: %w", err)
			}
		}
		for _, ov := range overlayRows {
			if err := stageDB.PutTurnOverlay(ov.ScopeID, ov.ItemID, ov.DataJSON, ov.UpdatedAtMs); err != nil {
				return fmt.Errorf("write turn_overlay %s/%s: %w", ov.ScopeID, ov.ItemID, err)
			}
		}
		for _, item := range engineStates {
			if err := stageDB.PutEngineSessionState(item.Engine, item.SessionID, item.DataJSON, item.UpdatedAtMs); err != nil {
				return fmt.Errorf("write engine_session_states %s/%s: %w", item.Engine, item.SessionID, err)
			}
		}
		for _, cfg := range configRows {
			if err := stageDB.PutConfig(cfg); err != nil {
				return fmt.Errorf("write config %s: %w", cfg.Key, err)
			}
		}
		return nil
	}

	if err := writeAll(); err != nil {
		_ = stageDB.Close()
		return rep, err
	}

	// Verify round-trip readback from staging DB before swapping.
	gotID, hasID, err := stageDB.GetNodeIdentity()
	if err != nil || !hasID || gotID.HostID != identity.HostID {
		_ = stageDB.Close()
		return rep, fmt.Errorf("post-write node_identity verification failed: err=%v got=%q want=%q", err, gotID.HostID, identity.HostID)
	}
	gotAgent, err := stageDB.LoadAgentStore()
	if err != nil || len(gotAgent.Projects) != rep.Projects || len(gotAgent.Sessions) != rep.Sessions {
		_ = stageDB.Close()
		return rep, fmt.Errorf("post-write agent store verification failed: err=%v projects=%d/%d sessions=%d/%d",
			err, len(gotAgent.Projects), rep.Projects, len(gotAgent.Sessions), rep.Sessions)
	}
	if err := stageDB.Close(); err != nil {
		return rep, fmt.Errorf("close staging kong.db: %w", err)
	}

	// Backup any existing kong.db before replacing.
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

	if opts.ArchiveLegacy && len(migratedPaths) > 0 {
		archiveDir := filepath.Join(stateDir, "backups", "pre-sqlite-"+tsTag)
		if err := os.MkdirAll(archiveDir, 0o700); err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("create archive dir failed: %v", err))
		} else {
			for _, src := range migratedPaths {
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
					if fp := kongd.SPKIFingerprint(leaf); fp != "" {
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

func peerSourceForRecord(r kongd.HostRecord) string {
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

func sshEndpointFromRecord(r kongd.HostRecord) string {
	for _, ep := range r.Endpoints {
		if clean := strings.TrimSpace(ep); strings.HasPrefix(clean, "ssh://") {
			return clean
		}
	}
	return ""
}

func loadLegacyPeerNodes(stateDir string, nowMs int64) ([]kongdb.PeerNodeRow, string, []string, error) {
	hostsPath := filepath.Join(stateDir, "hosts.json")
	raw, err := os.ReadFile(hostsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", nil, nil
		}
		return nil, "", nil, err
	}
	var doc struct {
		Version int                `json:"version"`
		Records []kongd.HostRecord `json:"records"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", nil, fmt.Errorf("parse %s: %w", hostsPath, err)
	}
	rows := make([]kongdb.PeerNodeRow, 0, len(doc.Records))
	for _, r := range doc.Records {
		if strings.TrimSpace(r.ID) == "" {
			continue
		}
		src := peerSourceForRecord(r)
		publicCopy := r
		publicCopy.Token = ""
		publicCopy.RelayURL = ""
		if src != "ssh" {
			nc := kongd.NodeCardFromHostRecord(r)
			publicCopy.Card = &nc
		}
		cardBytes, mErr := json.Marshal(publicCopy)
		if mErr != nil {
			return nil, "", nil, mErr
		}
		updMs := nowMs
		if ts, pErr := time.Parse(time.RFC3339, r.UpdatedAt); pErr == nil {
			updMs = ts.UnixMilli()
		}
		rows = append(rows, kongdb.PeerNodeRow{
			ID:           r.ID,
			HostID:       r.HostID,
			Label:        r.Label,
			Source:       src,
			NodeCardJSON: string(cardBytes),
			SSHEndpoint:  sshEndpointFromRecord(r),
			SSHAgent:     r.SSHAgent,
			AccessToken:  r.Token,
			RelaySecret:  r.RelayURL,
			Disabled:     r.Disabled,
			AuthFailed:   r.AuthFailed,
			AuthError:    r.AuthError,
			CreatedAtMs:  updMs,
			UpdatedAtMs:  updMs,
		})
	}
	return rows, hostsPath, nil, nil
}

func loadLegacyPairedDevices(serverDir string, preservedICloud []kongdb.PairedDeviceRow, nowMs int64) ([]kongdb.PairedDeviceRow, string, []string, error) {
	byID := make(map[string]kongdb.PairedDeviceRow)
	byHash := make(map[string]bool)
	for _, r := range preservedICloud {
		byID[r.ID] = r
		byHash[r.TokenSHA256] = true
	}
	if serverDir == "" {
		out := make([]kongdb.PairedDeviceRow, 0, len(byID))
		for _, r := range byID {
			out = append(out, r)
		}
		return out, "", nil, nil
	}
	pPath := filepath.Join(serverDir, "paired-clients.json")
	raw, err := os.ReadFile(pPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			out := make([]kongdb.PairedDeviceRow, 0, len(byID))
			for _, r := range byID {
				out = append(out, r)
			}
			return out, "", nil, nil
		}
		return nil, "", nil, err
	}
	var legacy map[string]struct {
		ID                 string    `json:"id"`
		Label              string    `json:"label"`
		CreatedAt          time.Time `json:"created_at"`
		LastSeenAt         time.Time `json:"last_seen_at"`
		ICloudPeerID       string    `json:"icloud_peer_id"`
		DesktopDeviceID    string    `json:"desktop_device_id"`
		HostScreenView     bool      `json:"host_screen_view"`
		HostDesktopControl bool      `json:"host_desktop_control"`
		AuthzVersion       int       `json:"authz_version"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return nil, "", nil, fmt.Errorf("parse %s: %w", pPath, err)
	}
	for hash, c := range legacy {
		hash = strings.TrimSpace(hash)
		if hash == "" || strings.TrimSpace(c.ID) == "" || byHash[hash] {
			continue
		}
		kind := "paired"
		deviceID := c.DesktopDeviceID
		if strings.TrimSpace(c.ICloudPeerID) != "" {
			kind = "icloud"
			deviceID = c.ICloudPeerID
		}
		createdMs := nowMs
		if !c.CreatedAt.IsZero() {
			createdMs = c.CreatedAt.UnixMilli()
		}
		var lastSeenMs int64
		if !c.LastSeenAt.IsZero() {
			lastSeenMs = c.LastSeenAt.UnixMilli()
		}
		authz := c.AuthzVersion
		if authz <= 0 {
			authz = 1
		}
		byID[c.ID] = kongdb.PairedDeviceRow{
			ID:             c.ID,
			TokenSHA256:    hash,
			Kind:           kind,
			DeviceID:       deviceID,
			Label:          c.Label,
			ScreenView:     c.HostScreenView,
			DesktopControl: c.HostDesktopControl,
			AuthzVersion:   authz,
			CreatedAtMs:    createdMs,
			LastSeenAtMs:   lastSeenMs,
		}
		byHash[hash] = true
	}
	out := make([]kongdb.PairedDeviceRow, 0, len(byID))
	for _, r := range byID {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAtMs != out[j].CreatedAtMs {
			return out[i].CreatedAtMs < out[j].CreatedAtMs
		}
		return out[i].ID < out[j].ID
	})
	return out, pPath, nil, nil
}

func loadLegacyAgentStore(stateDir string, nowMs int64) (kongdb.AgentStoreState, string, []string, error) {
	storePath := filepath.Join(stateDir, "agent_store.json")
	raw, err := os.ReadFile(storePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return kongdb.AgentStoreState{}, "", nil, nil
		}
		return kongdb.AgentStoreState{}, "", nil, err
	}
	var doc struct {
		SchemaVersion        int                         `json:"schema_version"`
		Revision             uint64                      `json:"revision"`
		Projects             []agentsvc.Project          `json:"projects"`
		Sessions             []agentsvc.Session          `json:"sessions"`
		Profiles             []agentsvc.ExecutionProfile `json:"profiles"`
		DismissedWarnings    []string                    `json:"dismissed_warnings"`
		BackgroundSessionIDs []string                    `json:"background_session_ids"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return kongdb.AgentStoreState{}, "", nil, fmt.Errorf("parse %s: %w", storePath, err)
	}

	bgSet := make(map[string]bool, len(doc.BackgroundSessionIDs))
	for _, id := range doc.BackgroundSessionIDs {
		bgSet[id] = true
	}

	projRows := make([]kongdb.ProjectRow, 0, len(doc.Projects))
	for i, p := range doc.Projects {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(p)
		if mErr != nil {
			return kongdb.AgentStoreState{}, "", nil, mErr
		}
		upd := p.UpdatedAt
		if upd <= 0 {
			upd = nowMs
		}
		projRows = append(projRows, kongdb.ProjectRow{
			ID:          p.ID,
			Name:        p.Name,
			RootPath:    p.RootPath,
			SortOrder:   i,
			Archived:    p.ArchivedAt != nil,
			DataJSON:    string(b),
			UpdatedAtMs: upd,
		})
	}

	sessRows := make([]kongdb.SessionRow, 0, len(doc.Sessions))
	for i, s := range doc.Sessions {
		if strings.TrimSpace(s.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(s)
		if mErr != nil {
			return kongdb.AgentStoreState{}, "", nil, mErr
		}
		upd := s.UpdatedAt
		if upd <= 0 {
			upd = nowMs
		}
		sessRows = append(sessRows, kongdb.SessionRow{
			ID:          s.ID,
			ProjectID:   s.ProjectID,
			Provider:    agentsvc.EngineForProfile(s.UserSelection),
			Status:      s.Status,
			Archived:    s.ArchivedAt != nil,
			Background:  bgSet[s.ID],
			SortOrder:   i,
			DataJSON:    string(b),
			UpdatedAtMs: upd,
		})
	}

	profRows := make([]kongdb.ExecutionProfileRow, 0, len(doc.Profiles))
	for _, ep := range doc.Profiles {
		if strings.TrimSpace(ep.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(ep)
		if mErr != nil {
			return kongdb.AgentStoreState{}, "", nil, mErr
		}
		profRows = append(profRows, kongdb.ExecutionProfileRow{
			ID:          ep.ID,
			DataJSON:    string(b),
			UpdatedAtMs: nowMs,
		})
	}

	return kongdb.AgentStoreState{
		Meta: kongdb.AgentStoreMeta{
			Revision:             doc.Revision,
			DismissedWarnings:    doc.DismissedWarnings,
			BackgroundSessionIDs: doc.BackgroundSessionIDs,
		},
		Projects:    projRows,
		Sessions:    sessRows,
		Profiles:    profRows,
		UpdatedAtMs: nowMs,
	}, storePath, nil, nil
}

func loadLegacyScheduledTasks(stateDir string, nowMs int64) ([]kongdb.ScheduledTaskRow, string, string, error) {
	p := filepath.Join(stateDir, "scheduled_tasks.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", "", nil
		}
		return nil, "", "", err
	}
	var doc struct {
		Tasks            []json.RawMessage `json:"tasks"`
		Deliveries       json.RawMessage   `json:"deliveries,omitempty"`
		ReplayKeys       json.RawMessage   `json:"replay_keys,omitempty"`
		Pending          json.RawMessage   `json:"pending,omitempty"`
		TurnAttributions json.RawMessage   `json:"turn_attributions,omitempty"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", "", fmt.Errorf("parse %s: %w", p, err)
	}
	rows := make([]kongdb.ScheduledTaskRow, 0, len(doc.Tasks))
	for _, item := range doc.Tasks {
		var hdr struct {
			Task struct {
				ID        string `json:"id"`
				ProjectID string `json:"project_id"`
				Enabled   bool   `json:"enabled"`
				UpdatedAt string `json:"updated_at"`
			} `json:"task"`
		}
		if json.Unmarshal(item, &hdr) != nil || strings.TrimSpace(hdr.Task.ID) == "" {
			continue
		}
		updMs := nowMs
		if ts, pErr := time.Parse(time.RFC3339Nano, hdr.Task.UpdatedAt); pErr == nil {
			updMs = ts.UnixMilli()
		} else if ts, pErr := time.Parse(time.RFC3339, hdr.Task.UpdatedAt); pErr == nil {
			updMs = ts.UnixMilli()
		}
		rows = append(rows, kongdb.ScheduledTaskRow{
			ID:          hdr.Task.ID,
			ProjectID:   hdr.Task.ProjectID,
			Enabled:     hdr.Task.Enabled,
			DataJSON:    string(item),
			UpdatedAtMs: updMs,
		})
	}
	metaObj := map[string]json.RawMessage{}
	if len(doc.Deliveries) > 0 && string(doc.Deliveries) != "null" {
		metaObj["deliveries"] = doc.Deliveries
	}
	if len(doc.ReplayKeys) > 0 && string(doc.ReplayKeys) != "null" {
		metaObj["replay_keys"] = doc.ReplayKeys
	}
	if len(doc.Pending) > 0 && string(doc.Pending) != "null" {
		metaObj["pending"] = doc.Pending
	}
	if len(doc.TurnAttributions) > 0 && string(doc.TurnAttributions) != "null" {
		metaObj["turn_attributions"] = doc.TurnAttributions
	}
	metaJSON := ""
	if len(metaObj) > 0 {
		if b, mErr := json.Marshal(metaObj); mErr == nil {
			metaJSON = string(b)
		}
	}
	return rows, metaJSON, p, nil
}

func loadLegacyWorktreeLeases(stateDir string, nowMs int64) ([]kongdb.WorktreeLeaseRow, string, error) {
	p := filepath.Join(stateDir, "worktrees", "leases.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", nil
		}
		return nil, "", err
	}
	var doc struct {
		Leases []agentsvc.WorktreeLease `json:"leases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", fmt.Errorf("parse %s: %w", p, err)
	}
	rows := make([]kongdb.WorktreeLeaseRow, 0, len(doc.Leases))
	for _, lease := range doc.Leases {
		if strings.TrimSpace(lease.ID) == "" {
			continue
		}
		b, mErr := json.Marshal(lease)
		if mErr != nil {
			return nil, "", mErr
		}
		upd := lease.CreatedAt
		if upd <= 0 {
			upd = nowMs
		}
		rows = append(rows, kongdb.WorktreeLeaseRow{
			ID:          lease.ID,
			ProjectID:   lease.ProjectID,
			SessionID:   lease.SessionID,
			DataJSON:    string(b),
			UpdatedAtMs: upd,
		})
	}
	return rows, p, nil
}

func loadLegacyDrafts(stateDir string, nowMs int64) ([]kongdb.DraftRow, string, error) {
	for _, name := range []string{"drafts.json", "agent_drafts.json"} {
		p := filepath.Join(stateDir, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			Entries map[string]json.RawMessage `json:"entries"`
			Drafts  map[string]json.RawMessage `json:"drafts"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		src := doc.Entries
		if len(src) == 0 {
			src = doc.Drafts
		}
		if len(src) == 0 {
			return nil, p, nil
		}
		rows := make([]kongdb.DraftRow, 0, len(src))
		for k, val := range src {
			var meta struct {
				SessionID string `json:"session_id"`
				ProjectID string `json:"project_id"`
				UpdatedAt int64  `json:"updated_at"`
			}
			_ = json.Unmarshal(val, &meta)
			upd := meta.UpdatedAt
			if upd <= 0 {
				upd = nowMs
			}
			rows = append(rows, kongdb.DraftRow{
				Key:         k,
				SessionID:   meta.SessionID,
				ProjectID:   meta.ProjectID,
				DataJSON:    string(val),
				UpdatedAtMs: upd,
			})
		}
		return rows, p, nil
	}
	return nil, "", nil
}

func loadLegacyLiveActivity(stateDir, serverDir string, nowMs int64) ([]kongdb.LiveActivityDeviceRow, string, error) {
	candidates := []string{}
	if serverDir != "" {
		candidates = append(candidates,
			filepath.Join(serverDir, "liveactivity-devices.json"),
			filepath.Join(serverDir, "liveactivity_devices.json"),
		)
	}
	candidates = append(candidates,
		filepath.Join(stateDir, "liveactivity-devices.json"),
		filepath.Join(stateDir, "liveactivity_devices.json"),
	)
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, "", err
		}
		var wrapped struct {
			Devices []json.RawMessage `json:"devices"`
		}
		if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Devices) > 0 {
			rows := make([]kongdb.LiveActivityDeviceRow, 0, len(wrapped.Devices))
			for _, item := range wrapped.Devices {
				var meta struct {
					DeviceID string `json:"device_id"`
				}
				if json.Unmarshal(item, &meta) != nil || strings.TrimSpace(meta.DeviceID) == "" {
					continue
				}
				rows = append(rows, kongdb.LiveActivityDeviceRow{
					DeviceID:    strings.TrimSpace(meta.DeviceID),
					DataJSON:    string(item),
					UpdatedAtMs: nowMs,
				})
			}
			return rows, p, nil
		}
		var devices map[string]json.RawMessage
		if json.Unmarshal(raw, &devices) == nil {
			rows := make([]kongdb.LiveActivityDeviceRow, 0, len(devices))
			for id, val := range devices {
				if strings.TrimSpace(id) == "" || id == "devices" {
					continue
				}
				rows = append(rows, kongdb.LiveActivityDeviceRow{
					DeviceID:    strings.TrimSpace(id),
					DataJSON:    string(val),
					UpdatedAtMs: nowMs,
				})
			}
			return rows, p, nil
		}
		return nil, p, nil
	}
	return nil, "", nil
}

func loadLegacyTurnOverlays(stateDir string, nowMs int64) ([]kongdb.TurnOverlayRow, []string, []string) {
	dir := filepath.Join(stateDir, "extensions-data", "overlays")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil
	}
	var rows []kongdb.TurnOverlayRow
	var files []string
	var warnings []string
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		full := filepath.Join(dir, ent.Name())
		raw, rErr := os.ReadFile(full)
		if rErr != nil || len(raw) == 0 || !json.Valid(raw) {
			warnings = append(warnings, fmt.Sprintf("skipped invalid overlay JSON %s", full))
			continue
		}
		scopeID := strings.TrimSuffix(ent.Name(), ".json")
		updMs := nowMs
		if info, iErr := ent.Info(); iErr == nil {
			updMs = info.ModTime().UnixMilli()
		}
		rows = append(rows, kongdb.TurnOverlayRow{
			ScopeID:     scopeID,
			ItemID:      "__plugin_state__",
			DataJSON:    strings.TrimSpace(string(raw)),
			UpdatedAtMs: updMs,
		})
		files = append(files, full)
	}
	return rows, files, warnings
}

func loadLegacyConfigs(stateDir, serverDir, hostID string, nowMs int64) ([]kongdb.ConfigRow, []string, []string) {
	type cfgMapping struct {
		key  string
		path string
	}
	var mappings []cfgMapping
	if serverDir != "" {
		mappings = append(mappings,
			cfgMapping{"mesh_profile", filepath.Join(serverDir, "mesh_profile.json")},
			cfgMapping{"node_config", filepath.Join(serverDir, "node_config.json")},
			cfgMapping{"node_secrets", filepath.Join(serverDir, "node_secrets.json")},
			cfgMapping{"workspace_layout", filepath.Join(serverDir, "workspace_layout.json")},
			cfgMapping{"resource_protection", filepath.Join(serverDir, "resource_protection.json")},
			cfgMapping{"shared_state", filepath.Join(serverDir, "state.json")},
		)
	}
	mappings = append(mappings,
		cfgMapping{"remotehost", filepath.Join(stateDir, "remotehost.json")},
		cfgMapping{"worktree_settings", filepath.Join(stateDir, "worktree_settings.json")},
		cfgMapping{"agent_archive_policy", filepath.Join(stateDir, "agent_archive_policy.json")},
		cfgMapping{"agent_experimental", filepath.Join(stateDir, "agent_experimental.json")},
		cfgMapping{"antigravity_auth_config", filepath.Join(stateDir, "antigravity_auth_config.json")},
		cfgMapping{"antigravity_binary_config", filepath.Join(stateDir, "antigravity_binary_config.json")},
		cfgMapping{"antigravity_models_cache", filepath.Join(stateDir, "antigravity_models_cache.json")},
		cfgMapping{"claude_config", filepath.Join(stateDir, "claude-config.json")},
		cfgMapping{"claude_model_manifest", filepath.Join(stateDir, "model-manifest.json")},
		cfgMapping{"codex_binary_config", filepath.Join(stateDir, "codex_binary_config.json")},
		cfgMapping{"codex_models_cache", filepath.Join(stateDir, "codex_models_cache.json")},
		cfgMapping{"ext_models_cache", filepath.Join(stateDir, "ext_models_cache.json")},
		cfgMapping{"external_clis", filepath.Join(stateDir, "external-clis.json")},
	)

	var rows []kongdb.ConfigRow
	var files []string
	var warnings []string
	hasNodeConfig := false

	for _, m := range mappings {
		raw, err := os.ReadFile(m.path)
		if err != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || !json.Valid([]byte(trimmed)) {
			warnings = append(warnings, fmt.Sprintf("skipped invalid JSON config %s", m.path))
			continue
		}
		if m.key == "node_config" {
			hasNodeConfig = true
		}
		var meta struct {
			Revision        int64  `json:"revision"`
			OriginHostID    string `json:"origin_host_id"`
			UpdatedAtUnixMs int64  `json:"updated_at_unix_ms"`
		}
		_ = json.Unmarshal([]byte(trimmed), &meta)
		rev := meta.Revision
		if rev <= 0 {
			rev = 1
		}
		upd := meta.UpdatedAtUnixMs
		if upd <= 0 {
			if info, iErr := os.Stat(m.path); iErr == nil {
				upd = info.ModTime().UnixMilli()
			} else {
				upd = nowMs
			}
		}
		origin := strings.TrimSpace(meta.OriginHostID)
		if origin == "" && (m.key == "node_config" || m.key == "shared_state") {
			origin = hostID
		}
		rows = append(rows, kongdb.ConfigRow{
			Key:          m.key,
			Revision:     rev,
			OriginHostID: origin,
			UpdatedAtMs:  upd,
			ValueJSON:    trimmed,
		})
		files = append(files, m.path)
	}
	if !hasNodeConfig && serverDir != "" {
		settingsPath := filepath.Join(serverDir, "settings.json")
		if raw, err := os.ReadFile(settingsPath); err == nil {
			var legacySettings kongd.ServerSettings
			if json.Unmarshal(raw, &legacySettings) == nil {
				nc := kongd.DefaultNodeConfig(legacySettings)
				if encoded, mErr := json.Marshal(nc); mErr == nil {
					rows = append(rows, kongdb.ConfigRow{
						Key:          "node_config",
						Revision:     1,
						OriginHostID: hostID,
						UpdatedAtMs:  nowMs,
						ValueJSON:    string(encoded),
					})
					files = append(files, settingsPath)
				}
			} else {
				warnings = append(warnings, fmt.Sprintf("skipped invalid legacy settings.json %s", settingsPath))
			}
		}
	}
	return rows, files, warnings
}
