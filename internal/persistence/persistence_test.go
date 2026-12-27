package persistence_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/application"
	"github.com/czen/specmoor/internal/persistence"
)

func TestHistoryPrunesBeforeReadinessAndOnCommit(t *testing.T) {
	root, path := configureHistoryService(t)
	writeHistoryLimit(t, root, 3)
	t.Run("initial retention", func(t *testing.T) {
		address := runHistoryService(t, root, nil)
		for i := 1; i <= 4; i++ {
			query := "sequence=" + strconv.Itoa(i)
			sendHistoryRequest(t, address, query)
			entries := waitLatest(t, path, query)
			if want := min(i, 3); len(entries) != want {
				t.Fatalf("after request %d: %d entries, want %d", i, len(entries), want)
			}
		}
		checkRows(t, historyDB(t, path), 3, 3)
	})

	if runtime.GOOS != "windows" {
		// A cleanly closed DB can be restored to writable mode without opening it for writing first.
		if err := os.Chmod(path, 0o400); err != nil {
			t.Fatal(err)
		}
	}
	writeHistoryLimit(t, root, 1)
	address := runHistoryService(t, root, nil)
	reader := historyDB(t, path)
	checkHistoryPermissions(t, path)
	checkRows(t, reader, 1, 1)
	var mode string
	var version int
	if err := reader.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal mode = %q, %v", mode, err)
	}
	if err := reader.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("schema version = %d, %v", version, err)
	}

	snapshot, err := reader.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Rollback()
	checkSnapshot := func(want string) {
		t.Helper()
		var query string
		if err := snapshot.QueryRow("SELECT query FROM requests").Scan(&query); err != nil || query != want {
			t.Fatalf("WAL reader snapshot query = %q, %v", query, err)
		}
	}
	checkSnapshot("sequence=4")
	sendHistoryRequest(t, address, "sequence=5")
	if entries := waitLatest(t, path, "sequence=5"); len(entries) != 1 {
		t.Fatalf("new WAL reader obtained %d entries, want 1", len(entries))
	}
	checkSnapshot("sequence=4")
	if err := snapshot.Commit(); err != nil {
		t.Fatal(err)
	}
	checkRows(t, reader, 1, 1)
}

func TestHistoryWriteContentionKeepsHTTPComplete(t *testing.T) {
	root, path := configureHistoryService(t)
	writeHistoryLimit(t, root, 1)
	failures := make(chan time.Time, 2)
	finishReport := make(chan struct{})
	address := runHistoryService(t, root, func(event application.Event) {
		if event.Type == "history-write-failed" {
			failures <- time.Now()
			<-finishReport
		}
	})
	t.Cleanup(func() { close(finishReport) })

	db := historyDB(t, path)
	lock, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.Exec("UPDATE requests SET duration_ms = duration_ms"); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	sendHistoryRequest(t, address, "first=private-query")
	sendHistoryRequest(t, address, "second=private-query")
	for range 2 {
		select {
		case at := <-failures:
			if elapsed := at.Sub(started); elapsed < 350*time.Millisecond || elapsed > 850*time.Millisecond {
				t.Errorf("failed write took %s across writer acquisition and SQLite contention", elapsed)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("writer contention did not report a failure")
		}
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkRows(t, db, 0, 0)
	sendHistoryRequest(t, address, "recovered=1")
	waitLatest(t, path, "recovered=1")
}

func TestListLogsSafelyReadsHistoryWithoutOriginalClassification(t *testing.T) {
	root, path := configureHistoryService(t)
	writeHistoryLimit(t, root, 1)
	store, err := persistence.OpenWriter(t.Context(), path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Record(t.Context(), persistence.Entry{
		Timestamp: time.Now(), Method: http.MethodGet, Path: "/probe", Query: "old-key=secret",
		RequestHeaders: http.Header{"Authorization": {"secret"}, "X-Old-Key": {"secret"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Emulate a v1 database created before credential classification was recorded.
	if _, err := historyDB(t, path).Exec("DROP TABLE request_credentials"); err != nil {
		t.Fatal(err)
	}
	entries, err := application.ListLogs(t.Context(), application.ListLogsOptions{StartDir: root})
	if err != nil || len(entries) != 1 {
		t.Fatalf("read v1 history = %+v, %v", entries, err)
	}
	entry := entries[0]
	if entry.RequestHeaders.Get("Authorization") != "[REDACTED]" || entry.RequestHeaders.Get("X-Old-Key") != "" || entry.Query != "" {
		t.Fatal("v1 history exposed unclassified fields")
	}
}

func TestHistoryDrainsAfterHTTPShutdownDeadline(t *testing.T) {
	root, path := configureHistoryService(t)
	writeHistoryLimit(t, root, 1)
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	active := make(chan struct{})
	unblock := make(chan struct{})
	finish := sync.OnceFunc(func() { close(unblock) })
	done := make(chan struct{})
	var startErr error
	go func() {
		defer close(done)
		startErr = application.Start(ctx, application.StartOptions{StartDir: root}, func(event application.Event) {
			switch event.Type {
			case "listener-ready":
				ready <- event.Address
			case "contract-violation":
				close(active)
				<-unblock
			}
		})
	}()
	t.Cleanup(func() {
		finish()
		cancel()
		<-done
	})

	var address string
	select {
	case address = <-ready:
	case <-done:
		t.Fatalf("Start before listener-ready: %v", startErr)
	case <-time.After(3 * time.Second):
		t.Fatal("listener was not ready")
	}

	client := &http.Client{Timeout: 14 * time.Second}
	exchanged := make(chan error, 1)
	go func() {
		resp, err := client.Get("http://" + address + "/probe?after=deadline")
		if resp != nil {
			_ = resp.Body.Close()
		}
		exchanged <- err
	}()
	select {
	case <-active:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach the Service")
	}

	cancel()
	select {
	case err := <-exchanged:
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("HTTP connection should close at the server deadline: %v", err)
		}
	case <-time.After(13 * time.Second):
		t.Fatal("HTTP shutdown exceeded its deadline")
	}
	select {
	case <-done:
		t.Fatal("Start returned before the active handler could persist its history")
	case <-time.After(100 * time.Millisecond):
	}

	finish()
	select {
	case <-done:
		if !errors.Is(startErr, context.DeadlineExceeded) {
			t.Fatalf("Service shutdown error = %v, want deadline exceeded", startErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Service did not finish after draining the active handler")
	}
	entries, err := persistence.List(t.Context(), path, persistence.ListOptions{})
	if err != nil || len(entries) != 1 || entries[0].Query != "after=deadline" {
		t.Fatalf("history after shutdown = %+v, %v", entries, err)
	}
}

func TestHistoryPruneFailureRollsBackRequestAndViolations(t *testing.T) {
	root, path := configureHistoryService(t)
	writeHistoryLimit(t, root, 1)
	failures := make(chan application.Event, 1)
	address := runHistoryService(t, root, func(event application.Event) {
		if event.Type == "history-write-failed" {
			failures <- event
		}
	})
	sendHistoryRequest(t, address, "seed=1")
	seed := waitLatest(t, path, "seed=1")[0]
	db := historyDB(t, path)
	if _, err := db.Exec(rejectPrune); err != nil {
		t.Fatal(err)
	}

	sendHistoryRequest(t, address, "private-query")
	select {
	case event := <-failures:
		encoded, err := json.Marshal(event)
		if err != nil || strings.Contains(string(encoded), "private-") {
			t.Fatal("storage diagnostic exposed private data")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prune failure did not report a diagnostic")
	}
	checkRows(t, db, 1, 1)
	if entries := waitLatest(t, path, "seed=1"); entries[0].ID != seed.ID {
		t.Fatal("rollback replaced the committed entry")
	}

	if _, err := db.Exec("DROP TRIGGER reject_prune"); err != nil {
		t.Fatal(err)
	}
	sendHistoryRequest(t, address, "recovered=1")
	waitLatest(t, path, "recovered=1")
	checkRows(t, db, 1, 1)
}

const rejectPrune = `CREATE TRIGGER reject_prune BEFORE DELETE ON requests
BEGIN
	SELECT RAISE(ABORT, 'private-storage-failure');
END`

func TestStartupHistoryFailureKeepsStorageDetailsPrivate(t *testing.T) {
	root, path := configureHistoryService(t)
	writeHistoryLimit(t, root, 2)
	t.Run("existing history", func(t *testing.T) {
		address := runHistoryService(t, root, nil)
		for _, query := range []string{"seed=1", "seed=2"} {
			sendHistoryRequest(t, address, query)
			waitLatest(t, path, query)
		}
		if _, err := historyDB(t, path).Exec(rejectPrune); err != nil {
			t.Fatal(err)
		}
	})
	writeHistoryLimit(t, root, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := application.Start(ctx, application.StartOptions{StartDir: root}, func(event application.Event) {
		if event.Type == "listener-ready" {
			t.Error("history startup pruning failed, but the listener became ready")
		}
	})
	if err == nil || strings.Contains(err.Error(), "private-storage-failure") {
		t.Error("startup exposed private storage details or did not report the error")
	}
	checkRows(t, historyDB(t, path), 2, 2)
}

func TestHistoryWriterRejectsSymlinkedLocations(t *testing.T) {
	for _, suffix := range []string{"directory", "", "-wal", "-shm", "-journal"} {
		name := suffix
		if suffix == "" {
			name = "database"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			directory := filepath.Join(root, ".local")
			path := filepath.Join(directory, "history.db")
			target := filepath.Join(root, "contract.yaml")
			link := path + suffix
			if suffix == "directory" {
				link, target = directory, root
			} else {
				if err := os.Mkdir(directory, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("read-only Contract"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlink setup unavailable: %v", err)
			}

			store, err := persistence.OpenWriter(t.Context(), path, 1)
			if store != nil {
				_ = store.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "symlink") {
				t.Errorf("history open error = %v, want a symlink rejection", err)
			}
			after, err := os.Stat(target)
			if err != nil || before.Mode() != after.Mode() {
				t.Fatalf("history initialization affected the link target: %v", err)
			}
			if suffix != "directory" {
				data, err := os.ReadFile(target)
				if err != nil || string(data) != "read-only Contract" {
					t.Fatal("history initialization changed the Contract")
				}
			}
		})
	}
}

func TestServiceRejectsHistoryFilesThatAliasContractSources(t *testing.T) {
	for _, suffix := range []string{"direct", "", "-wal", "-shm", "-journal"} {
		t.Run(suffix+" database", func(t *testing.T) {
			root, path := configureHistoryService(t)
			writeHistoryLimit(t, root, 1)
			if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, "contract.yaml")
			if suffix == "direct" {
				if err := os.Rename(target, path); err != nil {
					t.Fatal(err)
				}
				settings := "version: 1\ncontract: .local/history.db\nserver: {port: 0}\n"
				if err := os.WriteFile(filepath.Join(root, ".specmoor", "service.yaml"), []byte(settings), 0o600); err != nil {
					t.Fatal(err)
				}
				target = path
			} else if err := os.Link(target, path+suffix); err != nil {
				t.Skipf("hard link setup unavailable: %v", err)
			}
			if err := os.Chmod(target, 0o644); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			err = application.Start(ctx, application.StartOptions{StartDir: root}, func(event application.Event) {
				if event.Type == "listener-ready" {
					cancel()
					t.Error("Service became ready with a history file aliasing its Contract")
				}
			})
			if err == nil || !strings.Contains(err.Error(), "aliases a Contract source") {
				t.Errorf("Start error = %v, want a history file alias rejection", err)
			}
			after, err := os.Stat(target)
			if err != nil || after.Mode() != before.Mode() {
				t.Fatalf("opening history affected Contract permissions: %v", err)
			}
			if read, err := os.ReadFile(target); err != nil || string(read) != string(data) {
				t.Fatal("opening history changed the Contract")
			}
		})
	}
}

func checkHistoryPermissions(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	for name, mode := range map[string]os.FileMode{
		filepath.Dir(path): 0o700,
		path:               0o600,
		path + "-wal":      0o600,
		path + "-shm":      0o600,
	} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s permissions = %o, want %o", filepath.Base(name), info.Mode().Perm(), mode)
		}
	}
}

func configureHistoryService(t *testing.T) (string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "history #% with spaces")
	configDir := filepath.Join(root, ".specmoor")
	rulesDir := filepath.Join(configDir, "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	contract := `openapi: 3.1.0
info: {title: History, version: '1'}
paths:
  /probe:
    get:
      operationId: probe
      responses:
        '200':
          description: String response
          content:
            application/json:
              schema: {type: string}
`
	rules := `version: 1
rules:
  - id: advisory
    enabled: true
    operationId: probe
    validationMode: warning
    response: {status: 200, headers: {Content-Type: application/json}, body: false}
`
	for path, content := range map[string]string{
		filepath.Join(root, "contract.yaml"):     contract,
		filepath.Join(rulesDir, "advisory.yaml"): rules,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, filepath.Join(configDir, ".local", "history.db")
}

func writeHistoryLimit(t *testing.T, root string, limit int) {
	t.Helper()
	path := filepath.Join(root, ".specmoor", "service.yaml")
	settings := fmt.Sprintf("version: 1\ncontract: ../contract.yaml\nserver: {port: 0}\nhistory: {maxEntries: %d}\n", limit)
	if err := os.WriteFile(path, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runHistoryService(t *testing.T, root string, report func(application.Event)) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- application.Start(ctx, application.StartOptions{StartDir: root}, func(event application.Event) {
			if event.Type == "listener-ready" {
				ready <- event.Address
			}
			if report != nil {
				report(event)
			}
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Start during shutdown: %v", err)
		}
	})
	select {
	case address := <-ready:
		return address
	case err := <-done:
		done <- err
		t.Fatalf("Start before listener-ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("listener was not ready")
	}
	return ""
}

func sendHistoryRequest(t *testing.T, address, query string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+address+"/probe?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "private-credential")
	req.Close = true
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || string(body) != "false" {
		t.Fatalf("HTTP exchange = %d %q, %v", resp.StatusCode, body, err)
	}
}

func waitLatest(t *testing.T, path, query string) []persistence.Entry {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		entries, err := persistence.List(t.Context(), path, persistence.ListOptions{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) > 0 && entries[0].Query == query {
			return entries
		}
		if time.Now().After(deadline) {
			t.Fatalf("history did not record %q", query)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func historyDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func checkRows(t *testing.T, db *sql.DB, wantRequests, wantViolations int) {
	t.Helper()
	var requests, violations, orphans int
	err := db.QueryRow(`SELECT
		(SELECT count(*) FROM requests),
		(SELECT count(*) FROM violations),
		(SELECT count(*) FROM violations v LEFT JOIN requests r ON v.request_id = r.id WHERE r.id IS NULL)`).
		Scan(&requests, &violations, &orphans)
	if err != nil || requests != wantRequests || violations != wantViolations || orphans != 0 {
		t.Fatalf("row counts = %d requests, %d violations, %d orphans, %v", requests, violations, orphans, err)
	}
}
