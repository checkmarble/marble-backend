package continuous_screening

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
)

type ScreeningTestSuite struct {
	suite.Suite
	enforceSecurity              *mocks.EnforceSecurity
	repository                   *mocks.ContinuousScreeningRepository
	taskQueueRepository          *mocks.TaskQueueRepository
	clientDbRepository           *mocks.ContinuousScreeningClientDbRepository
	organizationSchemaRepository *mocks.OrganizationSchemaRepository
	ingestedDataReader           *mocks.IngestedDataReader
	ingestionUsecase             *mocks.ContinuousScreeningIngestionUsecase
	screeningProvider            *mocks.OpenSanctionsRepository
	caseEditor                   *mocks.CaseEditor
	objectRiskTag                *mocks.ObjectRiskTagWriter
	webhookEventsUsecase         *mocks.WebhookEventsUsecase
	executorFactory              executor_factory.ExecutorFactoryStub
	transactionFactory           executor_factory.TransactionFactoryStub

	ctx         context.Context
	orgId       uuid.UUID
	caseId      uuid.UUID
	matchId     uuid.UUID
	screeningId uuid.UUID
	userId      models.UserId
}

func (suite *ScreeningTestSuite) SetupTest() {
	suite.enforceSecurity = new(mocks.EnforceSecurity)
	suite.repository = new(mocks.ContinuousScreeningRepository)
	suite.taskQueueRepository = new(mocks.TaskQueueRepository)
	suite.clientDbRepository = new(mocks.ContinuousScreeningClientDbRepository)
	suite.organizationSchemaRepository = new(mocks.OrganizationSchemaRepository)
	suite.ingestedDataReader = new(mocks.IngestedDataReader)
	suite.ingestionUsecase = new(mocks.ContinuousScreeningIngestionUsecase)
	suite.screeningProvider = new(mocks.OpenSanctionsRepository)
	suite.caseEditor = new(mocks.CaseEditor)
	suite.objectRiskTag = new(mocks.ObjectRiskTagWriter)
	suite.webhookEventsUsecase = new(mocks.WebhookEventsUsecase)

	suite.executorFactory = executor_factory.NewExecutorFactoryStub()
	suite.transactionFactory = executor_factory.NewTransactionFactoryStub(suite.executorFactory)

	suite.ctx = context.Background()
	suite.orgId = uuid.MustParse("12345678-1234-1234-1234-123456789012")
	suite.caseId = pure_utils.NewId()
	suite.matchId = pure_utils.NewId()
	suite.screeningId = pure_utils.NewId()
	suite.userId = models.UserId("12345678-1234-1234-1234-123456789012")

	suite.repository.On("ListContinuousScreeningMatchCommentsByMatchIds", mock.Anything, mock.Anything,
		mock.Anything).Return([]models.ScreeningMatchComment{}, nil).Maybe()
}

func (suite *ScreeningTestSuite) makeUsecase() *ContinuousScreeningUsecase {
	return &ContinuousScreeningUsecase{
		executorFactory:              suite.executorFactory,
		transactionFactory:           suite.transactionFactory,
		enforceSecurity:              suite.enforceSecurity,
		enforceSecurityCase:          suite.enforceSecurity,
		enforceSecurityScreening:     suite.enforceSecurity,
		repository:                   suite.repository,
		taskQueueRepository:          suite.taskQueueRepository,
		clientDbRepository:           suite.clientDbRepository,
		organizationSchemaRepository: suite.organizationSchemaRepository,
		ingestedDataReader:           suite.ingestedDataReader,
		ingestionUsecase:             suite.ingestionUsecase,
		screeningProvider:            suite.screeningProvider,
		caseEditor:                   suite.caseEditor,
		inboxReader:                  suite.repository,
		objectRiskTagWriter:          suite.objectRiskTag,
		webhookEventsUsecase:         suite.webhookEventsUsecase,
	}
}

// makeOffloadedReader stores offloaded payloads in a temporary directory, like in production.
func (suite *ScreeningTestSuite) makeOffloadedReader() repositories.OffloadedReadWriter {
	return repositories.OffloadedReadWriter{
		Repository:                 repositories.NewMarbleDbRepository(0.3),
		BlobRepository:             repositories.NewBlobRepository(infra.GcpConfig{}),
		OffloadingBucketUrl:        "file://" + suite.T().TempDir(),
		ScreeningOffloadingEnabled: true,
	}
}

func (suite *ScreeningTestSuite) AssertExpectations() {
	t := suite.T()
	suite.enforceSecurity.AssertExpectations(t)
	suite.repository.AssertExpectations(t)
	suite.clientDbRepository.AssertExpectations(t)
	suite.organizationSchemaRepository.AssertExpectations(t)
	suite.ingestedDataReader.AssertExpectations(t)
	suite.ingestionUsecase.AssertExpectations(t)
	suite.screeningProvider.AssertExpectations(t)
	suite.caseEditor.AssertExpectations(t)
	suite.objectRiskTag.AssertExpectations(t)
	suite.webhookEventsUsecase.AssertExpectations(t)
}

func TestScreeningTestSuite(t *testing.T) {
	suite.Run(t, new(ScreeningTestSuite))
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_NotAttachedToCase() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:        suite.screeningId,
			OrgId:     suite.orgId,
			Status:    models.ScreeningStatusInReview,
			CaseId:    nil, // Not attached to a case
			IsPartial: false,
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "continuous screening is not in case")
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_LocksScreeningBeforeReading() {
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
	}
	lockErr := errors.New("lock timeout")

	// Mock expectations: the match and its screening are read only once the lock is held
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(lockErr)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.ErrorIs(err, lockErr)
	suite.repository.AssertNotCalled(suite.T(), "GetContinuousScreeningMatch", mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_MatchAlreadyReviewed() {
	// Setup: a colleague already marked this match, and another match keeps the screening in review
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	reviewedMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusNoHit,
		OpenSanctionEntityId:  "test-entity-id",
	}
	pendingMatch := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "other-entity-id",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:          suite.screeningId,
			OrgId:       suite.orgId,
			Status:      models.ScreeningStatusInReview,
			CaseId:      &suite.caseId,
			IsPartial:   false,
			TriggerType: models.ContinuousScreeningTriggerTypeDatasetUpdated,
		},
		Matches: []models.ContinuousScreeningMatch{reviewedMatch, pendingMatch},
	}

	// Mock expectations: nothing is read or written past the guard
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(reviewedMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.ErrorIs(err, models.UnprocessableEntityError)
	suite.Contains(err.Error(), "continuous screening match is not pending review")
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_ConfirmedHit_WithMultipleMatches() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id-1",
	}
	continuousScreeningMatch2 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id-2",
	}
	continuousScreeningMatch3 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id-3",
	}

	objectType := "test-object-type"
	objectId := "test-object-id"
	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:          suite.screeningId,
			OrgId:       suite.orgId,
			Status:      models.ScreeningStatusInReview,
			CaseId:      &suite.caseId,
			IsPartial:   false,
			TriggerType: models.ContinuousScreeningTriggerTypeObjectAdded,
			ObjectType:  &objectType,
			ObjectId:    &objectId,
		},
		Matches: []models.ContinuousScreeningMatch{
			continuousScreeningMatch1,
			continuousScreeningMatch2, continuousScreeningMatch3,
		},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusConfirmedHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusConfirmedHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusConfirmedHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatusByBatch", mock.Anything, mock.Anything,
		mock.MatchedBy(func(ids []uuid.UUID) bool {
			return len(ids) == 2
		}), models.ScreeningMatchStatusSkipped, mock.Anything).Return(
		[]models.ContinuousScreeningMatch{}, nil)
	suite.repository.On("BatchCreateCaseEvents", mock.Anything, mock.Anything,
		mock.MatchedBy(func(events []models.CreateCaseEventAttributes) bool {
			return len(events) == 2 &&
				events[0].OrgId == suite.orgId &&
				events[0].CaseId == suite.caseId.String() &&
				events[0].UserId != nil && *events[0].UserId == string(suite.userId) &&
				events[0].EventType == models.ScreeningMatchReviewed &&
				events[0].ResourceId != nil && *events[0].ResourceId ==
				continuousScreeningMatch2.Id.String() &&
				events[0].ResourceType != nil && *events[0].ResourceType ==
				models.ContinuousScreeningMatchResourceType &&
				events[0].NewValue != nil && *events[0].NewValue ==
				models.ScreeningMatchStatusSkipped.String() &&
				events[0].PreviousValue != nil && *events[0].PreviousValue ==
				continuousScreeningMatch2.Status.String() &&
				events[1].OrgId == suite.orgId &&
				events[1].CaseId == suite.caseId.String() &&
				events[1].UserId != nil && *events[1].UserId == string(suite.userId) &&
				events[1].EventType == models.ScreeningMatchReviewed &&
				events[1].ResourceId != nil && *events[1].ResourceId ==
				continuousScreeningMatch3.Id.String() &&
				events[1].ResourceType != nil && *events[1].ResourceType ==
				models.ContinuousScreeningMatchResourceType &&
				events[1].NewValue != nil && *events[1].NewValue ==
				models.ScreeningMatchStatusSkipped.String() &&
				events[1].PreviousValue != nil && *events[1].PreviousValue ==
				continuousScreeningMatch3.Status.String()
		})).Return([]models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_ConfirmedHit_WithSingleMatch() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id",
	}

	objectType := "test-object-type"
	objectId := "test-object-id"
	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:          suite.screeningId,
			OrgId:       suite.orgId,
			Status:      models.ScreeningStatusInReview,
			CaseId:      &suite.caseId,
			TriggerType: models.ContinuousScreeningTriggerTypeObjectAdded,
			ObjectType:  &objectType,
			ObjectId:    &objectId,
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch
	updatedMatch.Status = models.ScreeningMatchStatusConfirmedHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusConfirmedHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusConfirmedHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_ConfirmedHit_WithRiskTags() {
	// Setup - This test verifies that when a match is confirmed as a hit and contains
	// risk tags in its payload, the tags are extracted and written via objectRiskTag
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	// Payload with OpenSanctions topics that map to Marble risk topics, offloaded: the DB column is empty
	matchPayload := []byte(`{"properties": {"topics": ["sanctions", "pep"]}}`)
	offloadedReader := suite.makeOffloadedReader()
	suite.Require().NoError(offloadedReader.OffloadContinuousScreeningMatchPayload(
		suite.ctx, suite.orgId, suite.screeningId, suite.matchId, matchPayload))

	objectType := "test-object-type"
	objectId := "test-object-id"
	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:          suite.screeningId,
			OrgId:       suite.orgId,
			Status:      models.ScreeningStatusInReview,
			CaseId:      &suite.caseId,
			TriggerType: models.ContinuousScreeningTriggerTypeObjectAdded,
			ObjectType:  &objectType,
			ObjectId:    &objectId,
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch
	updatedMatch.Status = models.ScreeningMatchStatusConfirmedHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusConfirmedHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusConfirmedHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.EventType == models.ScreeningMatchReviewed
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.EventType == models.ScreeningReviewed
	})).Return(models.CaseEvent{}, nil)

	// Expect AttachObjectRiskTags to be called with the extracted tags
	// "sanctions" -> RiskTagSanctions, "pep" -> RiskTagPEPs
	suite.objectRiskTag.On("AttachObjectRiskTags", mock.Anything, mock.Anything,
		mock.MatchedBy(func(input models.ObjectRiskTagCreate) bool {
			if input.OrgId != suite.orgId ||
				input.ObjectType != objectType ||
				input.ObjectId != objectId ||
				len(input.Tags) != 2 {
				return false
			}
			// Check that both expected tags are present
			hasSanctions := false
			hasPEPs := false
			for _, tag := range input.Tags {
				if tag == models.RiskTagSanctions {
					hasSanctions = true
				}
				if tag == models.RiskTagPEPs {
					hasPEPs = true
				}
			}
			return hasSanctions && hasPEPs
		})).Return(nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	uc.offloadedReader = offloadedReader
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	updatedMatch.Payload = matchPayload // hydrated for the webhook
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_ConfirmedHit_WithRiskTags() {
	// Setup - This test verifies that when a dataset-triggered match is confirmed as a hit,
	// the tags are extracted from the SCREENING's entity payload (not the match payload)
	// and the object type/id come from the MATCH's metadata
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	// For dataset-triggered: tags come from the screening's entity payload, offloaded: the DB column is empty
	screeningEntityPayload := []byte(`{"properties": {"topics": ["pep", "regulatory"]}}`)
	offloadedReader := suite.makeOffloadedReader()
	suite.Require().NoError(offloadedReader.OffloadContinuousScreeningEntityPayload(
		suite.ctx, suite.orgId, suite.screeningId, screeningEntityPayload))

	// For dataset-triggered: object type/id come from match.Metadata
	objectType := "test-object-type"
	objectId := "test-object-id"
	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
		Metadata: &models.EntityNoteMetadata{
			ObjectType: objectType,
			ObjectId:   objectId,
		},
	}

	openSanctionEntityId := "open-sanction-entity-abc"
	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: &openSanctionEntityId,
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch
	updatedMatch.Status = models.ScreeningMatchStatusConfirmedHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusConfirmedHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusConfirmedHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.EventType == models.ScreeningMatchReviewed
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.EventType == models.ScreeningReviewed
	})).Return(models.CaseEvent{}, nil)

	// Expect AttachObjectRiskTags to be called with tags from the screening's entity payload
	// "pep" -> RiskTagPEPs, "regulatory" -> RiskTagAdverseMedia
	suite.objectRiskTag.On("AttachObjectRiskTags", mock.Anything, mock.Anything,
		mock.MatchedBy(func(input models.ObjectRiskTagCreate) bool {
			if input.OrgId != suite.orgId ||
				input.ObjectType != objectType ||
				input.ObjectId != objectId ||
				len(input.Tags) != 2 {
				return false
			}
			// Check that both expected tags are present
			hasPEPs := false
			hasAdverseMedia := false
			for _, tag := range input.Tags {
				if tag == models.RiskTagPEPs {
					hasPEPs = true
				}
				if tag == models.RiskTagAdverseMedia {
					hasAdverseMedia = true
				}
			}
			return hasPEPs && hasAdverseMedia
		})).Return(nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	uc.offloadedReader = offloadedReader
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_NoHit_WithWhitelist_AndOtherMatches() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
		Whitelist:  true,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id-1",
	}
	continuousScreeningMatch2 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id-2",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:          suite.screeningId,
			OrgId:       suite.orgId,
			Status:      models.ScreeningStatusInReview,
			CaseId:      &suite.caseId,
			ObjectType:  utils.Ptr("transactions"),
			ObjectId:    utils.Ptr("test-object-id"),
			TriggerType: models.ContinuousScreeningTriggerTypeObjectAdded,
			IsPartial:   false,
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch1, continuousScreeningMatch2},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble_transactions_test-object-id", "test-entity-id-1", &suite.userId).Return(nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_NoHit_LastMatch_ClosesCase() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
		Whitelist:  false,
	}

	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:          suite.screeningId,
			OrgId:       suite.orgId,
			Status:      models.ScreeningStatusInReview,
			CaseId:      &suite.caseId,
			ObjectType:  utils.Ptr("transactions"),
			ObjectId:    utils.Ptr("test-object-id"),
			TriggerType: models.ContinuousScreeningTriggerTypeObjectAdded,
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	// Expect whitelist creation on NoHit
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble_transactions_test-object-id", "test-entity-id", &suite.userId).Return(nil)

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil).Once()
	reviewedScreening := continuousScreeningWithMatches
	reviewedScreening.Status = models.ScreeningStatusNoHit
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(reviewedScreening, nil).Once()
	closure := models.CaseClosure{CaseId: suite.caseId.String(), IsFirstCaseClosed: true}
	suite.caseEditor.On("CloseCaseIfScreeningsAllNoHit", mock.Anything, mock.Anything,
		string(suite.userId), suite.caseId.String()).Return(&closure, nil).Once()
	suite.caseEditor.On("TrackCaseClosure", mock.Anything, closure).Once()
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusNoHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue == models.ScreeningStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_NoHit_DatasetUpdated_WhitelistsEntity() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	// Whitelist expectations: despite Whitelist=false, we still whitelist
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble-entity-123", "open-sanction-entity-abc", &suite.userId).Return(nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusNoHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue == models.ScreeningStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_NoHit_IsPartial_NoStatusChange() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
		Whitelist:  false,
	}

	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "test-entity-id",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:          suite.screeningId,
			OrgId:       suite.orgId,
			Status:      models.ScreeningStatusInReview,
			CaseId:      &suite.caseId,
			IsPartial:   true, // This should prevent status change
			ObjectType:  utils.Ptr("transactions"),
			ObjectId:    utils.Ptr("test-object-id"),
			TriggerType: models.ContinuousScreeningTriggerTypeObjectAdded,
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	// Expect whitelist creation on NoHit even if IsPartial
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble_transactions_test-object-id", "test-entity-id", &suite.userId).Return(nil)

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)
	// Note: No UpdateContinuousScreeningStatus call expected because IsPartial is true
	// Note: No ScreeningReviewed event expected because IsPartial prevents status change

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_InvalidStatus() {
	// Setup - invalid status
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusPending, // Invalid status for update
		ReviewerId: &suite.userId,
	}

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "invalid status received for screening match")
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestDismissContinuousScreening_LocksScreeningBeforeReading() {
	lockErr := errors.New("lock timeout")

	// Mock expectations: the screening is read only once the lock is held
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything,
		suite.screeningId).Return(lockErr)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.DismissContinuousScreening(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.ErrorIs(err, lockErr)
	suite.repository.AssertNotCalled(suite.T(), "GetContinuousScreeningWithMatchesById",
		mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestDismissContinuousScreening_InsufficientPermissions() {
	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:    suite.screeningId,
			OrgId: suite.orgId,
		},
		Matches: []models.ContinuousScreeningMatch{},
	}

	// Mock expectations
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything,
		suite.screeningId).Return(nil)
	suite.enforceSecurity.On("DismissContinuousScreeningHits", suite.orgId).Return(models.ForbiddenError)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.DismissContinuousScreening(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.Error(err)
	suite.Equal(models.ForbiddenError, err)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestDismissContinuousScreening_NoHitChangesOthersToSkipped() {
	// Setup
	match1 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusNoHit,
	}
	match2 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
	}
	match3 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:     suite.screeningId,
			OrgId:  suite.orgId,
			CaseId: &suite.caseId,
			Status: models.ScreeningStatusInReview,
		},
		Matches: []models.ContinuousScreeningMatch{match1, match2, match3},
	}

	// Expected result after dismissal
	expectedMatch2 := match2
	expectedMatch2.Status = models.ScreeningMatchStatusSkipped
	expectedMatch3 := match3
	expectedMatch3.Status = models.ScreeningMatchStatusSkipped

	expectedResult := continuousScreeningWithMatches
	expectedResult.Matches = []models.ContinuousScreeningMatch{match1, expectedMatch2, expectedMatch3}

	// Mock expectations
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything,
		suite.screeningId).Return(nil)
	suite.enforceSecurity.On("DismissContinuousScreeningHits", suite.orgId).Return(nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil).Once()
	suite.repository.On("UpdateContinuousScreeningMatchStatusByBatch",
		mock.Anything, mock.Anything, []uuid.UUID{match2.Id, match3.Id},
		models.ScreeningMatchStatusSkipped, mock.Anything).Return(
		[]models.ContinuousScreeningMatch{}, nil)
	suite.repository.On("BatchCreateCaseEvents", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs []models.CreateCaseEventAttributes,
	) bool {
		if len(attrs) != 2 {
			return false
		}
		// Check first event for match2
		if attrs[0].OrgId != suite.orgId ||
			attrs[0].CaseId != suite.caseId.String() ||
			attrs[0].EventType != models.ScreeningMatchReviewed ||
			attrs[0].ResourceId == nil || *attrs[0].ResourceId != match2.Id.String() ||
			attrs[0].ResourceType == nil || *attrs[0].ResourceType !=
			models.ContinuousScreeningMatchResourceType ||
			attrs[0].NewValue == nil || *attrs[0].NewValue !=
			models.ScreeningMatchStatusSkipped.String() ||
			attrs[0].PreviousValue == nil || *attrs[0].PreviousValue != match2.Status.String() {
			return false
		}
		// Check second event for match3
		if attrs[1].OrgId != suite.orgId ||
			attrs[1].CaseId != suite.caseId.String() ||
			attrs[1].EventType != models.ScreeningMatchReviewed ||
			attrs[1].ResourceId == nil || *attrs[1].ResourceId != match3.Id.String() ||
			attrs[1].ResourceType == nil || *attrs[1].ResourceType !=
			models.ContinuousScreeningMatchResourceType ||
			attrs[1].NewValue == nil || *attrs[1].NewValue !=
			models.ScreeningMatchStatusSkipped.String() ||
			attrs[1].PreviousValue == nil || *attrs[1].PreviousValue != match3.Status.String() {
			return false
		}
		return true
	})).Return([]models.CaseEvent{}, nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusNoHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue == models.ScreeningStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	closure := models.CaseClosure{CaseId: suite.caseId.String()}
	suite.caseEditor.On("CloseCaseIfScreeningsAllNoHit", mock.Anything, mock.Anything,
		string(suite.userId), suite.caseId.String()).Return(&closure, nil)
	suite.caseEditor.On("TrackCaseClosure", mock.Anything, closure).Once()
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(expectedResult, nil).Once()

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.DismissContinuousScreening(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.NoError(err)
	suite.Equal(expectedResult, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestDismissContinuousScreening_ConfirmedHit_NoUpdates() {
	// Setup
	match1 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusConfirmedHit,
	}
	match2 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusSkipped,
	}
	match3 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusSkipped,
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:     suite.screeningId,
			OrgId:  suite.orgId,
			CaseId: &suite.caseId,
			Status: models.ScreeningStatusInReview,
		},
		Matches: []models.ContinuousScreeningMatch{match1, match2, match3},
	}

	// Mock expectations - no pending matches, so no batch update calls
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything,
		suite.screeningId).Return(nil)
	suite.enforceSecurity.On("DismissContinuousScreeningHits", suite.orgId).Return(nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil).Once()
	// Note: UpdateContinuousScreeningMatchStatusByBatch and BatchCreateCaseEvents should NOT be called
	// because there are no pending matches to update
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusNoHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue == models.ScreeningStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil).Once()

	closure := models.CaseClosure{CaseId: suite.caseId.String()}
	suite.caseEditor.On("CloseCaseIfScreeningsAllNoHit", mock.Anything, mock.Anything,
		string(suite.userId), suite.caseId.String()).Return(&closure, nil)
	suite.caseEditor.On("TrackCaseClosure", mock.Anything, closure).Once()

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.DismissContinuousScreening(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.NoError(err)
	suite.Equal(continuousScreeningWithMatches, result)
	suite.AssertExpectations()
}

// failingCommitFactory runs the transaction, then fails its commit.
type failingCommitFactory struct {
	executor_factory.TransactionFactoryStub
}

func (f failingCommitFactory) Transaction(ctx context.Context, fn func(tx repositories.Transaction) error) error {
	if err := f.TransactionFactoryStub.Transaction(ctx, fn); err != nil {
		return err
	}
	return errors.New("commit failed")
}

func (suite *ScreeningTestSuite) TestDismissContinuousScreening_CommitFails_DoesNotTrackClosure() {
	screening := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:     suite.screeningId,
			OrgId:  suite.orgId,
			CaseId: &suite.caseId,
			Status: models.ScreeningStatusInReview,
		},
	}

	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything, suite.screeningId).Return(nil)
	suite.enforceSecurity.On("DismissContinuousScreeningHits", suite.orgId).Return(nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(screening, nil)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusNoHit).Return(models.ContinuousScreening{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.Anything).Return(models.CaseEvent{}, nil)
	suite.caseEditor.On("CloseCaseIfScreeningsAllNoHit", mock.Anything, mock.Anything,
		string(suite.userId), suite.caseId.String()).Return(&models.CaseClosure{CaseId: suite.caseId.String()}, nil)
	suite.caseEditor.On("TrackCaseClosure", mock.Anything, mock.Anything).Maybe()

	uc := suite.makeUsecase()
	uc.transactionFactory = failingCommitFactory{suite.transactionFactory}
	_, err := uc.DismissContinuousScreening(suite.ctx, suite.screeningId, &suite.userId)

	suite.ErrorContains(err, "commit failed")
	suite.caseEditor.AssertNotCalled(suite.T(), "TrackCaseClosure", mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestDismissContinuousScreening_NotInCase() {
	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:     suite.screeningId,
			OrgId:  suite.orgId,
			CaseId: nil, // Not in case
			Status: models.ScreeningStatusInReview,
		},
		Matches: []models.ContinuousScreeningMatch{},
	}

	// Mock expectations
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything,
		suite.screeningId).Return(nil)
	suite.enforceSecurity.On("DismissContinuousScreeningHits", suite.orgId).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.DismissContinuousScreening(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "continuous screening is not in case, can't dismiss")
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestDismissContinuousScreening_NotInReview() {
	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:     suite.screeningId,
			OrgId:  suite.orgId,
			CaseId: &suite.caseId,
			Status: models.ScreeningStatusConfirmedHit, // Not in review
		},
		Matches: []models.ContinuousScreeningMatch{},
	}

	// Mock expectations
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything,
		suite.screeningId).Return(nil)
	suite.enforceSecurity.On("DismissContinuousScreeningHits", suite.orgId).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.DismissContinuousScreening(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "continuous screening is not in review, can't dismiss")
	suite.AssertExpectations()
}

// The object may have changed since the screening: load more must search with the values stored in the search
// input, not with the current ones. Reading the data model or the ingested object again would fail here, as
// they are not mocked.
func (suite *ScreeningTestSuite) TestLoadMoreContinuousScreeningMatches() {
	// Setup
	configId := pure_utils.NewId()
	stableId := pure_utils.NewId()

	screening := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                                suite.screeningId,
			OrgId:                             suite.orgId,
			ContinuousScreeningConfigId:       configId,
			ContinuousScreeningConfigStableId: stableId,
			Status:                            models.ScreeningStatusInReview,
			IsPartial:                         true,
			NumberOfMatches:                   3,
			// LexisNexis sends the same search once per topic.
			SearchInput: []byte(`{"queries": {
				"a": {"schema": "Person", "properties": {"name": ["Name When Screened"]}, "filters": {"topics": [["sanctions"]]}},
				"b": {"schema": "Person", "properties": {"name": ["Name When Screened"]}, "filters": {"topics": [["pep"]]}}
			}}`),
			ObjectType:  utils.Ptr("person"),
			ObjectId:    utils.Ptr("test-object-id"),
			TriggerType: models.ContinuousScreeningTriggerTypeObjectAdded,
		},
		Matches: []models.ContinuousScreeningMatch{
			{OpenSanctionEntityId: "existing_1"},
			{OpenSanctionEntityId: "existing_2"},
			{OpenSanctionEntityId: "existing_3"},
		},
	}

	config := models.ContinuousScreeningConfig{
		Id:             configId,
		StableId:       stableId,
		OrgId:          suite.orgId,
		Name:           "Test Config",
		Datasets:       []string{"dataset1"},
		MatchThreshold: 80,
		MatchLimit:     10,
	}

	newMatches := []models.ScreeningMatch{
		{EntityId: "existing_1"}, // Should be deduplicated
		{EntityId: "existing_2"}, // Should be deduplicated
		{EntityId: "existing_3"}, // Should be deduplicated
		{EntityId: "new_1"},
		{EntityId: "new_2"},
		{EntityId: "new_3"},
		{EntityId: "new_4"},
	}

	searchResponse := models.ScreeningRawSearchResponseWithMatches{
		Matches: newMatches,
		Count:   7,
		Partial: false,
	}

	// Mock expectations
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
		Return(screening, nil)

	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).
		Return(nil)

	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything, suite.screeningId).
		Return(nil)

	suite.repository.On("GetContinuousScreeningConfig", mock.Anything, mock.Anything, configId).
		Return(config, nil)

	suite.repository.On("SearchScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, mock.Anything, mock.Anything).
		Return([]models.ScreeningWhitelist{
			{EntityId: "existing_2"}, // Also stored as a match: excluded once
			{EntityId: "whitelisted_1"},
		}, nil)

	suite.screeningProvider.On("Search", mock.Anything, mock.Anything, mock.MatchedBy(func(q models.OpenSanctionsQuery) bool {
		return q.Config.Datasets[0] == "dataset1" && q.RequireAllExcludedEntityIds &&
			assert.ObjectsAreEqual([]models.OpenSanctionsCheckQuery{{
				Type:    "Person",
				Filters: models.OpenSanctionsFilter{"name": {"Name When Screened"}},
			}}, q.Queries) &&
			slices.Equal(q.WhitelistedEntityIds, []string{"existing_1", "existing_2", "existing_3", "whitelisted_1"})
	})).Return(searchResponse, nil)

	insertedMatches := []models.ContinuousScreeningMatch{
		{OpenSanctionEntityId: "new_1"},
		{OpenSanctionEntityId: "new_2"},
		{OpenSanctionEntityId: "new_3"},
		{OpenSanctionEntityId: "new_4"},
	}

	suite.repository.On("InsertContinuousScreeningMatches", mock.Anything, mock.Anything,
		suite.screeningId, mock.MatchedBy(func(matches []models.ContinuousScreeningMatch) bool {
			return len(matches) == 4 &&
				matches[0].OpenSanctionEntityId == "new_1" &&
				matches[1].OpenSanctionEntityId == "new_2" &&
				matches[2].OpenSanctionEntityId == "new_3" &&
				matches[3].OpenSanctionEntityId == "new_4"
		})).Return(insertedMatches, nil)

	suite.repository.On("UpdateContinuousScreening", mock.Anything, mock.Anything,
		suite.screeningId, mock.MatchedBy(func(input models.UpdateContinuousScreeningInput) bool {
			return input.IsPartial != nil && *input.IsPartial == false &&
				input.NumberOfMatches != nil && *input.NumberOfMatches == 7
		})).Return(models.ContinuousScreening{}, nil)

	suite.taskQueueRepository.On("EnqueueContinuousScreeningMatchEnrichmentTask",
		mock.Anything, mock.Anything, suite.orgId, suite.screeningId).
		Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.LoadMoreContinuousScreeningMatches(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.NoError(err)
	suite.Equal(7, result.NumberOfMatches)
	suite.False(result.IsPartial)
	suite.Len(result.Matches, 7) // 3 existing + 4 new
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestLoadMoreContinuousScreeningMatches_NotInReview() {
	// Setup - screening status is not InReview
	screening := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:        suite.screeningId,
			OrgId:     suite.orgId,
			Status:    models.ScreeningStatusConfirmedHit, // Not InReview
			IsPartial: true,
		},
		Matches: []models.ContinuousScreeningMatch{},
	}

	// Mock expectations
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
		Return(screening, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).
		Return(nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.LoadMoreContinuousScreeningMatches(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "continuous screening is not in review, can't load more results")
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestLoadMoreContinuousScreeningMatches_NotPartial() {
	// Setup - screening is not partial
	screening := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:        suite.screeningId,
			OrgId:     suite.orgId,
			Status:    models.ScreeningStatusInReview,
			IsPartial: false, // Not partial
		},
		Matches: []models.ContinuousScreeningMatch{},
	}

	// Mock expectations
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
		Return(screening, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).
		Return(nil)

	// Execute
	uc := suite.makeUsecase()
	_, err := uc.LoadMoreContinuousScreeningMatches(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.Error(err)
	suite.Contains(err.Error(), "continuous screening is not partial, can't load more results")
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestLoadMoreContinuousScreeningMatches_NoNewMatches() {
	// Setup
	configId := pure_utils.NewId()
	stableId := pure_utils.NewId()

	screening := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                                suite.screeningId,
			OrgId:                             suite.orgId,
			ContinuousScreeningConfigId:       configId,
			ContinuousScreeningConfigStableId: stableId,
			Status:                            models.ScreeningStatusInReview,
			IsPartial:                         true,
			NumberOfMatches:                   3,
			SearchInput:                       []byte(`{"queries": {"a": {"schema": "Person", "properties": {"name": ["test"]}}}}`),
			ObjectType:                        utils.Ptr("person"),
			ObjectId:                          utils.Ptr("test-object-id"),
			TriggerType:                       models.ContinuousScreeningTriggerTypeObjectAdded,
		},
		Matches: []models.ContinuousScreeningMatch{
			{OpenSanctionEntityId: "existing_1"},
			{OpenSanctionEntityId: "existing_2"},
			{OpenSanctionEntityId: "existing_3"},
		},
	}

	config := models.ContinuousScreeningConfig{
		Id:             configId,
		StableId:       stableId,
		OrgId:          suite.orgId,
		Name:           "Test Config",
		Datasets:       []string{"dataset1"},
		MatchThreshold: 80,
		MatchLimit:     10,
	}

	// All matches are duplicates of existing matches
	duplicateMatches := []models.ScreeningMatch{
		{EntityId: "existing_1"},
		{EntityId: "existing_2"},
		{EntityId: "existing_3"},
	}

	searchResponse := models.ScreeningRawSearchResponseWithMatches{
		Matches: duplicateMatches,
		Count:   3,
		Partial: false,
	}

	// Mock expectations
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
		Return(screening, nil)

	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).
		Return(nil)

	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything, suite.screeningId).
		Return(nil)

	suite.repository.On("GetContinuousScreeningConfig", mock.Anything, mock.Anything, configId).
		Return(config, nil)

	suite.repository.On("SearchScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, mock.Anything, mock.Anything).
		Return([]models.ScreeningWhitelist{}, nil)

	suite.screeningProvider.On("Search", mock.Anything, mock.Anything, mock.MatchedBy(func(q models.OpenSanctionsQuery) bool {
		return q.Config.Datasets[0] == "dataset1" && q.RequireAllExcludedEntityIds &&
			slices.Equal(q.WhitelistedEntityIds, []string{"existing_1", "existing_2", "existing_3"})
	})).Return(searchResponse, nil)

	// InsertContinuousScreeningMatches called with empty slice (no new matches)
	suite.repository.On("InsertContinuousScreeningMatches", mock.Anything, mock.Anything,
		suite.screeningId, []models.ContinuousScreeningMatch{}).Return(
		[]models.ContinuousScreeningMatch{}, nil)

	suite.repository.On("UpdateContinuousScreening", mock.Anything, mock.Anything,
		suite.screeningId, mock.MatchedBy(func(input models.UpdateContinuousScreeningInput) bool {
			return input.IsPartial != nil && *input.IsPartial == false &&
				input.NumberOfMatches != nil && *input.NumberOfMatches == 3 // No change in count
		})).Return(models.ContinuousScreening{}, nil)

	suite.taskQueueRepository.On("EnqueueContinuousScreeningMatchEnrichmentTask",
		mock.Anything, mock.Anything, suite.orgId, suite.screeningId).
		Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.LoadMoreContinuousScreeningMatches(suite.ctx, suite.screeningId, &suite.userId)

	// Assert
	suite.NoError(err)
	suite.Equal(3, result.NumberOfMatches) // No new matches added
	suite.False(result.IsPartial)
	suite.Len(result.Matches, 3) // Still only existing matches
	suite.AssertExpectations()
}

// Once enriched, the entity payload of a dataset-triggered screening is Motiva's raw entity: dates have no
// timezone and linked entities are nested objects. Load more must search again with the stored search input,
// read only the previous entity IDs (referents) from the offloaded payload, to find the whitelist, and keep
// the new matches (customer data) in the DB.
func (suite *ScreeningTestSuite) TestLoadMoreContinuousScreeningMatches_DatasetUpdateEnrichedEntity() {
	configId := pure_utils.NewId()
	stableId := pure_utils.NewId()
	uc := suite.makeUsecase()
	uc.offloadedReader = suite.makeOffloadedReader()
	suite.Require().NoError(uc.offloadedReader.OffloadContinuousScreeningEntityPayload(suite.ctx, suite.orgId,
		suite.screeningId, []byte(`{
			"id": "os-entity-1",
			"schema": "Person",
			"referents": ["os-entity-old"],
			"last_change": "2026-12-13T07:52:35",
			"properties": {
				"name": ["Jane Doe"],
				"topics": ["sanction"],
				"sanctions": [{"id": "sanction-1", "schema": "Sanction", "properties": {"program": ["Program"]}}]
			}
		}`)))

	screening := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                                suite.screeningId,
			OrgId:                             suite.orgId,
			ContinuousScreeningConfigId:       configId,
			ContinuousScreeningConfigStableId: stableId,
			Status:                            models.ScreeningStatusInReview,
			IsPartial:                         true,
			TriggerType:                       models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId:              utils.Ptr("os-entity-1"),
			SearchInput: []byte(`{"queries": {"a": {
				"schema": "Person", "properties": {"name": ["Jane Doe"], "birthDate": ["1980-01-01"]}
			}}}`),
		},
		Matches: []models.ContinuousScreeningMatch{{OpenSanctionEntityId: "existing_1"}},
	}

	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
		Return(screening, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything, suite.screeningId).Return(nil)
	suite.repository.On("GetContinuousScreeningConfig", mock.Anything, mock.Anything, configId).
		Return(models.ContinuousScreeningConfig{
			Id:          configId,
			StableId:    stableId,
			OrgId:       suite.orgId,
			Provider:    models.ScreeningProviderLexisNexis,
			ObjectTypes: []string{"person"},
			MatchLimit:  1,
			Weights:     map[string]float64{"name_literal_match": 0.5},
		}, nil)
	suite.repository.On("SearchScreeningMatchWhitelistByIds", mock.Anything, mock.Anything, suite.orgId,
		[]string(nil), []string{"os-entity-old", "os-entity-1"}).
		Return([]models.ScreeningWhitelist{{EntityId: "os-entity-old", CounterpartyId: "whitelisted_1"}}, nil)
	// Like the initial screening, search with OpenSanctions whatever the provider of the configuration.
	searchExcluding := func(entityIds ...string) any {
		return mock.MatchedBy(func(q models.OpenSanctionsQuery) bool {
			return assert.ObjectsAreEqual([]models.OpenSanctionsCheckQuery{{
				Type:    "Person",
				Filters: models.OpenSanctionsFilter{"name": {"Jane Doe"}, "birthDate": {"1980-01-01"}},
			}}, q.Queries) && slices.Equal(q.WhitelistedEntityIds, entityIds) &&
				slices.Equal(q.ObjectTypes, []string{"person"}) && q.Partition &&
				assert.ObjectsAreEqual(map[string]float64{"name_literal_match": 0.5}, q.Config.Weights)
		})
	}
	// The best match is only monitored by another config: it is excluded and the search runs again.
	otherConfigCustomer := indexedCustomer("person", "other", 0.9)
	newCustomer := indexedCustomer("person", "new", 0.8)
	suite.screeningProvider.On("Search", mock.Anything, models.ScreeningProviderOpenSanctions,
		searchExcluding("existing_1", "whitelisted_1")).
		Return(models.ScreeningRawSearchResponseWithMatches{
			Matches: []models.ScreeningMatch{otherConfigCustomer}, Partial: true,
		}, nil).Once()
	suite.screeningProvider.On("Search", mock.Anything, models.ScreeningProviderOpenSanctions,
		searchExcluding("existing_1", "marble_person_other", "whitelisted_1")).
		Return(models.ScreeningRawSearchResponseWithMatches{
			Matches: []models.ScreeningMatch{newCustomer},
		}, nil).Once()
	suite.clientDbRepository.On("ListMonitoredObjectsByObjectIds", mock.Anything, mock.Anything, "person", []string{"other"}).
		Return([]models.ContinuousScreeningMonitoredObject{
			{ObjectType: "person", ObjectId: "other", ConfigStableId: pure_utils.NewId()},
		}, nil)
	suite.clientDbRepository.On("ListMonitoredObjectsByObjectIds", mock.Anything, mock.Anything, "person", []string{"new"}).
		Return([]models.ContinuousScreeningMonitoredObject{
			{ObjectType: "person", ObjectId: "new", ConfigStableId: stableId},
		}, nil)
	suite.repository.On("InsertContinuousScreeningMatches", mock.Anything, mock.Anything,
		suite.screeningId, mock.MatchedBy(func(matches []models.ContinuousScreeningMatch) bool {
			return len(matches) == 1 && string(matches[0].Payload) == string(newCustomer.Payload)
		})).Return([]models.ContinuousScreeningMatch{{OpenSanctionEntityId: newCustomer.EntityId}}, nil)
	suite.repository.On("UpdateContinuousScreening", mock.Anything, mock.Anything,
		suite.screeningId, mock.Anything).Return(models.ContinuousScreening{}, nil)
	suite.taskQueueRepository.On("EnqueueContinuousScreeningMatchEnrichmentTask",
		mock.Anything, mock.Anything, suite.orgId, suite.screeningId).Return(nil)

	_, err := uc.LoadMoreContinuousScreeningMatches(suite.ctx, suite.screeningId, &suite.userId)

	suite.NoError(err)
	suite.AssertExpectations()
}

// A review or dismiss that finishes the screening while load more is searching must stop load more
// from adding pending matches to it.
func (suite *ScreeningTestSuite) TestLoadMoreContinuousScreeningMatches_FinishedDuringSearch() {
	configId := pure_utils.NewId()
	stableId := pure_utils.NewId()

	inReview := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                                suite.screeningId,
			OrgId:                             suite.orgId,
			ContinuousScreeningConfigId:       configId,
			ContinuousScreeningConfigStableId: stableId,
			Status:                            models.ScreeningStatusInReview,
			IsPartial:                         true,
			NumberOfMatches:                   1,
			SearchInput:                       []byte(`{"queries": {"a": {"schema": "Person", "properties": {"name": ["test"]}}}}`),
			ObjectType:                        utils.Ptr("person"),
			ObjectId:                          utils.Ptr("test-object-id"),
			TriggerType:                       models.ContinuousScreeningTriggerTypeObjectAdded,
		},
		Matches: []models.ContinuousScreeningMatch{{OpenSanctionEntityId: "existing_1"}},
	}
	finished := inReview
	finished.Status = models.ScreeningStatusNoHit

	config := models.ContinuousScreeningConfig{
		Id:       configId,
		StableId: stableId,
		OrgId:    suite.orgId,
		Datasets: []string{"dataset1"},
	}

	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
		Return(inReview, nil).Once()
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("GetContinuousScreeningConfig", mock.Anything, mock.Anything, configId).
		Return(config, nil)
	suite.repository.On("SearchScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, mock.Anything, mock.Anything).
		Return([]models.ScreeningWhitelist{}, nil)
	suite.screeningProvider.On("Search", mock.Anything, mock.Anything, mock.Anything).
		Return(models.ScreeningRawSearchResponseWithMatches{
			Matches: []models.ScreeningMatch{{EntityId: "existing_1"}, {EntityId: "new_1"}},
			Count:   2,
		}, nil)

	// The screening was finished while the search ran: the read after the lock sees it.
	suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything, suite.screeningId).
		Return(nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
		Return(finished, nil).Once()

	uc := suite.makeUsecase()
	_, err := uc.LoadMoreContinuousScreeningMatches(suite.ctx, suite.screeningId, &suite.userId)

	suite.ErrorIs(err, models.UnprocessableEntityError)
	suite.Contains(err.Error(), "continuous screening is not in review, can't load more results")
	suite.repository.AssertNotCalled(suite.T(), "InsertContinuousScreeningMatches",
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	suite.repository.AssertNotCalled(suite.T(), "UpdateContinuousScreening",
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

// The matches left out by the limit may all be gone, or belong to other configs. When every match was already
// reviewed, no other review will finish the screening, so load more must do it.
func (suite *ScreeningTestSuite) TestLoadMoreContinuousScreeningMatches_NothingLeftToReview() {
	tests := []struct {
		name     string
		statuses []models.ScreeningMatchStatus
		expected models.ScreeningStatus
	}{
		{
			name:     "a match was confirmed",
			statuses: []models.ScreeningMatchStatus{models.ScreeningMatchStatusConfirmedHit, models.ScreeningMatchStatusNoHit},
			expected: models.ScreeningStatusConfirmedHit,
		},
		{
			name:     "no match was confirmed",
			statuses: []models.ScreeningMatchStatus{models.ScreeningMatchStatusNoHit, models.ScreeningMatchStatusNoHit},
			expected: models.ScreeningStatusNoHit,
		},
		{
			name:     "a match is still pending",
			statuses: []models.ScreeningMatchStatus{models.ScreeningMatchStatusConfirmedHit, models.ScreeningMatchStatusPending},
			expected: models.ScreeningStatusInReview,
		},
	}

	for _, tt := range tests {
		suite.Run(tt.name, func() {
			suite.SetupTest()
			configId := pure_utils.NewId()
			screening := models.ContinuousScreeningWithMatches{
				ContinuousScreening: models.ContinuousScreening{
					Id:                          suite.screeningId,
					OrgId:                       suite.orgId,
					CaseId:                      &suite.caseId,
					ContinuousScreeningConfigId: configId,
					Status:                      models.ScreeningStatusInReview,
					IsPartial:                   true,
					TriggerType:                 models.ContinuousScreeningTriggerTypeDatasetUpdated,
					OpenSanctionEntityId:        utils.Ptr("os-entity-1"),
					OpenSanctionEntityPayload:   []byte(`{"id": "os-entity-1", "schema": "Person"}`),
					SearchInput:                 []byte(`{"queries": {"a": {"schema": "Person", "properties": {"name": ["Jane Doe"]}}}}`),
				},
			}
			for i, status := range tt.statuses {
				screening.Matches = append(screening.Matches, models.ContinuousScreeningMatch{
					Id:                   pure_utils.NewId(),
					OpenSanctionEntityId: fmt.Sprintf("existing_%d", i),
					Status:               status,
				})
			}
			finished := screening
			finished.Status = tt.expected
			finished.IsPartial = false

			suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything, suite.screeningId).
				Return(screening, nil).Twice()
			suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
			suite.repository.On("LockContinuousScreeningById", mock.Anything, mock.Anything, suite.screeningId).Return(nil)
			suite.repository.On("GetContinuousScreeningConfig", mock.Anything, mock.Anything, configId).
				Return(models.ContinuousScreeningConfig{Id: configId, OrgId: suite.orgId, MatchLimit: 2}, nil)
			suite.repository.On("SearchScreeningMatchWhitelistByIds", mock.Anything, mock.Anything, suite.orgId,
				mock.Anything, mock.Anything).Return([]models.ScreeningWhitelist{}, nil)
			suite.screeningProvider.On("Search", mock.Anything, mock.Anything, mock.Anything).
				Return(models.ScreeningRawSearchResponseWithMatches{}, nil)
			suite.repository.On("InsertContinuousScreeningMatches", mock.Anything, mock.Anything, suite.screeningId,
				mock.Anything).Return([]models.ContinuousScreeningMatch{}, nil)
			suite.repository.On("UpdateContinuousScreening", mock.Anything, mock.Anything, suite.screeningId,
				mock.Anything).Return(models.ContinuousScreening{}, nil)
			suite.taskQueueRepository.On("EnqueueContinuousScreeningMatchEnrichmentTask",
				mock.Anything, mock.Anything, suite.orgId, suite.screeningId).Return(nil)

			if tt.expected != models.ScreeningStatusInReview {
				suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything, suite.screeningId,
					tt.expected).Return(models.ContinuousScreening{}, nil).Once()
				suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
					attrs models.CreateCaseEventAttributes,
				) bool {
					return attrs.CaseId == suite.caseId.String() && *attrs.UserId == string(suite.userId) &&
						attrs.EventType == models.ScreeningReviewed && *attrs.NewValue == tt.expected.String()
				})).Return(models.CaseEvent{}, nil).Once()
				suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
					suite.screeningId).Return(finished, nil).Once()
			}
			if tt.expected == models.ScreeningStatusNoHit {
				closure := models.CaseClosure{CaseId: suite.caseId.String()}
				suite.caseEditor.On("CloseCaseIfScreeningsAllNoHit", mock.Anything, mock.Anything,
					string(suite.userId), suite.caseId.String()).Return(&closure, nil).Once()
				suite.caseEditor.On("TrackCaseClosure", mock.Anything, closure).Once()
			}

			uc := suite.makeUsecase()
			result, err := uc.LoadMoreContinuousScreeningMatches(suite.ctx, suite.screeningId, &suite.userId)

			suite.Require().NoError(err)
			suite.Equal(tt.expected, result.Status)
			suite.False(result.IsPartial)
			suite.AssertExpectations()
		})
	}
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_ConfirmedHit_NotLastMatch() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
		Metadata: &models.EntityNoteMetadata{
			ObjectType: "test-object-type",
			ObjectId:   "test-object-id",
		},
	}
	continuousScreeningMatch2 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-456",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            false,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch1, continuousScreeningMatch2},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusConfirmedHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusConfirmedHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	// No screening status update since there are more pending matches (not last)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_ConfirmedHit_LastMatch() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
		Metadata: &models.EntityNoteMetadata{
			ObjectType: "test-object-type",
			ObjectId:   "test-object-id",
		},
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            false,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch1},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusConfirmedHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusConfirmedHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	// Update screening status to confirmed_hit (since it's the last match)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusConfirmedHit).Return(models.ContinuousScreening{}, nil)
	// Events for match update and screening status update
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_NoHit_NotLastMatch() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
	}
	continuousScreeningMatch2 := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-456",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            false,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch1, continuousScreeningMatch2},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble-entity-123", "open-sanction-entity-abc", &suite.userId).Return(nil)
	// No screening status update since there are more pending matches (not last)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_NoHit_LastMatch_NoConfirmedHit() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            false,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch1},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	// Update screening status to no_hit (since it's the last match and no confirmed hits)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusNoHit).Return(models.ContinuousScreening{}, nil)
	// Whitelist creation
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble-entity-123", "open-sanction-entity-abc", &suite.userId).Return(nil)
	// Events for match update and screening status update
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningResourceType &&
			attrs.NewValue != nil && *attrs.NewValue == models.ScreeningStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningStatusInReview.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_NoHit_LastMatch_WithConfirmedHit() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
	}

	confirmedMatch := models.ContinuousScreeningMatch{
		Id:                    pure_utils.NewId(),
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusConfirmedHit,
		OpenSanctionEntityId:  "marble-entity-111",
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            false,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{confirmedMatch, continuousScreeningMatch1},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	// Update screening status to confirmed_hit (since there's a confirmed hit and it's the last match)
	suite.repository.On("UpdateContinuousScreeningStatus", mock.Anything, mock.Anything,
		suite.screeningId, models.ScreeningStatusConfirmedHit).Return(models.ContinuousScreening{}, nil)
	// Whitelist creation
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble-entity-123", "open-sanction-entity-abc", &suite.userId).Return(nil)
	// Events for match update and screening status update
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String()
	})).Return(models.CaseEvent{}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.EventType == models.ScreeningReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.screeningId.String() &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningStatusConfirmedHit.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_ConfirmedHit_IsPartial() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusConfirmedHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
		Metadata: &models.EntityNoteMetadata{
			ObjectType: "test-object-type",
			ObjectId:   "test-object-id",
		},
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            true, // Partial results
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch1},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusConfirmedHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusConfirmedHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	// No screening status update since isPartial=True (more results could be loaded)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusConfirmedHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_DatasetUpdated_NoHit_IsPartial() {
	// Setup
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
	}

	continuousScreeningMatch1 := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            true, // Partial results
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch1},
	}

	caseData := models.Case{
		Id: suite.caseId.String(),
	}

	updatedMatch := continuousScreeningMatch1
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	// Mock expectations
	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch1, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	// No screening status update since isPartial=True (more results could be loaded)
	// Whitelist creation for no_hit
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble-entity-123", "open-sanction-entity-abc", &suite.userId).Return(nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.OrgId == suite.orgId &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.UserId != nil && *attrs.UserId == string(suite.userId) &&
			attrs.EventType == models.ScreeningMatchReviewed &&
			attrs.ResourceId != nil && *attrs.ResourceId == suite.matchId.String() &&
			attrs.ResourceType != nil && *attrs.ResourceType ==
			models.ContinuousScreeningMatchResourceType &&
			attrs.NewValue != nil && *attrs.NewValue ==
			models.ScreeningMatchStatusNoHit.String() &&
			attrs.PreviousValue != nil && *attrs.PreviousValue ==
			models.ScreeningMatchStatusPending.String()
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	// Execute
	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	// Assert
	suite.NoError(err)
	suite.Equal(updatedMatch, result)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestUpdateContinuousScreeningMatchStatus_WithComment() {
	comment := "looks clean, not a match"
	commentModel := models.ScreeningMatchComment{
		MatchId:     suite.matchId.String(),
		CommenterId: suite.userId,
		Comment:     comment,
	}
	input := models.ScreeningMatchUpdate{
		MatchId:    suite.matchId.String(),
		Status:     models.ScreeningMatchStatusNoHit,
		ReviewerId: &suite.userId,
		Comment:    &commentModel,
	}

	continuousScreeningMatch := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
		OpenSanctionEntityId:  "marble-entity-123",
	}

	continuousScreeningWithMatches := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:                   suite.screeningId,
			OrgId:                suite.orgId,
			Status:               models.ScreeningStatusInReview,
			CaseId:               &suite.caseId,
			IsPartial:            true,
			TriggerType:          models.ContinuousScreeningTriggerTypeDatasetUpdated,
			OpenSanctionEntityId: utils.Ptr("open-sanction-entity-abc"),
		},
		Matches: []models.ContinuousScreeningMatch{continuousScreeningMatch},
	}

	caseData := models.Case{Id: suite.caseId.String()}

	updatedMatch := continuousScreeningMatch
	updatedMatch.Status = models.ScreeningMatchStatusNoHit

	savedComment := commentModel
	savedComment.Id = pure_utils.NewId().String()

	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything,
		suite.matchId).Return(continuousScreeningMatch, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(continuousScreeningWithMatches, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).Return(caseData, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
	suite.repository.On("UpdateContinuousScreeningMatchStatus", mock.Anything, mock.Anything,
		suite.matchId, models.ScreeningMatchStatusNoHit, mock.Anything).Return(updatedMatch, nil)
	suite.repository.On("AddContinuousScreeningMatchComment", mock.Anything, mock.Anything,
		commentModel).Return(savedComment, nil)
	suite.caseEditor.On("PerformCaseActionSideEffects", mock.Anything, mock.Anything, caseData).Return(nil)
	suite.enforceSecurity.On("WriteWhitelist", mock.Anything).Return(nil)
	suite.repository.On("AddScreeningMatchWhitelist", mock.Anything, mock.Anything,
		suite.orgId, "marble-entity-123", "open-sanction-entity-abc", &suite.userId).Return(nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.EventType == models.ScreeningMatchReviewed
	})).Return(models.CaseEvent{}, nil)
	suite.webhookEventsUsecase.
		On("CreateWebhookEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(in models.WebhookEventCreate) bool {
			return in.EventContent.Type == models.WebhookEventType_ContinuousScreeningMatchReviewed
		})).Return(nil)

	uc := suite.makeUsecase()
	result, err := uc.UpdateContinuousScreeningMatchStatus(suite.ctx, input)

	suite.NoError(err)
	suite.Require().Len(result.Comments, 1)
	suite.Equal(comment, result.Comments[0].Comment)
	suite.Equal(suite.userId, result.Comments[0].CommenterId)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) setupAddMatchComment(inboxId uuid.UUID) {
	suite.enforceSecurity.On("UserId").Return(utils.Ptr(string(suite.userId)))
	match := models.ContinuousScreeningMatch{
		Id:                    suite.matchId,
		ContinuousScreeningId: suite.screeningId,
		Status:                models.ScreeningMatchStatusPending,
	}
	screening := models.ContinuousScreeningWithMatches{
		ContinuousScreening: models.ContinuousScreening{
			Id:     suite.screeningId,
			OrgId:  suite.orgId,
			Status: models.ScreeningStatusInReview,
			CaseId: &suite.caseId,
		},
		Matches: []models.ContinuousScreeningMatch{match},
	}

	suite.repository.On("LockContinuousScreeningByMatchId", mock.Anything, mock.Anything,
		suite.matchId).Return(nil)
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything, suite.matchId).Return(match, nil)
	suite.repository.On("GetContinuousScreeningWithMatchesById", mock.Anything, mock.Anything,
		suite.screeningId).Return(screening, nil)
	suite.repository.On("GetCaseById", mock.Anything, mock.Anything, suite.caseId.String()).
		Return(models.Case{Id: suite.caseId.String(), InboxId: inboxId}, nil)
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(nil)
	suite.repository.On("ListInboxes", mock.Anything, mock.Anything, suite.orgId, false).Return([]models.Inbox{}, nil)
	suite.enforceSecurity.On("ReadOrUpdateCase", mock.Anything, mock.Anything).Return(nil)
}

func (suite *ScreeningTestSuite) TestAddMatchComment_TentativeReview() {
	inboxId := uuid.New()
	suite.setupAddMatchComment(inboxId)

	suite.repository.On("SetContinuousScreeningMatchTentativeReview", mock.Anything, mock.Anything,
		mock.MatchedBy(func(c models.ScreeningMatchComment) bool {
			return c.MatchId == suite.matchId.String() && c.CommenterId == suite.userId && c.TentativeReview != nil &&
				c.TentativeReview.InboxId == inboxId
		})).Return(models.ScreeningMatchComment{
		Id:              "comment-id",
		MatchId:         suite.matchId.String(),
		CommenterId:     suite.userId,
		Comment:         "suspicious",
		TentativeReview: &models.ScreeningMatchTentativeReview{Status: "confirmed_hit", InboxId: inboxId},
	}, nil)
	suite.repository.On("CreateCaseEvent", mock.Anything, mock.Anything, mock.MatchedBy(func(
		attrs models.CreateCaseEventAttributes,
	) bool {
		return attrs.EventType == models.ScreeningMatchCommented &&
			*attrs.UserId == string(suite.userId) &&
			attrs.CaseId == suite.caseId.String() &&
			attrs.OrgId == suite.orgId &&
			*attrs.ResourceType == models.ContinuousScreeningMatchResourceType &&
			*attrs.ResourceId == suite.matchId.String() &&
			*attrs.NewValue == "confirmed_hit"
	})).Return(models.CaseEvent{}, nil)

	_, err := suite.makeUsecase().AddMatchComment(suite.ctx, suite.matchId, models.ScreeningMatchComment{
		CommenterId:     suite.userId,
		Comment:         "suspicious",
		TentativeReview: &models.ScreeningMatchTentativeReview{Status: "confirmed_hit"},
	})

	suite.NoError(err)
	suite.AssertExpectations()
}

func (suite *ScreeningTestSuite) TestAddMatchComment_TentativeReviewOnReviewedMatch() {
	suite.setupAddMatchComment(uuid.New())
	suite.repository.ExpectedCalls = filterCalls(suite.repository.ExpectedCalls, "GetContinuousScreeningMatch")
	suite.repository.On("GetContinuousScreeningMatch", mock.Anything, mock.Anything, suite.matchId).Return(
		models.ContinuousScreeningMatch{
			Id: suite.matchId, ContinuousScreeningId: suite.screeningId, Status: models.ScreeningMatchStatusNoHit,
		}, nil)

	_, err := suite.makeUsecase().AddMatchComment(suite.ctx, suite.matchId, models.ScreeningMatchComment{
		Comment:         "x",
		TentativeReview: &models.ScreeningMatchTentativeReview{Status: "no_hit"},
	})

	suite.ErrorIs(err, models.UnprocessableEntityError)
	suite.repository.AssertNotCalled(suite.T(), "SetContinuousScreeningMatchTentativeReview",
		mock.Anything, mock.Anything, mock.Anything)
}

func filterCalls(calls []*mock.Call, method string) []*mock.Call {
	kept := make([]*mock.Call, 0, len(calls))

	for _, call := range calls {
		if call.Method != method {
			kept = append(kept, call)
		}
	}

	return kept
}

func (suite *ScreeningTestSuite) TestAddMatchComment_PlainCommentWritesNoEvent() {
	suite.setupAddMatchComment(uuid.New())

	suite.repository.On("AddContinuousScreeningMatchComment", mock.Anything, mock.Anything,
		mock.Anything).Return(models.ScreeningMatchComment{Id: "comment-id"}, nil)

	_, err := suite.makeUsecase().AddMatchComment(suite.ctx, suite.matchId, models.ScreeningMatchComment{
		CommenterId: suite.userId,
		Comment:     "just a note",
	})

	suite.NoError(err)
	suite.repository.AssertNotCalled(suite.T(), "SetContinuousScreeningMatchTentativeReview",
		mock.Anything, mock.Anything, mock.Anything)
	suite.repository.AssertNotCalled(suite.T(), "CreateCaseEvent", mock.Anything, mock.Anything, mock.Anything)
}

func (suite *ScreeningTestSuite) TestAddMatchComment_InvalidStatus() {
	suite.enforceSecurity.On("UserId").Return(utils.Ptr(string(suite.userId))).Maybe()

	_, err := suite.makeUsecase().AddMatchComment(suite.ctx, suite.matchId, models.ScreeningMatchComment{
		CommenterId:     suite.userId,
		Comment:         "x",
		TentativeReview: &models.ScreeningMatchTentativeReview{Status: "pending"},
	})

	suite.ErrorIs(err, models.BadParameterError)
}

func (suite *ScreeningTestSuite) TestAddMatchComment_Forbidden() {
	suite.setupAddMatchComment(uuid.New())
	suite.enforceSecurity.ExpectedCalls = nil
	suite.enforceSecurity.On("UserId").Return(utils.Ptr(string(suite.userId)))
	suite.enforceSecurity.On("WriteContinuousScreeningHit", suite.orgId).Return(models.ForbiddenError)

	_, err := suite.makeUsecase().AddMatchComment(suite.ctx, suite.matchId, models.ScreeningMatchComment{
		CommenterId: suite.userId,
		Comment:     "x",
	})

	suite.ErrorIs(err, models.ForbiddenError)
	suite.repository.AssertNotCalled(suite.T(), "AddContinuousScreeningMatchComment",
		mock.Anything, mock.Anything, mock.Anything)
}
