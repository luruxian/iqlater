package gc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/pkg/pgtest"
)

func TestWorker_runVacuum_Disabled(t *testing.T) {
	t.Parallel()

	w := &Worker{Config: Config{VacuumEnabled: false}}
	require.NoError(t, w.runVacuum(context.Background()))
}

// TestWorker_runVacuum_Postgres exercises the real pgx code path that previously
// failed with "mismatched param and argument count".
func TestWorker_runVacuum_Postgres(t *testing.T) {
	for _, full := range []bool{false, true} {
		name := "vacuum"
		if full {
			name = "vacuum_full"
		}
		t.Run(name, func(t *testing.T) {
			client := pgtest.NewClient(t)

			w := &Worker{Ent: client, Config: Config{VacuumEnabled: true, VacuumFull: full}}
			require.NoError(t, w.runVacuum(context.Background()))
		})
	}
}
