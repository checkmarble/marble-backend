package worker_jobs

import (
	"context"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/sosodev/duration"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// purgeIndexesStub reports valid lifecycle indexes for the given tables only.
type purgeIndexesStub struct {
	lifecycleIndexRepository
	indexedTables []string
}

func (s purgeIndexesStub) ListAllIndexes(context.Context, repositories.Executor, ...models.IndexType) ([]models.ConcreteIndex, error) {
	var indexes []models.ConcreteIndex
	for _, table := range s.indexedTables {
		indexes = append(indexes,
			models.ConcreteIndex{TableName: table, Type: models.IndexTypeLifecycleActive, Indexed: []string{"valid_from"}, Status: models.IndexStatusValid},
			models.ConcreteIndex{TableName: table, Type: models.IndexTypeLifecycleStale, Indexed: []string{"valid_until"}, Status: models.IndexStatusValid},
		)
	}
	return indexes, nil
}

// purgeRepositoryStub records the purged tables. It has no more rows to delete, or fails with err.
type purgeRepositoryStub struct {
	purged []string
	err    error
}

func (s *purgeRepositoryStub) DeleteActiveRowsBefore(_ context.Context, _ repositories.Executor, table string, _ time.Time) (int, error) {
	s.purged = append(s.purged, table+" active")
	return 0, s.err
}

func (s *purgeRepositoryStub) DeleteStaleRowsBefore(_ context.Context, _ repositories.Executor, table string, _ time.Time) (int, error) {
	s.purged = append(s.purged, table+" stale")
	return 0, s.err
}

func runClientDataPurge(t *testing.T, purge *purgeRepositoryStub, indexedTables ...string) error {
	t.Helper()
	org := uuid.New()
	d := &duration.Duration{Days: 31}
	tables := map[string]models.Table{"no_policy": {Name: "no_policy"}}
	for _, name := range []string{"accounts", "companies", "transactions"} {
		tables[name] = models.Table{
			Name:      name,
			Lifecycle: models.TableLifecycle{Enabled: true, DeleteActiveRowsAfter: d, DeleteStaleRowsAfter: d},
		}
	}

	exec := &mocks.Executor{}
	executors := &mocks.ExecutorFactory{}
	executors.On("NewExecutor").Return(exec)
	executors.On("NewClientDbExecutor", mock.Anything, org).Return(exec, nil)
	dataModel := &mocks.DataModelRepository{}
	dataModel.On("GetDataModel", mock.Anything, exec, org, false, false).Return(models.DataModel{Tables: tables}, nil)

	worker := NewClientDataPurgeWorker(executors, dataModel, purge, purgeIndexesStub{indexedTables: indexedTables})
	return worker.Work(t.Context(), &river.Job[models.ClientDataPurgeArgs]{Args: models.ClientDataPurgeArgs{OrgId: org}})
}

func TestClientDataPurgeSkipsOnlyTablesWithoutIndexes(t *testing.T) {
	purge := &purgeRepositoryStub{}
	err := runClientDataPurge(t, purge, "companies")

	require.ElementsMatch(t, []string{"companies active", "companies stale"}, purge.purged)
	// The job must still end in error: this is what logs the skipped tables and reports them to Sentry.
	var cancelled *river.JobCancelError
	require.ErrorAs(t, err, &cancelled)
	require.ErrorContains(t, err, "required lifecycle index for table accounts on [valid_from] is not ready; "+
		"required lifecycle index for table transactions on [valid_from] is not ready")
}

func TestClientDataPurgeReportsSkippedTablesWhenOutOfTime(t *testing.T) {
	err := runClientDataPurge(t, &purgeRepositoryStub{err: context.DeadlineExceeded}, "companies", "transactions")
	require.ErrorContains(t, err, "required lifecycle index for table accounts on [valid_from] is not ready")
	// Errors caused by a deadline are not reported to Sentry.
	require.NotErrorIs(t, err, context.DeadlineExceeded)
}

func TestClientDataPurgeSucceedsWhenAllIndexesAreReady(t *testing.T) {
	purge := &purgeRepositoryStub{}
	require.NoError(t, runClientDataPurge(t, purge, "accounts", "companies", "transactions"))
	require.Len(t, purge.purged, 6)
}
