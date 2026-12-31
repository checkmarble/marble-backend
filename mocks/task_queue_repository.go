package mocks

import (
	"context"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
)

type TaskQueueRepository struct {
	mock.Mock
}

func (m *TaskQueueRepository) EnqueueDecisionTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	decision models.DecisionToCreate,
	scenarioIterationId string,
) error {
	return m.Called(ctx, tx, orgId, decision, scenarioIterationId).Error(0)
}

func (m *TaskQueueRepository) EnqueueDecisionTaskMany(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	decisions []models.DecisionToCreate,
	scenarioIterationId string,
) error {
	return m.Called(ctx, tx, orgId, decisions, scenarioIterationId).Error(0)
}

func (m *TaskQueueRepository) EnqueueScheduledExecStatusTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	scheduledExecutionId string,
) error {
	return m.Called(ctx, tx, orgId, scheduledExecutionId).Error(0)
}

func (m *TaskQueueRepository) EnqueueCreateIndexTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	indices []models.ConcreteIndex,
) error {
	return m.Called(ctx, tx, orgId, indices).Error(0)
}

func (m *TaskQueueRepository) EnqueueLifecycleIndexProvisionTask(ctx context.Context, tx repositories.Transaction, orgId uuid.UUID, tableID string) error {
	return m.Called(ctx, tx, orgId, tableID).Error(0)
}

func (m *TaskQueueRepository) EnqueueMatchEnrichmentTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	screeningId string,
) error {
	return m.Called(ctx, tx, orgId, screeningId).Error(0)
}

func (m *TaskQueueRepository) EnqueueCaseReviewTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	caseId uuid.UUID,
	aiCaseReviewId uuid.UUID,
) error {
	return m.Called(ctx, tx, orgId, caseId, aiCaseReviewId).Error(0)
}

func (m *TaskQueueRepository) EnqueueSarGenerationTask(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	jobId, declarationId uuid.UUID,
	maxAttempts int,
) error {
	return m.Called(ctx, tx, organizationId, jobId, declarationId, maxAttempts).Error(0)
}

func (m *TaskQueueRepository) EnqueueRuleDescriptionTask(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	ruleId string,
) error {
	return m.Called(ctx, tx, organizationId, ruleId).Error(0)
}

func (m *TaskQueueRepository) EnqueueAutoAssignmentTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	inboxId uuid.UUID,
) error {
	return m.Called(ctx, tx, orgId, inboxId).Error(0)
}

func (m *TaskQueueRepository) EnqueueDecisionWorkflowTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	decisionId string,
) error {
	return m.Called(ctx, tx, orgId, decisionId).Error(0)
}

func (m *TaskQueueRepository) EnqueueSendBillingEventTask(
	ctx context.Context,
	event models.BillingEvent,
) error {
	return m.Called(ctx, event).Error(0)
}

func (m *TaskQueueRepository) EnqueueContinuousScreeningDoScreeningTaskMany(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	objectType string,
	enqueueObjectUpdateTasks []models.ContinuousScreeningEnqueueObjectUpdateTask,
	triggerType models.ContinuousScreeningTriggerType,
) error {
	args := m.Called(ctx, tx, orgId, objectType, enqueueObjectUpdateTasks, triggerType)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueContinuousScreeningRegisterObjectTaskMany(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	objectType string,
	tasks []models.ContinuousScreeningRegisterObjectTask,
	shouldScreen bool,
) error {
	args := m.Called(ctx, tx, orgId, objectType, tasks, shouldScreen)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueContinuousScreeningEnsureDeltaTrackTask(
	ctx context.Context,
	args models.ContinuousScreeningEnsureDeltaTrackArgs,
) error {
	return m.Called(ctx, args).Error(0)
}

func (m *TaskQueueRepository) EnqueueContinuousScreeningMatchEnrichmentTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	continuousScreeningId uuid.UUID,
) error {
	return m.Called(ctx, tx, orgId, continuousScreeningId).Error(0)
}

func (m *TaskQueueRepository) EnqueueContinuousScreeningApplyDeltaFileTask(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	updateJobId uuid.UUID,
) error {
	return m.Called(ctx, tx, orgId, updateJobId).Error(0)
}

func (m *TaskQueueRepository) EnqueueCsvIngestionTask(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	uploadLogId uuid.UUID,
	ingestionOptions models.IngestionOptions,
) error {
	args := m.Called(ctx, tx, organizationId, uploadLogId, ingestionOptions)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueScheduledExecutionTask(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	scheduledExecutionId string,
) error {
	args := m.Called(ctx, tx, organizationId, scheduledExecutionId)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueScheduledExecutionCancelFinalizer(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	scheduledExecutionId string,
	at time.Time,
) error {
	args := m.Called(ctx, tx, organizationId, scheduledExecutionId, at)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueBatchExecutionCoordinator(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	scheduledExecutionId string,
) error {
	args := m.Called(ctx, tx, organizationId, scheduledExecutionId)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueGenerateThumbnailTask(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	bucket, key string,
) error {
	args := m.Called(ctx, tx, organizationId, bucket, key)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueAsyncDecisionExecutions(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	executionIds []uuid.UUID,
) error {
	args := m.Called(ctx, tx, organizationId, executionIds)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueWebhookDispatch(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	webhookEventId uuid.UUID,
) error {
	args := m.Called(ctx, tx, organizationId, webhookEventId)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueWebhookDelivery(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	deliveryId uuid.UUID,
) error {
	args := m.Called(ctx, tx, organizationId, deliveryId)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueWebhookDeliveryAt(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	deliveryId uuid.UUID,
	scheduledAt time.Time,
) error {
	args := m.Called(ctx, tx, organizationId, deliveryId, scheduledAt)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueTriggerScoreComputation(
	ctx context.Context,
	tx repositories.Transaction,
	record models.ScoringRecordRef,
) error {
	args := m.Called(ctx, tx, record)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueManyTriggerScoreComputation(
	ctx context.Context,
	tx repositories.Transaction,
	entities []models.ScoringRecordRef,
) error {
	args := m.Called(ctx, tx, entities)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueRulesetDryRun(
	ctx context.Context,
	tx repositories.Transaction,
	orgId uuid.UUID,
	dryRun models.ScoringDryRun,
) error {
	args := m.Called(ctx, tx, orgId, dryRun)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueScreeningHitSuggestionTask(
	ctx context.Context,
	organizationId uuid.UUID,
	screeningId string,
) error {
	args := m.Called(ctx, organizationId, screeningId)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueDeleteIndexByNameTask(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	indexNames []string,
) error {
	args := m.Called(ctx, tx, organizationId, indexNames)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueAsyncUploadTask(
	ctx context.Context,
	tx repositories.Transaction,
	organizationId uuid.UUID,
	uploadLogId uuid.UUID,
	objectType string,
	key string,
	ingestionOptions models.IngestionOptions,
) error {
	args := m.Called(ctx, tx, organizationId, uploadLogId, objectType, key, ingestionOptions)
	return args.Error(0)
}

func (m *TaskQueueRepository) EnqueueAsyncDecisionStorage(
	ctx context.Context,
	tx repositories.Transaction,
	items []models.AsyncDecisionStorageArgs,
) error {
	args := m.Called(ctx, tx, items)
	return args.Error(0)
}
