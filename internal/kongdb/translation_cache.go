//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// GetTranslationCache retrieves one cached translation entry by its content key.
func (db *DB) GetTranslationCache(cacheKey string) (TranslationCacheRow, bool, error) {
	if db == nil || db.core == nil {
		return TranslationCacheRow{}, false, errors.New("kongdb: nil database handle")
	}
	key := strings.TrimSpace(cacheKey)
	if key == "" {
		return TranslationCacheRow{}, false, nil
	}
	var out TranslationCacheRow
	var learningInt int
	err := db.core.sqlDB.QueryRow(`
		SELECT cache_key, op, learning, translated, reading_text, phrases_json,
		       batch_json, provider_key, model, created_at_ms, last_used_at_ms
		FROM translation_cache WHERE cache_key = ?
	`, key).Scan(
		&out.CacheKey, &out.Op, &learningInt, &out.Translated, &out.ReadingText,
		&out.PhrasesJSON, &out.BatchJSON, &out.ProviderKey, &out.Model,
		&out.CreatedAtMs, &out.LastUsedAtMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TranslationCacheRow{}, false, nil
	}
	if err != nil {
		return TranslationCacheRow{}, false, err
	}
	out.Learning = learningInt != 0
	return out, true, nil
}

// TouchTranslationCache updates the LRU timestamp for a cached translation entry.
func (db *DB) TouchTranslationCache(cacheKey string, lastUsedAtMs int64) error {
	key := strings.TrimSpace(cacheKey)
	if key == "" {
		return nil
	}
	if lastUsedAtMs <= 0 {
		lastUsedAtMs = time.Now().UnixMilli()
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			UPDATE translation_cache
			SET last_used_at_ms = ?
			WHERE cache_key = ?
		`, lastUsedAtMs, key)
		return err
	})
}

// PutTranslationCache inserts or updates a cached translation entry and enforces maxEntries via LRU eviction.
func (db *DB) PutTranslationCache(row TranslationCacheRow, maxEntries int) error {
	key := strings.TrimSpace(row.CacheKey)
	if key == "" {
		return errors.New("kongdb: cache_key is required")
	}
	row.CacheKey = key
	row.Op = strings.TrimSpace(row.Op)
	if strings.TrimSpace(row.PhrasesJSON) == "" {
		row.PhrasesJSON = "[]"
	}
	if strings.TrimSpace(row.BatchJSON) == "" {
		row.BatchJSON = "[]"
	}
	nowMs := time.Now().UnixMilli()
	if row.CreatedAtMs <= 0 {
		row.CreatedAtMs = nowMs
	}
	if row.LastUsedAtMs <= 0 {
		row.LastUsedAtMs = nowMs
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`
			INSERT INTO translation_cache (
				cache_key, op, learning, translated, reading_text, phrases_json,
				batch_json, provider_key, model, created_at_ms, last_used_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(cache_key) DO UPDATE SET
				op = excluded.op,
				learning = excluded.learning,
				translated = excluded.translated,
				reading_text = excluded.reading_text,
				phrases_json = excluded.phrases_json,
				batch_json = excluded.batch_json,
				provider_key = excluded.provider_key,
				model = excluded.model,
				last_used_at_ms = excluded.last_used_at_ms
		`,
			row.CacheKey, row.Op, boolToInt(row.Learning), row.Translated, row.ReadingText,
			row.PhrasesJSON, row.BatchJSON, row.ProviderKey, row.Model,
			row.CreatedAtMs, row.LastUsedAtMs,
		); err != nil {
			return err
		}
		if maxEntries > 0 {
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM translation_cache`).Scan(&count); err != nil {
				return err
			}
			if excess := count - maxEntries; excess > 0 {
				if _, err := tx.Exec(`
					DELETE FROM translation_cache
					WHERE cache_key IN (
						SELECT cache_key FROM translation_cache
						ORDER BY last_used_at_ms ASC, cache_key ASC
						LIMIT ?
					)
				`, excess); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// CountTranslationCache returns the number of entries stored in translation_cache.
func (db *DB) CountTranslationCache() (int64, error) {
	if db == nil || db.core == nil {
		return 0, errors.New("kongdb: nil database handle")
	}
	var count int64
	if err := db.core.sqlDB.QueryRow(`SELECT COUNT(*) FROM translation_cache`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// ClearTranslationCache deletes all cached translation entries and returns how many rows were removed.
func (db *DB) ClearTranslationCache() (int64, error) {
	var deleted int64
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM translation_cache`)
		if err != nil {
			return err
		}
		deleted, _ = res.RowsAffected()
		return nil
	})
	return deleted, err
}
