package pg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type PgClient interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	WithTx(ctx context.Context, fn func(pgx.Tx) error) error
}

var errNotStarted = errors.New("pg: client not started")

type errRow struct {
	err error
}

func (r errRow) Scan(...any) error {
	return r.err
}

type Client struct {
	cfg  config.PgConfig
	log  *logger.Logger
	pool *pgxpool.Pool
}

func New(cfg config.PgConfig, l *logger.Logger) *Client {
	return &Client{cfg: cfg, log: l}
}

func (c *Client) Start(ctx context.Context) error {
	if c.pool != nil {
		return errors.New("pg: client already started")
	}

	pc, err := pgxpool.ParseConfig(c.cfg.DSN)
	if err != nil {
		c.log.Error("database config failed", "err", err)
		return fmt.Errorf("pg: parse databse config error: %w", err)
	}
	if c.cfg.MaxConns > 0 {
		pc.MaxConns = int32(c.cfg.MaxConns)
	}

	c.log.Info("connecting database",
		"host", pc.ConnConfig.Host,
		"port", pc.ConnConfig.Port,
		"database", pc.ConnConfig.Database,
		"user", pc.ConnConfig.User,
		"max_conns", pc.MaxConns,
	)
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		c.log.Error("database connection failed", "err", err)
		return fmt.Errorf("pg: database connection: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		c.log.Error("database ping failed", "err", err)
		return fmt.Errorf("pg: database ping: %w", err)
	}
	c.pool = pool
	c.log.Info("database connected",
		"host", pc.ConnConfig.Host,
		"port", pc.ConnConfig.Port,
		"database", pc.ConnConfig.Database,
		"user", pc.ConnConfig.User,
		"max_conns", pc.MaxConns,
	)
	return nil
}

func (c *Client) Stop(_ context.Context) error {
	if c.pool == nil {
		return nil
	}
	c.pool.Close()
	c.pool = nil
	c.log.Info("database closed")
	return nil
}

func (c *Client) Migrate(ctx context.Context, migrationsFS fs.FS) error {
	if err := c.ready(); err != nil {
		return err
	}

	migrateDSN := c.cfg.DSN
	migrateDSN = strings.Replace(migrateDSN, "postgres://", "pgx5://", 1)
	migrateDSN = strings.Replace(migrateDSN, "postgresql://", "pgx5://", 1)

	err := executeWithRetry(ctx, c.log, func(context.Context) error {
		srcDriver, err := iofs.New(migrationsFS, ".")
		if err != nil {
			return fmt.Errorf("create iofs source driver: %w", err)
		}

		m, err := migrate.NewWithSourceInstance("iofs", srcDriver, migrateDSN)
		if err != nil {
			_ = srcDriver.Close()
			return fmt.Errorf("initialize migrate: %w", err)
		}
		defer func() { _, _ = m.Close() }()

		c.log.Info("running embedded database migrations...")
		if err := m.Up(); err != nil {
			if errors.Is(err, migrate.ErrNoChange) {
				c.log.Info("database migrations: no changes")
				return nil
			}
			return err
		}

		c.log.Info("database migrations applied successfully")
		return nil
	})

	if err != nil {
		c.log.Error("failed to apply migrations after retries", "err", err)
		return fmt.Errorf("pg: migrate: %w", err)
	}
	return nil
}

func (c *Client) Begin(ctx context.Context) (pgx.Tx, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	return c.pool.Begin(ctx)

}

func (c *Client) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if err := c.ready(); err != nil {
		return pgconn.CommandTag{}, err
	}
	return c.pool.Exec(ctx, sql, args...)
}

func (c *Client) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	return c.pool.Query(ctx, sql, args...)
}

func (c *Client) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if err := c.ready(); err != nil {
		return errRow{errNotStarted}
	}
	return c.pool.QueryRow(ctx, sql, args...)
}

func (c *Client) ready() error {
	if c.pool == nil {
		return errNotStarted
	}
	return nil
}

func (c *Client) WithTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return executeWithRetry(
		ctx, c.log, func(context.Context) error {
			tx, err := c.pool.Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if err := fn(tx); err != nil {
				return err

			}
			return wrapCommitErr(tx, tx.Commit(ctx))
		})
}

var ErrCommitOutcomeUnknown = errors.New("pg: commit outcome unknown")

func IsCommitOutcomeUnknown(err error) bool {
	return errors.Is(err, ErrCommitOutcomeUnknown)
}

func wrapCommitErr(tx pgx.Tx, err error) error {
	if err == nil {
		return nil
	}
	if tx != nil && tx.Conn() != nil && tx.Conn().PgConn().TxStatus() == 'I' {
		return err
	}
	return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, err)
}
