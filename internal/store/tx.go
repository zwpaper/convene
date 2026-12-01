package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

// WithWriteTxConn runs fn inside an immediate write transaction (BEGIN IMMEDIATE),
// providing both the underlying *sql.Conn and sqlcgen.Queries.
func (s *Store) WithWriteTxConn(ctx context.Context, fn func(conn *sql.Conn, q *sqlcgen.Queries) error) error {
	conn, err := s.WriteDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: acquire write conn: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("store: begin immediate: %w", err)
	}

	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	q := sqlcgen.New(conn)
	if err := fn(conn, q); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	committed = true
	return nil
}
