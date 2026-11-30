package store

import (
	"database/sql"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migrateSQLite "github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"github.com/jaimegago/joe/internal/observability"
)

// TestMigration037_ThinkingTokensColumn asserts what migration 037 does to
// llm_usage and, as much, what it leaves alone: a row written at the 036
// boundary keeps every value it had and reads NULL in the new column — not
// recorded, never zero, no backfill and no estimate — and the down step drops
// the column without touching the row.
func TestMigration037_ThinkingTokensColumn(t *testing.T) {
	s, err := New(DatabaseConfig{Driver: DriverSQLite, DSN: ":memory:"}, (*observability.Metrics)(nil))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	source, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("iofs.New: %v", err)
	}
	driver, err := migrateSQLite.WithInstance(s.db, &migrateSQLite.Config{})
	if err != nil {
		t.Fatalf("WithInstance: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", source, DriverSQLite, driver)
	if err != nil {
		t.Fatalf("NewWithInstance: %v", err)
	}

	// 1) Up to the 036 boundary and seed a row as the recorder wrote it then.
	if err := m.Migrate(36); err != nil {
		t.Fatalf("migrate to 36: %v", err)
	}
	if _, err := s.db.Exec(`INSERT INTO llm_usage
		(created_at, principal, model, input_tokens, output_tokens, estimated_cost_nano, currency, session_id, task_id)
		VALUES ('2026-11-20T00:00:00.000000000Z', 'user:alice', 'gemini-4-carbon', 24220, 334, 51780000, 'USD', 'sess-1', 'task-1')`); err != nil {
		t.Fatalf("seed a pre-037 row: %v", err)
	}

	// 2) Apply 037.
	if err := m.Steps(1); err != nil {
		t.Fatalf("apply 037: %v", err)
	}

	// 3) The old row is untouched and its thinking count is NULL.
	var (
		in, out  int
		cost     int64
		thinking sql.NullInt64
	)
	if err := s.db.QueryRow(`SELECT input_tokens, output_tokens, estimated_cost_nano, thinking_tokens FROM llm_usage`).
		Scan(&in, &out, &cost, &thinking); err != nil {
		t.Fatalf("read the pre-037 row after 037: %v", err)
	}
	if in != 24220 || out != 334 || cost != 51780000 {
		t.Errorf("pre-037 row = in %d / out %d / cost %d; want 24220 / 334 / 51780000 untouched", in, out, cost)
	}
	if thinking.Valid {
		t.Errorf("pre-037 row thinking_tokens = %d; want NULL (not recorded, never backfilled)", thinking.Int64)
	}

	// 4) A row written after 037 carries a count beside it.
	if _, err := s.db.Exec(`INSERT INTO llm_usage
		(created_at, model, input_tokens, output_tokens, thinking_tokens, estimated_cost_nano, currency)
		VALUES ('2026-11-30T00:00:00.000000000Z', 'gemini-4-carbon', 24220, 1276, 942, 0, 'USD')`); err != nil {
		t.Fatalf("insert a post-037 row: %v", err)
	}
	var reported int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM llm_usage WHERE thinking_tokens = 942`).Scan(&reported); err != nil || reported != 1 {
		t.Errorf("rows with thinking_tokens = 942: %d (err %v), want 1", reported, err)
	}

	// 5) Down drops the column and keeps both rows.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("revert 037: %v", err)
	}
	if _, err := s.db.Exec(`SELECT thinking_tokens FROM llm_usage`); err == nil {
		t.Error("thinking_tokens still selectable after the down step")
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM llm_usage`).Scan(&rows); err != nil || rows != 2 {
		t.Errorf("llm_usage rows after the down step = %d (err %v), want 2", rows, err)
	}
}
