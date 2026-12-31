package integration

import (
	"context"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContinuousScreeningDatasetFilesIndexedAt(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	tenantId := uuid.New()

	_, err := pgPool.Exec(ctx, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantId, tenantId.String())
	require.NoError(t, err)
	_, err = pgPool.Exec(ctx, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)",
		orgId, orgId.String(), tenantId)
	require.NoError(t, err)

	repo := testUsecases.Repositories.MarbleDbRepository
	exec := testUsecases.NewExecutorFactory().NewExecutor()

	create := func(fileType models.ContinuousScreeningDatasetFileType, version string) models.ContinuousScreeningDatasetFile {
		file, err := repo.CreateContinuousScreeningDatasetFile(ctx, exec, models.CreateContinuousScreeningDatasetFile{
			OrgId: orgId, FileType: fileType, Version: version, FilePath: version,
		})
		require.NoError(t, err)
		assert.Nil(t, file.IndexedAt)
		return file
	}
	old := create(models.ContinuousScreeningDatasetFileTypeFull, "20261220100000-001")
	recent := create(models.ContinuousScreeningDatasetFileTypeFull, "20261221100000-001")
	create(models.ContinuousScreeningDatasetFileTypeDelta, "20261221100000-001")

	notIndexedIds := func() []uuid.UUID {
		files, err := repo.ListContinuousScreeningNotIndexedFullFiles(ctx, exec)
		require.NoError(t, err)
		var ids []uuid.UUID
		for _, f := range files {
			if f.OrgId == orgId {
				ids = append(ids, f.Id)
			}
		}
		return ids
	}
	// Delta files are not listed.
	assert.Equal(t, []uuid.UUID{old.Id, recent.Id}, notIndexedIds())

	require.NoError(t, repo.MarkContinuousScreeningDatasetFilesIndexed(ctx, exec, []uuid.UUID{old.Id}))
	assert.Equal(t, []uuid.UUID{recent.Id}, notIndexedIds())

	marked, err := repo.GetContinuousScreeningDatasetFileById(ctx, exec, old.Id)
	require.NoError(t, err)
	require.NotNil(t, marked.IndexedAt)

	// Marking again keeps the first indexing time.
	require.NoError(t, repo.MarkContinuousScreeningDatasetFilesIndexed(ctx, exec, []uuid.UUID{old.Id, recent.Id}))
	remarked, err := repo.GetContinuousScreeningDatasetFileById(ctx, exec, old.Id)
	require.NoError(t, err)
	assert.Equal(t, *marked.IndexedAt, *remarked.IndexedAt)
	assert.Empty(t, notIndexedIds())

	// The client data indexing listing exposes indexed_at.
	indexVersion := recent.Version
	listing, err := repo.ListContinuousScreeningClientDataIndexing(ctx, exec, orgId, &indexVersion,
		models.PaginationAndSorting{Limit: 10, Sorting: models.SortingFieldCreatedAt, Order: models.SortingOrderDesc})
	require.NoError(t, err)
	require.Len(t, listing.Items.Items, 2)
	for _, item := range listing.Items.Items {
		assert.NotNil(t, item.IndexedAt)
	}
}
