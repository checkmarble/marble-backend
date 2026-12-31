package scenarios

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
)

func TestScenarioPublisher_PublishOrUnpublishIteration_unpublish_nominal(t *testing.T) {
	Iteration := models.ScenarioIteration{
		Id: pure_utils.NewId().String(),
	}

	scenario := models.Scenario{
		OrganizationId: pure_utils.NewId(),
		Id:             pure_utils.NewId().String(),
		LiveVersionID:  utils.Ptr(Iteration.Id),
	}

	scenarioAndIteration := models.ScenarioAndIteration{
		Scenario:  scenario,
		Iteration: Iteration,
	}

	publishedBy := "user_id"
	createScenarioInput := models.CreateScenarioPublicationInput{
		OrganizationId:      scenarioAndIteration.Scenario.OrganizationId,
		ScenarioId:          scenarioAndIteration.Scenario.Id,
		ScenarioIterationId: *scenarioAndIteration.Scenario.LiveVersionID,
		PublicationAction:   models.Unpublish,
		PublishedBy:         &publishedBy,
	}

	scenarioPublication := models.ScenarioPublication{
		Id:                  pure_utils.NewId().String(),
		OrganizationId:      pure_utils.NewId(),
		ScenarioId:          pure_utils.NewId().String(),
		ScenarioIterationId: pure_utils.NewId().String(),
		PublicationAction:   0,
		CreatedAt:           time.Now(),
	}

	transaction := new(mocks.Transaction)
	ctx := context.Background()

	repo := new(mocks.ScenarioPublisherRepository)
	repo.On("UpdateScenarioLiveIterationId", ctx, transaction, scenarioAndIteration.Scenario.Id, (*string)(nil)).Return(nil)

	spr := new(mocks.ScenarioPublicationRepository)
	spr.On("CreateScenarioPublication", ctx, transaction, createScenarioInput, mock.MatchedBy(func(id string) bool {
		_, err := uuid.Parse(id)
		return err == nil
	})).Return(nil)

	spr.On("GetScenarioPublicationById", ctx, transaction, mock.MatchedBy(func(id string) bool {
		_, err := uuid.Parse(id)
		return err == nil
	})).Return(scenarioPublication, nil)

	str := new(mocks.ScenarioTestrunRepository)
	str.On("GetTestRunByLiveVersionID", ctx, transaction, mock.Anything).Return(nil, nil)
	publisher := ScenarioPublisher{
		Repository:                     repo,
		ScenarioPublicationsRepository: spr,
		ScenarioTestRunRepository:      str,
	}

	publications, err := publisher.PublishOrUnpublishIteration(
		ctx, transaction, scenarioAndIteration, models.Unpublish, &publishedBy)
	assert.NoError(t, err)
	assert.Equal(t, []models.ScenarioPublication{scenarioPublication}, publications)

	spr.AssertExpectations(t)
	repo.AssertExpectations(t)
}

func TestScenarioPublisher_PublishOrUnpublishIteration_unpublish_CreateScenarioPublication_error(t *testing.T) {
	Iteration := models.ScenarioIteration{
		Id: pure_utils.NewId().String(),
	}

	scenario := models.Scenario{
		OrganizationId: pure_utils.NewId(),
		Id:             pure_utils.NewId().String(),
		LiveVersionID:  utils.Ptr(Iteration.Id),
	}

	scenarioAndIteration := models.ScenarioAndIteration{
		Scenario:  scenario,
		Iteration: Iteration,
	}

	createScenarioInput := models.CreateScenarioPublicationInput{
		OrganizationId:      scenarioAndIteration.Scenario.OrganizationId,
		ScenarioId:          scenarioAndIteration.Scenario.Id,
		ScenarioIterationId: *scenarioAndIteration.Scenario.LiveVersionID,
		PublicationAction:   models.Unpublish,
	}

	transaction := new(mocks.Transaction)
	ctx := context.Background()

	spr := new(mocks.ScenarioPublicationRepository)
	spr.On("CreateScenarioPublication", ctx, transaction, createScenarioInput, mock.MatchedBy(func(id string) bool {
		_, err := uuid.Parse(id)
		return err == nil
	})).Return(assert.AnError)

	swr := new(mocks.ScenarioRepository)

	repo := new(mocks.ScenarioPublisherRepository)
	repo.On("UpdateScenarioLiveIterationId", ctx, transaction, scenarioAndIteration.Scenario.Id, (*string)(nil)).Return(nil)

	publisher := ScenarioPublisher{
		Repository:                     repo,
		ScenarioPublicationsRepository: spr,
	}

	_, err := publisher.PublishOrUnpublishIteration(context.Background(), transaction,
		scenarioAndIteration, models.Unpublish, nil)
	assert.Error(t, err)

	spr.AssertExpectations(t)
	swr.AssertExpectations(t)
}

type validScenarioIteration struct{}

func (validScenarioIteration) Validate(context.Context, models.ScenarioAndIteration) models.ScenarioValidation {
	return models.ScenarioValidation{}
}

func TestScenarioPublisher_PublishOrUnpublishIteration_publish_records_author(t *testing.T) {
	version := 2
	iteration := models.ScenarioIteration{Id: pure_utils.NewId().String(), Version: &version}
	previousLiveIterationId := pure_utils.NewId().String()
	scenario := models.Scenario{
		OrganizationId: pure_utils.NewId(),
		Id:             pure_utils.NewId().String(),
		LiveVersionID:  &previousLiveIterationId,
	}
	publishedBy := "user_id"

	transaction := new(mocks.Transaction)
	ctx := context.Background()
	isUuid := mock.MatchedBy(func(id string) bool {
		_, err := uuid.Parse(id)
		return err == nil
	})

	spr := new(mocks.ScenarioPublicationRepository)
	// Publishing unpublishes the previous live iteration, and both publications record the author.
	spr.On("CreateScenarioPublication", ctx, transaction, models.CreateScenarioPublicationInput{
		OrganizationId:      scenario.OrganizationId,
		ScenarioId:          scenario.Id,
		ScenarioIterationId: previousLiveIterationId,
		PublicationAction:   models.Unpublish,
		PublishedBy:         &publishedBy,
	}, isUuid).Return(nil).Once()
	spr.On("CreateScenarioPublication", ctx, transaction, models.CreateScenarioPublicationInput{
		OrganizationId:      scenario.OrganizationId,
		ScenarioId:          scenario.Id,
		ScenarioIterationId: iteration.Id,
		PublicationAction:   models.Publish,
		PublishedBy:         &publishedBy,
	}, isUuid).Return(nil).Once()
	spr.On("GetScenarioPublicationById", ctx, transaction, isUuid).Return(models.ScenarioPublication{}, nil)

	repo := new(mocks.ScenarioPublisherRepository)
	repo.On("UpdateScenarioLiveIterationId", ctx, transaction, scenario.Id, (*string)(nil)).Return(nil)
	repo.On("UpdateScenarioLiveIterationId", ctx, transaction, scenario.Id, &iteration.Id).Return(nil)

	str := new(mocks.ScenarioTestrunRepository)
	str.On("GetTestRunByLiveVersionID", ctx, transaction, mock.Anything).Return(nil, nil)

	publisher := ScenarioPublisher{
		Repository:                     repo,
		ValidateScenarioIteration:      validScenarioIteration{},
		ScenarioPublicationsRepository: spr,
		ScenarioTestRunRepository:      str,
	}

	_, err := publisher.PublishOrUnpublishIteration(ctx, transaction,
		models.ScenarioAndIteration{Scenario: scenario, Iteration: iteration}, models.Publish, &publishedBy)
	assert.NoError(t, err)

	spr.AssertExpectations(t)
	repo.AssertExpectations(t)
}
