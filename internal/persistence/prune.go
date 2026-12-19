package persistence

import (
	"context"
	"database/sql"
)

func prune(ctx context.Context, tx *sql.Tx, limit int) error {
	_, err := tx.ExecContext(ctx, `
DELETE FROM requests
WHERE id <= (SELECT id FROM requests ORDER BY id DESC LIMIT 1 OFFSET ?)`, limit)
	return err
}
