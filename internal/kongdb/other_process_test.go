//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// otherProcess opens the database at path the way another Kong process does:
// on connections of its own, outside this process's shared handle.
func otherProcess(t *testing.T, path string) *sql.DB {
	t.Helper()
	other, err := sql.Open("sqlite", buildSQLiteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	return other
}

// A `kong` command opens the database while the server is in the middle of a
// write. The schema is there already, so opening has nothing to wait for.
func TestOpenWhileAnotherProcessWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kong.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	writing, err := otherProcess(t, path).Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writing.Rollback() }()
	if _, err := writing.Exec(`INSERT INTO configs (key, value_json, updated_at_ms) VALUES ('other', '1', 1)`); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("open while another process writes: %v", err)
	}
	_ = db.Close()
}

// Two processes that each read a value and write it back wait for each other:
// no write fails, and none is built on a value that was already replaced.
func TestWritesOfTwoProcessesWaitForEachOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kong.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO configs (key, value_json, updated_at_ms) VALUES ('count', '0', 0)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	addOne := func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT CAST(value_json AS INTEGER) FROM configs WHERE key = 'count'`).Scan(&n); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE configs SET value_json = CAST(? AS TEXT) WHERE key = 'count'`, n+1)
		return err
	}
	const each = 100
	other := otherProcess(t, path)
	done := make(chan error, 1)
	go func() {
		for range each {
			tx, err := other.Begin()
			if err == nil {
				if err = addOne(tx); err == nil {
					err = tx.Commit()
				} else {
					_ = tx.Rollback()
				}
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := range each {
		if err := db.withWriteTx(addOne); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if err := <-done; err != nil {
		t.Fatalf("the other process: %v", err)
	}
	var n int
	if err := db.core.sqlDB.QueryRow(`SELECT CAST(value_json AS INTEGER) FROM configs WHERE key = 'count'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2*each {
		t.Fatalf("count = %d, want %d", n, 2*each)
	}
}
