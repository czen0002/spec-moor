package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const writeBudget = 500 * time.Millisecond

var historySideFiles = [...]string{"-wal", "-shm", "-journal"}

type Store struct {
	db         *sql.DB
	maxEntries int
}

func OpenWriter(ctx context.Context, path string, maxEntries int, contractPaths ...string) (*Store, error) {
	if maxEntries < 1 {
		return nil, errors.New("history.maxEntries must be at least 1")
	}
	sources := make([]os.FileInfo, 0, len(contractPaths))
	for _, source := range contractPaths {
		info, err := os.Stat(source)
		if err != nil {
			return nil, fmt.Errorf("verify Contract source: %w", err)
		}
		sources = append(sources, info)
	}
	if err := prepareFiles(path, sources); err != nil {
		return nil, err
	}
	db, err := open(path, url.Values{
		"mode":          {"rw"},
		"_busy_timeout": {strconv.FormatInt(writeBudget.Milliseconds(), 10)},
		"_pragma":       {"foreign_keys(ON)", "synchronous(NORMAL)"},
		"_txlock":       {"immediate"},
	})
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	var mode string
	if err = db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		err = errors.New("could not enable SQLite WAL")
	} else if err = initialize(ctx, db, maxEntries); err != nil {
		err = errors.New("could not migrate or prune local history")
	}
	if err == nil {
		err = checkHistoryPaths(path, sources...)
	}
	if err != nil {
		_ = db.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return &Store{db: db, maxEntries: maxEntries}, nil
}

func prepareFiles(path string, sources []os.FileInfo) error {
	if err := checkHistoryPaths(path, sources...); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := setHistoryMode(dir, os.ModeDir|0o700, false); err != nil {
		return err
	}
	if err := setHistoryMode(path, 0o600, true, sources...); err != nil {
		return err
	}
	// SQLite inherits the DB mode for newly created side files. Secure any existing
	// ones before SQLite takes locks, since closing a descriptor can release POSIX locks.
	for _, suffix := range historySideFiles {
		if err := setHistoryMode(path+suffix, 0o600, false, sources...); err != nil {
			return err
		}
	}
	// The driver opens by path and manages side files itself. The Service assumes
	// its private history directory is controlled by the local user during SQLite access.
	return checkHistoryPaths(path, sources...)
}

func setHistoryMode(path string, mode os.FileMode, create bool, sources ...os.FileInfo) (err error) {
	directory := mode.IsDir()
	mode = mode.Perm()
	before, err := os.Lstat(path)
	flags := historyReadFlags
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !create {
			return nil
		}
		flags = os.O_CREATE | os.O_EXCL | os.O_RDWR
	case err != nil:
		return err
	default:
		if err := checkHistoryInfo(path, before, directory, sources); err != nil {
			return err
		}
		if runtime.GOOS == "windows" || before.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == mode {
			return nil
		}
	}
	file, err := os.OpenFile(path, flags, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	actual, err := file.Stat()
	if err != nil {
		return err
	}
	if err := checkHistoryInfo(path, actual, directory, sources); err != nil {
		return err
	}
	if before != nil && !os.SameFile(actual, before) {
		return fmt.Errorf("history path %q changed while opening", path)
	}
	return file.Chmod(mode)
}

func checkHistoryPaths(path string, sources ...os.FileInfo) error {
	if err := checkHistoryPath(filepath.Dir(path), true); err != nil {
		return err
	}
	if err := checkHistoryPath(path, false, sources...); err != nil {
		return err
	}
	for _, suffix := range historySideFiles {
		if err := checkHistoryPath(path+suffix, false, sources...); err != nil {
			return err
		}
	}
	return nil
}

func checkHistoryPath(path string, directory bool, sources ...os.FileInfo) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return checkHistoryInfo(path, info, directory, sources)
}

func checkHistoryInfo(path string, info os.FileInfo, directory bool, sources []os.FileInfo) error {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("history path %q is a symlink", path)
	case directory && !info.IsDir():
		return fmt.Errorf("history path %q must be a directory", path)
	case !directory && !info.Mode().IsRegular():
		return fmt.Errorf("history path %q must be a regular file", path)
	}
	for _, source := range sources {
		if os.SameFile(info, source) {
			return fmt.Errorf("history path %q aliases a Contract source", path)
		}
	}
	return nil
}

func open(path string, settings url.Values) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	name := filepath.ToSlash(absolute)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	dsn := url.URL{Scheme: "file", Path: name, RawQuery: settings.Encode()}
	return sql.Open("sqlite", dsn.String())
}

func (s *Store) Close() error { return s.db.Close() }

// Record applies the same deadline to waiting for the writer and the entire transaction.
func (s *Store) Record(ctx context.Context, entry Entry) error {
	ctx, cancel := context.WithTimeout(ctx, writeBudget)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
INSERT INTO requests (timestamp, method, path, query, operation_anchor, matched_rule_id, response_source,
    status_code, duration_ms, inbound_validation_mode, outbound_validation_mode, validation_status,
    request_headers_json, request_body, response_headers_json, response_body)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.Timestamp.UTC().Format(time.RFC3339Nano), entry.Method, entry.Path, entry.Query, entry.OperationAnchor,
		entry.MatchedRuleID, entry.ResponseSource, entry.StatusCode, entry.DurationMS, entry.InboundMode, entry.OutboundMode,
		entry.ValidationStatus, encodeHeaders(entry.RequestHeaders), entry.RequestBody, encodeHeaders(entry.ResponseHeaders), entry.ResponseBody)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if entry.credentials != nil {
		fields, err := json.Marshal(entry.credentials)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO request_credentials (request_id, fields_json) VALUES (?, ?)", id, string(fields)); err != nil {
			return err
		}
	}
	for _, v := range entry.Violations {
		// The v1 column reserves its empty default for absent pointers. "#" is the root URI fragment.
		var pointer string
		if v.Pointer != nil {
			pointer = *v.Pointer
			if pointer == "" {
				pointer = "#"
			}
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO violations (request_id, direction, pointer, parameter_name, parameter_location, reason, spec_file, spec_line, spec_column)
VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, 0), NULLIF(?, 0))`,
			id, v.Direction, pointer, v.ParameterName, v.ParameterLocation, v.Reason, v.SpecFile, v.SpecLine, v.SpecColumn); err != nil {
			return err
		}
	}
	if err := prune(ctx, tx, s.maxEntries); err != nil {
		return err
	}
	return tx.Commit()
}

func encodeHeaders(headers http.Header) string {
	if headers == nil {
		return "{}"
	}
	encoded, _ := json.Marshal(headers)
	return string(encoded)
}
