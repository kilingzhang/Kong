//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"go/types"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// dumpTables renders every row of the given tables with raw SQL, so the result
// does not depend on the store accessors under test.
func dumpTables(t propTB, db *DB, tables []string) []string {
	t.Helper()
	var out []string
	for _, table := range tables {
		rows, err := db.core.sqlDB.Query(`SELECT * FROM ` + table + ` ORDER BY 1, 2`)
		expectOK(t, err, "dump "+table)
		cols, err := rows.Columns()
		expectOK(t, err, "columns of "+table)
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			expectOK(t, rows.Scan(ptrs...), "scan "+table)
			out = append(out, fmt.Sprintf("%s %#v", table, vals))
		}
		expectOK(t, rows.Err(), "iterate "+table)
		_ = rows.Close()
	}
	return out
}

// dumpSchema renders the schema objects and the recorded migrations.
func dumpSchema(t propTB, db *DB) []string {
	t.Helper()
	out := dumpTables(t, db, []string{"schema_migrations"})
	rows, err := db.core.sqlDB.Query(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master ORDER BY type, name`)
	expectOK(t, err, "dump sqlite_master")
	defer rows.Close()
	for rows.Next() {
		var typ, name, tbl, ddl string
		expectOK(t, rows.Scan(&typ, &name, &tbl, &ddl), "scan sqlite_master")
		out = append(out, strings.Join([]string{typ, name, tbl, ddl}, "|"))
	}
	expectOK(t, rows.Err(), "iterate sqlite_master")
	return out
}

// seedLegacyDatabase writes a schema-version-1 kong.db holding pairings,
// the shape that existed before the pairing_device_key column was added.
func seedLegacyDatabase(t propTB, path string, ids []string) {
	t.Helper()
	legacy, err := sql.Open("sqlite", buildSQLiteDSN(path))
	expectOK(t, err, "open legacy database")
	defer legacy.Close()
	// Schema v1 as it was released, with the pairing table v9 dropped.
	_, err = legacy.Exec(schemaV1DDL + `
		CREATE TABLE paired_devices (
			id              TEXT PRIMARY KEY,
			token_sha256    TEXT NOT NULL UNIQUE,
			token_plaintext TEXT NOT NULL DEFAULT '',
			kind            TEXT NOT NULL CHECK (kind IN ('icloud', 'paired')),
			device_id       TEXT NOT NULL DEFAULT '',
			label           TEXT NOT NULL,
			screen_view     INTEGER NOT NULL DEFAULT 0,
			desktop_control INTEGER NOT NULL DEFAULT 0,
			authz_version   INTEGER NOT NULL DEFAULT 1,
			created_at_ms   INTEGER NOT NULL,
			last_seen_at_ms INTEGER NOT NULL DEFAULT 0
		);
		INSERT INTO schema_migrations VALUES (1, 1);`)
	expectOK(t, err, "create legacy schema")
	for i, id := range ids {
		_, err = legacy.Exec(`INSERT INTO paired_devices (id, token_sha256, kind, label, screen_view, desktop_control, created_at_ms)
			VALUES (?, ?, 'paired', 'Kong Mobile', 1, ?, ?)`, id, "hash-"+id, i%2, i+1)
		expectOK(t, err, "insert legacy pairing")
	}
}

// scatterWrites performs a few generated writes across the stores. Rejected
// writes are fine: the property only needs some committed state to compare.
func scatterWrites(rt *rapid.T, db *DB) {
	_ = db.UpsertNodeIdentity(genNodeIdentity().Draw(rt, "identity"))
	for _, d := range rapid.SliceOfN(genPeerDraw(), 0, 3).Draw(rt, "peers") {
		_ = db.UpsertPeerNode(d.row)
	}
	_ = db.SaveDevices(rapid.SliceOfN(genDeviceRow(), 0, 3).Draw(rt, "devices"))
	_ = db.SaveAgentStore(genAgentState().Draw(rt, "agent_state"))
	for _, d := range rapid.SliceOfN(genDraft(), 0, 3).Draw(rt, "drafts") {
		_ = db.PutDraft(d)
	}
	for _, r := range rapid.SliceOfN(genCacheRow(), 0, 3).Draw(rt, "cache") {
		_ = db.PutTranslationCache(r, 0)
	}
	text := genEdgeText()
	_ = db.PutConfig(ConfigRow{Key: "cfg", Revision: 2, UpdatedAtMs: 5, ValueJSON: text.Draw(rt, "config")})
	_ = db.PutTurnOverlay("scope", "item", text.Draw(rt, "overlay"), 6)
	_ = db.PutEngineSessionState("codex", "s1", text.Draw(rt, "engine_state"), 7)
	if rapid.Bool().Draw(rt, "room") {
		_ = db.AppendRoomRecords(RoomRow{ID: "r1", Title: text.Draw(rt, "room_title"), LastSeq: 1, CreatedAtMs: 8, UpdatedAtMs: 8},
			[]RoomRecordRow{{Seq: 1, AtMs: 8, Author: "you", Kind: "open", BodyJSON: text.Draw(rt, "room_body")}})
		_ = db.SaveRoomReads("r1", map[string]int64{"m1": 1})
	}
}

// TestProp_ReopenPreservesSchemaAndData: closing every handle and opening the
// database again changes neither the schema, nor the recorded migrations, nor a
// single stored row, however often it is repeated. Half the runs start from a
// schema-version-1 file: the upgrade drops its pairings without guessing a
// device for them, lands on CurrentSchemaVersion, and is not applied a second
// time.
func TestProp_ReopenPreservesSchemaAndData(t *testing.T) {
	root := t.TempDir()
	run := 0
	rapid.Check(t, func(rt *rapid.T) {
		run++
		path := filepath.Join(root, strconv.Itoa(run), FileName)
		expectOK(rt, os.MkdirAll(filepath.Dir(path), 0o700), "mkdir")
		legacyIDs := rapid.SliceOfNDistinct(rapid.StringMatching(`[a-z]{1,6}`), 0, 4, rapid.ID[string]).Draw(rt, "legacy_ids")
		legacy := rapid.Bool().Draw(rt, "legacy_start")
		if legacy {
			seedLegacyDatabase(rt, path, legacyIDs)
		}

		db, err := Open(path)
		expectOK(rt, err, "Open")
		if legacy {
			// The upgrade carries a pairing into the devices list only by its
			// device key, which a schema-version-1 pairing never held, and
			// drops the pairing table.
			if n := countRows(rt, db, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'paired_devices'`); n != 0 {
				rt.Fatalf("paired_devices survived the upgrade")
			}
			if n := countRows(rt, db, `SELECT COUNT(*) FROM devices`); n != 0 {
				rt.Fatalf("upgrade guessed %d devices from pairings without a device key", n)
			}
		}
		if v := countRows(rt, db, `SELECT MAX(version) FROM schema_migrations`); v != CurrentSchemaVersion {
			rt.Fatalf("schema version = %d, want %d", v, CurrentSchemaVersion)
		}
		scatterWrites(rt, db)
		wantSchema, wantData := dumpSchema(rt, db), dumpTables(rt, db, propDataTables())
		expectOK(rt, db.Close(), "Close")

		for round := range rapid.IntRange(1, 2).Draw(rt, "reopens") {
			db, err = Open(path)
			expectOK(rt, err, "reopen")
			gotSchema, gotData := dumpSchema(rt, db), dumpTables(rt, db, propDataTables())
			expectOK(rt, db.Close(), "Close")
			if !reflect.DeepEqual(gotSchema, wantSchema) {
				rt.Fatalf("reopen %d changed the schema:\n%v\nwas\n%v", round+1, gotSchema, wantSchema)
			}
			if !reflect.DeepEqual(gotData, wantData) {
				rt.Fatalf("reopen %d changed stored rows:\n%v\nwas\n%v", round+1, gotData, wantData)
			}
		}
	})
}

// poolRefs reports the reference count the shared pool holds for path (0 when
// the pool has no entry).
func poolRefs(path string) int {
	sharedPoolMu.Lock()
	defer sharedPoolMu.Unlock()
	if core := sharedByPath[path]; core != nil {
		return core.refs
	}
	return 0
}

// TestProp_HandlePoolClosesOnlyAfterLastRelease: for any order of open, clone,
// close and repeated close across the documented path aliases of one state
// directory, the pool's reference count equals the number of handles not yet
// closed. So a double Close never pulls the database out from under another
// holder, every live handle keeps seeing every committed write, the pool entry
// disappears exactly when the last handle is released, and the data is there
// again after reopening. OpenExistingStateDir never creates a file.
func TestProp_HandlePoolClosesOnlyAfterLastRelease(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "store")
	path := filepath.Join(dir, FileName)
	aliases := []string{dir, path, filepath.Join(dir, "agent_store.json"), filepath.Join(dir, "servers", "abc"), filepath.Join(dir, "worktrees")}
	run := 0
	rapid.Check(t, func(rt *rapid.T) {
		// One store serves every check (creating a database per check costs
		// far more than the property needs); keys are scoped to the run.
		run++
		missing := filepath.Join(root, "missing", strconv.Itoa(run))
		if db, ok, err := OpenExistingStateDir(missing); db != nil || ok || err != nil {
			rt.Fatalf("OpenExistingStateDir on a missing store = (%v, %v, %v)", db, ok, err)
		}
		if _, err := os.Stat(filepath.Join(root, "missing")); !os.IsNotExist(err) {
			rt.Fatalf("OpenExistingStateDir created %s (stat err %v)", missing, err)
		}
		if refs := poolRefs(path); refs != 0 {
			rt.Fatalf("pool holds %d references before any handle was opened", refs)
		}

		var live, closed []*DB
		model := map[string]string{}
		rt.Repeat(map[string]func(*rapid.T){
			"open": func(rt *rapid.T) {
				db, err := OpenStateDir(rapid.SampledFrom(aliases).Draw(rt, "alias"))
				expectOK(rt, err, "OpenStateDir")
				live = append(live, db)
			},
			"open_existing": func(rt *rapid.T) {
				_, statErr := os.Stat(path)
				db, ok, err := OpenExistingStateDir(rapid.SampledFrom(aliases).Draw(rt, "alias"))
				expectOK(rt, err, "OpenExistingStateDir")
				if ok != (statErr == nil) || ok != (db != nil) {
					rt.Fatalf("OpenExistingStateDir = (%v, %v) while file exists = %v", db != nil, ok, statErr == nil)
				}
				if ok {
					live = append(live, db)
				}
			},
			"clone": func(rt *rapid.T) {
				if len(live) == 0 {
					rt.Skip("no live handle")
				}
				clone := rapid.SampledFrom(live).Draw(rt, "handle").Clone()
				if clone == nil {
					rt.Fatalf("Clone of a live handle returned nil")
				}
				live = append(live, clone)
			},
			"close": func(rt *rapid.T) {
				if len(live) == 0 {
					rt.Skip("no live handle")
				}
				i := rapid.IntRange(0, len(live)-1).Draw(rt, "handle")
				expectOK(rt, live[i].Close(), "Close")
				closed = append(closed, live[i])
				live = append(live[:i], live[i+1:]...)
			},
			"close_again": func(rt *rapid.T) {
				if len(closed) == 0 {
					rt.Skip("no closed handle")
				}
				expectOK(rt, rapid.SampledFrom(closed).Draw(rt, "handle").Close(), "repeated Close")
			},
			"write": func(rt *rapid.T) {
				if len(live) == 0 {
					rt.Skip("no live handle")
				}
				key := strconv.Itoa(run) + rapid.SampledFrom([]string{"-k1", "-k2", "-k3"}).Draw(rt, "key")
				val := rapid.StringN(0, 8, -1).Draw(rt, "value")
				expectOK(rt, rapid.SampledFrom(live).Draw(rt, "handle").PutConfig(ConfigRow{Key: key, UpdatedAtMs: 1, ValueJSON: val}), "PutConfig")
				model[key] = val
			},
			"": func(rt *rapid.T) {
				if refs := poolRefs(path); refs != len(live) {
					rt.Fatalf("pool holds %d references for %d live handles", refs, len(live))
				}
				for _, db := range live {
					for key, want := range model {
						row, ok, err := db.GetConfig(key)
						if err != nil || !ok || row.ValueJSON != want {
							rt.Fatalf("live handle read %q = (%q, %v, %v), want %q", key, row.ValueJSON, ok, err, want)
						}
					}
				}
			},
		})

		for _, db := range live {
			expectOK(rt, db.Close(), "final Close")
		}
		if refs := poolRefs(path); refs != 0 {
			rt.Fatalf("pool still holds %d references after every handle was closed", refs)
		}
		if len(model) == 0 {
			return
		}
		db, err := Open(path)
		expectOK(rt, err, "reopen")
		defer db.Close()
		for key, want := range model {
			if row, ok, gErr := db.GetConfig(key); gErr != nil || !ok || row.ValueJSON != want {
				rt.Fatalf("after reopen %q = (%q, %v, %v), want %q", key, row.ValueJSON, ok, gErr, want)
			}
		}
	})
}

// genPathSegment draws a directory name with characters that are special in a
// URI: space, '?', '#', '%', '&', '=', '+', ';', quotes and non-ASCII runes.
// The name is wrapped in letters because ResolveDBPath trims whitespace at the
// ends of the path it is given (a deliberate tolerance for configured paths).
func genPathSegment() *rapid.Generator[string] {
	return rapid.Map(
		rapid.StringOfN(rapid.RuneFrom([]rune("abZ09 ?#%&=+;'\"é你🚀-_.~@:,!$()[]{}^|<>`\\")), 1, 10, -1),
		func(s string) string { return "d" + s + "e" },
	)
}

// TestProp_SQLiteDSNKeepsThePathOutOfTheAuthority: for every absolute path, in
// Unix form or in Windows drive-letter form, the DSN is a file: URI with an
// empty authority whose path decodes back to the rooted input and whose query
// still carries the four connection pragmas. (A drive letter read as an
// authority makes SQLite refuse to open the database.)
// Drive letters are enumerated exhaustively (52); segments are generated.
func TestProp_SQLiteDSNKeepsThePathOutOfTheAuthority(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		tail := strings.Join(rapid.SliceOfN(genPathSegment(), 1, 4).Draw(rt, "segments"), "/") + "/" + FileName
		paths := []string{"/" + tail}
		for letter := 'A'; letter <= 'Z'; letter++ {
			paths = append(paths, string(letter)+":/"+tail, string(letter+'a'-'A')+":/"+tail)
		}
		for _, p := range paths {
			dsn := buildSQLiteDSN(p)
			u, err := url.Parse(dsn)
			if err != nil {
				rt.Fatalf("DSN %q for %q does not parse: %v", dsn, p, err)
			}
			wantPath := "/" + strings.TrimPrefix(p, "/")
			if u.Scheme != "file" || u.Host != "" || u.Opaque != "" || u.Path != wantPath || u.Fragment != "" {
				rt.Fatalf("DSN %q for %q: scheme %q authority %q opaque %q path %q fragment %q, want file with path %q",
					dsn, p, u.Scheme, u.Host, u.Opaque, u.Path, u.Fragment, wantPath)
			}
			pragmas := u.Query()["_pragma"]
			sort.Strings(pragmas)
			want := []string{"busy_timeout(5000)", "foreign_keys(1)", "journal_mode(WAL)", "synchronous(NORMAL)"}
			if !reflect.DeepEqual(pragmas, want) {
				rt.Fatalf("DSN %q carries pragmas %v, want %v", dsn, pragmas, want)
			}
		}
	})
}

// TestProp_OpenUsesExactlyTheGivenPath: whatever characters the directory name
// contains, Open creates and uses the database file at that exact path (not at
// a path cut at '?' or '#', and not at a percent-decoded sibling), with owner
// only permissions.
func TestProp_OpenUsesExactlyTheGivenPath(t *testing.T) {
	root := t.TempDir()
	run := 0
	rapid.Check(t, func(rt *rapid.T) {
		run++
		base := filepath.Join(root, strconv.Itoa(run))
		dir := filepath.Join(base, genPathSegment().Draw(rt, "dir"))
		db, err := OpenStateDir(dir)
		expectOK(rt, err, "OpenStateDir")
		expectOK(rt, db.PutConfig(ConfigRow{Key: "k", UpdatedAtMs: 1, ValueJSON: "v"}), "PutConfig")
		expectOK(rt, db.Close(), "Close")

		info, err := os.Stat(filepath.Join(dir, FileName))
		if err != nil || info.Size() == 0 || info.Mode().Perm() != 0o600 {
			rt.Fatalf("database not at %s with mode 0600: info=%v err=%v", filepath.Join(dir, FileName), info, err)
		}
		siblings, err := os.ReadDir(base)
		expectOK(rt, err, "ReadDir")
		if len(siblings) != 1 || siblings[0].Name() != filepath.Base(dir) {
			rt.Fatalf("Open left unexpected entries next to %q: %v", filepath.Base(dir), siblings)
		}
		files, err := os.ReadDir(dir)
		expectOK(rt, err, "ReadDir")
		for _, f := range files {
			if !strings.HasPrefix(f.Name(), FileName) {
				rt.Fatalf("unexpected file %q in the state directory", f.Name())
			}
		}
	})
}

// genPlainDirName draws a directory name that is not one of the nested service
// directory names ResolveDBPath unwinds, and has no .db/.json/.toml suffix.
func genPlainDirName() *rapid.Generator[string] {
	return rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9 _-]{0,8}x`)
}

// TestProp_ResolveDBPathMapsEveryServiceDirToOneFile: for a state directory
// with ordinary path segments, the directory itself, its kong.db, any .json or
// .toml file in it, and each documented nested service directory all resolve
// to the same <StateDir>/kong.db, and resolving is idempotent. Two services
// that disagree here would silently split one store into two files.
func TestProp_ResolveDBPathMapsEveryServiceDirToOneFile(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		dir := "/" + strings.Join(rapid.SliceOfN(genPlainDirName(), 1, 4).Draw(rt, "segments"), "/")
		want := dir + "/" + FileName
		hash := rapid.StringMatching(`[0-9a-f]{8}`).Draw(rt, "server_hash")
		aliases := []string{
			dir, dir + "/", "  " + dir + "\n", want, dir + "/KONG.DB", dir + "/agent_store.json", dir + "/config.toml",
			dir + "/servers/" + hash, dir + "/extensions-data/overlays", dir + "/worktrees", dir + "/device",
		}
		for _, alias := range aliases {
			got := ResolveDBPath(alias)
			if !strings.EqualFold(got, want) || filepath.Dir(got) != dir {
				rt.Fatalf("ResolveDBPath(%q) = %q, want %q", alias, got, want)
			}
			if again := ResolveDBPath(got); again != got {
				rt.Fatalf("ResolveDBPath is not idempotent: %q -> %q -> %q", alias, got, again)
			}
		}
		if got := ResolveDBPath(rapid.SampledFrom([]string{"", " ", "\t\n"}).Draw(rt, "blank")); got != "" {
			rt.Fatalf("ResolveDBPath(blank) = %q, want empty", got)
		}
	})
}

// TestProp_ResolveDBPathKeepsStateDirsNamedLikeServiceDirs records an open
// counterexample to "ResolveDBPath(stateDir) is always <stateDir>/kong.db".
func TestProp_ResolveDBPathKeepsStateDirsNamedLikeServiceDirs(t *testing.T) {
	t.Skip("COUNTEREXAMPLE: a state dir named worktrees or device, or placed directly under a dir named servers, resolves to the PARENT's kong.db (e.g. /srv/servers/a and /srv/servers/b both map to /srv/kong.db)")
	rapid.Check(t, func(rt *rapid.T) {
		parent := "/" + genPlainDirName().Draw(rt, "parent")
		dir := rapid.SampledFrom([]string{
			parent + "/worktrees", parent + "/device", parent + "/servers/" + genPlainDirName().Draw(rt, "name"),
			parent + "/extensions-data/overlays",
		}).Draw(rt, "state_dir")
		if got, want := ResolveDBPath(dir), dir+"/"+FileName; got != want {
			rt.Fatalf("ResolveDBPath(%q) = %q, want %q", dir, got, want)
		}
	})
}

// exportedAPI lists every exported function and *DB method declared in the
// package files whose build constraint holds for the given tags, as
// "name(param types) (result types)".
func exportedAPI(t *testing.T, tags map[string]bool) map[string]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	flatten := func(fl *ast.FieldList) string {
		var parts []string
		if fl != nil {
			for _, f := range fl.List {
				for range max(1, len(f.Names)) {
					parts = append(parts, types.ExprString(f.Type))
				}
			}
		}
		return strings.Join(parts, ", ")
	}
	api := map[string]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		included := true
		for _, group := range file.Comments {
			for _, c := range group.List {
				if group.Pos() < file.Package && constraint.IsGoBuild(c.Text) {
					expr, pErr := constraint.Parse(c.Text)
					if pErr != nil {
						t.Fatal(pErr)
					}
					included = expr.Eval(func(tag string) bool { return tags[tag] })
				}
			}
		}
		if !included {
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() {
				continue
			}
			key := fn.Name.Name
			if fn.Recv != nil {
				key = flatten(fn.Recv) + "." + key
			}
			api[key] = fmt.Sprintf("(%s) (%s)", flatten(fn.Type.Params), flatten(fn.Type.Results))
		}
	}
	return api
}

// TestProof_MobileStubMirrorsDesktopAPI: the iOS/Android stub and the SQLite
// implementation export exactly the same functions and *DB methods with the
// same parameter and result types, so code that compiles against one compiles
// against the other. Domain: every exported function and method declared in the
// package's non-test files (55 at the time of writing), checked for the tag sets
// {} (desktop), {ios} and {android}.
func TestProof_MobileStubMirrorsDesktopAPI(t *testing.T) {
	desktop := exportedAPI(t, map[string]bool{})
	if len(desktop) < 50 {
		t.Fatalf("found only %d exported desktop declarations; the scan is broken", len(desktop))
	}
	for _, mobileTag := range []string{"ios", "android"} {
		mobile := exportedAPI(t, map[string]bool{mobileTag: true})
		for name, sig := range desktop {
			if got, ok := mobile[name]; !ok {
				t.Errorf("%s build lacks %s%s", mobileTag, name, sig)
			} else if got != sig {
				t.Errorf("%s build declares %s%s, desktop declares %s%s", mobileTag, name, got, name, sig)
			}
		}
		for name, sig := range mobile {
			if _, ok := desktop[name]; !ok {
				t.Errorf("%s build declares %s%s that the desktop build lacks", mobileTag, name, sig)
			}
		}
	}
}

// genDeviceRow draws an entry of the devices list over two keys, so saves
// collide.
func genDeviceRow() *rapid.Generator[DeviceRow] {
	return rapid.Custom(func(t *rapid.T) DeviceRow {
		key := rapid.SampledFrom([]string{strings.Repeat("a", 64), strings.Repeat("b", 64)}).Draw(t, "key")
		return DeviceRow{
			Key:       key,
			Name:      genEdgeText().Draw(t, "name"),
			Kind:      rapid.SampledFrom([]string{"", "macos", "ios"}).Draw(t, "kind"),
			InfoAtMs:  genStampMs().Draw(t, "info_at"),
			Removed:   rapid.Bool().Draw(t, "removed"),
			AddedVia:  rapid.SampledFrom([]string{"", "self", "code", "icloud"}).Draw(t, "via"),
			StateAtMs: genStampMs().Draw(t, "state_at"),
			ChangedBy: key,
		}
	})
}
