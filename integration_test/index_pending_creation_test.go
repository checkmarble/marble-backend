package integration

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// This test drives the repository directly, on purpose: ListIndicesPendingCreation has no HTTP entry point.
// Its only callers are the index creation status job and the index cleanup job, so the repository is the
// code under test. Same approach as TestLifecycleIndexesAndPurge.
func TestListIndicesPendingCreationReportsConcurrentBuild(t *testing.T) {
	ctx := utils.StoreLoggerInContext(context.Background(), utils.NewLogger("text"))
	creds, _, _ := setupOrgAndCreds(ctx, t, "indexes pending creation")
	admin := generateUsecaseWithCredForMarbleAdmin(testUsecases)
	exec, err := admin.NewExecutorFactory().NewClientDbExecutor(ctx, creds.OrganizationId)
	require.NoError(t, err)
	repo := &admin.Repositories.ClientDbRepository

	const tableName = "pending_creation_test"
	table := pgx.Identifier{exec.DatabaseSchema().Schema, tableName}.Sanitize()
	_, err = exec.Exec(ctx, "CREATE TABLE "+table+" (id bigint PRIMARY KEY, amount bigint NOT NULL, valid_until timestamptz NOT NULL)")
	require.NoError(t, err)
	_, err = exec.Exec(ctx, "INSERT INTO "+table+" (id, amount, valid_until) SELECT n, n, 'infinity' FROM generate_series(1, 10000) AS n")
	require.NoError(t, err)

	// An open writing transaction makes the concurrent build wait for writers, so it stays in progress.
	writer, err := pgPool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = writer.Rollback(ctx) }()
	_, err = writer.Exec(ctx, "INSERT INTO "+table+" (id, amount, valid_until) VALUES (-1, 0, 'infinity')")
	require.NoError(t, err)

	index := models.ConcreteIndex{TableName: tableName, Type: models.IndexTypeAggregation, Indexed: []string{"amount"}}
	indexName := index.Name()

	buildDone := make(chan error, 1)
	go func() {
		buildDone <- repo.CreateIndexesConcurrently(ctx, exec, []models.ConcreteIndex{index})
	}()

	require.Eventually(t, func() bool {
		pending, err := repo.ListIndicesPendingCreation(ctx, exec)
		return err == nil && slices.Equal(pending, []string{indexName})
	}, 10*time.Second, 50*time.Millisecond, "the concurrent build should be reported as pending creation by its name")

	require.NoError(t, writer.Commit(ctx))
	require.NoError(t, <-buildDone)

	pending, err := repo.ListIndicesPendingCreation(ctx, exec)
	require.NoError(t, err)
	require.Empty(t, pending, "a finished build must not be reported as pending creation")

	invalid, err := repo.ListInvalidIndices(ctx, exec)
	require.NoError(t, err)
	require.Empty(t, invalid, "the build must have finished valid")
}
