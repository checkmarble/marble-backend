package mocks

import (
	"context"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

type ScenarioIterationWriteRepository struct {
	mock.Mock
}

func (s *ScenarioIterationWriteRepository) CreateScenarioIterationAndRules(
	ctx context.Context,
	exec repositories.Executor, organizationId uuid.UUID, scenarioIteration models.CreateScenarioIterationInput,
) (models.ScenarioIteration, error) {
	args := s.Called(ctx, exec, organizationId, scenarioIteration)
	return args.Get(0).(models.ScenarioIteration), args.Error(1)
}

func (s *ScenarioIterationWriteRepository) UpdateScenarioIteration(ctx context.Context, exec repositories.Executor,
	scenarioIteration models.UpdateScenarioIterationInput,
) (models.ScenarioIteration, error) {
	args := s.Called(ctx, exec, scenarioIteration)
	return args.Get(0).(models.ScenarioIteration), args.Error(1)
}

func (s *ScenarioIterationWriteRepository) CommitScenarioIterationVersion(ctx context.Context,
	exec repositories.Executor, scenarioIterationId string, input models.CommitScenarioIterationInput,
) error {
	args := s.Called(ctx, exec, scenarioIterationId, input)
	return args.Error(0)
}

func (s *ScenarioIterationWriteRepository) DeleteScenarioIteration(ctx context.Context, exec repositories.Executor, scenarioIterationId string) error {
	args := s.Called(ctx, exec, scenarioIterationId)
	return args.Error(0)
}
