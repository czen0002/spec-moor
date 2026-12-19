package persistence

import (
	"context"
	"database/sql"
	"fmt"
)

const schema = `
CREATE TABLE requests (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    timestamp TEXT NOT NULL,
    method TEXT NOT NULL,
    path TEXT NOT NULL,
    query TEXT NOT NULL DEFAULT '',
    operation_anchor TEXT NOT NULL DEFAULT '',
    matched_rule_id TEXT NOT NULL DEFAULT '',
    response_source TEXT NOT NULL,
    status_code INTEGER NOT NULL,
    duration_ms INTEGER NOT NULL,
    inbound_validation_mode TEXT,
    outbound_validation_mode TEXT,
    validation_status TEXT NOT NULL,
    request_headers_json TEXT NOT NULL DEFAULT '{}',
    request_body TEXT,
    response_headers_json TEXT NOT NULL DEFAULT '{}',
    response_body TEXT
);
CREATE TABLE violations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id INTEGER NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
    direction TEXT NOT NULL,
    pointer TEXT NOT NULL DEFAULT '',
    parameter_name TEXT NOT NULL DEFAULT '',
    parameter_location TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    spec_file TEXT,
    spec_line INTEGER,
    spec_column INTEGER
);
CREATE INDEX idx_violations_request_id ON violations(request_id);
CREATE INDEX idx_requests_operation_anchor ON requests(operation_anchor);
CREATE INDEX idx_requests_validation_status ON requests(validation_status);
PRAGMA user_version = 1;
`

const credentialSchema = `
CREATE TABLE IF NOT EXISTS request_credentials (
    request_id INTEGER PRIMARY KEY REFERENCES requests(id) ON DELETE CASCADE,
    fields_json TEXT NOT NULL
);
`

func initialize(ctx context.Context, db *sql.DB, maxEntries int) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
	case 1:
	default:
		return fmt.Errorf("unsupported history schema version %d", version)
	}
	if _, err := tx.ExecContext(ctx, credentialSchema); err != nil {
		return err
	}
	if err := prune(ctx, tx, maxEntries); err != nil {
		return err
	}
	return tx.Commit()
}
