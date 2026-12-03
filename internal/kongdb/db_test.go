//go:build !ios && !android

package kongdb

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestOpenAndRoundTripAllTables(t *testing.T) {
	stateDir := t.TempDir()
	db, err := OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	defer db.Close()

	info, err := os.Stat(filepath.Join(stateDir, "kong.db"))
	if err != nil {
		t.Fatalf("stat kong.db: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("expected 0600 permissions on kong.db, got %o", mode)
	}

	// Shared handle resolution from nested paths.
	db2, err := OpenStateDir(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatalf("OpenStateDir json alias: %v", err)
	}
	defer db2.Close()
	if db.Path() != db2.Path() {
		t.Fatalf("expected shared path %q, got %q", db.Path(), db2.Path())
	}

	// Node identity.
	wantID := NodeIdentity{
		HostID:             "hostid:0123456789abcdef",
		IrohSecretHex:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		TLSCertPEM:         "CERT",
		TLSKeyPEM:          "KEY",
		TLSFP:              "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ICloudAccountScope: "acct-1",
		ICloudTokenID:      "tok-1",
		CreatedAtMs:        100,
		UpdatedAtMs:        200,
	}
	if err := db.UpsertNodeIdentity(wantID); err != nil {
		t.Fatalf("UpsertNodeIdentity: %v", err)
	}
	gotID, ok, err := db2.GetNodeIdentity()
	if err != nil || !ok || gotID != wantID {
		t.Fatalf("GetNodeIdentity = (%+v, %v, %v), want %+v", gotID, ok, err, wantID)
	}

	// Concurrent writes across shared handles must not hit SQLITE_BUSY.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = db.PutConfigJSON("k", int64(idx+1), "h", int64(1000+idx), map[string]int{"i": idx})
		}(i)
	}
	wg.Wait()

	// Reopen after closing all handles.
	_ = db2.Close()
	_ = db.Close()

	reopened, err := OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	reID, ok, err := reopened.GetNodeIdentity()
	if err != nil || !ok || reID.HostID != wantID.HostID {
		t.Fatalf("after reopen got (%+v, %v, %v)", reID, ok, err)
	}
}

func TestTranslationCacheRoundTripLRUAndClear(t *testing.T) {
	stateDir := t.TempDir()
	db, err := OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}

	row1 := TranslationCacheRow{
		CacheKey:     "key-1",
		Op:           "analyze_chinese",
		Learning:     true,
		Translated:   "第一条译文",
		ReadingText:  "第一条译文",
		PhrasesJSON:  `[{"expression":"cache hit","meaning":"缓存命中","example":"A cache hit saves time."}]`,
		BatchJSON:    "[]",
		ProviderKey:  "pk-1",
		Model:        "m-1",
		CreatedAtMs:  100,
		LastUsedAtMs: 100,
	}
	if err := db.PutTranslationCache(row1, 2); err != nil {
		t.Fatalf("PutTranslationCache row1: %v", err)
	}
	row2 := TranslationCacheRow{
		CacheKey:     "key-2",
		Op:           "to_english",
		Translated:   "Second translation",
		CreatedAtMs:  200,
		LastUsedAtMs: 200,
	}
	if err := db.PutTranslationCache(row2, 2); err != nil {
		t.Fatalf("PutTranslationCache row2: %v", err)
	}

	// Reopen DB and verify round-trip persistence.
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	db, err = OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()

	got1, ok, err := db.GetTranslationCache("key-1")
	if err != nil || !ok || got1.Translated != "第一条译文" || !got1.Learning || got1.Model != "m-1" {
		t.Fatalf("GetTranslationCache(key-1) = (%+v, %v, %v)", got1, ok, err)
	}
	cnt, err := db.CountTranslationCache()
	if err != nil || cnt != 2 {
		t.Fatalf("CountTranslationCache = (%d, %v), want 2", cnt, err)
	}

	// Touch key-1 so key-2 becomes the LRU entry, then insert key-3 with maxEntries=2.
	if err := db.TouchTranslationCache("key-1", 300); err != nil {
		t.Fatalf("TouchTranslationCache: %v", err)
	}
	row3 := TranslationCacheRow{
		CacheKey:     "key-3",
		Op:           "to_english",
		Translated:   "Third translation",
		CreatedAtMs:  400,
		LastUsedAtMs: 400,
	}
	if err := db.PutTranslationCache(row3, 2); err != nil {
		t.Fatalf("PutTranslationCache row3: %v", err)
	}
	if _, ok, _ := db.GetTranslationCache("key-1"); !ok {
		t.Fatal("expected touched key-1 to survive LRU eviction")
	}
	if _, ok, _ := db.GetTranslationCache("key-2"); ok {
		t.Fatal("expected untouched key-2 to be evicted as LRU")
	}
	if _, ok, _ := db.GetTranslationCache("key-3"); !ok {
		t.Fatal("expected key-3 to be present")
	}

	cleared, err := db.ClearTranslationCache()
	if err != nil || cleared != 2 {
		t.Fatalf("ClearTranslationCache = (%d, %v), want 2", cleared, err)
	}
	cnt, err = db.CountTranslationCache()
	if err != nil || cnt != 0 {
		t.Fatalf("CountTranslationCache after clear = (%d, %v), want 0", cnt, err)
	}
}

func TestBuildSQLiteDSNRootsWindowsDrivePaths(t *testing.T) {
	cases := []struct {
		name string
		path string
		want string
	}{
		{
			name: "windows drive path",
			path: "C:/Users/dev/AppData/Roaming/Kong/kong.db",
			want: "file:///C:/Users/dev/AppData/Roaming/Kong/kong.db?",
		},
		{
			name: "unix path",
			path: "/Users/dev/Library/Application Support/Kong/kong.db",
			want: "file:///Users/dev/Library/Application%20Support/Kong/kong.db?",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildSQLiteDSN(tc.path)
			if !strings.HasPrefix(got, tc.want) {
				t.Fatalf("buildSQLiteDSN(%q) = %q, want prefix %q", tc.path, got, tc.want)
			}
			parsed, err := url.Parse(got)
			if err != nil {
				t.Fatalf("parse %q: %v", got, err)
			}
			if parsed.Host != "" {
				t.Fatalf("buildSQLiteDSN(%q) has URI authority %q; sqlite rejects drive letters as authorities", tc.path, parsed.Host)
			}
		})
	}
}

func TestGetEngineSessionStateMetaUTF8ByteLength(t *testing.T) {
	stateDir := t.TempDir()
	db, err := OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	defer db.Close()

	if _, _, exists, err := db.GetEngineSessionStateMeta("claude", "missing"); err != nil || exists {
		t.Fatalf("missing row got exists=%v err=%v", exists, err)
	}

	// Include multi-byte UTF-8 CJK and emoji characters so LENGTH(CAST(... AS BLOB))
	// must match byte length len(payload) rather than character count.
	payload := `{"session_id":"s-utf8","text":"你好世界🚀✅ — 多字节测试 payload"}`
	if err := db.PutEngineSessionState("claude", "s-utf8", payload, 123456789); err != nil {
		t.Fatalf("PutEngineSessionState: %v", err)
	}
	updatedAtMs, sizeBytes, exists, err := db.GetEngineSessionStateMeta("claude", "s-utf8")
	if err != nil || !exists {
		t.Fatalf("GetEngineSessionStateMeta failed: exists=%v err=%v", exists, err)
	}
	if updatedAtMs != 123456789 {
		t.Fatalf("updatedAtMs = %d, want 123456789", updatedAtMs)
	}
	if sizeBytes != int64(len(payload)) {
		t.Fatalf("sizeBytes = %d, want exact UTF-8 byte length %d", sizeBytes, len(payload))
	}
}
