package spike

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestWAL(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "history.db")
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(2000)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode=%q err=%v", mode, err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE history (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	reader, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	checkCount := func(row *sql.Row, want int) {
		t.Helper()
		var count int
		if err := row.Scan(&count); err != nil || count != want {
			t.Fatalf("count=%d want=%d err=%v", count, want, err)
		}
	}
	checkCount(reader.QueryRowContext(ctx, "SELECT count(*) FROM history"), 0)

	written := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(ctx, "INSERT INTO history DEFAULT VALUES")
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("writer did not finish during the reader snapshot")
	}
	checkCount(reader.QueryRowContext(ctx, "SELECT count(*) FROM history"), 0)
	if err := reader.Commit(); err != nil {
		t.Fatal(err)
	}
	checkCount(db.QueryRowContext(ctx, "SELECT count(*) FROM history"), 1)
	t.Logf("journal_mode=%s reader snapshot=0 after writer commit=0 fresh reader=1", mode)
}

func TestWatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "contract.yaml")
	fixture, err := os.ReadFile(contractPath("3.1.0", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, fixture)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()
	if err := watcher.Add(dir); err != nil {
		t.Fatal(err)
	}

	waitEvent := func(name string, ops fsnotify.Op) {
		t.Helper()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case event := <-watcher.Events:
				t.Logf("%s %s", event.Op, filepath.Base(event.Name))
				if event.Name == name && event.Op&ops != 0 {
					return
				}
			case err := <-watcher.Errors:
				t.Fatal(err)
			case <-timer.C:
				t.Fatalf("no %s event for %s", ops, name)
			}
		}
	}
	edit := append(fixture, []byte("# edited\n")...)
	write(path, edit)
	waitEvent(path, fsnotify.Write)
	temp := filepath.Join(dir, "replacement.tmp")
	write(temp, fixture)
	if err := os.Rename(temp, path); err != nil {
		t.Fatal(err)
	}
	waitEvent(path, fsnotify.Create|fsnotify.Rename|fsnotify.Write)
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(fixture) {
		t.Fatalf("atomic replacement did not leave original fixture bytes: %v", err)
	}
	write(path, edit)
	waitEvent(path, fsnotify.Write)
}
