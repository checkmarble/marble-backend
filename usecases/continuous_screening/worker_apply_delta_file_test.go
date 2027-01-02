package continuous_screening

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/alicebob/miniredis/v2"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/httpmodels"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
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

type noHitScreeningProvider struct{}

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
			redisClient, repo, nil, new(mocks.TaskQueueRepository), blobRepo, noHitScreeningProvider{}, "",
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

// indexedCustomers is the organization's index, from the best to the worst match. Like the screening API, it
// removes the excluded entities before it applies the limit, and is partial when the limit leaves matches out.
type indexedCustomers []models.ScreeningMatch

func (customers indexedCustomers) Search(
	_ context.Context, _ models.ScreeningProvider, query models.OpenSanctionsQuery,
) (models.ScreeningRawSearchResponseWithMatches, error) {
	var found []models.ScreeningMatch
	for _, customer := range customers {
		if !slices.Contains(query.WhitelistedEntityIds, customer.EntityId) {
			found = append(found, customer)
		}
	}
	matches := found[:min(len(found), query.OrgConfig.MatchLimit)]

	return models.ScreeningRawSearchResponseWithMatches{
		Matches: matches,
		Count:   len(matches),
		Partial: len(found) > len(matches),
	}, nil
}

func indexedCustomer(objectType, objectId string, score float64) models.ScreeningMatch {
	metadata, _ := json.Marshal(models.EntityNoteMetadata{ObjectType: objectType, ObjectId: objectId})
	// The customer's own notes come before the metadata and may be JSON, even with the same keys.
	payload, _ := json.Marshal(map[string]any{
		"properties": map[string][]string{"notes": {
			`{"vip": true}`, `{"object_type": "person", "object_id": "someone_else"}`, string(metadata),
		}},
	})

	return models.ScreeningMatch{
		EntityId: pure_utils.MarbleEntityIdBuilder(objectType, objectId),
		Score:    score,
		Payload:  payload,
	}
}

type deltaFile struct {
	*strings.Reader
}

func (deltaFile) Close() error { return nil }

type deltaWorkerUsecase struct {
	*mocks.ContinuousScreeningUsecase
}

func (deltaWorkerUsecase) AdaptLegacyDatasets(
	_ context.Context, config models.ContinuousScreeningConfig,
) (models.ContinuousScreeningConfig, error) {
	return config, nil
}

// Two configs use the same list. When a record is added to it, each config must only open a case for the
// customers it monitors, although all customers are in the same index.
func TestWork_OnlyMatchesCustomersMonitoredByTheConfig(t *testing.T) {
	configA, configB := uuid.New(), uuid.New()

	type expectation struct {
		entityIds []string
		partial   bool
	}

	tests := []struct {
		name       string
		matchLimit int
		index      indexedCustomers
		monitored  []models.ContinuousScreeningMonitoredObject
		expected   map[uuid.UUID]expectation
	}{
		{
			name:       "customer monitored by one config",
			matchLimit: 10,
			index:      indexedCustomers{indexedCustomer("person", "paul", 0.9)},
			monitored: []models.ContinuousScreeningMonitoredObject{
				{ObjectType: "person", ObjectId: "paul", ConfigStableId: configA},
			},
			expected: map[uuid.UUID]expectation{
				configA: {entityIds: []string{"marble_person_paul"}},
				configB: {},
			},
		},
		{
			name:       "customer monitored by both configs",
			matchLimit: 10,
			index:      indexedCustomers{indexedCustomer("person", "paul", 0.9)},
			monitored: []models.ContinuousScreeningMonitoredObject{
				{ObjectType: "person", ObjectId: "paul", ConfigStableId: configA},
				{ObjectType: "person", ObjectId: "paul", ConfigStableId: configB},
			},
			expected: map[uuid.UUID]expectation{
				configA: {entityIds: []string{"marble_person_paul"}},
				configB: {entityIds: []string{"marble_person_paul"}},
			},
		},
		{
			name:       "same object id in two object types",
			matchLimit: 10,
			index: indexedCustomers{
				indexedCustomer("person", "1", 0.9),
				indexedCustomer("company", "1", 0.8),
			},
			monitored: []models.ContinuousScreeningMonitoredObject{
				{ObjectType: "person", ObjectId: "1", ConfigStableId: configA},
				{ObjectType: "company", ObjectId: "1", ConfigStableId: configB},
			},
			expected: map[uuid.UUID]expectation{
				configA: {entityIds: []string{"marble_person_1"}},
				configB: {entityIds: []string{"marble_company_1"}},
			},
		},
		{
			// The customers of config A fill the match limit several times before the one of config B.
			name:       "customers of another config do not take the places of the config's own",
			matchLimit: 2,
			index: indexedCustomers{
				indexedCustomer("person", "a1", 0.95),
				indexedCustomer("person", "a2", 0.94),
				indexedCustomer("person", "a3", 0.93),
				indexedCustomer("person", "a4", 0.92),
				indexedCustomer("person", "b1", 0.91),
			},
			monitored: []models.ContinuousScreeningMonitoredObject{
				{ObjectType: "person", ObjectId: "a1", ConfigStableId: configA},
				{ObjectType: "person", ObjectId: "a2", ConfigStableId: configA},
				{ObjectType: "person", ObjectId: "a3", ConfigStableId: configA},
				{ObjectType: "person", ObjectId: "a4", ConfigStableId: configA},
				{ObjectType: "person", ObjectId: "b1", ConfigStableId: configB},
			},
			expected: map[uuid.UUID]expectation{
				configA: {entityIds: []string{"marble_person_a1", "marble_person_a2"}, partial: true},
				configB: {entityIds: []string{"marble_person_b1"}},
			},
		},
		{
			// The second search returns more matches than there are places left.
			name:       "the match limit applies to the config's own customers",
			matchLimit: 2,
			index: indexedCustomers{
				indexedCustomer("person", "a1", 0.95),
				indexedCustomer("person", "b1", 0.94),
				indexedCustomer("person", "b2", 0.93),
				indexedCustomer("person", "b3", 0.92),
			},
			monitored: []models.ContinuousScreeningMonitoredObject{
				{ObjectType: "person", ObjectId: "a1", ConfigStableId: configA},
				{ObjectType: "person", ObjectId: "b1", ConfigStableId: configB},
				{ObjectType: "person", ObjectId: "b2", ConfigStableId: configB},
				{ObjectType: "person", ObjectId: "b3", ConfigStableId: configB},
			},
			expected: map[uuid.UUID]expectation{
				configB: {entityIds: []string{"marble_person_b1", "marble_person_b2"}, partial: true},
			},
		},
	}

	for _, tt := range tests {
		for configStableId, expected := range tt.expected {
			configName := map[uuid.UUID]string{configA: "config A", configB: "config B"}[configStableId]

			t.Run(fmt.Sprintf("%s/%s", tt.name, configName), func(t *testing.T) {
				screening, cases := runDeltaFileJob(t, configStableId, tt.matchLimit, tt.index, tt.monitored)

				assert.Equal(t, expected.entityIds, entityIdsOf(screening.Matches))
				assert.Equal(t, len(expected.entityIds), screening.NumberOfMatches)
				assert.Equal(t, expected.partial, screening.Partial)
				if len(expected.entityIds) == 0 {
					assert.Equal(t, models.ScreeningStatusNoHit, screening.Status)
					assert.Zero(t, cases)
				} else {
					assert.Equal(t, models.ScreeningStatusInReview, screening.Status)
					assert.Equal(t, 1, cases)
				}
			})
		}
	}
}

// Searching again is useless when the first search already returned every match.
func TestSearchCustomersOfConfig_StopsWhenAllMatchesWereReturned(t *testing.T) {
	index := indexedCustomers{indexedCustomer("person", "paul", 0.9)}
	clientDbRepo := new(mocks.ContinuousScreeningClientDbRepository)
	clientDbRepo.On("ListMonitoredObjectsByObjectIds", mock.Anything, mock.Anything, "person", []string{"paul"}).
		Return([]models.ContinuousScreeningMonitoredObject{
			{ObjectType: "person", ObjectId: "paul", ConfigStableId: uuid.New()},
		}, nil)
	searches := 0

	result, err := searchCustomersOfConfig(context.Background(), nil, clientDbRepo, uuid.New(),
		models.OpenSanctionsQuery{OrgConfig: models.OrganizationOpenSanctionsConfig{MatchLimit: 10}},
		func(query models.OpenSanctionsQuery) (models.ScreeningRawSearchResponseWithMatches, error) {
			searches++
			return index.Search(context.Background(), models.ScreeningProviderOpenSanctions, query)
		})

	require.NoError(t, err)
	assert.Empty(t, result.Matches)
	assert.False(t, result.Partial)
	assert.Equal(t, 1, searches)
}

type failingClientDbFactory struct {
	executor_factory.ExecutorFactoryStub
}

func (failingClientDbFactory) NewClientDbExecutor(context.Context, uuid.UUID) (repositories.Executor, error) {
	return nil, assert.AnError
}

func TestWork_RecordsFailureWhenClientDbIsUnavailable(t *testing.T) {
	orgId, updateId := uuid.New(), uuid.New()
	repo := new(mocks.ContinuousScreeningRepository)
	repo.On("GetOrganizationById", mock.Anything, mock.Anything, orgId).Return(models.Organization{}, nil)
	repo.On("GetEnrichedContinuousScreeningUpdateJob", mock.Anything, mock.Anything, updateId).
		Return(models.EnrichedContinuousScreeningUpdateJob{
			ContinuousScreeningUpdateJob: models.ContinuousScreeningUpdateJob{Id: updateId, OrgId: orgId},
		}, nil)
	repo.On("GetContinuousScreeningJobOffset", mock.Anything, mock.Anything, updateId).
		Return((*models.ContinuousScreeningJobOffset)(nil), nil)
	repo.On("UpdateContinuousScreeningUpdateJob", mock.Anything, mock.Anything, updateId,
		models.ContinuousScreeningUpdateJobStatusProcessing).Return(nil).Once()
	repo.On("CreateContinuousScreeningJobError", mock.Anything, mock.Anything, mock.Anything).Return(nil).Once()
	repo.On("UpdateContinuousScreeningUpdateJob", mock.Anything, mock.Anything, updateId,
		models.ContinuousScreeningUpdateJobStatusFailed).Return(nil).Once()
	blobRepo := new(mocks.MockBlobRepository)
	blobRepo.On("GetBlob", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(models.Blob{ReadCloser: deltaFile{strings.NewReader("")}}, nil)
	usecase := new(mocks.ContinuousScreeningUsecase)
	usecase.On("CheckFeatureAccess", mock.Anything, orgId).Return(nil)

	executorFactory := executor_factory.NewExecutorFactoryStub()
	worker := NewApplyDeltaFileWorker(failingClientDbFactory{executorFactory},
		executor_factory.NewTransactionFactoryStub(executorFactory), nil, repo, nil, nil, blobRepo, nil, "",
		deltaWorkerUsecase{usecase}, repositories.OffloadedReadWriter{}, DeltaSearchRates{Production: 1, NonProduction: 1})

	err := worker.Work(context.Background(), &river.Job[models.ContinuousScreeningApplyDeltaFileArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1},
		Args:   models.ContinuousScreeningApplyDeltaFileArgs{OrgId: orgId, UpdateId: updateId},
	})

	require.ErrorIs(t, err, assert.AnError)
	repo.AssertExpectations(t)
}

func entityIdsOf(matches []models.ScreeningMatch) (ids []string) {
	for _, match := range matches {
		ids = append(ids, match.EntityId)
	}
	return ids
}

// runDeltaFileJob applies a delta file that adds one record to the list used by the config, and returns the
// stored screening and the number of cases opened.
func runDeltaFileJob(
	t *testing.T,
	configStableId uuid.UUID,
	matchLimit int,
	index indexedCustomers,
	monitored []models.ContinuousScreeningMonitoredObject,
) (models.ScreeningWithMatches, int) {
	t.Helper()
	orgId := uuid.New()
	updateJob := models.EnrichedContinuousScreeningUpdateJob{
		ContinuousScreeningUpdateJob: models.ContinuousScreeningUpdateJob{Id: uuid.New(), OrgId: orgId},
		Config: models.ContinuousScreeningConfig{
			Id:          uuid.New(),
			StableId:    configStableId,
			OrgId:       orgId,
			Provider:    models.ScreeningProviderOpenSanctions,
			ObjectTypes: []string{"person", "company"},
			MatchLimit:  matchLimit,
			Filters: models.ScreeningConfigFilters{
				Sanctions: &models.ScreeningConfigFilter{Enabled: true, Datasets: []string{"list"}},
			},
		},
	}

	repo := new(mocks.ContinuousScreeningRepository)
	repo.On("GetOrganizationById", mock.Anything, mock.Anything, orgId).Return(models.Organization{}, nil)
	repo.On("GetEnrichedContinuousScreeningUpdateJob", mock.Anything, mock.Anything, updateJob.Id).Return(updateJob, nil)
	repo.On("UpdateContinuousScreeningUpdateJob", mock.Anything, mock.Anything, updateJob.Id, mock.Anything).Return(nil)
	repo.On("GetContinuousScreeningJobOffset", mock.Anything, mock.Anything, updateJob.Id).
		Return((*models.ContinuousScreeningJobOffset)(nil), nil)
	repo.On("SearchScreeningMatchWhitelistByIds", mock.Anything, mock.Anything, orgId, mock.Anything, mock.Anything).
		Return([]models.ScreeningWhitelist{}, nil)
	var stored []models.CreateContinuousScreening
	repo.On("InsertContinuousScreening", mock.Anything, mock.Anything, mock.Anything).
		Run(func(args mock.Arguments) {
			stored = append(stored, args.Get(2).(models.CreateContinuousScreening))
		}).
		Return(models.ContinuousScreeningWithMatches{}, nil)

	clientDbRepo := new(mocks.ContinuousScreeningClientDbRepository)
	for _, objectType := range updateJob.Config.ObjectTypes {
		clientDbRepo.On("ListMonitoredObjectsByObjectIds", mock.Anything, mock.Anything, objectType, mock.Anything).
			Return(slices.DeleteFunc(slices.Clone(monitored), func(o models.ContinuousScreeningMonitoredObject) bool {
				return o.ObjectType != objectType
			}), nil)
	}

	blobRepo := new(mocks.MockBlobRepository)
	blobRepo.On("GetBlob", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(models.Blob{
		ReadCloser: deltaFile{strings.NewReader(
			`{"op": "ADD", "entity": {"id": "paul", "caption": "Paul", "schema": "Person", "datasets": ["list"], "properties": {"name": ["Paul"]}}}`)},
	}, nil)

	usecase := new(mocks.ContinuousScreeningUsecase)
	usecase.On("CheckFeatureAccess", mock.Anything, orgId).Return(nil)
	usecase.On("HandleCaseCreation", mock.Anything, mock.Anything, mock.Anything, "Paul", mock.Anything).
		Return(models.Case{}, nil)

	taskQueueRepo := new(mocks.TaskQueueRepository)
	taskQueueRepo.On("EnqueueContinuousScreeningMatchEnrichmentTask", mock.Anything, mock.Anything, orgId, mock.Anything).
		Return(nil)

	executorFactory := executor_factory.NewExecutorFactoryStub()
	worker := NewApplyDeltaFileWorker(
		executorFactory,
		executor_factory.NewTransactionFactoryStub(executorFactory),
		nil,
		repo,
		clientDbRepo,
		taskQueueRepo,
		blobRepo,
		index,
		"",
		deltaWorkerUsecase{usecase},
		repositories.OffloadedReadWriter{},
		DeltaSearchRates{Production: 1000, NonProduction: 1000},
	)

	require.NoError(t, worker.Work(context.Background(), &river.Job[models.ContinuousScreeningApplyDeltaFileArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1},
		Args:   models.ContinuousScreeningApplyDeltaFileArgs{OrgId: orgId, UpdateId: updateJob.Id},
	}))
	require.Len(t, stored, 1)

	cases := 0
	for _, call := range usecase.Calls {
		if call.Method == "HandleCaseCreation" {
			cases++
		}
	}
	return stored[0].Screening, cases
}
