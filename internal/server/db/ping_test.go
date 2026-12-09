package db

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/pkg/pgtest"
)

func TestPing(t *testing.T) {
	require.NoError(t, Ping(t.Context(), "postgres", pgtest.DSN()))

	require.ErrorContains(t, Ping(t.Context(), "oracle", pgtest.DSN()), "invalid dialect")
	require.Error(t, Ping(t.Context(), "postgres", "postgres://localhost:5432/iqlater_ping_missing_db?sslmode=disable&connect_timeout=5"))
}
