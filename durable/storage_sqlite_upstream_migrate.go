package durable

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed storage_sqlite_schema_v152.json
var upstreamSQLiteSchema string

const (
	legacySQLiteSchemaVersion   = 2
	upstreamSQLiteSchemaVersion = 3
)

// v1.8.0 storage/sqlite/migrations.ts: strip escaped backslashes before
// checking for the escapes json_extract cannot preserve as indexed text.
func upstreamPlainIndexedStrings() []string {
	escapes := func(column string) string {
		unescaped := `replace(` + column + `, '\\', '')`
		return `(` + unescaped + ` GLOB '*\ud[89a-f]*' OR ` + unescaped + ` GLOB '*\u0000*')`
	}
	const check = "pi_schema_durable_schema_v3_check"
	return []string{
		`CREATE TABLE ` + check + ` (refused INTEGER CONSTRAINT "an indexed string holds a lone surrogate or NUL, which plain text cannot keep" CHECK (refused = 0))`,
		`INSERT INTO ` + check + ` SELECT
			(SELECT count(*) FROM pi_schema_tasks WHERE ` + escapes("kind") + `)
			+ (SELECT count(*) FROM pi_schema_submissions WHERE request_id IS NOT NULL AND ` + escapes("request_id") + `)
			+ (SELECT count(*) FROM pi_schema_documents WHERE ` + escapes("kind") + ` OR ` + escapes("key_value") + `)`,
		`DROP TABLE ` + check,
		`UPDATE pi_schema_tasks SET kind = json_extract(kind, '$')`,
		`UPDATE pi_schema_submissions SET request_id = json_extract(request_id, '$') WHERE request_id IS NOT NULL`,
		`UPDATE pi_schema_documents SET kind = json_extract(kind, '$'), key_value = json_extract(key_value, '$')`,
	}
}

// migrateUpstreamSQLite applies the extracted statements inside the writer's
// opening transaction before reading the migrated records. Viewers never call it.
func (s *SQLiteStorage) migrateUpstreamSQLite() error {
	ctx := context.Background()
	table := s.upstreamTable("durable_schema")
	if err := s.exec("CREATE TABLE IF NOT EXISTS " + table + " (singleton INTEGER PRIMARY KEY CHECK (singleton = 1), version INTEGER NOT NULL CHECK (version >= 0)) STRICT"); err != nil {
		return err
	}
	if err := s.exec("INSERT OR IGNORE INTO " + table + " (singleton, version) VALUES (1, 0)"); err != nil {
		return err
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "SELECT version FROM "+table+" WHERE singleton=1").Scan(&version); err != nil {
		return err
	}
	// Historical native mirrors keep their existing JSON indexes. The source
	// layout is authoritative only when there is no native frame namespace.
	current := legacySQLiteSchemaVersion
	if s.upstreamSchema {
		current = upstreamSQLiteSchemaVersion
	}
	if version == current {
		return nil
	}
	if version > current {
		return fmt.Errorf("SQLite schema version %d is newer than supported version %d", version, current)
	}
	if version < 0 {
		return ErrCorrupt
	}
	type migration struct {
		Version    int      `json:"version"`
		Statements []string `json:"statements"`
	}
	var migrations []migration
	if err := json.Unmarshal([]byte(upstreamSQLiteSchema), &migrations); err != nil || len(migrations) != legacySQLiteSchemaVersion {
		return ErrCorrupt
	}
	if current == upstreamSQLiteSchemaVersion {
		migrations = append(migrations, migration{upstreamSQLiteSchemaVersion, upstreamPlainIndexedStrings()})
	}
	for i, migration := range migrations {
		if migration.Version != i+1 {
			return ErrCorrupt
		}
		if migration.Version <= version {
			continue
		}
		for _, statement := range migration.Statements {
			if err := s.exec(strings.ReplaceAll(statement, "pi_schema_", s.prefix)); err != nil {
				return err
			}
		}
		if err := s.exec("UPDATE "+table+" SET version=? WHERE singleton=1", migration.Version); err != nil {
			return err
		}
	}
	return nil
}
