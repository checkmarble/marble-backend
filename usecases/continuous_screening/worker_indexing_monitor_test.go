package continuous_screening

import (
	"context"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestIsDatasetFileIndexed(t *testing.T) {
	v := func(s string) *string { return &s }

	tests := []struct {
		name         string
		fileVersion  string
		indexVersion *string
		want         bool
	}{
		{"no index", "20261221100000-001", nil, false},
		{"same version", "20261221100000-001", v("20261221100000-001"), true},
		{"older file", "20261220100000-001", v("20261221100000-001"), true},
		{"newer file", "20261222100000-001", v("20261221100000-001"), false},
		{"same second, lower suffix", "20261221100000-001", v("20261221100000-002"), true},
		{"same second, higher suffix", "20261221100000-003", v("20261221100000-002"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isDatasetFileIndexed(tt.fileVersion, tt.indexVersion))
		})
	}
}

func TestIsIndexingStuck(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	threshold := 3 * time.Hour

	tests := []struct {
		name      string
		age       time.Duration
		threshold time.Duration
		want      bool
	}{
		{"recent file", time.Hour, threshold, false},
		{"exactly at threshold", threshold, threshold, false},
		{"past threshold", threshold + time.Minute, threshold, true},
		{"alert disabled", 48 * time.Hour, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := models.ContinuousScreeningDatasetFile{CreatedAt: now.Add(-tt.age)}
			age, stuck := isIndexingStuck(file, now, tt.threshold)
			assert.Equal(t, tt.want, stuck)
			assert.Equal(t, tt.age, age)
		})
	}
}

func TestEvaluateOrgIndexing(t *testing.T) {
	files := []models.ContinuousScreeningDatasetFile{
		{Id: uuid.New(), Version: "20261221100000-001"},
		{Id: uuid.New(), Version: "20261220100000-001"},
		{Id: uuid.New(), Version: "20261222100000-001"},
		{Id: uuid.New(), Version: "20261221180000-001"},
	}

	t.Run("index in the middle", func(t *testing.T) {
		indexVersion := "20261221100000-001"
		status := evaluateOrgIndexing(files, &indexVersion)
		assert.ElementsMatch(t, []uuid.UUID{files[0].Id, files[1].Id}, status.indexedIds)
		require.NotNil(t, status.oldestNotIndexed)
		assert.Equal(t, files[3].Id, status.oldestNotIndexed.Id)
	})

	t.Run("no index", func(t *testing.T) {
		status := evaluateOrgIndexing(files, nil)
		assert.Empty(t, status.indexedIds)
		require.NotNil(t, status.oldestNotIndexed)
		assert.Equal(t, files[1].Id, status.oldestNotIndexed.Id)
	})

	t.Run("all indexed", func(t *testing.T) {
		indexVersion := "20261222100000-001"
		status := evaluateOrgIndexing(files, &indexVersion)
		assert.Len(t, status.indexedIds, len(files))
		assert.Nil(t, status.oldestNotIndexed)
	})
}

type fakeIndexingMonitorRepo struct {
	files        []models.ContinuousScreeningDatasetFile
	markedIds    []uuid.UUID
	markedCalled bool
}

func (r *fakeIndexingMonitorRepo) ListContinuousScreeningNotIndexedFullFiles(
	ctx context.Context, exec repositories.Executor,
) ([]models.ContinuousScreeningDatasetFile, error) {
	return r.files, nil
}

func (r *fakeIndexingMonitorRepo) MarkContinuousScreeningDatasetFilesIndexed(
	ctx context.Context, exec repositories.Executor, ids []uuid.UUID,
) error {
	r.markedCalled = true
	r.markedIds = append(r.markedIds, ids...)
	return nil
}

func TestIndexingMonitorWorker_Work(t *testing.T) {
	now := time.Now()
	indexedOrg := uuid.New() // Motiva has indexed its latest file
	laggingOrg := uuid.New() // Motiva is on an older version, newest file is recent
	stuckOrg := uuid.New()   // Motiva is on an older version, next file is old
	noIndexOrg := uuid.New() // Motiva has no index for this org at all
	indexVersion := "20261221100000-001"

	file := func(orgId uuid.UUID, version string, age time.Duration) models.ContinuousScreeningDatasetFile {
		return models.ContinuousScreeningDatasetFile{
			Id:        uuid.New(),
			OrgId:     orgId,
			FileType:  models.ContinuousScreeningDatasetFileTypeFull,
			Version:   version,
			CreatedAt: now.Add(-age),
		}
	}
	files := []models.ContinuousScreeningDatasetFile{
		file(indexedOrg, "20261221100000-001", 10*time.Hour),
		file(laggingOrg, "20261221100000-001", 10*time.Hour),
		file(laggingOrg, "20261221200000-001", time.Hour),
		file(stuckOrg, "20261221100000-001", 10*time.Hour),
		file(stuckOrg, "20261221150000-001", 5*time.Hour),
		file(stuckOrg, "20261221200000-001", time.Hour),
		file(noIndexOrg, "20261221100000-001", 10*time.Hour),
		file(noIndexOrg, "20261221200000-001", time.Hour),
	}

	catalog := models.OpenSanctionsRawCatalog{Datasets: map[string]models.OpenSanctionsRawDataset{
		orgCustomDatasetName(indexedOrg): {IndexVersion: &indexVersion},
		orgCustomDatasetName(laggingOrg): {IndexVersion: &indexVersion},
		orgCustomDatasetName(stuckOrg):   {IndexVersion: &indexVersion},
	}}

	repo := &fakeIndexingMonitorRepo{files: files}
	provider := new(mocks.OpenSanctionsRepository)
	provider.On("GetRawCatalog", mock.Anything, models.ScreeningProviderOpenSanctions).
		Return(catalog, nil).Once()

	worker := NewIndexingMonitorWorker(executor_factory.NewExecutorFactoryStub(), repo, provider, 3*time.Hour)
	var alerts []stuckIndexingAlert
	worker.reportStuck = func(ctx context.Context, alert stuckIndexingAlert) {
		alerts = append(alerts, alert)
	}

	require.NoError(t, worker.Work(context.Background(), nil))
	provider.AssertExpectations(t)

	assert.ElementsMatch(t, []uuid.UUID{files[0].Id, files[1].Id, files[3].Id}, repo.markedIds)

	// One alert per stuck org, on its oldest file not indexed.
	require.Len(t, alerts, 2)
	byOrg := map[uuid.UUID]stuckIndexingAlert{}
	for _, a := range alerts {
		byOrg[a.file.OrgId] = a
	}
	assert.Equal(t, files[4].Id, byOrg[stuckOrg].file.Id)
	assert.Equal(t, &indexVersion, byOrg[stuckOrg].indexVersion)
	assert.Equal(t, files[6].Id, byOrg[noIndexOrg].file.Id)
	assert.Nil(t, byOrg[noIndexOrg].indexVersion)
}

func TestIndexingMonitorWorker_Work_NoFilesSkipsCatalog(t *testing.T) {
	repo := &fakeIndexingMonitorRepo{}
	provider := new(mocks.OpenSanctionsRepository)

	worker := NewIndexingMonitorWorker(executor_factory.NewExecutorFactoryStub(), repo, provider, 3*time.Hour)
	require.NoError(t, worker.Work(context.Background(), nil))

	provider.AssertNotCalled(t, "GetRawCatalog", mock.Anything, mock.Anything)
	assert.False(t, repo.markedCalled)
}
