package usecases

import (
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/ai_agent"
	"github.com/checkmarble/marble-backend/usecases/continuous_screening"
	"github.com/checkmarble/marble-backend/usecases/decision_phantom"
	"github.com/checkmarble/marble-backend/usecases/decision_workflows"
	"github.com/checkmarble/marble-backend/usecases/evaluate_scenario"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/feature_access"
	"github.com/checkmarble/marble-backend/usecases/inboxes"
	"github.com/checkmarble/marble-backend/usecases/indexes"
	"github.com/checkmarble/marble-backend/usecases/sargen"
	"github.com/checkmarble/marble-backend/usecases/sargen/engine"
	"github.com/checkmarble/marble-backend/usecases/sargen/formats"
	"github.com/checkmarble/marble-backend/usecases/scoring"
	"github.com/checkmarble/marble-backend/usecases/scoring/scoring_jobs"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/usecases/webhooks"
	"github.com/checkmarble/marble-backend/usecases/worker_jobs"
	"github.com/checkmarble/marble-backend/utils"
)

type UsecasesWithCreds struct {
	Usecases
	Credentials models.Credentials
}

type UsecaseTransactionWrapper func(tx repositories.Transaction, org models.Organization, user models.User) *UsecasesWithCreds

// Used to recreate the whole usecase hierarchy from a transaction for Marble
// database and and organization for the ingested data database, impersonating
// the provided user.
func (usecases *UsecasesWithCreds) NewWithRootImpersonatedExecutor(tx repositories.Transaction,
	org models.Organization, user models.User,
) *UsecasesWithCreds {
	executorFactory := executor_factory.NewIdentityExecutorFactory(tx,
		usecases.Repositories.ExecutorGetter, org)

	bundle := usecases.Credentials.RoleBindingBundle
	bundle.Location = org.Timezone()

	return &UsecasesWithCreds{
		Usecases: usecases.Usecases.WithRootExecutor(executorFactory),
		Credentials: models.Credentials{
			OrganizationId:    org.Id,
			RoleBindings:      usecases.Credentials.RoleBindings,
			Permissions:       usecases.Credentials.Permissions,
			RoleBindingBundle: bundle,
			ActorIdentity: models.Identity{
				UserId: user.UserId,
			},
		},
	}
}

func (usecases *UsecasesWithCreds) NewEnforceSecurity() security.EnforceSecurity {
	return security.NewEnforceSecurity(usecases.Credentials)
}

func (usecases *UsecasesWithCreds) NewEnforceScenarioSecurity() security.EnforceSecurityScenario {
	return &security.EnforceSecurityScenarioImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceTestRunScenarioSecurity() security.EnforceSecurityTestRun {
	return &security.EnforceSecurotyTestRunImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceDecisionSecurity() security.EnforceSecurityDecision {
	return &security.EnforceSecurityDecisionImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforcePhantomDecisionSecurity() security.EnforceSecurityPhantomDecision {
	return &security.EnforceSecurityPhantomDecisionImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceCustomListSecurity() security.EnforceSecurityCustomList {
	return &security.EnforceSecurityCustomListImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceOrganizationSecurity() security.EnforceSecurityOrganization {
	return &security.EnforceSecurityOrganizationImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceIngestionSecurity() security.EnforceSecurityIngestion {
	return &security.EnforceSecurityIngestionImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceUserSecurity() security.EnforceSecurityUser {
	return &security.EnforceSecurityUserImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceCaseSecurity() security.EnforceSecurityCase {
	return &security.EnforceSecurityCaseImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceTagSecurity() security.EnforceSecurityTags {
	return &security.EnforceSecurityImpl{
		Credentials: usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceScreeningSecurity() security.EnforceSecurityScreening {
	return &security.EnforceSecurityImpl{
		Credentials: usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceAnnotationSecurity() security.EnforceSecurityAnnotation {
	return &security.EnforceSecurityAnnotationImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceSecurityContinuousScreening() security.EnforceSecurityContinuousScreening {
	return &security.EnforceSecurityContinuousScreeningImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceSecurityAudit() security.EnforceSecurityAudit {
	return &security.EnforceSecurityAuditImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewEnforceSecurityScoring() security.EnforceSecurityScoring {
	return &security.EnforceSecurityScoringImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewDecisionUsecase() DecisionUsecase {
	return DecisionUsecase{
		enforceSecurity:           usecases.NewEnforceDecisionSecurity(),
		enforceSecurityScenario:   usecases.NewEnforceScenarioSecurity(),
		enforceSecurityTestRun:    usecases.NewEnforceTestRunScenarioSecurity(),
		executorFactory:           usecases.NewExecutorFactory(),
		transactionFactory:        usecases.NewTransactionFactory(),
		dataModelRepository:       usecases.Repositories.MarbleDbRepository,
		repository:                usecases.Repositories.MarbleDbRepository,
		orgRepository:             usecases.Repositories.MarbleDbRepository,
		screeningRepository:       usecases.Repositories.MarbleDbRepository,
		webhookEventsSender:       usecases.NewWebhookEventsUsecase(),
		phantomUseCase:            usecases.NewPhantomDecisionUseCase(),
		scenarioTestRunRepository: usecases.Repositories.MarbleDbRepository,
		scenarioEvaluator:         usecases.NewScenarioEvaluator(),
		openSanctionsRepository:   usecases.Repositories.OpenSanctionsRepository,
		taskQueueRepository:       usecases.Repositories.TaskQueueRepository,
		offloadedReader:           usecases.NewOffloadedReader(),
		payloadEnricher:           usecases.NewPayloadEnrichmentUsecase(),
		redisClient:               usecases.Repositories.RedisClient,
	}
}

func (usecases *UsecasesWithCreds) NewAsyncDecisionExecutionUsecase() AsyncDecisionExecutionUsecase {
	return *NewAsyncDecisionExecutionUsecase(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewEnforceDecisionSecurity(),
		usecases.NewEnforceScenarioSecurity(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases *UsecasesWithCreds) NewOffloadedReader() repositories.OffloadedReadWriter {
	return repositories.OffloadedReadWriter{
		Repository:                 usecases.Repositories.MarbleDbRepository,
		BlobRepository:             usecases.Repositories.BlobRepository,
		OffloadingBucketUrl:        usecases.offloadingBucketUrl,
		ScreeningOffloadingEnabled: usecases.screeningOffloadingEnabled,
	}
}

func (usecases *UsecasesWithCreds) NewPhantomDecisionUseCase() decision_phantom.PhantomDecisionUsecase {
	return decision_phantom.NewPhantomDecisionUseCase(
		usecases.NewEnforcePhantomDecisionSecurity(),
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewScenarioEvaluator(),
	)
}

func (usecases *UsecasesWithCreds) NewScenarioEvaluator() evaluate_scenario.ScenarioEvaluator {
	return evaluate_scenario.NewScenarioEvaluator(
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewScreeningUsecase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.Repositories.IngestedDataReadRepository,
		usecases.NewEvaluateAstExpression(),
		usecases.Repositories.MarbleDbRepository,
		usecases.NewFeatureAccessReader(),
		usecases.Repositories.NameRecognitionRepository,
	)
}

func (usecases *UsecasesWithCreds) NewScreeningUsecase() ScreeningUsecase {
	return ScreeningUsecase{
		enforceSecurityScenario:   usecases.NewEnforceScenarioSecurity(),
		enforceSecurityDecision:   usecases.NewEnforceDecisionSecurity(),
		enforceSecurityCase:       usecases.NewEnforceCaseSecurity(),
		enforceSecurity:           usecases.NewEnforceScreeningSecurity(),
		featureAccessReader:       usecases.NewFeatureAccessReader(),
		externalRepository:        usecases.Repositories.MarbleDbRepository,
		caseUsecase:               usecases.NewCaseUseCase(),
		organizationRepository:    usecases.Repositories.MarbleDbRepository,
		inboxReader:               utils.Ptr(usecases.NewInboxReader()),
		scenarioFetcher:           usecases.NewScenarioFetcher(),
		openSanctionsProvider:     usecases.Repositories.OpenSanctionsRepository,
		screeningConfigRepository: usecases.Repositories.MarbleDbRepository,
		taskQueueRepository:       usecases.Repositories.TaskQueueRepository,
		repository:                usecases.Repositories.MarbleDbRepository,
		blobRepository:            usecases.Repositories.BlobRepository,
		blobBucketUrl:             usecases.caseManagerBucketUrl,
		offloadedReader:           usecases.NewOffloadedReader(),
		executorFactory:           usecases.NewExecutorFactory(),
		transactionFactory:        usecases.NewTransactionFactory(),
	}
}

func (usecases *UsecasesWithCreds) NewDecisionWorkflows() decision_workflows.DecisionsWorkflows {
	return decision_workflows.NewDecisionWorkflows(
		usecases.NewCaseUseCase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.NewWebhookEventsUsecase(),
		usecases.NewScenarioEvaluator(),
		usecases.NewEvaluateAstExpression(),
		usecases.Repositories.TaskQueueRepository,
		usecases.caseManagerBucketUrl,
		utils.Ptr(usecases.NewAiAgentUsecase()),
	)
}

func (usecases *UsecasesWithCreds) NewScenarioUsecase() ScenarioUsecase {
	return ScenarioUsecase{
		transactionFactory:        usecases.NewTransactionFactory(),
		scenarioFetcher:           usecases.NewScenarioFetcher(),
		validateScenarioAst:       usecases.NewValidateScenarioAst(),
		executorFactory:           usecases.NewExecutorFactory(),
		enforceSecurity:           usecases.NewEnforceScenarioSecurity(),
		repository:                usecases.Repositories.MarbleDbRepository,
		orgRepository:             usecases.Repositories.MarbleDbRepository,
		dataModelRepository:       usecases.Repositories.MarbleDbRepository,
		workflowRepository:        usecases.Repositories.MarbleDbRepository,
		iterationRepository:       usecases.Repositories.MarbleDbRepository,
		screeningConfigRepository: usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewWorkflowUsecase() WorkflowUsecase {
	return WorkflowUsecase{
		executorFactory:     usecases.NewExecutorFactory(),
		enforceSecurity:     usecases.NewEnforceScenarioSecurity(),
		repository:          usecases.Repositories.MarbleDbRepository,
		scenarioRepository:  usecases.Repositories.MarbleDbRepository,
		validateScenarioAst: usecases.NewValidateScenarioAst(),
	}
}

func (usecases *UsecasesWithCreds) NewScenarioIterationUsecase() ScenarioIterationUsecase {
	return ScenarioIterationUsecase{
		repository:                usecases.Repositories.MarbleDbRepository,
		screeningConfigRepository: usecases.Repositories.MarbleDbRepository,
		screeningProvider:         usecases.Repositories.OpenSanctionsRepository,
		enforceSecurity:           usecases.NewEnforceScenarioSecurity(),
		scenarioFetcher:           usecases.NewScenarioFetcher(),
		validateScenarioIteration: usecases.NewValidateScenarioIteration(),
		executorFactory:           usecases.NewExecutorFactory(),
		transactionFactory:        usecases.NewTransactionFactory(),
		taskQueueRepository:       usecases.Repositories.TaskQueueRepository,
	}
}

func (usecases *UsecasesWithCreds) NewRuleUsecase() RuleUsecase {
	return RuleUsecase{
		enforceSecurity:           usecases.NewEnforceScenarioSecurity(),
		enforceSecurityTestRun:    usecases.NewEnforceTestRunScenarioSecurity(),
		repository:                usecases.Repositories.MarbleDbRepository,
		scenarioFetcher:           usecases.NewScenarioFetcher(),
		transactionFactory:        usecases.NewTransactionFactory(),
		executorFactory:           usecases.NewExecutorFactory(),
		scenarioTestRunRepository: usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewCustomListUseCase() CustomListUseCase {
	return CustomListUseCase{
		enforceSecurity:      usecases.NewEnforceCustomListSecurity(),
		transactionFactory:   usecases.NewTransactionFactory(),
		executorFactory:      usecases.NewExecutorFactory(),
		CustomListRepository: usecases.Repositories.CustomListRepository,
	}
}

func (usecases *UsecasesWithCreds) NewScenarioPublicationUsecase() *ScenarioPublicationUsecase {
	return NewScenarioPublicationUsecase(
		usecases.NewTransactionFactory(),
		usecases.NewExecutorFactory(),
		usecases.Repositories.ScenarioPublicationRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.NewEnforceScenarioSecurity(),
		usecases.NewScenarioFetcher(),
		usecases.NewScenarioPublisher(),
		usecases.NewClientDbIndexEditor(),
		usecases.NewFeatureAccessReader(),
		usecases.Repositories.OpenSanctionsRepository,
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases *UsecasesWithCreds) NewOrganizationIndexesUsecase() OrganizationIndexesUsecase {
	return NewOrganizationIndexesUsecase(
		usecases.NewExecutorFactory(),
		usecases.NewEnforceOrganizationSecurity(),
		&usecases.Repositories.ClientDbRepository,
	)
}

func (usecases *UsecasesWithCreds) NewClientDbIndexEditor() indexes.ClientDbIndexEditor {
	return indexes.NewClientDbIndexEditor(
		usecases.NewExecutorFactory(),
		usecases.NewScenarioFetcher(),
		&usecases.Repositories.ClientDbRepository,
		usecases.NewEnforceScenarioSecurity(),
		usecases.NewEnforceOrganizationSecurity(),
	)
}

func (usecases *UsecasesWithCreds) NewOrganizationUseCase() OrganizationUseCase {
	return NewOrganizationUseCase(
		usecases.NewEnforceOrganizationSecurity(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewOrganizationCreator(),
		usecases.Repositories.OrganizationSchemaRepository,
		usecases.NewExecutorFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.Repositories.MarbleDbRepository,
		usecases.license.IsManagedMarble,
	)
}

func (usecases *UsecasesWithCreds) NewTenantUsecase() TenantUsecase {
	return NewTenantUsecase(
		usecases.NewEnforceTenantSecurity(),
		usecases.NewTransactionFactory(),
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases *UsecasesWithCreds) NewTenantOIDCUsecase() TenantOIDCUsecase {
	return NewTenantOIDCUsecase(
		usecases.NewEnforceTenantSecurity(),
		usecases.NewTransactionFactory(),
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.license.Sso,
		usecases.allowInsecureTenantOIDC,
	)
}

func (usecases *UsecasesWithCreds) NewEnforceTenantSecurity() security.EnforceSecurityTenant {
	return &security.EnforceSecurityTenantImpl{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
}

func (usecases *UsecasesWithCreds) NewDataModelUseCase() usecase {
	return usecase{
		clientDbIndexEditor:           usecases.NewClientDbIndexEditor(),
		dataModelRepository:           usecases.Repositories.MarbleDbRepository,
		enforceSecurity:               usecases.NewEnforceOrganizationSecurity(),
		executorFactory:               usecases.NewExecutorFactory(),
		organizationSchemaRepository:  usecases.Repositories.OrganizationSchemaRepository,
		transactionFactory:            usecases.NewTransactionFactory(),
		dataModelIngestedDataReadRepo: usecases.Repositories.IngestedDataReadRepository,
		indexEditor:                   usecases.NewClientDbIndexEditor(),
		taskQueueRepository:           usecases.Repositories.TaskQueueRepository,
		destroyUsecase:                usecases.NewDataModelDestroyUsecase(),
	}
}

func (usecases *UsecasesWithCreds) NewAnalyticsSettingsUsecase() AnalyticsSettingsUsecase {
	return AnalyticsSettingsUsecase{
		enforceSecurity: usecases.NewEnforceOrganizationSecurity(),
		repository:      usecases.Repositories.MarbleDbRepository,
		executorFactory: usecases.NewExecutorFactory(),
	}
}

func (usecases *UsecasesWithCreds) NewIngestionUseCase() IngestionUseCase {
	return IngestionUseCase{
		enforceSecurity:                     usecases.NewEnforceIngestionSecurity(),
		transactionFactory:                  usecases.NewTransactionFactory(),
		executorFactory:                     usecases.NewExecutorFactory(),
		scoringScoreUsecase:                 usecases.NewScoringScoresUsecase(),
		ingestionRepository:                 usecases.Repositories.IngestionRepository,
		blobRepository:                      usecases.Repositories.BlobRepository,
		dataModelRepository:                 usecases.Repositories.MarbleDbRepository,
		uploadLogRepository:                 usecases.Repositories.UploadLogRepository,
		payloadEnricher:                     usecases.Usecases.NewPayloadEnrichmentUsecase(),
		ingestionBucketUrl:                  usecases.ingestionBucketUrl,
		continuousScreeningRepository:       usecases.Repositories.MarbleDbRepository,
		continuousScreeningClientRepository: &usecases.Repositories.ClientDbRepository,
		featureAccessReader:                 usecases.NewFeatureAccessReader(),
		graphRepository:                     usecases.Repositories.MarbleDbRepository,
		graphRelationRepository:             usecases.Repositories.MarbleDbRepository,
		graphIncrementalRepository:          usecases.Repositories.MarbleDbRepository,
		batchIngestionMaxSize:               usecases.Usecases.batchIngestionMaxSize,
		taskEnqueuer:                        usecases.Repositories.TaskQueueRepository,
		webhookEventsUsecase:                usecases.NewWebhookEventsUsecase(),
		isManagedMarble:                     usecases.license.IsManagedMarble,
	}
}

func (usecases *UsecasesWithCreds) NewRunScheduledExecution() worker_jobs.RunScheduledExecution {
	return *worker_jobs.NewRunScheduledExecution(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.Repositories.IngestedDataReadRepository,
		usecases.NewTransactionFactory(),
		usecases.Repositories.TaskQueueRepository,
		usecases.Repositories.ScenarioPublicationRepository,
		usecases.Repositories.BlobRepository,
		usecases.offloadingBucketUrl,
	)
}

func (usecases *UsecasesWithCreds) NewBatchExecutionCoordinator() *worker_jobs.BatchExecutionCoordinator {
	c := worker_jobs.NewBatchExecutionCoordinator(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewOffloadedReader(),
		usecases.Repositories.BlobRepository,
		usecases.offloadingBucketUrl,
		usecases.NewWebhookEventsUsecase(),
		usecases.NewScenarioFetcher(),
		usecases.NewPhantomDecisionUseCase(),
		usecases.NewScenarioEvaluator(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.batchExecutionConcurrency,
	)
	return &c
}

func (usecases *UsecasesWithCreds) NewBatchExecutionCoordinatorWorker() *worker_jobs.BatchExecutionCoordinatorWorker {
	return worker_jobs.NewBatchExecutionCoordinatorWorker(usecases.NewBatchExecutionCoordinator())
}

func (usecases *UsecasesWithCreds) NewScheduledExecutionUsecase() ScheduledExecutionUsecase {
	return ScheduledExecutionUsecase{
		enforceSecurity:     usecases.NewEnforceDecisionSecurity(),
		transactionFactory:  usecases.NewTransactionFactory(),
		executorFactory:     usecases.NewExecutorFactory(),
		repository:          usecases.Repositories.MarbleDbRepository,
		taskQueueRepository: usecases.Repositories.TaskQueueRepository,
	}
}

func (usecases *UsecasesWithCreds) NewUserUseCase() UserUseCase {
	return UserUseCase{
		enforceUserSecurity:    usecases.NewEnforceUserSecurity(),
		executorFactory:        usecases.NewExecutorFactory(),
		transactionFactory:     usecases.NewTransactionFactory(),
		userRepository:         usecases.Repositories.MarbleDbRepository,
		grantRepository:        usecases.Repositories.MarbleDbRepository,
		organizationRepository: usecases.Repositories.MarbleDbRepository,
		firebaseAdmin:          usecases.firebaseAdmin,
		featureAccessReader:    usecases.NewFeatureAccessReader(),
	}
}

func (usecases *UsecasesWithCreds) NewInboxReader() inboxes.InboxReader {
	sec := security.EnforceSecurityInboxes{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
	return inboxes.InboxReader{
		EnforceSecurity: sec,
		InboxRepository: usecases.Repositories.MarbleDbRepository,
		Credentials:     usecases.Credentials,
		ExecutorFactory: usecases.NewExecutorFactory(),
	}
}

func (usecases *UsecasesWithCreds) NewCaseUseCase() *CaseUseCase {
	return &CaseUseCase{
		enforceSecurity:         usecases.NewEnforceCaseSecurity(),
		enforceSecurityTags:     usecases.NewEnforceTagSecurity(),
		enforceSecurityDecision: usecases.NewEnforceDecisionSecurity(),
		transactionFactory:      usecases.NewTransactionFactory(),
		executorFactory:         usecases.NewExecutorFactory(),
		repository:              usecases.Repositories.MarbleDbRepository,
		cache:                   usecases.Repositories.RedisClient,
		decisionRepository:      usecases.Repositories.MarbleDbRepository,
		inboxReader:             usecases.NewInboxReader(),
		caseManagerBucketUrl:    usecases.caseManagerBucketUrl,
		blobRepository:          usecases.Repositories.BlobRepository,
		webhookEventsUsecase:    usecases.NewWebhookEventsUsecase(),
		screeningRepository:     usecases.Repositories.MarbleDbRepository,
		ingestedDataReader:      usecases.NewIngestedDataReaderUsecase(),
		caseEntityReader:        usecases.NewCaseEntityReader(),
		taskQueueRepository:     usecases.Repositories.TaskQueueRepository,
		featureAccessReader:     usecases.NewFeatureAccessReader(),
		publicApiAdapterUsecase: usecases.NewPublicApiAdapterUsecase(),
		scoringScoreUsecase:     usecases.NewScoringScoresUsecase(),
		offloadedReader:         usecases.NewOffloadedReader(),
	}
}

func (usecases *UsecasesWithCreds) NewSuspiciousActivityReportUsecase() *SuspiciousActivityReportUsecase {
	return &SuspiciousActivityReportUsecase{
		executorFactory:      usecases.NewExecutorFactory(),
		transactionFactory:   usecases.NewTransactionFactory(),
		enforceCaseSecurity:  usecases.NewEnforceCaseSecurity(),
		caseUsecase:          usecases.NewCaseUseCase(),
		repository:           usecases.Repositories.MarbleDbRepository,
		blobRepository:       usecases.NewCaseUseCase().blobRepository,
		caseManagerBucketUrl: usecases.caseManagerBucketUrl,
	}
}

func (usecases *UsecasesWithCreds) NewSarGenerationUsecase() *sargen.Usecase {
	repo := usecases.Repositories.MarbleDbRepository
	return sargen.NewUsecase(sargen.Deps{
		ExecutorFactory:     usecases.NewExecutorFactory(),
		TransactionFactory:  usecases.NewTransactionFactory(),
		EnforceCaseSecurity: usecases.NewEnforceCaseSecurity(),
		Repository:          repo,
		CaseEvents:          repo,
		CaseReader:          repo,
		InboxReader:         utils.Ptr(usecases.NewInboxReader()),
		BlobRepository:      usecases.Repositories.BlobRepository,
		BucketUrl:           usecases.caseManagerBucketUrl,
		SelectionRepo:       repo,
		DecisionReader:      repo,
		CaseEntityLister:    repo,
		CaseEntityObjects:   usecases.NewCaseEntityReader(),
		IngestedReader:      usecases.NewIngestedDataReaderUsecase(),
		DataModelReader:     utils.Ptr(usecases.NewDataModelUseCase()),
		Generation:          repo,
		Enqueuer:            usecases.Repositories.TaskQueueRepository,
		AiAccess:            sargen.AiAccessFromCaseReview(utils.Ptr(usecases.NewAiAgentUsecase())),
		JobTimeout:          utils.GetEnvDuration("SAR_GENERATION_TIMEOUT", engine.DefaultTimeout),
	})
}

// NewSarGenerationWorker builds the River worker of SAR generation jobs. The
// orchestrator reads with the declaration's organization, not the credentials.
// timeout is SAR_GENERATION_TIMEOUT and parallelism SAR_GENERATION_PARALLELISM
// (<= 0 -> engine defaults), traceBucketUrl SAR_GENERATION_TRACE_BUCKET_URL
// (empty: no trace is stored), all parsed by the worker config.
func (usecases *UsecasesWithCreds) NewSarGenerationWorker(timeout time.Duration, parallelism int,
	traceBucketUrl string,
) *engine.Worker {
	repo := usecases.Repositories.MarbleDbRepository
	var traces engine.TraceStore
	if traceBucketUrl != "" {
		traces = engine.BlobTraceStore{Blobs: usecases.Repositories.BlobRepository, BucketUrl: traceBucketUrl}
	}
	aiAgent := usecases.NewAiAgentUsecase()
	prompts := engine.FSPrompts{FS: usecases.aiPromptsFS}
	o := engine.NewOrchestrator(engine.Deps{
		ExecutorFactory:    usecases.NewExecutorFactory(),
		TransactionFactory: usecases.NewTransactionFactory(),
		Declarations:       repo,
		Selection:          repo,
		Generation:         repo,
		DataModels:         utils.Ptr(usecases.NewDataModelUseCase()),
		CaseContext:        repo,
		Runner:             engine.NewAgentRunner(engine.NewLlmberjackLLM(&aiAgent, usecases.aiAgentModelConfig), prompts, engine.AgentLimits{}),
		Prompts:            prompts,
		Traces:             traces,
		FormatGetter:       formats.Get,
		Parallelism:        parallelism,
	})
	return engine.NewWorker(o, repo, usecases.NewExecutorFactory(), timeout)
}

func (usecases *UsecasesWithCreds) NewInboxUsecase() InboxUsecase {
	sec := security.EnforceSecurityInboxes{
		EnforceSecurity: usecases.NewEnforceSecurity(),
		Credentials:     usecases.Credentials,
	}
	executorFactory := usecases.NewExecutorFactory()
	return InboxUsecase{
		enforceSecurity:    sec,
		inboxRepository:    usecases.Repositories.MarbleDbRepository,
		userRepository:     usecases.Repositories.MarbleDbRepository,
		credentials:        usecases.Credentials,
		transactionFactory: usecases.NewTransactionFactory(),
		executorFactory:    executorFactory,
		inboxReader:        usecases.NewInboxReader(),
		inboxUsers: inboxes.InboxUsers{
			EnforceSecurity:     sec,
			InboxUserRepository: usecases.Repositories.MarbleDbRepository,
			Credentials:         usecases.Credentials,
			TransactionFactory:  usecases.NewTransactionFactory(),
			ExecutorFactory:     executorFactory,
			UserRepository:      usecases.Repositories.MarbleDbRepository,
			GrantRepository:     usecases.Repositories.MarbleDbRepository,
			Cache:               usecases.Repositories.RedisClient,
		},
	}
}

func (usecases *UsecasesWithCreds) NewTagUseCase() TagUseCase {
	return TagUseCase{
		enforceSecurity:    usecases.NewEnforceTagSecurity(),
		transactionFactory: usecases.NewTransactionFactory(),
		executorFactory:    usecases.NewExecutorFactory(),
		repository:         usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewApiKeyUseCase() ApiKeyUseCase {
	return ApiKeyUseCase{
		executorFactory:    usecases.NewExecutorFactory(),
		transactionFactory: usecases.NewTransactionFactory(),
		enforceSecurity: &security.EnforceSecurityApiKeyImpl{
			EnforceSecurity: usecases.NewEnforceSecurity(),
			Credentials:     usecases.Credentials,
		},
		apiKeyRepository:    usecases.Repositories.MarbleDbRepository,
		featureAccessReader: usecases.NewFeatureAccessReader(),
	}
}

func (usecases *UsecasesWithCreds) NewAnalyticsUseCase() AnalyticsUseCase {
	return AnalyticsUseCase{
		enforceSecurity: &security.EnforceSecurityAnalyticsImpl{
			EnforceSecurity: usecases.NewEnforceSecurity(),
			Credentials:     usecases.Credentials,
		},
		analyticsRepository: &usecases.Repositories.MarbleAnalyticsRepository,
	}
}

func (usecases *UsecasesWithCreds) NewLicenseUsecase() ProtectedLicenseUseCase {
	return ProtectedLicenseUseCase{
		enforceSecurity:      security.NewEnforceSecurity(usecases.Credentials),
		transactionFactory:   usecases.NewTransactionFactory(),
		executorFactory:      usecases.NewExecutorFactory(),
		licenseRepository:    usecases.Repositories.MarbleDbRepository,
		offlineLicenseSigner: usecases.offlineLicenseSigner,
	}
}

func (usecases *UsecasesWithCreds) NewFeatureFlagUsecase() FeatureFlagUsecase {
	return FeatureFlagUsecase{
		enforceSecurity:    security.NewEnforceSecurity(usecases.Credentials),
		transactionFactory: usecases.NewTransactionFactory(),
		executorFactory:    usecases.NewExecutorFactory(),
		repository:         usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewWebhookEventsUsecase() webhooks.WebhookEventsUsecase {
	return webhooks.NewWebhookEventsUsecase(
		security.NewEnforceSecurity(usecases.Credentials),
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.Usecases.failedWebhooksRetryPageSize,
		usecases.Usecases.license.Webhooks,
		usecases.NewPublicApiAdapterUsecase(),
	)
}

func (usecases *UsecasesWithCreds) NewWebhooksUsecase() webhooks.WebhooksUsecase {
	return webhooks.NewWebhooksUsecase(
		security.NewEnforceSecurity(usecases.Credentials),
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		webhooks.NewWebhookDeliveryService(webhooks.WebhookDeliveryConfig{
			AllowInsecureURLs: usecases.Usecases.allowInsecureWebhookURLs,
			MarbleVersion:     usecases.Usecases.apiVersion,
			IPWhitelist:       usecases.Usecases.webhookIPWhitelist,
		}),
	)
}

func (usecases *UsecasesWithCreds) NewRuleSnoozeUsecase() RuleSnoozeUsecase {
	return NewRuleSnoozeUsecase(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewCaseUseCase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		security.NewEnforceSecurity(usecases.Credentials),
	)
}

func (usecases UsecasesWithCreds) NewAsyncDecisionWorker() *worker_jobs.AsyncDecisionWorker {
	w := worker_jobs.NewAsyncDecisionWorker(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewTransactionFactory(),
		usecases.NewOffloadedReader(),
		usecases.NewWebhookEventsUsecase(),
		usecases.NewScenarioFetcher(),
		usecases.NewPhantomDecisionUseCase(),
		usecases.NewScenarioEvaluator(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
	)
	return &w
}

func (usecases UsecasesWithCreds) NewNewAsyncScheduledExecWorker() *worker_jobs.AsyncScheduledExecWorker {
	w := worker_jobs.NewAsyncScheduledExecWorker(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
	)
	return &w
}

func (usecases UsecasesWithCreds) NewIndexCreationWorker() *worker_jobs.IndexCreationWorker {
	w := worker_jobs.NewIndexCreationWorker(
		usecases.NewExecutorFactory(),
		&usecases.Repositories.ClientDbRepository,
	)
	return &w
}

func (usecases UsecasesWithCreds) NewLifecycleIndexProvisionWorker() *worker_jobs.LifecycleIndexProvisionWorker {
	return worker_jobs.NewLifecycleIndexProvisionWorker(usecases.NewExecutorFactory(), usecases.Repositories.MarbleDbRepository, &usecases.Repositories.ClientDbRepository)
}

func (usecases UsecasesWithCreds) NewIndexCreationStatusWorker() *worker_jobs.IndexCreationStatusWorker {
	w := worker_jobs.NewIndexCreationStatusWorker(
		usecases.NewExecutorFactory(),
		&usecases.Repositories.ClientDbRepository,
	)
	return &w
}

func (usecases UsecasesWithCreds) NewGraphBuildWorker(interval time.Duration) *worker_jobs.GraphBuildWorker {
	builder := worker_jobs.NewGraphBuilder(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
	)
	return worker_jobs.NewGraphBuildWorker(builder, usecases.NewExecutorFactory(), interval)
}

func (usecases UsecasesWithCreds) NewIndexCleanupWorker() *worker_jobs.IndexCleanupWorker {
	w := worker_jobs.NewIndexCleanupWorker(
		usecases.NewExecutorFactory(),
		&usecases.Repositories.ClientDbRepository,
	)
	return &w
}

func (usecases UsecasesWithCreds) NewIndexDeletionWorker() *worker_jobs.IndexDeletionWorker {
	w := worker_jobs.NewIndexDeletionWorker(
		usecases.NewExecutorFactory(),
		&usecases.Repositories.ClientDbRepository,
		usecases.NewClientDbIndexEditor(),
	)
	return &w
}

func (usecases UsecasesWithCreds) NewIndexDeletionByNameWorker() *worker_jobs.IndexDeletionByNameWorker {
	return worker_jobs.NewIndexDeletionByNameWorker(
		usecases.NewExecutorFactory(),
		&usecases.Repositories.ClientDbRepository,
	)
}

func (usecases UsecasesWithCreds) NewTestRunSummaryWorker() *worker_jobs.TestRunSummaryWorker {
	w := worker_jobs.NewTestRunSummaryWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
	)
	return &w
}

func (usecases UsecasesWithCreds) NewMatchEnrichmentWorker() *worker_jobs.MatchEnrichmentWorker {
	w := worker_jobs.NewMatchEnrichmentWorker(
		usecases.NewExecutorFactory(),
		usecases.Usecases.Repositories.OpenSanctionsRepository,
		usecases.NewScreeningUsecase(),
		usecases.Repositories.MarbleDbRepository,
	)
	return &w
}

func (usecases UsecasesWithCreds) NewOffloadingWorker() *worker_jobs.OffloadingWorker {
	return worker_jobs.NewOffloadingWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.BlobRepository,
		usecases.offloadingBucketUrl,
		usecases.offloadingConfig,
	)
}

func (usecases UsecasesWithCreds) NewAutoAssignmentWorker() *worker_jobs.AutoAssignmentWorker {
	return worker_jobs.NewAutoAssignmentWorker(
		usecases.NewFeatureAccessReader(),
		usecases.Usecases.NewAutoAssignmentUsecase(),
	)
}

func (usecases UsecasesWithCreds) NewAnalyticsExportWorker() *worker_jobs.AnalyticsExportWorker {
	return worker_jobs.NewAnalyticsExportWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewAnalyticsExecutorFactory(),
		usecases.license,
		usecases.Repositories.MarbleDbRepository,
		usecases.analyticsConfig,
	)
}

func (usecases UsecasesWithCreds) NewAnalyticsMergeWorker() *worker_jobs.AnalyticsMergeWorker {
	return worker_jobs.NewAnalyticsMergeWorker(
		usecases.NewExecutorFactory(),
		usecases.NewAnalyticsExecutorFactory(),
		usecases.license,
		usecases.Repositories.MarbleDbRepository,
		usecases.analyticsConfig,
		usecases.Repositories.BlobRepository,
	)
}

func (usecases UsecasesWithCreds) NewCaseEntityReader() caseEntityReader {
	return caseEntityReader{
		clientDbRepository: usecases.Repositories.IngestedDataReadRepository,
		executorFactory:    usecases.NewExecutorFactory(),
		dataModelUsecase:   usecases.NewDataModelUseCase(),
	}
}

func (usecases UsecasesWithCreds) NewIngestedDataReaderUsecase() IngestedDataReaderUsecase {
	return NewIngestedDataReaderUsecase(
		usecases.Repositories.IngestedDataReadRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.NewDataModelUseCase(),
	)
}

func (usecases *UsecasesWithCreds) NewGraphWalkUsecase() GraphWalkUsecase {
	return GraphWalkUsecase{
		enforceSecurity:         usecases.NewEnforceSecurity(),
		executorFactory:         usecases.NewExecutorFactory(),
		featureAccessReader:     usecases.NewFeatureAccessReader(),
		dataModelRepository:     usecases.Repositories.MarbleDbRepository,
		graphRepository:         usecases.Repositories.MarbleDbRepository,
		graphRelationRepository: usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewGraphRelationUsecase() GraphRelationUsecase {
	return GraphRelationUsecase{
		enforceSecurity:         usecases.NewEnforceOrganizationSecurity(),
		executorFactory:         usecases.NewExecutorFactory(),
		featureAccessReader:     usecases.NewFeatureAccessReader(),
		dataModelRepository:     usecases.Repositories.MarbleDbRepository,
		graphRelationRepository: usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases UsecasesWithCreds) NewFeatureAccessReader() feature_access.FeatureAccessReader {
	return feature_access.NewFeatureAccessReader(
		usecases.NewEnforceOrganizationSecurity(),
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.Repositories.RedisClient,
		usecases.Usecases.license,
		usecases.Usecases.hasAnalyticsSetup,
		usecases.Usecases.hasOpensanctionsSetup,
		usecases.Usecases.hasNameRecognizerSetup,
	)
}

func (usecases *UsecasesWithCreds) NewScenarioTestRunUseCase() ScenarioTestRunUsecase {
	return ScenarioTestRunUsecase{
		transactionFactory:         usecases.NewTransactionFactory(),
		executorFactory:            usecases.NewExecutorFactory(),
		enforceSecurity:            usecases.NewEnforceTestRunScenarioSecurity(),
		repository:                 usecases.Repositories.MarbleDbRepository,
		orgRepository:              usecases.Repositories.MarbleDbRepository,
		clientDbIndexEditor:        usecases.NewClientDbIndexEditor(),
		scenarioRepository:         usecases.Repositories.MarbleDbRepository,
		scenarioIteratorRepository: usecases.Repositories.MarbleDbRepository,
		featureAccessReader:        usecases.NewFeatureAccessReader(),
		screeningConfigRepository:  usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewEntityAnnotationUsecase() EntityAnnotationUsecase {
	return EntityAnnotationUsecase{
		enforceSecurityAnnotation:  usecases.NewEnforceAnnotationSecurity(),
		repository:                 usecases.Repositories.MarbleDbRepository,
		dataModelRepository:        usecases.Repositories.MarbleDbRepository,
		ingestedDataReadRepository: usecases.Repositories.IngestedDataReadRepository,
		caseUsecase:                usecases.NewCaseUseCase(),
		tagRepository:              usecases.Repositories.MarbleDbRepository,
		blobRepository:             usecases.Repositories.BlobRepository,
		bucketUrl:                  usecases.caseManagerBucketUrl,
		taskQueueRepository:        usecases.Repositories.TaskQueueRepository,
		executorFactory:            usecases.NewExecutorFactory(),
		transactionFactory:         usecases.NewTransactionFactory(),
	}
}

func (usecases *UsecasesWithCreds) NewAiAgentUsecase() ai_agent.AiAgentUsecase {
	return ai_agent.NewAiAgentUsecase(
		usecases.NewEnforceCaseSecurity(),
		usecases.NewEnforceDecisionSecurity(),
		usecases.NewEnforceOrganizationSecurity(),
		usecases.NewEnforceScenarioSecurity(),
		usecases.Repositories.MarbleDbRepository,
		usecases.NewInboxReader(),
		usecases.NewExecutorFactory(),
		usecases.NewIngestedDataReaderUsecase(),
		usecases.NewDataModelUseCase(),
		utils.Ptr(usecases.NewRuleUsecase()),
		utils.Ptr(usecases.NewCustomListUseCase()),
		utils.Ptr(usecases.NewScenarioUsecase()),
		usecases.NewBillingUsecase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.BlobRepository,
		usecases.NewOffloadedReader(),
		usecases.Repositories.TaskQueueRepository,
		usecases.NewTransactionFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.Repositories.TaskQueueRepository,
		utils.Ptr(usecases.NewScreeningUsecase()),
		usecases.aiAgentConfig,
		usecases.caseManagerBucketUrl, // TODO: I think we could avoid passing the caseManagerBucketURL here only for the creation of the model
		usecases.aiPromptsFS,
		usecases.aiAgentModelConfig,
	)
}

func (usecases *UsecasesWithCreds) NewCaseReviewWorker(timeout time.Duration) *ai_agent.CaseReviewWorker {
	w := ai_agent.NewCaseReviewWorker(
		usecases.Repositories.BlobRepository,
		usecases.caseManagerBucketUrl,
		utils.Ptr(usecases.NewAiAgentUsecase()),
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		timeout,
	)
	return &w
}

func (usecases *UsecasesWithCreds) NewScreeningHitSuggestionWorker(timeout time.Duration) *ai_agent.ScreeningHitSuggestionWorker {
	w := ai_agent.NewScreeningHitSuggestionWorker(
		utils.Ptr(usecases.NewAiAgentUsecase()),
		timeout,
	)
	return &w
}

func (usecases *UsecasesWithCreds) NewRuleDescriptionWorker(timeout time.Duration) *ai_agent.RuleDescriptionWorker {
	w := ai_agent.NewRuleDescriptionWorker(
		utils.Ptr(usecases.NewAiAgentUsecase()),
		timeout,
	)
	return &w
}

func (usecases *UsecasesWithCreds) NewUserSettingsUsecase() UserSettingsUsecase {
	return UserSettingsUsecase{
		executorFactory: usecases.NewExecutorFactory(),
		enforceSecurity: usecases.NewEnforceSecurity(),
		repository:      usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewDecisionWorkflowsWorker() *decision_workflows.DecisionWorkflowsWorker {
	decisionUsecase := usecases.NewDecisionUsecase()
	return decision_workflows.NewDecisionWorkflowsWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewDecisionWorkflows(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
		usecases.Repositories.MarbleDbRepository,
		&decisionUsecase,
	)
}

func (usecases *UsecasesWithCreds) NewCaseAnalyticsUsecase() CaseAnalyticsUsecase {
	return CaseAnalyticsUsecase{
		executorFactory: usecases.NewExecutorFactory(),
		inboxReader:     usecases.NewInboxReader(),
		license:         usecases.license,
		repository:      usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewAnalyticsQueryUsecase() AnalyticsQueryUsecase {
	return AnalyticsQueryUsecase{
		enforceSecurity:    usecases.NewEnforceScenarioSecurity(),
		executorFactory:    usecases.NewExecutorFactory(),
		analyticsFactory:   usecases.NewAnalyticsExecutorFactory(),
		license:            usecases.license,
		scenarioRepository: usecases.Repositories.MarbleDbRepository,
		inboxReader:        usecases.NewInboxReader(),
	}
}

func (usecases *UsecasesWithCreds) NewAnalyticsMetadataUsecase() AnalyticsMetadataUsecase {
	return AnalyticsMetadataUsecase{
		enforceSecurity:    usecases.NewEnforceScenarioSecurity(),
		executorFactory:    usecases.NewExecutorFactory(),
		analyticsFactory:   usecases.NewAnalyticsExecutorFactory(),
		scenarioRepository: usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningUsecase() *continuous_screening.ContinuousScreeningUsecase {
	return continuous_screening.NewContinuousScreeningUsecase(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewEnforceSecurityContinuousScreening(),
		usecases.NewEnforceCaseSecurity(),
		usecases.NewEnforceScreeningSecurity(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		&usecases.Repositories.ClientDbRepository,
		usecases.Repositories.OrganizationSchemaRepository,
		usecases.Repositories.IngestedDataReadRepository,
		utils.Ptr(usecases.NewIngestionUseCase()),
		usecases.Repositories.OpenSanctionsRepository,
		usecases.NewCaseUseCase(),
		utils.Ptr(usecases.NewInboxReader()),
		utils.Ptr(usecases.NewInboxUsecase()),
		usecases.NewFeatureAccessReader(),
		usecases.NewEntityAnnotationUsecase(),
		usecases.NewWebhookEventsUsecase(),
		usecases.NewOffloadedReader(),
	)
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningDoScreeningWorker() *continuous_screening.DoScreeningWorker {
	return continuous_screening.NewDoScreeningWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		&usecases.Repositories.ClientDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
		usecases.NewContinuousScreeningUsecase(),
		usecases.NewOffloadedReader(),
	)
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningRegisterObjectWorker() *continuous_screening.RegisterObjectWorker {
	return continuous_screening.NewRegisterObjectWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		&usecases.Repositories.ClientDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
		usecases.NewContinuousScreeningUsecase(),
		usecases.NewOffloadedReader(),
	)
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningEnsureDeltaTrackWorker() *continuous_screening.EnsureDeltaTrackWorker {
	return continuous_screening.NewEnsureDeltaTrackWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		&usecases.Repositories.ClientDbRepository,
	)
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningApplyDeltaFileWorker(rates continuous_screening.DeltaSearchRates) *continuous_screening.ApplyDeltaFileWorker {
	return continuous_screening.NewApplyDeltaFileWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.RedisClient,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.Repositories.BlobRepository,
		usecases.Repositories.OpenSanctionsRepository,
		usecases.continuousScreeningBucketUrl,
		usecases.NewContinuousScreeningUsecase(),
		usecases.NewOffloadedReader(),
		rates,
	)
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningScanDatasetUpdatesWorker() *continuous_screening.ScanDatasetUpdatesWorker {
	return continuous_screening.NewScanDatasetUpdatesWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.OpenSanctionsRepository.Config,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.OpenSanctionsRepository,
		usecases.Repositories.BlobRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.NewFeatureAccessReader(),
		usecases.continuousScreeningBucketUrl,
	)
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningIndexingMonitorWorker(
	alertThreshold time.Duration,
) *continuous_screening.IndexingMonitorWorker {
	return continuous_screening.NewIndexingMonitorWorker(
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.OpenSanctionsRepository,
		alertThreshold,
	)
}

func (usecases *UsecasesWithCreds) NewContinuousScreeningMatchEnrichmentWorker() *continuous_screening.ContinuousScreeningMatchEnrichmentWorker {
	return continuous_screening.NewContinuousScreeningMatchEnrichmentWorker(
		usecases.NewExecutorFactory(),
		usecases.Repositories.OpenSanctionsRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewOffloadedReader(),
	)
}

func (usecases *UsecasesWithCreds) NewGenerateThumbnailWorker() *worker_jobs.GenerateThumbnailWorker {
	return worker_jobs.NewGenerateThumbnailWorker(
		usecases.Repositories.BlobRepository,
	)
}

func (usecases *UsecasesWithCreds) NewAuditUsecase() AuditUsecase {
	return NewAuditUsecase(
		usecases.NewEnforceSecurityAudit(),
		usecases.NewExecutorFactory(),
		usecases.license,
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases UsecasesWithCreds) NewScheduledScenarioWorker() *worker_jobs.ScheduledScenarioWorker {
	runScheduledExecution := usecases.NewRunScheduledExecution()
	return worker_jobs.NewScheduledScenarioWorker(&runScheduledExecution)
}

func (usecases UsecasesWithCreds) NewScheduledExecutionWorker() *worker_jobs.ScheduledExecutionWorker {
	runScheduledExecution := usecases.NewRunScheduledExecution()
	return worker_jobs.NewScheduledExecutionWorker(&runScheduledExecution)
}

func (usecases UsecasesWithCreds) NewScheduledExecutionCancelFinalizerWorker() *worker_jobs.ScheduledExecutionCancelFinalizerWorker {
	runScheduledExecution := usecases.NewRunScheduledExecution()
	return worker_jobs.NewScheduledExecutionCancelFinalizerWorker(&runScheduledExecution)
}

func (usecases UsecasesWithCreds) NewCsvIngestionWorker() *CsvIngestionWorker {
	ingestionUsecase := usecases.NewIngestionUseCase()
	return NewCsvIngestionWorker(&ingestionUsecase)
}

func (usecases UsecasesWithCreds) NewWebhookDispatchWorker() *worker_jobs.WebhookDispatchWorker {
	return worker_jobs.NewWebhookDispatchWorker(
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
	)
}

func (usecases UsecasesWithCreds) NewWebhookDeliveryWorker() *worker_jobs.WebhookDeliveryWorker {
	deliveryService := webhooks.NewWebhookDeliveryService(webhooks.WebhookDeliveryConfig{
		AllowInsecureURLs: usecases.Usecases.allowInsecureWebhookURLs,
		MarbleVersion:     usecases.Usecases.apiVersion,
		IPWhitelist:       usecases.Usecases.webhookIPWhitelist,
	})

	return worker_jobs.NewWebhookDeliveryWorker(
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.TaskQueueRepository,
		deliveryService,
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
	)
}

func (usecases UsecasesWithCreds) NewWebhookCleanupWorker() *worker_jobs.WebhookCleanupWorker {
	return worker_jobs.NewWebhookCleanupWorker(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
	)
}

func (usecases UsecasesWithCreds) NewScoreComputationWorker() *scoring_jobs.ScoreComputationWorker {
	return scoring_jobs.NewScoreComputationWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.NewScoringScoresUsecase(),
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases UsecasesWithCreds) NewTriggeredScoreComputationWorker() *scoring_jobs.TriggeredScoreComputationWorker {
	return scoring_jobs.NewTriggeredScoreComputationWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.NewScoringRulesetsUsecase(),
		usecases.NewScoringScoresUsecase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.NewOffloadedReader(),
	)
}

func (usecases UsecasesWithCreds) NewAsyncDecisionExecutionWorker() *worker_jobs.AsyncDecisionExecutionWorker {
	ingestionUsecase := usecases.NewIngestionUseCase()
	decisionUsecase := usecases.NewDecisionUsecase()
	return worker_jobs.NewAsyncDecisionExecutionWorker(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		&ingestionUsecase,
		&decisionUsecase,
		usecases.NewWebhookEventsUsecase(),
	)
}

func (usecases UsecasesWithCreds) NewAsyncDecisionExecutionCleanupWorker() *worker_jobs.AsyncDecisionExecutionCleanupWorker {
	return worker_jobs.NewAsyncDecisionExecutionCleanupWorker(
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
	)
}

func (usecases UsecasesWithCreds) NewRulesetDryRunWorker() *scoring_jobs.RulesetDryRunWorker {
	return scoring_jobs.NewRulesetDryRunWorker(
		usecases.NewExecutorFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.NewScoringRulesetsUsecase(),
		usecases.NewScoringScoresUsecase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
	)
}

func (usecases UsecasesWithCreds) NewInitialComputationWorker() *scoring_jobs.InitialComputationWorker {
	return scoring_jobs.NewInitialComputationWorker(
		usecases.NewExecutorFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.NewScoringScoresUsecase(),
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases UsecasesWithCreds) NewInitialInsertionWorker() *scoring_jobs.InitialInsertionWorker {
	return scoring_jobs.NewInitialInsertionWorker(
		usecases.NewExecutorFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.NewScoringRulesetsUsecase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
	)
}

func (usecases *UsecasesWithCreds) NewDataModelDestroyUsecase() DataModelDestroyUsecase {
	return NewDataModelDestroyUsecase(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewEnforceOrganizationSecurity(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.OrganizationSchemaRepository,
	)
}

func (usecases *UsecasesWithCreds) NewPublicApiAdapterUsecase() PublicApiAdapterUsecase {
	return PublicApiAdapterUsecase{
		enforceSecurity: usecases.NewEnforceOrganizationSecurity(),
		repository:      usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *UsecasesWithCreds) NewOrgImportUsecase() OrgImportUsecase {
	return NewOrgImportUsecase(
		usecases.NewWithRootImpersonatedExecutor,
		usecases.NewTransactionFactory(),
		security.EnforceSecurityOrgImportImpl{
			EnforceSecurity: usecases.NewEnforceSecurity(),
			Credentials:     usecases.Credentials,
		},
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.firebaseAdmin,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewDataModelUseCase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.CustomListRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewClientDbIndexEditor(),
		usecases.NewScenarioPublicationUsecase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewIngestionUseCase(),
		usecases.NewDecisionUsecase(),
	)
}

func (usecases *UsecasesWithCreds) NewOrgExportUsecase() OrgExportUsecase {
	return NewOrgExportUsecase(
		usecases.NewExecutorFactory(),
		security.EnforceSecurityOrgImportImpl{
			EnforceSecurity: usecases.NewEnforceSecurity(),
			Credentials:     usecases.Credentials,
		},
		usecases.apiVersion,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewDataModelUseCase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.CustomListRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases *UsecasesWithCreds) NewClient360Usecase() Client360Usecase {
	return NewClient360Usecase(
		usecases.NewEnforceSecurity(),
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
		usecases.NewClientDbIndexEditor(),
	)
}

func (usecases *UsecasesWithCreds) NewScoringSettingsUsecase() scoring.ScoringSettingsUsecase {
	return scoring.NewScoringSettingsUsecase(
		usecases.NewEnforceSecurityScoring(),
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases *UsecasesWithCreds) NewScoringRulesetsUsecase() scoring.ScoringRulesetsUsecase {
	return scoring.NewScoringRulesetsUsecase(
		usecases.NewEnforceSecurityScoring(),
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.Repositories.RedisClient,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewClientDbIndexEditor(),
		usecases.Repositories.TaskQueueRepository,
		usecases.NewValidateScenarioAst(),
	)
}

func (usecases *UsecasesWithCreds) NewScoringScoresUsecase() scoring.ScoringScoresUsecase {
	return scoring.NewScoringScoresUsecase(
		usecases.NewEnforceSecurityScoring(),
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.NewFeatureAccessReader(),
		usecases.NewScoringRulesetsUsecase(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewOffloadedReader(),
		usecases.Repositories.IngestedDataReadRepository,
		usecases.Repositories.TaskQueueRepository,
		usecases.NewEvaluateAstExpression(),
		usecases.NewWebhookEventsUsecase(),
	)
}

func (usecases UsecasesWithCreds) NewAsyncUploadWorker() worker_jobs.AsyncUploadWorker {
	ingestionUsecase := usecases.NewIngestionUseCase()
	return worker_jobs.NewAsyncUploadWorker(
		usecases.NewTransactionFactory(),
		usecases.Repositories.TaskQueueRepository,
		usecases.Repositories.BlobRepository,
		usecases.Repositories.UploadLogRepository,
		&ingestionUsecase,
		usecases.ingestionBucketUrl,
	)
}

func (usecases UsecasesWithCreds) NewRuleCatalogUsecase() ai_agent.RuleCatalogUsecase {
	return ai_agent.NewRuleCatalogUsecase(usecases.aiPromptsFS)
}

func (usecases UsecasesWithCreds) NewClientDataPurgeWorker() *worker_jobs.ClientDataPurgeWorker {
	return worker_jobs.NewClientDataPurgeWorker(
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		&usecases.Repositories.ClientDbRepository,
	)
}

func (usecases UsecasesWithCreds) NewScreeningSavedSearchesUsecase() ScreeningSearchesUsecase {
	return NewScreeningSearchesUsecase(
		usecases.NewEnforceScreeningSecurity(),
		usecases.NewFeatureAccessReader(),
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
	)
}

func (usecases UsecasesWithCreds) NewAsyncDecisionStorageWorker() worker_jobs.AsyncDecisionStorageWorker {
	decisionUsecase := usecases.NewDecisionUsecase()

	return worker_jobs.NewAsyncDecisionStorageWorker(
		usecases.NewTransactionFactory(),
		usecases.Repositories.RedisClient,
		&decisionUsecase,
	)
}

func (usecases *UsecasesWithCreds) NewUsageTrackingWriter() UsageTrackingWriter {
	return UsageTrackingWriter{
		repository:      usecases.Repositories.MarbleDbRepository,
		executorFactory: usecases.NewExecutorFactory(),
		enforceSecurity: usecases.NewEnforceSecurity(),
		isMarbleSaas:    usecases.isMarbleSaas,
	}
}

func (usecases UsecasesWithCreds) NewCustomerAggregateUsecase() CustomerAggregateUsecase {
	return NewCustomerAggregateUsecase(
		usecases.NewEnforceOrganizationSecurity(),
		usecases.NewExecutorFactory(),
		usecases.Repositories.RedisClient,
		usecases.NewDataModelUseCase(),
		usecases.Usecases.AstEvaluationEnvironmentFactory,
		usecases.Repositories.MarbleDbRepository,
	)
}
