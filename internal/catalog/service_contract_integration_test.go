//go:build integration

package catalog

import (
	"os"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/pg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testDSN() string {
	if dsn := os.Getenv("TEST_PG_DSN"); dsn != "" {
		return dsn
	}
	return "postgres://admin:admin123@127.0.0.1:5432/meetmemo?sslmode=disable"
}

func TestContractPgMeetingService(t *testing.T) {
	ctx := t.Context()
	client := pg.New(config.PgConfig{DSN: testDSN()}, logger.New())
	require.NoError(t, client.Start(ctx))
	t.Cleanup(func() { _ = client.Stop(ctx) })
	require.NoError(t, client.Migrate(ctx, os.DirFS("../../migrations")))

	runContract(t, func(t *testing.T) MeetingService {
		return NewPgMeetingService(newMemoryFileStore(), client, logger.New())
	})
}
