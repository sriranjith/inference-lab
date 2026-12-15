package benchmark

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestStoreClearsOldReportsOnce(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "benchmarks.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
		CREATE TABLE benchmark_runs (id TEXT PRIMARY KEY, created_at TEXT NOT NULL, report TEXT NOT NULL);
		INSERT INTO benchmark_runs VALUES ('old', '2026-12-10', '{}');
		PRAGMA user_version = 1;
	`)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	items, err := store.Recent(ctx)
	if err != nil || len(items) != 0 {
		t.Fatalf("old reports were retained: %s, %v", items, err)
	}
	if _, err := store.Save(ctx, "new", "2026-12-13", map[string]string{"id": "new"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	items, err = reopened.Recent(ctx)
	if err != nil || len(items) != 1 || string(items[0]) != `{"id":"new","runNumber":1}` {
		t.Fatalf("new report was not retained: %s, %v", items, err)
	}
}

func TestStoreRejectsFutureSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "benchmarks.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := OpenStore(t.Context(), path); err == nil {
		t.Fatal("future schema accepted")
	}
}
