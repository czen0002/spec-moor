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
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const writeBudget = 500 * time.Millisecond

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
	if err == nil {
		for _, suffix := range []string{"-wal", "-shm"} {
			err = os.Chmod(path+suffix, 0o600)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			if err != nil {
				break
			}
		}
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
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	// WAL and SHM files inherit the database's permissions when SQLite creates them.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(file.Chmod(0o600), file.Close())
}

func checkHistoryPaths(path string, sources ...os.FileInfo) error {
	if err := checkHistoryPath(filepath.Dir(path), true); err != nil {
		return err
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := checkHistoryPath(path+suffix, false, sources...); err != nil {
			return err
		}
	}
	return nil
}

func checkHistoryPath(path string, directory bool, sources ...os.FileInfo) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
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
