package pg

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

// --- Общие моки для пакета pg ---

type mockRow struct {
	values []any
	err    error
}

func (r *mockRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i := range dest {
		if i >= len(r.values) {
			break
		}
		if r.values[i] == nil {
			continue
		}
		dv := reflect.ValueOf(dest[i])
		if dv.Kind() != reflect.Ptr {
			return errors.New("dest must be pointer")
		}
		sv := reflect.ValueOf(r.values[i])
		dv.Elem().Set(sv)
	}
	return nil
}

type mockRows struct {
	pgx.Rows
	data [][]any
	idx  int
	err  error
}

func (r *mockRows) Close() {}
func (r *mockRows) Err() error {
	return r.err
}
func (r *mockRows) Next() bool {
	if r.idx < len(r.data) {
		r.idx++
		return true
	}
	return false
}
func (r *mockRows) Scan(dest ...any) error {
	row := &mockRow{values: r.data[r.idx-1]}
	return row.Scan(dest...)
}

type mockPgClient struct {
	queryRowFn func(sql string, args ...any) pgx.Row
	queryFn    func(sql string, args ...any) (pgx.Rows, error)
	execFn     func(sql string, args ...any) (pgconn.CommandTag, error)
	txErr      error
	commitErr  error
	committed  bool
	rolledBack bool
}

func (m *mockPgClient) Begin(_ context.Context) (pgx.Tx, error) {
	if m.txErr != nil {
		return nil, m.txErr
	}
	return &mockTx{client: m}, nil
}

func (m *mockPgClient) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if m.execFn != nil {
		return m.execFn(sql, args...)
	}
	return pgconn.NewCommandTag("OK 1"), nil
}

func (m *mockPgClient) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if m.queryFn != nil {
		return m.queryFn(sql, args...)
	}
	return &mockRows{}, nil
}

func (m *mockPgClient) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if m.queryRowFn != nil {
		return m.queryRowFn(sql, args...)
	}
	return &mockRow{err: pgx.ErrNoRows}
}

func (m *mockPgClient) WithTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if m.txErr != nil {
		return m.txErr
	}
	tx := &mockTx{client: m}
	if err := fn(tx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	return wrapCommitErr(tx, tx.Commit(ctx))
}

type mockTx struct {
	pgx.Tx
	client *mockPgClient
}

func (t *mockTx) Conn() *pgx.Conn {
	return nil
}

func (t *mockTx) Commit(_ context.Context) error {
	t.client.committed = true
	if t.client.commitErr != nil {
		return errors.New("commmit failed: connection lost")
	}
	return nil
}

func (t *mockTx) Rollback(_ context.Context) error {
	t.client.rolledBack = true
	return nil
}

func (t *mockTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.client.Exec(ctx, sql, args...)
}

func (t *mockTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.client.Query(ctx, sql, args...)
}

func (t *mockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return t.client.QueryRow(ctx, sql, args...)
}

// --- Тесты Client (незапущенное состояние) ---

func TestClient_NotStarted(t *testing.T) {
	ctx := context.Background()
	c := New(config.PgConfig{}, logger.New())

	_, err := c.Begin(ctx)
	assert.ErrorIs(t, err, errNotStarted)

	_, err = c.Exec(ctx, "SELECT 1")
	assert.ErrorIs(t, err, errNotStarted)

	_, err = c.Query(ctx, "SELECT 1")
	assert.ErrorIs(t, err, errNotStarted)

	var dest int
	err = c.QueryRow(ctx, "SELECT 1").Scan(&dest)
	assert.ErrorIs(t, err, errNotStarted)

	err = c.Migrate(ctx, nil)
	assert.ErrorIs(t, err, errNotStarted)

	// Stop на незапущенном клиенте безопасен
	assert.NoError(t, c.Stop(ctx))
}

// --- Тесты классификатора ошибок PostgreSQL ---

func TestPostgresErrorClassifier_Classify(t *testing.T) {
	classifier := NewPostgresErrorClassifier()

	tests := []struct {
		name string
		err  error
		want PGErrorClassification
	}{
		{
			name: "nil error",
			err:  nil,
			want: NonRetriable,
		},
		{
			name: "generic go error",
			err:  errors.New("some random error"),
			want: NonRetriable,
		},
		{
			name: "connection failure is retriable",
			err:  &pgconn.PgError{Code: pgerrcode.ConnectionFailure},
			want: Retriable,
		},
		{
			name: "serialization failure is retriable",
			err:  &pgconn.PgError{Code: pgerrcode.SerializationFailure},
			want: Retriable,
		},
		{
			name: "deadlock detected is retriable",
			err:  &pgconn.PgError{Code: pgerrcode.DeadlockDetected},
			want: Retriable,
		},
		{
			name: "cannot connect now is retriable",
			err:  &pgconn.PgError{Code: pgerrcode.CannotConnectNow},
			want: Retriable,
		},
		{
			name: "unique violation is non-retriable",
			err:  &pgconn.PgError{Code: pgerrcode.UniqueViolation},
			want: NonRetriable,
		},
		{
			name: "syntax error is non-retriable",
			err:  &pgconn.PgError{Code: pgerrcode.SyntaxError},
			want: NonRetriable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, classifier.Classify(tt.err))
		})
	}
}

// --- Тесты executeWithRetry ---

func TestExecuteWithRetry(t *testing.T) {
	log := logger.New()

	t.Run("does not retry non-retriable error", func(t *testing.T) {
		ctx := context.Background()
		var attempts atomic.Int32
		nonRetriableErr := &pgconn.PgError{Code: pgerrcode.UniqueViolation}

		err := executeWithRetry(ctx, log, func(context.Context) error {
			attempts.Add(1)
			return nonRetriableErr
		})

		assert.ErrorIs(t, err, nonRetriableErr)
		assert.Equal(t, int32(1), attempts.Load())
	})

	t.Run("retries retriable error and succeeds on second attempt", func(t *testing.T) {
		ctx := context.Background()
		var attempts atomic.Int32
		retriableErr := &pgconn.PgError{Code: pgerrcode.DeadlockDetected}

		err := executeWithRetry(ctx, log, func(context.Context) error {
			if attempts.Add(1) == 1 {
				return retriableErr
			}
			return nil
		})

		assert.NoError(t, err)
		assert.Equal(t, int32(2), attempts.Load())
	})

	t.Run("aborts retry when context is cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var attempts atomic.Int32
		retriableErr := &pgconn.PgError{Code: pgerrcode.ConnectionFailure}

		err := executeWithRetry(ctx, log, func(context.Context) error {
			attempts.Add(1)
			cancel() // отменяем контекст сразу после первой неудачной попытки
			return retriableErr
		})

		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, int32(1), attempts.Load())
	})
}
