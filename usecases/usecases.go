package usecases

import (
	"io/fs"
	"time"

	"github.com/authenticvision/rgeo"
	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/idp"
	"github.com/checkmarble/marble-backend/usecases/ast_eval"
	"github.com/checkmarble/marble-backend/usecases/ast_eval/evaluate"
	"github.com/checkmarble/marble-backend/usecases/billing"
	"github.com/checkmarble/marble-backend/usecases/continuous_screening"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/metrics_collection"
	"github.com/checkmarble/marble-backend/usecases/organization"
	"github.com/checkmarble/marble-backend/usecases/payload_parser"
	"github.com/checkmarble/marble-backend/usecases/scenarios"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/usecases/worker_jobs"
	"github.com/google/uuid"
	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
)

type Usecases struct {
	Repositories                 repositories.Repositories
	batchExecutionConcurrency    map[models.OrganizationEnvironment]int
	appName                      string
	apiVersion                   string
	disableSegment               bool
	isMarbleSaas                 bool
	batchIngestionMaxSize        int
	ingestionBucketUrl           string
	caseManagerBucketUrl         string
	offloadingBucketUrl          string
	offloadingConfig             infra.OffloadingConfig
	failedWebhooksRetryPageSize  int
	hasAnalyticsSetup            bool
	hasOpensanctionsSetup        bool
	hasNameRecognizerSetup       bool
	license                      models.LicenseValidation
	offlineLicenseSigner         infra.OfflineLicenseSigner
	metricsCollectionConfig      infra.MetricCollectionConfig
	firebaseAdmin                idp.Adminer
	aiAgentConfig                infra.AIAgentConfiguration
	analyticsConfig              infra.AnalyticsConfig
	continuousScreeningBucketUrl string
	csServeFilesDirectly         bool
	marbleApiInternalUrl         string
	csCreateFullDatasetInterval  time.Duration
	allowInsecureWebhookURLs     bool // Allow HTTP webhook URLs (dev only)
	allowInsecureTenantOIDC      bool
	webhookIPWhitelist           string // Comma-separated CIDR ranges to whitelist for webhooks
	screeningOffloadingEnabled   bool
	aiPromptsServingDir          string
	aiPromptsFS                  fs.FS
	aiAgentModelConfig           *models.AiAgentModelConfig

	coordsEnricher *rgeo.Rgeo
	ipEnricher     *maxminddb.Reader

	rootExecutorFactory *executor_factory.IdentityExecutorFactory
}

type Option func(*options)

func WithBatchExecutionConcurrency(limits map[models.OrganizationEnvironment]int) Option {
	return func(o *options) {
		o.batchExecutionConcurrency = limits
	}
}

func WithDisableSegment(disableSegment bool) Option {
	return func(o *options) {
		o.disableSegment = disableSegment
	}
}

func WithMarbleSaas(isMarbleSaas bool) Option {
	return func(o *options) {
		o.isMarbleSaas = isMarbleSaas
	}
}

func WithAppName(appName string) Option {
	return func(o *options) {
		o.appName = appName
	}
}

func WithApiVersion(apiVersion string) Option {
	return func(o *options) {
		o.apiVersion = apiVersion
	}
}

func WithIngestionBucketUrl(bucket string) Option {
	return func(o *options) {
		o.ingestionBucketUrl = bucket
	}
}

func WithOffloadingBucketUrl(bucket string) Option {
	return func(o *options) {
		o.offloadingBucketUrl = bucket
	}
}

func WithOffloading(cfg infra.OffloadingConfig) Option {
	return func(o *options) {
		o.offloadingConfig = cfg
	}
}

func WithCaseManagerBucketUrl(bucket string) Option {
	return func(o *options) {
		o.caseManagerBucketUrl = bucket
	}
}

func WithFailedWebhooksRetryPageSize(size int) Option {
	return func(o *options) {
		o.failedWebhooksRetryPageSize = size
	}
}

func WithLicense(license models.LicenseValidation) Option {
	return func(o *options) {
		o.license = license
	}
}

func WithOfflineLicenseSigner(signer infra.OfflineLicenseSigner) Option {
	return func(o *options) {
		o.offlineLicenseSigner = signer
	}
}

func WithBatchIngestionMaxSize(size int) Option {
	return func(o *options) {
		o.batchIngestionMaxSize = size
	}
}

func WithAnalyticsEnabled(enabled bool) Option {
	return func(o *options) {
		o.hasAnalyticsSetup = enabled
	}
}

func WithOpensanctions(isSet bool) Option {
	return func(o *options) {
		if isSet {
			o.hasOpensanctionsSetup = true
		}
	}
}

func WithNameRecognition(isSet bool) Option {
	return func(o *options) {
		if isSet {
			o.hasNameRecognitionSetup = true
		}
	}
}

func WithFirebaseAdmin(enabled bool, client idp.Adminer) Option {
	return func(o *options) {
		if enabled {
			o.firebaseClient = client
		}
	}
}

func WithAnalyticsConfig(config infra.AnalyticsConfig) Option {
	return func(o *options) {
		o.analyticsConfig = config
	}
}

func WithMetricsCollectionConfig(config infra.MetricCollectionConfig) Option {
	return func(o *options) {
		o.metricsCollectionConfig = config
	}
}

func WithAIAgentConfig(config infra.AIAgentConfiguration) Option {
	return func(o *options) {
		o.aiAgentConfig = config
	}
}

func WithContinuousScreeningBucketUrl(bucket string) Option {
	return func(o *options) {
		o.continuousScreeningBucketUrl = bucket
	}
}

func WithCsServeFilesDirectly(v bool) Option {
	return func(o *options) {
		o.csServeFilesDirectly = v
	}
}

func WithMarbleApiInternalUrl(url string) Option {
	return func(o *options) {
		o.marbleApiInternalUrl = url
	}
}

func WithCsCreateFullDatasetInterval(interval time.Duration) Option {
	return func(o *options) {
		o.csCreateFullDatasetInterval = interval
	}
}

// WithAllowInsecureWebhookURLs allows HTTP webhook URLs (for development only).
// In production, only HTTPS is allowed.
func WithAllowInsecureWebhookURLs(allow bool) Option {
	return func(o *options) {
		o.allowInsecureWebhookURLs = allow
	}
}

func WithAllowInsecureTenantOIDC(allow bool) Option {
	return func(o *options) { o.allowInsecureTenantOIDC = allow }
}

// WithWebhookIPWhitelist sets a comma-separated list of CIDR ranges that are
// allowed as webhook targets even if they would normally be blocked (e.g., private IPs).
// This is useful for self-hosted deployments where webhooks need to reach internal services.
func WithWebhookIPWhitelist(whitelist string) Option {
	return func(o *options) {
		o.webhookIPWhitelist = whitelist
	}
}

func WithIpEnrichmentDatabase(db *maxminddb.Reader) Option {
	return func(o *options) {
		o.ipEnricher = db
	}
}

func WithScreeningOffloadingEnabled(enabled bool) Option {
	return func(o *options) {
		o.screeningOffloadingEnabled = enabled
	}
}

func WithAIPromptsServingDir(dir string) Option {
	return func(o *options) {
		o.aiPromptsServingDir = dir
	}
}

func WithAIPromptsFS(aiPromptsFS fs.FS) Option {
	return func(o *options) {
		o.aiPromptsFS = aiPromptsFS
	}
}

func WithAIAgentModelConfig(config *models.AiAgentModelConfig) Option {
	return func(o *options) {
		o.aiAgentModelConfig = config
	}
}

type options struct {
	batchExecutionConcurrency    map[models.OrganizationEnvironment]int
	appName                      string
	apiVersion                   string
	batchIngestionMaxSize        int
	ingestionBucketUrl           string
	caseManagerBucketUrl         string
	offloadingBucketUrl          string
	offloadingConfig             infra.OffloadingConfig
	failedWebhooksRetryPageSize  int
	license                      models.LicenseValidation
	offlineLicenseSigner         infra.OfflineLicenseSigner
	hasAnalyticsSetup            bool
	hasOpensanctionsSetup        bool
	hasNameRecognitionSetup      bool
	metricsCollectionConfig      infra.MetricCollectionConfig
	firebaseClient               idp.Adminer
	aiAgentConfig                infra.AIAgentConfiguration
	analyticsConfig              infra.AnalyticsConfig
	continuousScreeningBucketUrl string
	csServeFilesDirectly         bool
	marbleApiInternalUrl         string
	csCreateFullDatasetInterval  time.Duration
	allowInsecureWebhookURLs     bool
	allowInsecureTenantOIDC      bool
	screeningOffloadingEnabled   bool
	webhookIPWhitelist           string
	ipEnricher                   *maxminddb.Reader
	aiPromptsServingDir          string
	aiPromptsFS                  fs.FS
	aiAgentModelConfig           *models.AiAgentModelConfig
	disableSegment               bool
	isMarbleSaas                 bool
}

func newUsecasesWithOptions(repositories repositories.Repositories, o *options) Usecases {
	if o.batchExecutionConcurrency == nil {
		o.batchExecutionConcurrency = worker_jobs.DefaultBatchExecutionConcurrency()
	}
	if o.batchIngestionMaxSize == 0 {
		o.batchIngestionMaxSize = DefaultApiBatchIngestionSize
	}

	coordsEnricher, err := rgeo.New(rgeo.Countries110)
	if err == nil {
		coordsEnricher.Build()
	}

	return Usecases{
		Repositories:                 repositories,
		batchExecutionConcurrency:    o.batchExecutionConcurrency,
		appName:                      o.appName,
		apiVersion:                   o.apiVersion,
		disableSegment:               o.disableSegment,
		isMarbleSaas:                 o.isMarbleSaas,
		batchIngestionMaxSize:        o.batchIngestionMaxSize,
		ingestionBucketUrl:           o.ingestionBucketUrl,
		caseManagerBucketUrl:         o.caseManagerBucketUrl,
		offloadingBucketUrl:          o.offloadingBucketUrl,
		offloadingConfig:             o.offloadingConfig,
		failedWebhooksRetryPageSize:  o.failedWebhooksRetryPageSize,
		license:                      o.license,
		offlineLicenseSigner:         o.offlineLicenseSigner,
		hasAnalyticsSetup:            o.hasAnalyticsSetup,
		hasOpensanctionsSetup:        o.hasOpensanctionsSetup,
		hasNameRecognizerSetup:       o.hasNameRecognitionSetup,
		metricsCollectionConfig:      o.metricsCollectionConfig,
		firebaseAdmin:                o.firebaseClient,
		aiAgentConfig:                o.aiAgentConfig,
		analyticsConfig:              o.analyticsConfig,
		continuousScreeningBucketUrl: o.continuousScreeningBucketUrl,
		csServeFilesDirectly:         o.csServeFilesDirectly,
		marbleApiInternalUrl:         o.marbleApiInternalUrl,
		csCreateFullDatasetInterval:  o.csCreateFullDatasetInterval,
		allowInsecureWebhookURLs:     o.allowInsecureWebhookURLs,
		allowInsecureTenantOIDC:      o.allowInsecureTenantOIDC,
		webhookIPWhitelist:           o.webhookIPWhitelist,
		screeningOffloadingEnabled:   o.screeningOffloadingEnabled,
		aiPromptsServingDir:          o.aiPromptsServingDir,
		aiPromptsFS:                  o.aiPromptsFS,
		aiAgentModelConfig:           o.aiAgentModelConfig,

		coordsEnricher: coordsEnricher,
		ipEnricher:     o.ipEnricher,
	}
}

func NewUsecases(repositories repositories.Repositories, opts ...Option) Usecases {
	o := &options{}
	for _, opt := range opts {
		opt(o)
	}
	return newUsecasesWithOptions(repositories, o)
}

func (usecases Usecases) WithRootExecutor(exec executor_factory.IdentityExecutorFactory) Usecases {
	usecases.rootExecutorFactory = &exec

	return usecases
}

func (usecases Usecases) GetBlobHosts() []string {
	hosts := make([]string, 0)

	if h := usecases.Repositories.BlobRepository.ExtractHost(usecases.caseManagerBucketUrl); h != nil {
		hosts = append(hosts, h...)
	}

	return hosts
}

func (usecases *Usecases) NewExecutorFactory() executor_factory.ExecutorFactory {
	if usecases.rootExecutorFactory != nil {
		return usecases.rootExecutorFactory
	}

	return executor_factory.NewDbExecutorFactory(
		usecases.appName,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.ExecutorGetter,
		uuid.Nil, // No org ID on regular usecases
	)
}

func (usecases *Usecases) NewTransactionFactory() executor_factory.TransactionFactory {
	if usecases.rootExecutorFactory != nil {
		return usecases.rootExecutorFactory
	}

	return executor_factory.NewDbExecutorFactory(
		usecases.appName,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.ExecutorGetter,
		uuid.Nil, // No org ID on regular usecases
	)
}

func (usecases *Usecases) NewAnalyticsExecutorFactory() executor_factory.AnalyticsExecutorFactory {
	return executor_factory.NewAnalyticsExecutorFactory(usecases.analyticsConfig)
}

func (usecases *Usecases) NewVersionUsecase() VersionUsecase {
	return VersionUsecase{
		ApiVersion: usecases.apiVersion,
	}
}

func (usecases *Usecases) NewLivenessUsecase() LivenessUsecase {
	return LivenessUsecase{
		executorFactory:    usecases.NewExecutorFactory(),
		livenessRepository: usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *Usecases) NewHealthUsecase() HealthUsecase {
	return HealthUsecase{
		executorFactory:         usecases.NewExecutorFactory(),
		healthRepository:        usecases.Repositories.MarbleDbRepository,
		hasOpensanctionsSetup:   usecases.hasOpensanctionsSetup,
		openSanctionsRepository: &usecases.Repositories.OpenSanctionsRepository,
	}
}

func (usecases *Usecases) NewSeedUseCase() SeedUseCase {
	return SeedUseCase{
		transactionFactory:     usecases.NewTransactionFactory(),
		executorFactory:        usecases.NewExecutorFactory(),
		userRepository:         usecases.Repositories.MarbleDbRepository,
		grantRepository:        usecases.Repositories.MarbleDbRepository,
		organizationCreator:    usecases.NewOrganizationCreator(),
		organizationRepository: usecases.Repositories.MarbleDbRepository,
		customListRepository:   usecases.Repositories.CustomListRepository,
		firebaseAdmin:          usecases.firebaseAdmin,
	}
}

func (usecases *Usecases) NewAllowedNetworksUsecase() AllowedNetworksUsecase {
	return AllowedNetworksUsecase{
		executorFactory: usecases.NewExecutorFactory(),
		repository:      usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *Usecases) NewOrganizationCreator() organization.OrganizationCreator {
	return organization.OrganizationCreator{
		CustomListRepository:   usecases.Repositories.CustomListRepository,
		ExecutorFactory:        usecases.NewExecutorFactory(),
		OrganizationRepository: usecases.Repositories.MarbleDbRepository,
		TransactionFactory:     usecases.NewTransactionFactory(),
	}
}

func (usecases *Usecases) AstEvaluationEnvironmentFactory(params ast_eval.EvaluationEnvironmentFactoryParams) ast_eval.AstEvaluationEnvironment {
	environment := ast_eval.NewAstEvaluationEnvironment()

	// execution of a scenario with a dedicated security context
	enforceSecurity := &security.EnforceSecurityImpl{
		Credentials: models.Credentials{
			OrganizationId: params.OrganizationId,
			RoleBindings:   []models.RoleBinding{{OrgId: params.OrganizationId}},
		},
	}

	adminUc := UsecasesWithCreds{
		Usecases:    *usecases,
		Credentials: enforceSecurity.Credentials,
	}

	environment.AddEvaluator(
		ast.FUNC_CUSTOM_LIST_ACCESS,
		evaluate.NewCustomListValuesAccess(
			usecases.Repositories.CustomListRepository,
			enforceSecurity,
			usecases.NewExecutorFactory(),
			params.DatabaseAccessReturnFakeValue,
		),
	)

	environment.AddEvaluator(
		ast.FUNC_DB_ACCESS,
		evaluate.DatabaseAccess{
			OrganizationId:             params.OrganizationId,
			DataModel:                  params.DataModel,
			ClientObject:               params.ClientObject,
			ExecutorFactory:            usecases.NewExecutorFactory(),
			IngestedDataReadRepository: usecases.Repositories.IngestedDataReadRepository,
			ReturnFakeValue:            params.DatabaseAccessReturnFakeValue,
		},
	)

	environment.AddEvaluator(ast.FUNC_PAYLOAD,
		evaluate.NewPayload(ast.FUNC_PAYLOAD, params.ClientObject))

	environment.AddEvaluator(ast.FUNC_AGGREGATOR, evaluate.AggregatorEvaluator{
		OrganizationId:             params.OrganizationId,
		DataModel:                  params.DataModel,
		ClientObject:               params.ClientObject,
		ExecutorFactory:            usecases.NewExecutorFactory(),
		IngestedDataReadRepository: usecases.Repositories.IngestedDataReadRepository,
		ReturnFakeValue:            params.DatabaseAccessReturnFakeValue,
	})

	environment.AddEvaluator(ast.FUNC_FILTER, evaluate.FilterEvaluator{
		DataModel: params.DataModel,
	})

	environment.AddEvaluator(ast.FUNC_TIMESTAMP_EXTRACT,
		evaluate.NewTimestampExtract(
			usecases.NewExecutorFactory(),
			usecases.Repositories.MarbleDbRepository,
			params.OrganizationId,
		))

	environment.AddEvaluator(ast.FUNC_TIMESTAMP_EXTRACT_FILTER_OPTIONS, evaluate.NewTimestampExtractOptionsEvaluator(
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		params.OrganizationId,
	))

	environment.AddEvaluator(
		ast.FUNC_MONITORING_LIST_CHECK,
		evaluate.EntityAnnotationCheck{
			AnnotationType:     models.EntityAnnotationRiskTag,
			OrgId:              params.OrganizationId,
			DataModel:          params.DataModel,
			ClientObject:       params.ClientObject,
			ExecutorFactory:    usecases.NewExecutorFactory(),
			Repository:         usecases.Repositories.MarbleDbRepository,
			IngestedDataReader: usecases.Repositories.IngestedDataReadRepository,
			ClientDbRepository: &usecases.Repositories.ClientDbRepository,
			ReturnFakeValue:    params.DatabaseAccessReturnFakeValue,
		},
	)

	environment.AddEvaluator(
		ast.FUNC_RECORD_HAS_TAGS,
		evaluate.EntityAnnotationCheck{
			AnnotationType:     models.EntityAnnotationTag,
			OrgId:              params.OrganizationId,
			DataModel:          params.DataModel,
			ClientObject:       params.ClientObject,
			ExecutorFactory:    usecases.NewExecutorFactory(),
			Repository:         usecases.Repositories.MarbleDbRepository,
			IngestedDataReader: usecases.Repositories.IngestedDataReadRepository,
			ClientDbRepository: &usecases.Repositories.ClientDbRepository,
			ReturnFakeValue:    params.DatabaseAccessReturnFakeValue,
		},
	)

	environment.AddEvaluator(
		ast.FUNC_RECORD_HAS_PAST_ALERTS,
		evaluate.PastAlerts{
			ExecutorFactory: usecases.NewExecutorFactory(),
			Repository:      usecases.Repositories.MarbleDbRepository,
			OrgId:           params.OrganizationId,
			DataModel:       params.DataModel,
			ClientObject:    params.ClientObject,
		},
	)

	environment.AddEvaluator(
		ast.FUNC_RECORD_RISK_LEVEL,
		evaluate.NewRecordRiskLevelEvaluator(
			params.OrganizationId,
			usecases.NewExecutorFactory(),
			usecases.NewTransactionFactory(),
			adminUc.NewScoringRulesetsUsecase(),
			adminUc.NewScoringScoresUsecase(),
			usecases.Repositories.MarbleDbRepository,
			params.DataModel,
			params.ClientObject,
		),
	)

	environment.AddEvaluator(ast.FUNC_HAS_IP_FLAG, evaluate.HasIpFlag{
		PayloadEnricher: usecases.NewPayloadEnrichmentUsecase(),
	})

	return environment
}

func (usecases *Usecases) NewEvaluateAstExpression() ast_eval.EvaluateAstExpression {
	return ast_eval.EvaluateAstExpression{
		AstEvaluationEnvironmentFactory: usecases.AstEvaluationEnvironmentFactory,
	}
}

func (usecases *Usecases) NewScenarioPublisher() ScenarioPublisher {
	return scenarios.ScenarioPublisher{
		Repository:                     usecases.Repositories.MarbleDbRepository,
		ValidateScenarioIteration:      usecases.NewValidateScenarioIteration(),
		ScenarioPublicationsRepository: usecases.Repositories.ScenarioPublicationRepository,
		ScenarioTestRunRepository:      usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *Usecases) NewValidateScenarioAst() scenarios.ValidateScenarioAst {
	return &scenarios.ValidateScenarioAstImpl{
		AstValidator: usecases.NewAstValidator(),
	}
}

func (usecases *Usecases) NewValidateScenarioIteration() scenarios.ValidateScenarioIteration {
	return &scenarios.ValidateScenarioIterationImpl{
		AstValidator: usecases.NewAstValidator(),
	}
}

func (usecases *Usecases) NewAstValidator() scenarios.AstValidator {
	return &scenarios.AstValidatorImpl{
		DataModelRepository:             usecases.Repositories.MarbleDbRepository,
		AstEvaluationEnvironmentFactory: usecases.AstEvaluationEnvironmentFactory,
		ExecutorFactory:                 usecases.NewExecutorFactory(),
	}
}

func (usecases *Usecases) NewScenarioFetcher() scenarios.ScenarioFetcher {
	return scenarios.ScenarioFetcher{
		Repository: usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *Usecases) NewLicenseUsecase() PublicLicenseUseCase {
	return NewPublicLicenseUsecase(
		usecases.NewExecutorFactory(),
		usecases.Repositories.MetricsIngestionRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.license,
	)
}

func (usecases *Usecases) NewPromptServingUsecase() PromptServingUsecase {
	licenseUsecase := usecases.NewLicenseUsecase()
	return NewPromptServingUsecase(
		&licenseUsecase,
		usecases.aiPromptsServingDir,
	)
}

func (usecases *Usecases) NewTaskQueueWorker(riverClient *river.Client[pgx.Tx], queueWhitelist []string, queueWorkers OrganizationQueueWorkers) *TaskQueueWorker {
	return NewTaskQueueWorker(
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		queueWhitelist,
		riverClient,
		queueWorkers,
	)
}

func (usecases *Usecases) NewMetricsCollectionWorker(licenseConfiguration models.LicenseConfiguration) worker_jobs.MetricCollectionWorker {
	return worker_jobs.NewMetricCollectionWorker(
		metrics_collection.NewCollectorsV1(
			usecases.NewExecutorFactory(),
			usecases.Repositories.MarbleDbRepository,
			&usecases.Repositories.ClientDbRepository,
			usecases.apiVersion,
			licenseConfiguration,
		),
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.metricsCollectionConfig,
	)
}

func (usecases *Usecases) NewMetricsIngestionUsecase() MetricsIngestionUsecase {
	return NewMetricsIngestionUsecase(
		usecases.Repositories.MetricsIngestionRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.NewExecutorFactory(),
	)
}

func (usecases *Usecases) NewAutoAssignmentUsecase() AutoAssignmentUsecase {
	return AutoAssignmentUsecase{
		executorFactory:    usecases.NewExecutorFactory(),
		transactionFactory: usecases.NewTransactionFactory(),
		caseRepository:     usecases.Repositories.MarbleDbRepository,
		orgRepository:      usecases.Repositories.MarbleDbRepository,
		repository:         usecases.Repositories.MarbleDbRepository,
	}
}

func (usecases *Usecases) NewOidcUsecase() OidcUsecase {
	return OidcUsecase{}
}

func (usecases *Usecases) NewTenantOIDCDiscoveryUsecase() TenantOIDCDiscoveryUsecase {
	return NewTenantOIDCDiscoveryUsecase(usecases.NewExecutorFactory(), usecases.Repositories.MarbleDbRepository, usecases.license.Sso)
}

func (usecases *Usecases) NewBillingUsecase() billing.BillingUsecase {
	return billing.NewBillingUsecase(
		usecases.Repositories.LagoRepository.IsConfigured(),
		usecases.Repositories.LagoRepository,
		usecases.Repositories.TaskQueueRepository,
	)
}

func (usecases *Usecases) NewSendBillingEventWorker() *billing.SendLagoBillingEventWorker {
	return billing.NewSendLagoBillingEventWorker(
		usecases.Repositories.LagoRepository,
	)
}

func (usecases *Usecases) NewContinuousScreeningManifestUsecase() *continuous_screening.ContinuousScreeningManifestUsecase {
	return continuous_screening.NewContinuousScreeningManifestUsecase(
		usecases.NewExecutorFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.BlobRepository,
		usecases.marbleApiInternalUrl,
		usecases.continuousScreeningBucketUrl,
		usecases.csServeFilesDirectly,
	)
}

func (usecases *Usecases) NewContinuousScreeningCreateFullDatasetWorker() *continuous_screening.CreateFullDatasetWorker {
	return continuous_screening.NewCreateFullDatasetWorker(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.IngestedDataReadRepository,
		usecases.Repositories.BlobRepository,
		usecases.continuousScreeningBucketUrl,
		usecases.csCreateFullDatasetInterval,
	)
}

func (usecases *Usecases) NewPayloadEnrichmentUsecase() payload_parser.PayloadEnrichementUsecase {
	return payload_parser.NewPayloadEnrichmentUsecase(
		usecases.coordsEnricher,
		usecases.ipEnricher,
	)
}

func (usecases *Usecases) NewOnboardingUsecase(usesFirebase bool) OnboardingUsecase {
	return NewOnboardingUsecase(
		usecases.NewExecutorFactory(),
		usecases.NewTransactionFactory(),
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usecases.Repositories.MarbleDbRepository,
		usesFirebase,
		usecases.firebaseAdmin,
	)
}

func (usecases *Usecases) NewUsageTrackingReader() UsageTrackingReader {
	return UsageTrackingReader{
		repository:      usecases.Repositories.MarbleDbRepository,
		executorFactory: usecases.NewExecutorFactory(),
		isMarbleSaas:    usecases.isMarbleSaas,
		disableSegment:  usecases.disableSegment,
	}
}
