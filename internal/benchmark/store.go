package benchmark

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// historyLimit is the number of runs returned by Recent.
const historyLimit = 30

// schemaVersion is stored in PRAGMA user_version.
const schemaVersion = 2

// Store persists benchmark reports in SQLite.
type Store struct {
	db *sql.DB
}

// OpenStore opens (and migrates) the benchmark history at path.
func OpenStore(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// SQLite serializes writers; one connection avoids SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize benchmark history: %w", err)
	}
	return s, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks the database is usable.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		// Rollback is a no-op after Commit and preserves any migration error.
		_ = tx.Rollback()
	}()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case schemaVersion:
		return nil
	case 1:
		// Reports from the original runner are incompatible; clear them once.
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
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(schemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// Save stores report and returns its sequential run number.
func (s *Store) Save(ctx context.Context, id, timestamp string, report any) (int64, error) {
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

// Recent returns the newest reports, each with its runNumber.
func (s *Store) Recent(ctx context.Context) ([]json.RawMessage, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT rowid, report FROM benchmark_runs ORDER BY created_at DESC, id DESC LIMIT ?", historyLimit)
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
		fields["runNumber"] = json.RawMessage(strconv.FormatInt(number, 10))
		raw, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		reports = append(reports, raw)
	}
	return reports, rows.Err()
}
