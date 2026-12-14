package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	_ "modernc.org/sqlite"
)

type BenchmarkStore struct {
	db *sql.DB
}

// OpenBenchmarkStore opens the SQLite benchmark history.
func OpenBenchmarkStore(ctx context.Context, path string) (*BenchmarkStore, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &BenchmarkStore{db: db}
	if err := store.initialize(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize benchmark history: %w", err)
	}
	return store, nil
}

func (s *BenchmarkStore) Close() error { return s.db.Close() }

func (s *BenchmarkStore) initialize(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 2:
		return nil
	case 1:
		// Clear reports from the original runner as part of the one-time history reset.
		if _, err := tx.ExecContext(ctx, "PRAGMA secure_delete = ON; DELETE FROM benchmark_runs"); err != nil {
			return err
		}
	case 0:
		if _, err := tx.ExecContext(ctx, `CREATE TABLE benchmark_runs (
			id TEXT PRIMARY KEY,
			created_at TEXT NOT NULL,
			report TEXT NOT NULL
		);
		CREATE INDEX benchmark_runs_recent ON benchmark_runs (created_at DESC, id DESC);`); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported benchmark storage version %d", version)
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 2"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *BenchmarkStore) save(ctx context.Context, id, timestamp string, report any) (int64, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return 0, err
	}
	result, err := s.db.ExecContext(ctx, "INSERT INTO benchmark_runs (id, created_at, report) VALUES (?, ?, ?)", id, timestamp, string(raw))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

func (s *BenchmarkStore) recent(ctx context.Context) ([]json.RawMessage, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT rowid, report FROM benchmark_runs ORDER BY created_at DESC, id DESC LIMIT 30")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reports := []json.RawMessage{}
	for rows.Next() {
		var report string
		var number int64
		if err := rows.Scan(&number, &report); err != nil {
			return nil, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(report), &fields); err != nil {
			return nil, err
		}
		fields["runNumber"] = json.RawMessage(fmt.Sprintf("%d", number))
		raw, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		reports = append(reports, raw)
	}
	return reports, rows.Err()
}
