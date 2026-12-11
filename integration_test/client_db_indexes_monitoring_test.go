package integration

import (
	"context"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestListClientDbIndexesReportsEachStatus(t *testing.T) {
	ctx := utils.StoreLoggerInContext(context.Background(), utils.NewLogger("text"))
	creds, _, _ := setupOrgAndCreds(ctx, t, "client db indexes monitoring")
	admin := generateUsecaseWithCredForMarbleAdmin(testUsecases)
	exec, err := admin.NewExecutorFactory().NewClientDbExecutor(ctx, creds.OrganizationId)
	require.NoError(t, err)
	repo := &admin.Repositories.ClientDbRepository

	const tableName = "monitoring_test"
	table := pgx.Identifier{exec.DatabaseSchema().Schema, tableName}.Sanitize()
	_, err = exec.Exec(ctx, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, amount bigint NOT NULL, valid_until timestamptz NOT NULL)")
	require.NoError(t, err)
	// Two rows share the same amount, so a unique index on amount cannot be built.
	_, err = exec.Exec(ctx, "INSERT INTO "+table+" (id, amount, valid_until) VALUES (1, 7, 'infinity'), (2, 7, 'infinity'), (3, 8, 'infinity')")
	require.NoError(t, err)

	_, err = exec.Exec(ctx, "CREATE INDEX monitoring_valid_idx ON "+table+" (amount) WHERE valid_until = 'infinity'")
	require.NoError(t, err)
	_, err = exec.Exec(ctx, "CREATE UNIQUE INDEX CONCURRENTLY monitoring_failed_idx ON "+table+" (amount)")
	require.Error(t, err, "building a unique index over duplicates must fail")

	// An open writing transaction makes the next concurrent build wait for writers, so it stays in progress.
	writer, err := pgPool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = writer.Rollback(ctx) }()
	_, err = writer.Exec(ctx, "INSERT INTO "+table+" (id, amount, valid_until) VALUES (4, 9, 'infinity')")
	require.NoError(t, err)

	pendingIndex := models.ConcreteIndex{TableName: tableName, Type: models.IndexTypeAggregation, Indexed: []string{"id"}}
	pendingName := pendingIndex.Name()
	buildDone := make(chan error, 1)
	go func() {
		buildDone <- repo.CreateIndexesConcurrently(ctx, exec, []models.ConcreteIndex{pendingIndex})
	}()

	byName := func() map[string]models.ClientDbIndex {
		listed, err := repo.ListClientDbIndexes(ctx, exec)
		require.NoError(t, err)
		result := make(map[string]models.ClientDbIndex, len(listed))
		for _, idx := range listed {
			// org setup creates indexes on other tables; only the table under test is asserted on
			if idx.TableName == tableName {
				result[idx.Name] = idx
			}
		}
		return result
	}

	require.Eventually(t, func() bool {
		idx, ok := byName()[pendingName]
		return ok && idx.Status == models.ClientDbIndexStatusInProgress
	}, 10*time.Second, 50*time.Millisecond)

	indexes := byName()
	require.Len(t, indexes, 4)
	statuses := make(map[string]models.ClientDbIndexStatus, len(indexes))
	for name, idx := range indexes {
		statuses[name] = idx.Status
	}
	require.Equal(t, map[string]models.ClientDbIndexStatus{
		tableName + "_pkey":     models.ClientDbIndexStatusValid,
		"monitoring_valid_idx":  models.ClientDbIndexStatusValid,
		"monitoring_failed_idx": models.ClientDbIndexStatusFailed,
		pendingName:             models.ClientDbIndexStatusInProgress,
	}, statuses)

	inProgress := indexes[pendingName]
	require.NotNil(t, inProgress.Phase, "an index in progress reports its phase")
	require.NotNil(t, inProgress.PercentDone, "an index in progress reports its percentage done")
	require.Nil(t, indexes["monitoring_valid_idx"].Phase, "a finished index has no phase")
	require.True(t, indexes["monitoring_failed_idx"].IsUnique)
	require.False(t, indexes["monitoring_valid_idx"].IsUnique)

	require.NoError(t, writer.Commit(ctx))
	require.NoError(t, <-buildDone)

	indexes = byName()
	require.Equal(t, models.ClientDbIndexStatusValid, indexes[pendingName].Status,
		"once the build has finished it is valid, not in progress")
	require.Nil(t, indexes[pendingName].Phase)
	require.Equal(t, models.ClientDbIndexStatusFailed, indexes["monitoring_failed_idx"].Status)
}
