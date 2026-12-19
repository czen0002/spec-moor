package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"time"
)

var ErrInvalidLimit = errors.New("history limit must be positive")

type ListOptions struct {
	Operation      string
	OperationAlias string
	Limit          int
	ViolationsOnly bool
}

// List uses a separate read-only connection and returns entries newest first.
func List(ctx context.Context, path string, options ListOptions) ([]Entry, error) {
	if options.Limit < 0 {
		return nil, ErrInvalidLimit
	}
	if options.Limit == 0 {
		options.Limit = 50
	}
	entries := []Entry{}
	if err := checkHistoryPaths(path); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return entries, nil
	} else if err != nil {
		return nil, err
	}
	db, err := open(path, url.Values{"mode": {"ro"}, "_busy_timeout": {strconv.FormatInt(writeBudget.Milliseconds(), 10)}})
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var hasCredentials bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'request_credentials')").Scan(&hasCredentials); err != nil {
		return nil, err
	}
	credentials := "NULL"
	if hasCredentials {
		credentials = "(SELECT fields_json FROM request_credentials WHERE request_id = requests.id)"
	}
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`
SELECT id, timestamp, method, path, query, operation_anchor, matched_rule_id, response_source, status_code, duration_ms,
    inbound_validation_mode, outbound_validation_mode, validation_status, request_headers_json, request_body,
    response_headers_json, response_body, %s,
    (SELECT json_group_array(json_object('direction', direction,
        'pointer', CASE pointer WHEN '' THEN NULL WHEN '#' THEN '' ELSE pointer END,
        'parameterName', parameter_name, 'parameterLocation', parameter_location, 'reason', reason,
        'specFile', spec_file, 'specLine', spec_line, 'specColumn', spec_column) ORDER BY v.id)
     FROM violations v WHERE v.request_id = requests.id)
FROM requests
WHERE (? = '' OR operation_anchor IN (?, NULLIF(?, '')))
    AND (NOT ? OR EXISTS (SELECT 1 FROM violations v WHERE v.request_id = requests.id))
ORDER BY id DESC LIMIT ?`, credentials),
		options.Operation, options.Operation, options.OperationAlias, options.ViolationsOnly, options.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var entry Entry
		var timestamp, requestHeaders, responseHeaders, violations string
		var fields *string
		if err := rows.Scan(&entry.ID, &timestamp, &entry.Method, &entry.Path, &entry.Query, &entry.OperationAnchor,
			&entry.MatchedRuleID, &entry.ResponseSource, &entry.StatusCode, &entry.DurationMS, &entry.InboundMode, &entry.OutboundMode,
			&entry.ValidationStatus, &requestHeaders, &entry.RequestBody, &responseHeaders, &entry.ResponseBody, &fields, &violations); err != nil {
			return nil, err
		}
		entry.Timestamp, err = time.Parse(time.RFC3339Nano, timestamp)
		if err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(requestHeaders), &entry.RequestHeaders),
			json.Unmarshal([]byte(responseHeaders), &entry.ResponseHeaders), json.Unmarshal([]byte(violations), &entry.Violations)); err != nil {
			return nil, err
		}
		if fields != nil {
			if err := json.Unmarshal([]byte(*fields), &entry.credentials); err != nil {
				return nil, err
			}
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
