package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"strings"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const sqlitePragmas = "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=journal_size_limit(67108864)"

// Store manages separate SQLite write and read connection pools.
type Store struct {
	WriteDB *sql.DB
	ReadDB  *sql.DB
}

// NewUUIDv7 returns a new UUIDv7 string.
func NewUUIDv7() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// Open initializes the SQLite write and read pools with per-connection PRAGMAs.
// Never pass ":memory:?cache=shared"; use a file path (e.g. t.TempDir() + "/test.db").
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("store: dbPath must not be empty")
	}
	if strings.Contains(dbPath, ":memory:") {
		return nil, errors.New("store: in-memory SQLite DSNs are not supported; use a file path")
	}

	dsn := buildSQLiteDSN(dbPath)

	writeDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open write db: %w", err)
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)

	if err := writeDB.PingContext(ctx); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: ping write db: %w", err)
	}

	readConns := max(4, runtime.NumCPU())
	readDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: open read db: %w", err)
	}
	readDB.SetMaxOpenConns(readConns)
	readDB.SetMaxIdleConns(readConns)

	if err := readDB.PingContext(ctx); err != nil {
		_ = readDB.Close()
		_ = writeDB.Close()
		return nil, fmt.Errorf("store: ping read db: %w", err)
	}

	return &Store{
		WriteDB: writeDB,
		ReadDB:  readDB,
	}, nil
}

func buildSQLiteDSN(dbPath string) string {
	base := dbPath
	if !strings.HasPrefix(base, "file:") {
		base = "file:" + base
	}
	if strings.Contains(base, "?") {
		return base + "&" + sqlitePragmas
	}
	return base + "?" + sqlitePragmas
}

// Close closes both the read and write database pools.
func (s *Store) Close() error {
	var errs []error
	if s.ReadDB != nil {
		errs = append(errs, s.ReadDB.Close())
	}
	if s.WriteDB != nil {
		errs = append(errs, s.WriteDB.Close())
	}
	return errors.Join(errs...)
}

// Migrate applies all embedded goose migrations against WriteDB.
func (s *Store) Migrate(ctx context.Context) error {
	subFS, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("store: migrations subfs: %w", err)
	}

	provider, err := goose.NewProvider(goose.DialectSQLite3, s.WriteDB, subFS)
	if err != nil {
		return fmt.Errorf("store: goose provider: %w", err)
	}

	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("store: goose up: %w", err)
	}
	return nil
}

// WithWriteTx runs fn inside an immediate write transaction (BEGIN IMMEDIATE)
// to prevent SQLITE_BUSY transaction upgrade deadlocks.
func (s *Store) WithWriteTx(ctx context.Context, fn func(q *sqlcgen.Queries) error) error {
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
	if err := fn(q); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	committed = true
	return nil
}

// ReadQueries returns a sqlc Queries handle backed by the concurrent ReadDB pool.
func (s *Store) ReadQueries() *sqlcgen.Queries {
	return sqlcgen.New(s.ReadDB)
}
