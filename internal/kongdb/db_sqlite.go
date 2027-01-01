//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type sharedCore struct {
	path       string
	sqlDB      *sql.DB
	writeMu    sync.Mutex
	failWrites bool
	refs       int
}

var (
	sharedPoolMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP ref-counted SQLite WAL handle registry evicted on final Close
	sharedByPath = make(map[string]*sharedCore)
)

// DB is a reference-counted handle to <StateDir>/kong.db backed by pure-Go SQLite
// in WAL mode with serialized in-process write transactions.
type DB struct {
	core      *sharedCore
	closeOnce sync.Once
}

// OpenStateDir opens (or reuses the active in-process handle for) <StateDir>/kong.db.
func OpenStateDir(stateDir string) (*DB, error) {
	p := ResolveDBPath(stateDir)
	if p == "" {
		return nil, errors.New("kongdb: state directory is empty")
	}
	return Open(p)
}

// OpenExistingStateDir opens <StateDir>/kong.db only if the database file already exists on disk.
func OpenExistingStateDir(stateDir string) (*DB, bool, error) {
	p := ResolveDBPath(stateDir)
	if p == "" {
		return nil, false, nil
	}
	sharedPoolMu.Lock()
	absPath, err := filepath.Abs(p)
	if err == nil {
		if existing := sharedByPath[absPath]; existing != nil {
			existing.refs++
			sharedPoolMu.Unlock()
			return &DB{core: existing}, true, nil
		}
	}
	sharedPoolMu.Unlock()
	if info, sErr := os.Stat(p); sErr != nil || info.IsDir() {
		return nil, false, nil
	}
	db, oErr := Open(p)
	if oErr != nil {
		return nil, false, oErr
	}
	return db, true, nil
}

// Open opens (or reuses the active in-process handle for) the SQLite database at dbPath.
func Open(dbPath string) (*DB, error) {
	resolved := ResolveDBPath(dbPath)
	if resolved == "" {
		return nil, errors.New("kongdb: database path is empty")
	}
	absPath, err := filepath.Abs(resolved)
	if err != nil {
		return nil, fmt.Errorf("kongdb: resolve path %q: %w", resolved, err)
	}

	sharedPoolMu.Lock()
	defer sharedPoolMu.Unlock()

	if existing := sharedByPath[absPath]; existing != nil {
		existing.refs++
		return &DB{core: existing}, nil
	}

	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("kongdb: create directory %s: %w", dir, err)
	}
	if f, err := os.OpenFile(absPath, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		_ = f.Chmod(0o600)
		_ = f.Close()
	}

	dsn := buildSQLiteDSN(absPath)
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("kongdb: open sqlite %s: %w", absPath, err)
	}
	sqlDB.SetMaxOpenConns(4)
	sqlDB.SetMaxIdleConns(2)

	if err := initConnectionPragmasAndSchema(sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	_ = os.Chmod(absPath, 0o600)

	core := &sharedCore{
		path:  absPath,
		sqlDB: sqlDB,
		refs:  1,
	}
	sharedByPath[absPath] = core
	return &DB{core: core}, nil
}

func buildSQLiteDSN(absPath string) string {
	// SQLite reads everything between "file://" and the next slash as a URI
	// authority, so a Windows drive path would become an invalid authority
	// ("invalid uri authority: C:"). Always root the path: file:///C:/... on
	// Windows, file:///Users/... on Unix.
	p := filepath.ToSlash(absPath)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{
		Scheme: "file",
		Path:   p,
		// Every transaction here writes. An immediate one waits its turn when
		// another Kong process is writing (busy_timeout). A deferred one that
		// reads first takes the write lock later and fails at once if another
		// process wrote in between.
		RawQuery: strings.Join([]string{
			"_txlock=immediate",
			"_pragma=busy_timeout(5000)",
			"_pragma=journal_mode(WAL)",
			"_pragma=synchronous(NORMAL)",
			"_pragma=foreign_keys(1)",
		}, "&"),
	}
	return u.String()
}

func initConnectionPragmasAndSchema(sqlDB *sql.DB) error {
	// A database that is up to date needs no write, so opening it never waits
	// for a process that is writing. A new one has no table to read yet.
	var current sql.NullInt64
	if err := sqlDB.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&current); err == nil && current.Int64 >= CurrentSchemaVersion {
		return nil
	}
	tx, err := sqlDB.Begin()
	if err != nil {
		return fmt.Errorf("kongdb: begin schema tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(schemaV1DDL); err != nil {
		return fmt.Errorf("kongdb: apply schema v1: %w", err)
	}
	const recordMigration = `INSERT OR IGNORE INTO schema_migrations (version, applied_at_ms) VALUES (?, ?)`
	now := time.Now().UnixMilli()
	if _, err := tx.Exec(recordMigration, 1, now); err != nil {
		return fmt.Errorf("kongdb: record schema v1: %w", err)
	}
	var version int
	if err := tx.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		return fmt.Errorf("kongdb: check schema version: %w", err)
	}
	// Schema v9 dropped paired_devices. A database made before it still has
	// the table, and the steps up to v9 that changed it run on it; a new one
	// never had it.
	var pairedTables int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'paired_devices'`).Scan(&pairedTables); err != nil {
		return fmt.Errorf("kongdb: check paired_devices: %w", err)
	}
	hasPaired := pairedTables > 0
	if version < 2 {
		if hasPaired {
			if _, err := tx.Exec(`ALTER TABLE paired_devices ADD COLUMN pairing_device_key TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("kongdb: apply schema v2: %w", err)
			}
		}
		if _, err := tx.Exec(recordMigration, 2, now); err != nil {
			return fmt.Errorf("kongdb: record schema v2: %w", err)
		}
	}
	if version < 3 {
		// Devices reach each other on one link by device key: the LAN TLS
		// identity and the Kong relay secret have nothing left to serve.
		for _, stmt := range []string{
			`ALTER TABLE node_identity DROP COLUMN tls_cert_pem`,
			`ALTER TABLE node_identity DROP COLUMN tls_key_pem`,
			`ALTER TABLE node_identity DROP COLUMN tls_fp`,
			`ALTER TABLE peer_nodes DROP COLUMN relay_secret`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("kongdb: apply schema v3: %w", err)
			}
		}
		if _, err := tx.Exec(recordMigration, 3, now); err != nil {
			return fmt.Errorf("kongdb: record schema v3: %w", err)
		}
	}
	if version < 4 {
		// Command execution used to be derived from the credential kind. Keep
		// it as an explicit per-device grant so every paired device has the
		// same three switches and the owner's choice survives re-pairing.
		if hasPaired {
			if _, err := tx.Exec(`ALTER TABLE paired_devices ADD COLUMN remote_exec INTEGER NOT NULL DEFAULT 1`); err != nil {
				return fmt.Errorf("kongdb: apply schema v4: %w", err)
			}
			// Tailscale mesh credentials historically required `kong remote
			// trust` before running commands. Preserve that state for existing
			// devices.
			if _, err := tx.Exec(`UPDATE paired_devices SET remote_exec = 0 WHERE pairing_device_key LIKE 'ts-mesh:%'`); err != nil {
				return fmt.Errorf("kongdb: apply schema v4 tailscale defaults: %w", err)
			}
		}
		if _, err := tx.Exec(recordMigration, 4, now); err != nil {
			return fmt.Errorf("kongdb: record schema v4: %w", err)
		}
	}
	if version < 5 {
		// A device is known by its pairing key and by the link endpoint it
		// speaks from. The endpoint lets a device that stops presenting its
		// key keep the permissions the owner already set for it.
		if hasPaired {
			if _, err := tx.Exec(`ALTER TABLE paired_devices ADD COLUMN link_endpoint TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("kongdb: apply schema v5: %w", err)
			}
		}
		if _, err := tx.Exec(recordMigration, 5, now); err != nil {
			return fmt.Errorf("kongdb: record schema v5: %w", err)
		}
	}
	if version < 6 {
		// Bots.
		if _, err := tx.Exec(schemaV6BotsDDL); err != nil {
			return fmt.Errorf("kongdb: apply schema v6: %w", err)
		}
		if _, err := tx.Exec(recordMigration, 6, now); err != nil {
			return fmt.Errorf("kongdb: record schema v6: %w", err)
		}
	}
	if version < 7 {
		if _, err := tx.Exec(schemaV7DDL); err != nil {
			return fmt.Errorf("kongdb: apply schema v7: %w", err)
		}
		if _, err := tx.Exec(recordMigration, 7, now); err != nil {
			return fmt.Errorf("kongdb: record schema v7: %w", err)
		}
	}
	if version < 8 {
		if _, err := tx.Exec(schemaV8BotRoutinesDDL); err != nil {
			return fmt.Errorf("kongdb: apply schema v8: %w", err)
		}
		if _, err := tx.Exec(recordMigration, 8, now); err != nil {
			return fmt.Errorf("kongdb: record schema v8: %w", err)
		}
	}
	if version < 9 {
		if _, err := tx.Exec(schemaV9DevicesDDL); err != nil {
			return fmt.Errorf("kongdb: apply schema v9: %w", err)
		}
		if err := migrateDevicesListTx(tx, hasPaired); err != nil {
			return fmt.Errorf("kongdb: apply schema v9 devices: %w", err)
		}
		// The list replaces the credential model: pairing credentials, their
		// grants, tokens held for other devices, the shared iCloud
		// credential, the command trust list and the opt-out sets
		// (docs/specs/devices.md 7).
		for _, stmt := range []string{
			`DROP TABLE IF EXISTS paired_devices`,
			`ALTER TABLE peer_nodes DROP COLUMN access_token`,
			`ALTER TABLE peer_nodes DROP COLUMN auth_failed`,
			`ALTER TABLE peer_nodes DROP COLUMN auth_error`,
			`ALTER TABLE node_identity DROP COLUMN icloud_token_id`,
			`ALTER TABLE node_identity DROP COLUMN icloud_account_scope`,
			`DELETE FROM configs WHERE key IN ('remote_exec_trusted_hosts', 'icloud_mesh_opt_out', 'tailscale_mesh_opt_out')`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("kongdb: apply schema v9 cleanup: %w", err)
			}
		}
		if _, err := tx.Exec(recordMigration, 9, now); err != nil {
			return fmt.Errorf("kongdb: record schema v9: %w", err)
		}
	}
	for i, ddl := range []string{schemaV10RoomsDDL, schemaV11ChatHomeDDL, schemaV12IssuesDDL, schemaV13BotLogDDL, schemaV14BotMemoryDDL, schemaV15BotTalkDDL, schemaV16BotActivityDDL, schemaV17BotRuntimeDDL, schemaV18FlowsDDL, schemaV19FlowDeclinedDDL, schemaV20FlowsFollowedDDL, schemaV21InterestsDDL, schemaV22OwnWorkDDL} {
		v := 10 + i // these only add tables
		if version >= v {
			continue
		}
		if _, err := tx.Exec(ddl); err != nil {
			return fmt.Errorf("kongdb: apply schema v%d: %w", v, err)
		}
		if _, err := tx.Exec(recordMigration, v, now); err != nil {
			return fmt.Errorf("kongdb: record schema v%d: %w", v, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("kongdb: commit schema: %w", err)
	}
	return nil
}

// Path returns the absolute filesystem path of kong.db.
func (db *DB) Path() string {
	if db == nil || db.core == nil {
		return ""
	}
	return db.core.path
}

// Clone increments the reference count and returns an independent handle to the same DB.
func (db *DB) Clone() *DB {
	if db == nil || db.core == nil {
		return nil
	}
	sharedPoolMu.Lock()
	defer sharedPoolMu.Unlock()
	if sharedByPath[db.core.path] != db.core {
		return nil
	}
	db.core.refs++
	return &DB{core: db.core}
}

// Close releases one reference to the shared DB, closing the underlying SQLite pool when refs reach 0.
func (db *DB) Close() error {
	if db == nil || db.core == nil {
		return nil
	}
	var closeErr error
	db.closeOnce.Do(func() {
		sharedPoolMu.Lock()
		core := db.core
		core.refs--
		shouldClose := core.refs <= 0
		if shouldClose {
			delete(sharedByPath, core.path)
		}
		sharedPoolMu.Unlock()
		if shouldClose {
			closeErr = core.sqlDB.Close()
		}
	})
	return closeErr
}

// SetFailWritesForTest toggles simulated SQLite write failures on the shared DB handle.
func (db *DB) SetFailWritesForTest(fail bool) {
	if db == nil || db.core == nil {
		return
	}
	db.core.writeMu.Lock()
	db.core.failWrites = fail
	db.core.writeMu.Unlock()
}

func (db *DB) withWriteTx(fn func(tx *sql.Tx) error) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	db.core.writeMu.Lock()
	defer db.core.writeMu.Unlock()

	if db.core.failWrites {
		return errors.New("kongdb: forced write failure")
	}

	tx, err := db.core.sqlDB.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
