package usecases

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/scenarios"
	"github.com/checkmarble/marble-backend/utils"
)

// fakeScenarioFetcherRepository serves a single scenario and iteration to a scenarios.ScenarioFetcher.
type fakeScenarioFetcherRepository struct {
	scenarios.ScenarioFetcherRepository

	scenario  models.Scenario
	iteration models.ScenarioIteration
}

func (r fakeScenarioFetcherRepository) GetScenarioIteration(context.Context,
	repositories.Executor, string,
) (models.ScenarioIteration, error) {
	return r.iteration, nil
}

func (r fakeScenarioFetcherRepository) ListScreeningConfigs(context.Context,
	repositories.Executor, string, bool,
) ([]models.ScreeningConfig, error) {
	return nil, nil
}

func (r fakeScenarioFetcherRepository) GetOrganizationById(context.Context,
	repositories.Executor, uuid.UUID,
) (models.Organization, error) {
	return models.Organization{}, nil
}

func (r fakeScenarioFetcherRepository) GetScenarioById(context.Context,
	repositories.Executor, string, models.ScreeningProvider,
) (models.Scenario, error) {
	return r.scenario, nil
}

type validScenarioIteration struct{}

func (validScenarioIteration) Validate(context.Context, models.ScenarioAndIteration) models.ScenarioValidation {
	return models.ScenarioValidation{}
}

func TestNormalizeVersionNote(t *testing.T) {
	maxLength := models.ScenarioIterationVersionNoteMaxLength

	tests := []struct {
		name     string
		note     *string
		expected *string
		err      error
	}{
		{name: "no note", note: nil, expected: nil},
		{name: "blank note", note: utils.Ptr(" \n\t "), expected: nil},
		{name: "trimmed", note: utils.Ptr("  line 1\nline 2  "), expected: utils.Ptr("line 1\nline 2")},
		// The limit counts characters, not bytes.
		{
			name:     "multi-byte note at the maximum",
			note:     utils.Ptr(strings.Repeat("é", maxLength)),
			expected: utils.Ptr(strings.Repeat("é", maxLength)),
		},
		{name: "over the maximum", note: utils.Ptr(strings.Repeat("a", maxLength+1)), err: models.BadParameterError},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			note, err := normalizeVersionNote(test.note)
			if test.err != nil {
				assert.ErrorIs(t, err, test.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.expected, note)
		})
	}
}

func TestCommitScenarioIterationVersion(t *testing.T) {
	const iterationId = "iteration_id"
	userId := "11111111-1111-1111-1111-111111111111"
	scenario := models.Scenario{
		Id:             "22222222-2222-2222-2222-222222222222",
		OrganizationId: uuid.MustParse("33333333-3333-3333-3333-333333333333"),
	}
	previousVersion := 2

	tests := []struct {
		name         string
		version      *int
		versionNote  *string
		actingUserId *string
		committed    *models.CommitScenarioIterationInput
		err          error
	}{
		{
			name:         "by a user, with a note",
			versionNote:  utils.Ptr(" note "),
			actingUserId: &userId,
			committed:    &models.CommitScenarioIterationInput{Version: 3, VersionNote: utils.Ptr("note"), CommittedBy: &userId},
		},
		{
			name:      "with an API key",
			committed: &models.CommitScenarioIterationInput{Version: 3},
		},
		{
			// A committed version's note can't be replaced by committing it again.
			name:        "already committed",
			version:     &previousVersion,
			versionNote: utils.Ptr("new note"),
			err:         models.ErrScenarioIterationNotDraft,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			transaction := new(mocks.Transaction)
			transactionFactory := &mocks.TransactionFactory{TxMock: transaction}
			transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)

			iteration := models.ScenarioIteration{Id: iterationId, ScenarioId: scenario.Id, Version: test.version}
			enforceSecurity := new(mocks.EnforceSecurity)
			enforceSecurity.On("UpdateScenario", scenario).Return(nil)
			enforceSecurity.On("UserId").Return(test.actingUserId)

			repository := new(mocks.ScenarioIterationReadWriterRepository)
			if test.committed != nil {
				repository.ScenarioIterationReadRepository.
					On("ListScenarioIterations", transaction, scenario.OrganizationId, mock.Anything).
					Return([]models.ScenarioIteration{{Version: &previousVersion}, iteration}, nil)
				repository.ScenarioIterationWriteRepository.
					On("CommitScenarioIterationVersion", ctx, transaction, iterationId, *test.committed).Return(nil)
				repository.ScenarioIterationReadRepository.
					On("GetScenarioIteration", ctx, transaction, iterationId).Return(iteration, nil)
			}

			usecase := ScenarioIterationUsecase{
				repository:      repository,
				enforceSecurity: enforceSecurity,
				scenarioFetcher: scenarios.ScenarioFetcher{
					Repository: fakeScenarioFetcherRepository{scenario: scenario, iteration: iteration},
				},
				validateScenarioIteration: validScenarioIteration{},
				transactionFactory:        transactionFactory,
			}

			_, err := usecase.CommitScenarioIterationVersion(ctx, iterationId, test.versionNote)

			if test.err != nil {
				assert.ErrorIs(t, err, test.err)
			} else {
				require.NoError(t, err)
			}
			repository.ScenarioIterationReadRepository.AssertExpectations(t)
			repository.ScenarioIterationWriteRepository.AssertExpectations(t)
		})
	}
}

func TestCreateDraftFromScenarioIteration_keeps_stable_ids(t *testing.T) {
	ctx := context.Background()
	organizationId := uuid.MustParse("33333333-3333-3333-3333-333333333333")
	version := 1
	source := models.ScenarioIteration{
		Id:             "source_id",
		OrganizationId: organizationId,
		ScenarioId:     "22222222-2222-2222-2222-222222222222",
		Version:        &version,
		Rules:          []models.Rule{{Id: "rule_id", StableRuleId: "stable_rule_id"}},
	}

	transaction := new(mocks.Transaction)
	transactionFactory := &mocks.TransactionFactory{TxMock: transaction}
	transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)

	enforceSecurity := new(mocks.EnforceSecurity)
	enforceSecurity.On("CreateScenario", organizationId).Return(nil)
	enforceSecurity.On("ReadOrganization", organizationId).Return(nil)

	repository := new(mocks.ScenarioIterationReadWriterRepository)
	repository.ScenarioIterationReadRepository.
		On("GetScenarioIteration", ctx, transaction, source.Id).Return(source, nil)
	repository.ScenarioIterationReadRepository.
		On("ListScenarioIterations", transaction, organizationId, mock.Anything).
		Return([]models.ScenarioIteration{source}, nil)
	repository.ScenarioIterationWriteRepository.
		On("CreateScenarioIterationAndRules", ctx, transaction, organizationId,
			mock.MatchedBy(func(input models.CreateScenarioIterationInput) bool {
				return len(input.Body.Rules) == 1 && input.Body.Rules[0].StableRuleId == "stable_rule_id"
			})).
		Return(models.ScenarioIteration{Id: "draft_id"}, nil)

	screeningConfigRepository := new(mocks.ScreeningConfigRepository)
	screeningConfigRepository.On("ListScreeningConfigs", ctx, transaction, source.Id, false).
		Return([]models.ScreeningConfig{{Id: "config_id", StableId: "stable_config_id"}}, nil)
	screeningConfigRepository.On("CreateScreeningConfig", ctx, transaction, "draft_id",
		mock.MatchedBy(func(input models.UpdateScreeningConfigInput) bool {
			return input.StableId != nil && *input.StableId == "stable_config_id"
		})).
		Return(models.ScreeningConfig{}, nil)

	usecase := ScenarioIterationUsecase{
		repository:                repository,
		screeningConfigRepository: screeningConfigRepository,
		enforceSecurity:           enforceSecurity,
		transactionFactory:        transactionFactory,
	}

	_, err := usecase.CreateDraftFromScenarioIteration(ctx, organizationId, source.Id)
	require.NoError(t, err)

	repository.ScenarioIterationWriteRepository.AssertExpectations(t)
	screeningConfigRepository.AssertExpectations(t)
}
