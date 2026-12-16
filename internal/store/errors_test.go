package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/google/uuid"
)

func TestFakeRecordLifecycle(t *testing.T) {
	ctx := t.Context()
	f := NewFake()
	a, err := f.GetOrCreateUser(ctx, "example", "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.GetOrCreateUser(ctx, "example", "alice", "alice@example.org")
	if err != nil || a.ID != b.ID || a.Email != "" {
		t.Fatal(a, b, err)
	}
	if u, err := f.GetUserByID(ctx, a.ID); err != nil || u.Email != b.Email {
		t.Fatal(u, err)
	}
	if _, err := f.GetUserByID(ctx, uuid.Nil); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := f.GetMachine(ctx, uuid.Nil); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	m, err := f.CreateMachine(ctx, a.TenantID, "a", "host", "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateMachine(ctx, a.TenantID, "b", "host", "b"); err != nil {
		t.Fatal(err)
	}
	if err := f.RenameMachine(ctx, m.ID, "b"); !errors.Is(err, ErrDuplicateName) {
		t.Fatal(err)
	}
	for _, err := range []error{f.TouchMachine(ctx, uuid.Nil), f.DeleteMachine(ctx, uuid.Nil), f.RenameMachine(ctx, uuid.Nil, "new"), f.RevokeAPIKey(ctx, "unknown", a.ID)} {
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("want not found, got %v", err)
		}
	}
}

func TestDatabaseIsolationAndErrors(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	if active, limit := s.PoolUsage(); limit <= 0 || active < 0 || active > limit {
		t.Fatal(active, limit)
	}
	u, err := s.GetOrCreateUser(ctx, "example", "alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := s.GetUserByID(ctx, u.ID); err != nil || saved.Subject != u.Subject {
		t.Fatal(saved, err)
	}
	if _, err := s.GetUserByID(ctx, uuid.Nil); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	m, err := s.CreateMachine(ctx, u.TenantID, "a", "host", "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMachine(ctx, u.TenantID, "b", "host", "b"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameMachine(ctx, m.ID, "b"); !errors.Is(err, ErrDuplicateName) {
		t.Fatal(err)
	}
	for _, err := range []error{s.RenameMachine(ctx, uuid.Nil, "new"), s.DeleteMachine(ctx, uuid.Nil)} {
		if !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, a := s.GetOrCreateUser(cancelled, "test", "user", "")
	_, b := s.GetUserByID(cancelled, u.ID)
	_, c := s.CreateMachine(cancelled, u.TenantID, "third", "host", "c")
	_, d := s.GetMachine(cancelled, m.ID)
	_, e := s.ListMachines(cancelled, u.TenantID)
	_, f := s.IsAPIKeyRevoked(cancelled, "test")
	for i, err := range []error{a, b, c, d, e, f, s.RenameMachine(cancelled, m.ID, "mutate"), s.DeleteMachine(cancelled, m.ID), s.RevokeAPIKey(cancelled, "test", u.ID)} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("operation %d returned %v", i, err)
		}
	}
	if got, err := s.GetMachine(ctx, m.ID); err != nil || got.Name != "a" {
		t.Fatal(got, err)
	}
}

func TestUserCreationRollback(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	user, err := s.GetOrCreateUser(ctx, "local", "a", "")
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the interleaving where another session inserts the user just
	// after our initial lookup but before our transaction begins.
	saved, err := s.createUser(ctx, "local", "a", "")
	if err != nil || user.ID != saved.ID {
		t.Fatal(saved, err)
	}
	// PostgreSQL text cannot contain NUL.
	if _, err := s.GetOrCreateUser(ctx, "local", "a", "bad\x00"); err == nil {
		t.Fatal("invalid email update")
	}
	if _, err := s.GetOrCreateUser(ctx, "local", "b", "bad\x00"); err == nil {
		t.Fatal("invalid tenant name")
	}
	if _, err := s.createUser(ctx, "local", "bad\x00", "valid"); err == nil {
		t.Fatal("invalid user")
	}
	var tenants int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM tenants").Scan(&tenants); err != nil || tenants != 1 {
		t.Fatal(tenants, err)
	}
	rows, err := s.pool.Query(ctx, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if _, err := collectMachines(rows); err == nil {
		t.Fatal("accepted wrong column count")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.createUser(cancelled, "local", "c", ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := connectPool(cancelled, "postgres://localhost/example"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := connectPool(ctx, "postgres://%"); err == nil {
		t.Fatal("invalid database accepted")
	}
}

type failedMigration struct{ reason error }

func (m failedMigration) Up() error { return m.reason }

func TestMigrationErrors(t *testing.T) {
	if err := migrateFS(fstest.MapFS{}, "pgx", ""); err == nil || !strings.Contains(err.Error(), "loading embedded migrations") {
		t.Fatal(err)
	}
	if err := migrateFS(migrationsFS, "no-such-driver", ""); err == nil || !strings.Contains(err.Error(), "opening database") {
		t.Fatal(err)
	}
	cause := errors.New("migration failed")
	if err := applyMigrations(nil, cause); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	if err := applyMigrations(failedMigration{cause}, nil); !errors.Is(err, cause) {
		t.Fatal(err)
	}
}

func TestDeferredConstraintRollback(t *testing.T) {
	testStore(t)
	// Keep all operations on one dedicated connection. The temporary table
	// shadows users just for this connection, and rejects the new subject only
	// at COMMIT. The associated tenant must be rolled back as well.
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	ctx := t.Context()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TEMP TABLE allowed_subjects (subject TEXT PRIMARY KEY);
 CREATE TEMP TABLE users (
 LIKE users INCLUDING ALL,
 FOREIGN KEY (subject) REFERENCES allowed_subjects(subject) DEFERRABLE INITIALLY DEFERRED
 )`)
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{pool: pool}
	if _, err := s.GetOrCreateUser(ctx, "example", "alice", ""); err == nil || !strings.Contains(err.Error(), "committing:") {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM tenants").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
