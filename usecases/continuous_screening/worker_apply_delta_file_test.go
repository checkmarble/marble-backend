package continuous_screening

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/httpmodels"
	"github.com/checkmarble/marble-backend/repositories/screening"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// matchesFilters (LexisNexis): a record matches when at least one enabled
// section matches; it must not slip through when no section matches.
func TestMatchesFilters_LexisNexis(t *testing.T) {
	enabled := func(datasets []string, topics map[string][]string) *models.ScreeningConfigFilter {
		return &models.ScreeningConfigFilter{Enabled: true, Datasets: datasets, Topics: topics}
	}

	// Mirrors cmd/filter.json: sanctions (with datasets) + peps + adverse_media
	// enabled, other & global disabled.
	filters := models.ScreeningConfigFilters{
		Global:       &models.ScreeningConfigFilter{Enabled: false},
		Other:        &models.ScreeningConfigFilter{Enabled: false},
		Sanctions:    enabled([]string{"ofac", "eulist"}, nil),
		Peps:         enabled(nil, nil),
		AdverseMedia: enabled(nil, nil),
	}

	job := models.EnrichedContinuousScreeningUpdateJob{
		Config: models.ContinuousScreeningConfig{
			Provider: models.ScreeningProviderLexisNexis,
			Filters:  filters,
		},
	}

	recordWithTopics := func(topics ...string) models.OpenSanctionsDeltaFileRecord {
		return models.OpenSanctionsDeltaFileRecord{
			Entity: models.OpenSanctionsDeltaFileEntity{
				Properties: map[string][]string{"topics": topics},
			},
		}
	}

	sanctionRecordOnLists := func(programIds ...string) models.OpenSanctionsDeltaFileRecord {
		record := recordWithTopics("sanctions")
		record.Entity.Properties["programId"] = programIds
		return record
	}

	tests := []struct {
		name     string
		record   models.OpenSanctionsDeltaFileRecord
		expected bool
	}{
		{
			// Matches the enabled adverse_media section (no datasets required).
			name:     "matches an enabled section",
			record:   recordWithTopics("adverse_media"),
			expected: true,
		},
		{
			// "sanctions" topic, but no programId in the configured datasets.
			// No section matches and global must not let it through.
			name:     "matches no enabled section",
			record:   recordWithTopics("sanctions"),
			expected: false,
		},
		{
			// Delta files keep the original case, configs hold the lowercase value from the index.
			name:     "matches a configured list written with another case",
			record:   sanctionRecordOnLists("SECO", "EUList"),
			expected: true,
		},
		{
			name:     "does not match a list that is not configured",
			record:   sanctionRecordOnLists("SECO", "OFAC-SDN"),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, matchesFilters(job, tt.record))
		})
	}
}

// matchesFilters (LexisNexis, custom datasets): custom records match on dataset
// membership only, the same way the screening query selects custom datasets.
func TestMatchesFilters_LexisNexisCustomDatasets(t *testing.T) {
	const monitored = models.CustomCatalogPrefix + "monitored"
	const unmonitored = models.CustomCatalogPrefix + "unmonitored"

	jobWithFilters := func(filters models.ScreeningConfigFilters) models.EnrichedContinuousScreeningUpdateJob {
		return models.EnrichedContinuousScreeningUpdateJob{
			Config: models.ContinuousScreeningConfig{
				Provider: models.ScreeningProviderLexisNexis,
				Filters:  filters,
			},
		}
	}

	recordInDatasets := func(datasets ...string) models.OpenSanctionsDeltaFileRecord {
		return models.OpenSanctionsDeltaFileRecord{
			Entity: models.OpenSanctionsDeltaFileEntity{
				Datasets:   datasets,
				Properties: map[string][]string{},
			},
		}
	}

	tests := []struct {
		name     string
		filters  models.ScreeningConfigFilters
		record   models.OpenSanctionsDeltaFileRecord
		expected bool
	}{
		{
			name: "matches a selected custom dataset",
			filters: models.ScreeningConfigFilters{
				Custom: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{monitored}},
			},
			record:   recordInDatasets(monitored),
			expected: true,
		},
		{
			name: "does not match an unselected custom dataset",
			filters: models.ScreeningConfigFilters{
				Custom: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{monitored}},
			},
			record:   recordInDatasets(unmonitored),
			expected: false,
		},
		{
			// The screening query includes custom datasets regardless of the section's enabled flag.
			name: "matches a selected custom dataset in a disabled section",
			filters: models.ScreeningConfigFilters{
				Custom: &models.ScreeningConfigFilter{Enabled: false, Datasets: []string{monitored}},
			},
			record:   recordInDatasets(monitored),
			expected: true,
		},
		{
			// Global topics are not applied to custom datasets in the screening query.
			name: "global topics do not apply to custom datasets",
			filters: models.ScreeningConfigFilters{
				Global: &models.ScreeningConfigFilter{Enabled: true, Topics: map[string][]string{"alive": {"alive"}}},
				Custom: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{monitored}},
			},
			record:   recordInDatasets(monitored),
			expected: true,
		},
		{
			// When no filter is enabled, the screening query includes all custom datasets.
			name:     "matches any custom dataset when no filter is enabled",
			filters:  models.ScreeningConfigFilters{},
			record:   recordInDatasets(unmonitored),
			expected: true,
		},
		{
			name:     "does not match a non-custom dataset when no filter is enabled",
			filters:  models.ScreeningConfigFilters{},
			record:   recordInDatasets("lexisnexis"),
			expected: false,
		},
		{
			name: "does not match any custom dataset when other filters are enabled",
			filters: models.ScreeningConfigFilters{
				Sanctions: &models.ScreeningConfigFilter{Enabled: true},
			},
			record:   recordInDatasets(unmonitored),
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, matchesFilters(jobWithFilters(tt.filters), tt.record))
		})
	}
}

// Test the json decoder offset behavior and resume from offset mechanism
// Mock the S3/Blob storage with OneByteReader to simulate chunked data (stream)
func TestWork_JsonDecoderOffsetBehavior(t *testing.T) {
	record1 := `{"op": "ADD", "entity": {"id": "ent1", "schema": "Person", "datasets": ["ds1"]}}`
	record2 := `{"op": "ADD", "entity": {"id": "ent2", "schema": "Company", "datasets": ["ds2"]}}`
	record3 := `{"op": "MOD", "entity": {"id": "ent3", "schema": "Vessel", "datasets": ["ds3"]}}`

	rawContent := record1 + "\n" + record2 + "\n" + record3 + "\n"

	reader1 := iotest.OneByteReader(strings.NewReader(rawContent))
	jsonReader1 := json.NewDecoder(reader1)

	var r1 httpmodels.HTTPOpenSanctionsDeltaFileRecord
	err := jsonReader1.Decode(&r1)
	assert.NoError(t, err)

	savedOffset := jsonReader1.InputOffset()
	assert.Equal(t, int64(len(record1)), savedOffset,
		"Phase 1 offset should match exactly record1 length (before newline)")

	resumedReader := strings.NewReader(rawContent)
	_, err = resumedReader.Seek(savedOffset, io.SeekStart)
	assert.NoError(t, err)

	jsonReader2 := json.NewDecoder(iotest.OneByteReader(resumedReader))

	var r2 httpmodels.HTTPOpenSanctionsDeltaFileRecord
	err = jsonReader2.Decode(&r2)
	assert.NoError(t, err)

	// `1+` because of the newline from the previous json record
	assert.Equal(t, int64(1+len(record2)), jsonReader2.InputOffset(), "Phase 2 relative offset check")

	totalProgress := savedOffset + jsonReader2.InputOffset()
	assert.Equal(t, int64(len(record1)+1+len(record2)), totalProgress, "Phase 2 total progress check")

	var r3 httpmodels.HTTPOpenSanctionsDeltaFileRecord
	err = jsonReader2.Decode(&r3)
	assert.NoError(t, err)

	finalProgress := savedOffset + jsonReader2.InputOffset()
	assert.Equal(t, int64(len(record1)+1+len(record2)+1+len(record3)), finalProgress,
		"Phase 3 final progress should match records + intermediate newlines")
}

func TestBuildOpenSanctionQuery(t *testing.T) {
	orgId := uuid.New()
	repo := new(mocks.ContinuousScreeningRepository)
	repo.On("SearchScreeningMatchWhitelistByIds", mock.Anything, mock.Anything,
		orgId, mock.Anything, mock.Anything).
		Return([]models.ScreeningWhitelist{}, nil)
	worker := &ApplyDeltaFileWorker{repository: repo}

	record := models.OpenSanctionsDeltaFileRecord{
		Entity: models.OpenSanctionsDeltaFileEntity{
			Id:     "entity-123",
			Schema: "Person",
			Properties: map[string][]string{
				"name":                {"John Doe"},
				"alias":               {"John D", "J Doe"},
				"weakAlias":           {"JD"},
				"abbreviation":        {"J.D."},
				"birthPlace":          {"Paris"},
				"gender":              {"male"},
				"title":               {"Dr"},
				"nameSuffix":          {"Jr"},
				"customMatchingField": {"keep unknown properties"},
				"notes":               {strings.Repeat("Background information. ", 500)},
				"description":         {"Informational description"},
				"biography":           {"Informational biography"},
				"indexText":           {"Full-text content"},
				"sourceUrl":           {"https://example.com/source/1", "https://example.com/source/2"},
				"classification":      {"Informational classification"},
				"appearance":          {"Informational appearance"},
				"capital":             {"1000000"},
				"model":               {"Informational model"},
				"modifiedAt":          {"2026-11-02"},
				"wikipediaUrl":        {"https://en.wikipedia.org/wiki/Example"},
				"position":            {"Director"},
				"topics":              {"sanction"},
				"programId":           {"GlobalSanctions"},
			},
		},
	}
	originalPayload, err := json.Marshal(record.Entity)
	assert.NoError(t, err)

	job := models.EnrichedContinuousScreeningUpdateJob{
		ContinuousScreeningUpdateJob: models.ContinuousScreeningUpdateJob{OrgId: orgId},
		Config: models.ContinuousScreeningConfig{
			OrgId:          orgId,
			ObjectTypes:    []string{"person_A"},
			MatchThreshold: 80,
			MatchLimit:     50,
		},
	}

	query, err := worker.buildOpenSanctionQuery(context.Background(), nil, job, record)
	if !assert.NoError(t, err) {
		return
	}

	// ObjectTypes threaded from config
	assert.Equal(t, []string{"person_A"}, query.ObjectTypes)

	// Continuous screening matches store Motiva's per-feature explanations.
	assert.True(t, query.Explain)

	// Keep matching inputs, including nonmatchable fields used by algorithms and unknown fields.
	assert.Equal(t, models.OpenSanctionsFilter{
		"name":                {"John Doe"},
		"alias":               {"John D", "J Doe"},
		"weakAlias":           {"JD"},
		"abbreviation":        {"J.D."},
		"birthPlace":          {"Paris"},
		"gender":              {"male"},
		"title":               {"Dr"},
		"nameSuffix":          {"Jr"},
		"customMatchingField": {"keep unknown properties"},
	}, query.Queries[0].Filters)

	// The worker still needs the complete source entity for its separately stored payload.
	entityPayload, err := json.Marshal(record.Entity)
	assert.NoError(t, err)
	assert.JSONEq(t, string(originalPayload), string(entityPayload))
}

type deltaFileReader struct{ *bytes.Reader }

func (deltaFileReader) Close() error { return nil }

type noHitScreeningProvider struct{ indexedOrgId uuid.UUID }

func (p noHitScreeningProvider) GetRawCatalog(context.Context, models.ScreeningProvider) (
	models.OpenSanctionsRawCatalog, error,
) {
	return withOrgIndexes(models.OpenSanctionsRawCatalog{}, p.indexedOrgId), nil
}

func (noHitScreeningProvider) Search(context.Context, models.ScreeningProvider, models.OpenSanctionsQuery) (
	models.ScreeningRawSearchResponseWithMatches, error,
) {
	return models.ScreeningRawSearchResponseWithMatches{}, nil
}

type deltaFileUsecaseStub struct{ applyDeltaFileWorkerUsecase }

func (deltaFileUsecaseStub) CheckFeatureAccess(context.Context, uuid.UUID) error { return nil }

func (deltaFileUsecaseStub) AdaptLegacyDatasets(_ context.Context, config models.ContinuousScreeningConfig) (
	models.ContinuousScreeningConfig, error,
) {
	return config, nil
}

// Two configs of the same organization use the same list: each one screens a new version of an entry
// once, whatever the other config already did.
func TestWork_SkipsAlreadyProcessedEntriesPerConfig(t *testing.T) {
	redisClient, err := repositories.NewRedisClient(infra.RedisConfig{Address: miniredis.RunT(t).Addr()})
	require.NoError(t, err)

	orgId := uuid.New()
	deltaFile := []byte(`{"op": "ADD", "entity": {"id": "ent1", "schema": "Person", "datasets": ["ds1"], ` +
		`"last_change": "2026-12-01T00:00:00", "properties": {"name": ["John Doe"]}}}`)
	newConfig := func(name string) models.ContinuousScreeningConfig {
		return models.ContinuousScreeningConfig{
			Id:       uuid.New(),
			StableId: uuid.New(),
			OrgId:    orgId,
			Name:     name,
			Provider: models.ScreeningProviderOpenSanctions,
			Filters: models.ScreeningConfigFilters{
				Sanctions: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{"ds1"}},
			},
		}
	}

	// Runs the job of one config on the delta file, and returns the number of entries it screened.
	runJob := func(config models.ContinuousScreeningConfig) int {
		updateJobId := uuid.New()
		screened := 0

		repo := new(mocks.ContinuousScreeningRepository)
		repo.On("GetEnrichedContinuousScreeningUpdateJob", mock.Anything, mock.Anything, updateJobId).
			Return(models.EnrichedContinuousScreeningUpdateJob{
				ContinuousScreeningUpdateJob: models.ContinuousScreeningUpdateJob{Id: updateJobId, OrgId: orgId},
				Config:                       config,
			}, nil)
		repo.On("GetOrganizationById", mock.Anything, mock.Anything, orgId).Return(models.Organization{}, nil)
		repo.On("GetContinuousScreeningJobOffset", mock.Anything, mock.Anything, updateJobId).
			Return((*models.ContinuousScreeningJobOffset)(nil), nil)
		repo.On("UpdateContinuousScreeningUpdateJob", mock.Anything, mock.Anything, updateJobId, mock.Anything).Return(nil)
		repo.On("SearchScreeningMatchWhitelistByIds", mock.Anything, mock.Anything, orgId, mock.Anything, mock.Anything).
			Return([]models.ScreeningWhitelist{}, nil)
		repo.On("InsertContinuousScreening", mock.Anything, mock.Anything, mock.Anything).
			Run(func(mock.Arguments) { screened++ }).
			Return(models.ContinuousScreeningWithMatches{}, nil)

		blobRepo := new(mocks.MockBlobRepository)
		blobRepo.On("GetBlob", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(models.Blob{ReadCloser: deltaFileReader{bytes.NewReader(deltaFile)}}, nil)

		executorFactory := executor_factory.NewExecutorFactoryStub()
		worker := NewApplyDeltaFileWorker(executorFactory, executor_factory.NewTransactionFactoryStub(executorFactory),
			redisClient, repo, new(mocks.TaskQueueRepository), blobRepo, noHitScreeningProvider{orgId}, "",
			deltaFileUsecaseStub{}, repositories.OffloadedReadWriter{}, DeltaSearchRates{Production: 1000, NonProduction: 1000})

		require.NoError(t, worker.Work(context.Background(), &river.Job[models.ContinuousScreeningApplyDeltaFileArgs]{
			JobRow: &rivertype.JobRow{},
			Args:   models.ContinuousScreeningApplyDeltaFileArgs{OrgId: orgId, UpdateId: updateJobId},
		}))

		return screened
	}

	sanctions, customList := newConfig("sanctions"), newConfig("custom list")

	assert.Equal(t, 1, runJob(sanctions))
	assert.Equal(t, 1, runJob(customList), "the entry was only processed for the other config")
	assert.Equal(t, 0, runJob(sanctions), "the entry was already processed for this config")

	// Editing a config creates a new row: new ID, same stable ID.
	sanctions.Id = uuid.New()
	assert.Equal(t, 0, runJob(sanctions), "the entry was already processed before the config was edited")
}

// isMissingScopeError must see through wrapping, since the search error is wrapped before it reaches the switch.
func TestIsMissingScopeError(t *testing.T) {
	scoped404 := &screening.HTTPError{StatusCode: http.StatusNotFound, Scope: "marble_org_abc"}
	assert.True(t, isMissingScopeError(errors.Wrap(scoped404, "could not search")))

	scoped503 := &screening.HTTPError{StatusCode: http.StatusServiceUnavailable, Scope: "marble_org_abc"}
	assert.False(t, isMissingScopeError(errors.Wrap(scoped503, "could not search")))
}

func TestHandleMissingIndex(t *testing.T) {
	missingIndex := &screening.HTTPError{StatusCode: http.StatusNotFound, Scope: "marble_org_abc"}
	fullFile := &models.ContinuousScreeningDatasetFile{Version: "20260101000000-001"}

	tcs := []struct {
		name           string
		fullFile       *models.ContinuousScreeningDatasetFile
		jobAge         time.Duration
		expectedStatus *models.ContinuousScreeningUpdateJobStatus // nil when the job must be left as is
		expectedErr    error
	}{
		{"no file: nothing to screen, skipped", nil, time.Minute,
			utils.Ptr(models.ContinuousScreeningUpdateJobStatusSkipped), nil},
		{"file without index: waits for the index", fullFile, time.Minute,
			nil, river.JobSnooze(MissingIndexSnoozeDelay)},
		{"index missing for too long: failed", fullFile, MissingIndexMaxWait + time.Minute,
			utils.Ptr(models.ContinuousScreeningUpdateJobStatusFailed), nil},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			job := &river.Job[models.ContinuousScreeningApplyDeltaFileArgs]{
				JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10, CreatedAt: time.Now().Add(-tc.jobAge)},
				Args:   models.ContinuousScreeningApplyDeltaFileArgs{OrgId: uuid.New(), UpdateId: uuid.New()},
			}
			repo := new(mocks.ContinuousScreeningRepository)
			repo.On("GetContinuousScreeningLatestDatasetFileByOrgId", mock.Anything, mock.Anything,
				job.Args.OrgId, models.ContinuousScreeningDatasetFileTypeFull).Return(tc.fullFile, nil)
			if tc.expectedStatus != nil {
				repo.On("UpdateContinuousScreeningUpdateJob", mock.Anything, mock.Anything,
					job.Args.UpdateId, *tc.expectedStatus).Return(nil)
			}
			if tc.expectedStatus != nil && *tc.expectedStatus == models.ContinuousScreeningUpdateJobStatusFailed {
				repo.On("CreateContinuousScreeningJobError", mock.Anything, mock.Anything, mock.Anything).Return(nil)
			}

			worker := &ApplyDeltaFileWorker{repository: repo}
			err := worker.handleMissingIndex(context.Background(), nil, job, missingIndex)

			assert.Equal(t, tc.expectedErr, err)
			repo.AssertExpectations(t)
		})
	}
}

// Motiva answers a search on an organization it knows but has not indexed yet with an empty result, not a 404:
// the job must wait for the index instead of completing without having screened anything.
func TestWork_KnownOrgWithoutIndex_WaitsWithoutSearching(t *testing.T) {
	ctx := context.Background()
	job := &river.Job[models.ContinuousScreeningApplyDeltaFileArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10, CreatedAt: time.Now()},
		Args:   models.ContinuousScreeningApplyDeltaFileArgs{OrgId: uuid.New(), UpdateId: uuid.New()},
	}
	datasetName := orgCustomDatasetName(job.Args.OrgId)

	repo := new(mocks.ContinuousScreeningRepository)
	repo.On("GetEnrichedContinuousScreeningUpdateJob", mock.Anything, mock.Anything, job.Args.UpdateId).
		Return(models.EnrichedContinuousScreeningUpdateJob{}, nil)
	repo.On("GetContinuousScreeningLatestDatasetFileByOrgId", mock.Anything, mock.Anything,
		job.Args.OrgId, models.ContinuousScreeningDatasetFileTypeFull).
		Return(&models.ContinuousScreeningDatasetFile{Version: "20260101000000-001"}, nil)
	// Listed in the catalog, but without an index version. Search is not mocked: calling it would panic.
	provider := new(mocks.OpenSanctionsRepository)
	provider.On("GetRawCatalog", mock.Anything, models.ScreeningProviderOpenSanctions).
		Return(models.OpenSanctionsRawCatalog{Datasets: map[string]models.OpenSanctionsRawDataset{
			datasetName: {Name: datasetName, Version: "20260101000000-001"},
		}}, nil)

	worker := &ApplyDeltaFileWorker{
		executorFactory:   executor_factory.NewExecutorFactoryStub(),
		repository:        repo,
		screeningProvider: provider,
		usecase:           deltaFileUsecaseStub{},
	}

	assert.Equal(t, river.JobSnooze(MissingIndexSnoozeDelay), worker.Work(ctx, job))
	provider.AssertExpectations(t)
	repo.AssertExpectations(t)
}

func TestWork_CatalogUnavailable_WaitsWithoutFailing(t *testing.T) {
	job := &river.Job[models.ContinuousScreeningApplyDeltaFileArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 10, CreatedAt: time.Now()},
		Args:   models.ContinuousScreeningApplyDeltaFileArgs{OrgId: uuid.New(), UpdateId: uuid.New()},
	}

	repo := new(mocks.ContinuousScreeningRepository)
	repo.On("GetEnrichedContinuousScreeningUpdateJob", mock.Anything, mock.Anything, job.Args.UpdateId).
		Return(models.EnrichedContinuousScreeningUpdateJob{}, nil)
	provider := new(mocks.OpenSanctionsRepository)
	provider.On("GetRawCatalog", mock.Anything, models.ScreeningProviderOpenSanctions).
		Return(models.OpenSanctionsRawCatalog{}, &screening.HTTPError{StatusCode: http.StatusServiceUnavailable})

	worker := &ApplyDeltaFileWorker{
		executorFactory:   executor_factory.NewExecutorFactoryStub(),
		repository:        repo,
		screeningProvider: provider,
		usecase:           deltaFileUsecaseStub{},
	}

	assert.Equal(t, river.JobSnooze(TransientErrorSnoozeDelay), worker.Work(context.Background(), job))
}
