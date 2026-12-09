package datamigrate_test

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/channel"
	"github.com/looplj/axonhub/internal/ent/migrate/datamigrate"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
)

// settingsHasKey reports whether the top-level key exists in channels.settings,
// including keys whose value is JSON null.
func settingsHasKey(t *testing.T, driver *entsql.Driver, id int, key string) bool {
	t.Helper()
	var exists bool
	err := driver.DB().QueryRowContext(context.Background(),
		"SELECT jsonb_exists(settings::jsonb, $1) FROM channels WHERE id = $2",
		key, id).Scan(&exists)
	require.NoError(t, err)
	return exists
}

// settingsField returns channels.settings->key as JSON text, or nil when absent.
func settingsField(t *testing.T, driver *entsql.Driver, id int, key string) []byte {
	t.Helper()
	var null sql.NullString
	err := driver.DB().QueryRowContext(context.Background(),
		"SELECT (settings::jsonb -> $1)::text FROM channels WHERE id = $2",
		key, id).Scan(&null)
	require.NoError(t, err)
	if !null.Valid {
		return nil
	}
	return []byte(null.String)
}

func TestV1_0_0_Beta9_StripsProviderQuotaFromSettings(t *testing.T) {
	client := pgtest.NewClient(t)
	defer client.Close()

	ctx := authz.WithTestBypass(context.Background())

	ch := client.Channel.Create().
		SetName("opencode-legacy").
		SetType(channel.TypeOpencodeGo).
		SetCredentials(objects.ChannelCredentials{APIKey: "sk-test"}).SetSupportedModels([]string{"test-model"}).SetDefaultTestModel("test-model").
		SetSettings(&objects.ChannelSettings{
			RateLimit: &objects.ChannelRateLimit{RPM: int64Ptr(10)},
		}).
		SaveX(ctx)

	// Simulate a legacy row: inject the obsolete providerQuota (incl. auth cookie).
	driver := client.Driver().(*entsql.Driver)
	legacySettings := `{"rateLimit":{"rpm":10},"providerQuota":{"opencodeGo":{"workspaceId":"wk_1","authCookie":"auth=live-session-cookie"}}}`
	_, err := driver.ExecContext(ctx,
		"UPDATE channels SET settings = $1 WHERE id = $2", legacySettings, ch.ID)
	require.NoError(t, err)

	require.NoError(t, datamigrate.NewV1_0_0_Beta9().Migrate(ctx, client))

	require.False(t, settingsHasKey(t, driver, ch.ID, "providerQuota"))
	require.JSONEq(t, `{"rpm":10}`, string(settingsField(t, driver, ch.ID, "rateLimit")))
}

func TestV1_0_0_Beta9_IsIdempotent(t *testing.T) {
	client := pgtest.NewClient(t)
	defer client.Close()

	ctx := authz.WithTestBypass(context.Background())

	ch := client.Channel.Create().
		SetName("opencode-legacy-2").
		SetType(channel.TypeOpencodeGo).
		SetCredentials(objects.ChannelCredentials{APIKey: "sk-test"}).SetSupportedModels([]string{"test-model"}).SetDefaultTestModel("test-model").
		SetSettings(&objects.ChannelSettings{}).
		SaveX(ctx)

	driver := client.Driver().(*entsql.Driver)
	_, err := driver.ExecContext(ctx,
		"UPDATE channels SET settings = $1 WHERE id = $2",
		`{"providerQuota":{"opencodeGo":{"workspaceId":"wk_2"}}}`, ch.ID)
	require.NoError(t, err)

	require.NoError(t, datamigrate.NewV1_0_0_Beta9().Migrate(ctx, client))
	require.NoError(t, datamigrate.NewV1_0_0_Beta9().Migrate(ctx, client))

	require.False(t, settingsHasKey(t, driver, ch.ID, "providerQuota"))
}

func TestV1_0_0_Beta9_StripsJsonNullProviderQuota(t *testing.T) {
	client := pgtest.NewClient(t)
	defer client.Close()

	ctx := authz.WithTestBypass(context.Background())

	ch := client.Channel.Create().
		SetName("opencode-json-null").
		SetType(channel.TypeOpencodeGo).
		SetCredentials(objects.ChannelCredentials{APIKey: "sk-test"}).
		SetSupportedModels([]string{"test-model"}).
		SetDefaultTestModel("test-model").
		SetSettings(&objects.ChannelSettings{}).
		SaveX(ctx)

	driver := client.Driver().(*entsql.Driver)
	// JSON-null providerQuota is still a present key and must be purged too.
	_, err := driver.ExecContext(ctx,
		"UPDATE channels SET settings = $1 WHERE id = $2",
		`{"providerQuota":null}`, ch.ID)
	require.NoError(t, err)

	require.NoError(t, datamigrate.NewV1_0_0_Beta9().Migrate(ctx, client))

	require.False(t, settingsHasKey(t, driver, ch.ID, "providerQuota"))
}

func TestV1_0_0_Beta9_LeavesUntouchedChannelsAlone(t *testing.T) {
	client := pgtest.NewClient(t)
	defer client.Close()

	ctx := authz.WithTestBypass(context.Background())

	ch := client.Channel.Create().
		SetName("opencode-clean").
		SetType(channel.TypeOpencodeGo).
		SetCredentials(objects.ChannelCredentials{APIKey: "sk-test"}).SetSupportedModels([]string{"test-model"}).SetDefaultTestModel("test-model").
		SetSettings(&objects.ChannelSettings{
			RateLimit: &objects.ChannelRateLimit{RPM: int64Ptr(10)},
		}).
		SaveX(ctx)

	driver := client.Driver().(*entsql.Driver)
	require.NoError(t, datamigrate.NewV1_0_0_Beta9().Migrate(ctx, client))

	require.JSONEq(t, `{"rpm":10}`, string(settingsField(t, driver, ch.ID, "rateLimit")))
	require.False(t, settingsHasKey(t, driver, ch.ID, "providerQuota"))
}

func int64Ptr(v int64) *int64 { return &v }

// On PostgreSQL updated_at is a typed timestamptz, so the SQLite-only
// monotonic-suffix cleanup is skipped; the migration (including the
// providerQuota purge) must leave updated_at untouched.
func TestV1_0_0_Beta9_PreservesUpdatedAtOnPostgres(t *testing.T) {
	client := pgtest.NewClient(t)
	defer client.Close()

	ctx := authz.WithTestBypass(context.Background())

	ch := client.Channel.Create().
		SetName("pg-updated-at").
		SetType(channel.TypeOpencodeGo).
		SetCredentials(objects.ChannelCredentials{APIKey: "sk-test"}).
		SetSupportedModels([]string{"test-model"}).
		SetDefaultTestModel("test-model").
		SetSettings(&objects.ChannelSettings{}).
		SaveX(ctx)

	driver := client.Driver().(*entsql.Driver)
	fixed := time.Date(2026, 8, 18, 0, 13, 11, 396794000, time.UTC)
	_, err := driver.ExecContext(ctx,
		"UPDATE channels SET updated_at = $1, settings = $2 WHERE id = $3",
		fixed, `{"providerQuota":{"opencodeGo":{"workspaceId":"wk_3"}}}`, ch.ID)
	require.NoError(t, err)

	require.NoError(t, datamigrate.NewV1_0_0_Beta9().Migrate(ctx, client))

	require.False(t, settingsHasKey(t, driver, ch.ID, "providerQuota"))
	got := client.Channel.GetX(ctx, ch.ID)
	require.True(t, fixed.Equal(got.UpdatedAt), "updated_at changed: %v", got.UpdatedAt)

	// The optimistic lock in UpdateChannel compares updated_at = <snapshot>.
	var n int
	require.NoError(t, driver.DB().QueryRowContext(context.Background(),
		"SELECT count(*) FROM channels WHERE id = $1 AND updated_at = $2", ch.ID, got.UpdatedAt).Scan(&n))
	require.Equal(t, 1, n)
}

type recordingDriver struct {
	dialect     string
	execQueries []string
}

func (d *recordingDriver) Dialect() string { return d.dialect }

func (d *recordingDriver) Close() error { return nil }

func (d *recordingDriver) Tx(context.Context) (dialect.Tx, error) {
	return nil, errors.New("unexpected tx")
}

func (d *recordingDriver) Query(context.Context, string, any, any) error {
	return errors.New("unexpected query")
}

func (d *recordingDriver) Exec(_ context.Context, query string, _ any, v any) error {
	d.execQueries = append(d.execQueries, query)
	result, ok := v.(*sql.Result)
	if !ok {
		return fmt.Errorf("expected *sql.Result, got %T", v)
	}
	*result = sqldriver.RowsAffected(0)
	return nil
}

func TestV1_0_0_Beta9_PostgresSkipsMonotonicUpdatedAtCleanup(t *testing.T) {
	drv := &recordingDriver{dialect: dialect.Postgres}
	client := ent.NewClient(ent.Driver(drv))
	defer client.Close()

	ctx := authz.WithTestBypass(context.Background())
	require.NoError(t, datamigrate.NewV1_0_0_Beta9().Migrate(ctx, client))
	require.Equal(t, []string{
		`UPDATE channels SET settings = settings #- '{providerQuota}' WHERE settings ? 'providerQuota'`,
	}, drv.execQueries)
}
