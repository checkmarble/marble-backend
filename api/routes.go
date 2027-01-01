package api

import (
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/mcp"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pubapi"
	pubapiv1 "github.com/checkmarble/marble-backend/pubapi/v1"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/checkmarble/marble-backend/usecases"

	limits "github.com/gin-contrib/size"
	"github.com/gin-gonic/gin"
	timeout "github.com/vearne/gin-timeout"
)

const maxCaseFileSize = 30 * 1024 * 1024 // 30MB

func timeoutMiddleware(duration time.Duration) gin.HandlerFunc {
	return timeout.Timeout(
		timeout.WithTimeout(duration),
		timeout.WithErrorHttpCode(http.StatusRequestTimeout),
		timeout.WithDefaultMsg("Request timeout"),
	)
}

func requirePermission(permission models.Permission) gin.HandlerFunc {
	return func(c *gin.Context) {
		creds, found := utils.CredentialsFromCtx(c.Request.Context())
		if !found || !creds.HasPermission(permission) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}

		c.Next()
	}
}

func addDefaultRoutes(r *gin.Engine, conf Configuration, uc usecases.Usecases) {
	tom := timeoutMiddleware(conf.DefaultTimeout)

	r.GET("/liveness", tom, HandleLivenessProbe(uc))
	r.GET("/health", tom, handleHealth(uc))
	r.GET("/version", tom, handleVersion(uc))
}

func addRoutes(r *gin.Engine, conf Configuration, uc usecases.Usecases, auth utils.Authentication, tokenHandler TokenHandler, logger *slog.Logger) {
	tom := timeoutMiddleware(conf.DefaultTimeout)
	parsedAppUrl, err := url.Parse(conf.MarbleAppUrl)
	if err != nil || parsedAppUrl.Scheme == "" || parsedAppUrl.Host == "" {
		logger.Error("Failed to parse the Marble app URL environment variable. The decision page url passed in the decisions API response will be empty.", "url", conf.MarbleAppUrl)
	}

	allowedNetworksGuard := uc.NewAllowedNetworksUsecase()

	r.POST("/token", tom, allowedNetworksGuard.Guard(usecases.AllowedNetworksLogin), tokenHandler.GenerateToken)
	r.GET("/config", tom, handleGetConfig(uc, conf))
	r.GET("/is-sso-available", tom, handleIsSSOEnabled(uc))
	r.GET("/signup-status", tom, handleSignupStatus(uc))
	r.GET("/validate-license/*license_key", tom, handleValidateLicense(uc))

	if conf.TenantOIDCRegistry != nil {
		r.POST("/auth/discovery", tom, handlePostTenantOIDCDiscovery(uc, conf.MarbleAppUrl))
	}

	if conf.OidcConfig.Provider != nil || conf.TenantOIDCRegistry != nil {
		r.POST("/oidc/token", tom, handleOidcTokenExchange(uc, conf))
	}

	if conf.EnablePrometheus {
		r.GET("/metrics", gin.WrapH(promhttp.Handler()))
	}

	if os.Getenv("DEBUG_ENABLE_PROFILING") == "1" {
		utils.SetupProfilerEndpoints(r, "marble-backend", conf.AppVersion, conf.GcpConfig.ProjectId)
	}

	if infra.IsMarbleSaasProject() {
		r.POST("/metrics", tom, handleMetricsIngestion(uc))
		r.GET("/ai-prompts/download", tom, handleAiPromptsDownload(uc))
	}

	r.POST("/admin/onboard", tom, handleCreateInitialOrganization(uc, conf))

	// Public API initialization
	{
		cfg := pubapi.Config{
			DefaultTimeout:  conf.DefaultTimeout,
			DecisionTimeout: conf.DecisionTimeout,
		}

		pubapi.InitPublicApi()

		pubapiv1.Routes(cfg, "v1", r.Group("/v1"),
			auth.AuthedBy(utils.PublicApiKey, utils.ApiKeyAsBearerToken), uc)
		pubapiv1.BetaRoutes(cfg, r.Group("/v1beta"),
			auth.AuthedBy(utils.PublicApiKey, utils.ApiKeyAsBearerToken), uc)
	}

	// Experimental MCP server exposing analytics. Declared on the root router (not the JWT-or-key group below)
	// so that API keys can be sent as a Bearer token, which is what MCP clients do.
	// Authentication must stay on the parent group: the feature flag middleware needs the org from the credentials.
	// The path is on the route, not the group: a group path would make the route "/mcp/" and redirect "/mcp".
	// It is the only place accepting personal access tokens.
	mcpGroup := r.Group("",
		auth.AuthedBy(utils.PublicApiKey, utils.ApiKeyAsBearerToken, utils.PersonalAccessToken),
		allowedNetworksGuard.Guard(usecases.AllowedNetworksOther))
	infra.RouteWithFeatureFlag(mcpGroup, infra.MCP_FEATURE_FLAG, func(sub gin.IRoutes) {
		sub = sub.Use(requirePermission(models.MCP_ACCESS))
		mcpHandler := gin.WrapH(mcp.NewHandler(uc))
		sub.POST("/mcp", timeoutMiddleware(conf.AnalyticsTimeout), mcpHandler)
		sub.GET("/mcp", mcpHandler)
	})

	// Screening Indexer endpoints
	{
		indexerGroup := r.Group("/" + models.ScreeningIndexerKey)

		// Authenticated endpoints for downloading the actual dataset files
		authedIndexerGroup := indexerGroup.Group("/",
			auth.AuthedBy(utils.ScreeningIndexerToken))
		authedIndexerGroup.GET("/catalogs", tom, handleGetContinuousScreeningCatalog(uc))
		authedIndexerGroup.GET("/org/:org_id/delta", tom,
			handleGetContinuousScreeningDeltaList(uc))
		authedIndexerGroup.GET("/org/:org_id/delta/:delta_id",
			handleGetContinuousScreeningDelta(uc))
		authedIndexerGroup.GET("/org/:org_id/full", tom,
			handleGetContinuousScreeningFull(uc))
	}

	authenticated := r.Group("/", auth.Authenticate(utils.FederatedBearerToken, utils.PublicApiKey),
		allowedNetworksGuard.Guard(usecases.AllowedNetworksOther))

	authenticated.GET("/credentials", tom, handleGetCredentials())
	authenticated.GET("/me/organizations", tom, handleMyOrganizations(uc))
	authenticated.GET("/feature_access", tom, handleGetOrganizationFeatureAccess(uc))

	router := authenticated.Group("/", auth.RequireActiveBinding())

	router.PATCH("/config/usage-tracking", tom, handleUpdateUsageTracking(uc))

	infra.RouteWithFeatureFlag(router, infra.CUSTOM_ROLES_FEATURE_FLAG, func(r gin.IRoutes) {
		r.GET("/roles", tom, handleGetRoles(uc))
		r.POST("/roles", tom, handleCreateRole(uc))
		r.PUT("/roles/permissions", tom, handleUpdateRolePermissions(uc))
		r.DELETE("/roles/*slug", tom, handleDeleteRole(uc))
		r.PUT("/roles/sections", tom, handleUpdateRoleSections(uc))
	})

	router.GET("/decisions",
		timeoutMiddleware(conf.DecisionTimeout),
		handleListDecisions(uc, parsedAppUrl))
	router.GET("/decisions/:decision_id", tom, handleGetDecision(uc, parsedAppUrl))
	router.GET("/decisions/:decision_id/active-snoozes", tom, handleSnoozesOfDecision(uc))
	router.POST("/decisions/:decision_id/snooze", tom, handleSnoozeDecision(uc))

	router.POST("/ingestion/:object_type/batch", timeoutMiddleware(conf.BatchTimeout), handlePostCsvIngestion(uc))
	router.GET("/ingestion/:object_type/upload-logs", tom, handleListUploadLogs(uc))

	router.GET("/graph/relations", tom, handleListGraphRelations(uc))
	router.POST("/graph/relations", tom, handleCreateGraphRelation(uc))
	router.DELETE("/graph/relations/:relation_id", tom, handleDeleteGraphRelation(uc))
	router.GET("/graph/:node_type/:node_id", tom, handleGraphWalk(uc))

	router.GET("/client_data/:object_type/:object_id", tom, handleGetIngestedObject(uc))
	router.GET("/client_data/:object_type/:object_id/annotations", tom, handleListEntityAnnotations(uc))
	router.GET("/client_data/:object_type/:object_id/cases", tom, handleEntityRelatedCases(uc))
	router.GET("/client_data/annotations/:id", tom, handleGetEntityAnnotation(uc))
	router.POST("/client_data/:object_type/annotations", tom,
		handleListEntityAnnotationsForObjects(uc))
	router.POST("/client_data/:object_type/:object_id/annotations", tom, handleCreateEntityAnnotation(uc))
	router.POST("/client_data/:object_type/:object_id/annotations/file", tom, handleCreateEntityFileAnnotation(uc))
	router.POST("/client_data/:object_type/list", tom, handleReadClientDataAsList(uc))

	router.GET("/client360/tables", tom, handleClient360ListTables(uc))
	router.POST("/client360/search", tom, handleClient360SearchObjects(uc))

	router.GET("/client360/:recordType/aggregates/:recordId/compute", tom, handleGetCustomerAggregates(uc))
	router.POST("/client360/:recordType/aggregates", tom, handleCreateCustomerAggregate(uc))
	router.PUT("/client360/:recordType/aggregates/:id", tom, handleUpdateCustomerAggregate(uc))
	router.DELETE("/client360/:recordType/aggregates/:id", tom, handleDeleteCustomerAggregate(uc))

	router.GET("/annotations/file/:annotationId/:partId", tom, handleGetEntityFileAnnotation(uc))
	router.DELETE("/annotations/:annotationId", tom, handleDeleteEntityAnnotation(uc))

	router.GET("/scenarios", tom, listScenarios(uc))
	router.POST("/scenarios", tom, createScenario(uc))
	router.GET("/scenarios/:scenario_id", tom, getScenario(uc))
	router.PATCH("/scenarios/:scenario_id", tom, updateScenario(uc))
	router.POST("/scenarios/:scenario_id/copy", tom, copyScenario(uc))
	router.POST("/scenarios/:scenario_id/validate-ast", tom, validateScenarioAst(uc))
	router.POST(
		"/scenarios/:scenario_id/ast-ai-description", timeoutMiddleware(conf.BatchTimeout),
		handleAiDescriptionAST(uc),
	)
	router.GET("/scenarios/:scenario_id/rules/latest", tom, listLatestScenarioRules(uc))

	router.GET("/scenarios/catalog", tom, getRuleCatalog(uc))

	router.POST("/scenarios/:scenario_id/generate-ast",
		timeoutMiddleware(conf.BatchTimeout), handleGenerateRule(uc))

	router.GET("/scenario-iterations/metadata", tom, handleListScenarioIterationsMetadata(uc))
	router.GET("/scenario-iterations", tom, handleListScenarioIterations(uc))
	router.POST("/scenario-iterations", tom, handleCreateScenarioIteration(uc))
	router.GET("/scenario-iterations/:iteration_id", tom, handleGetScenarioIteration(uc))
	router.POST("/scenario-iterations/:iteration_id", tom, handleCreateDraftFromIteration(uc))
	router.PATCH("/scenario-iterations/:iteration_id", tom, handleUpdateScenarioIteration(uc))

	router.POST("/scenario-iterations/:iteration_id/screening", tom, handleCreateScreeningConfig(uc))
	router.PATCH("/scenario-iterations/:iteration_id/screening/:config_id", tom, handleUpdateScreeningCheckConfig(uc))
	router.DELETE("/scenario-iterations/:iteration_id/screening/:config_id", tom, handleDeleteScreeningConfig(uc))
	router.POST("/scenario-iterations/:iteration_id/validate", tom, handleValidateScenarioIteration(uc))
	router.POST("/scenario-iterations/:iteration_id/commit",
		tom,
		handleCommitScenarioIterationVersion(uc))
	router.POST("/scenario-iterations/:iteration_id/schedule-execution", tom, handleCreateScheduledExecution(uc))
	router.GET("/scenario-iterations/:iteration_id/active-snoozes", tom, handleSnoozesOfScenarioIteration(uc))

	router.GET("/scenario-iteration-rules/metadata", tom, handleListRulesMetadata(uc))
	router.GET("/scenario-iteration-rules", tom, handleListRules(uc))
	router.POST("/scenario-iteration-rules", tom, handleCreateRule(uc))
	router.GET("/scenario-iteration-rules/:rule_id", tom, handleGetRule(uc))
	router.PATCH("/scenario-iteration-rules/:rule_id", tom, handleUpdateRule(uc))
	router.DELETE("/scenario-iteration-rules/:rule_id", tom, handleDeleteRule(uc))

	router.GET("/screenings/freshness", tom, handleScreeningDatasetFreshness(uc))
	router.GET("/screenings/datasets", tom, handleScreeningDatasetCatalog(uc))
	router.GET("/screenings/available-filters", tom, handleGetAvailableFilters(uc))
	router.GET("/screenings", tom, handleListScreenings(uc))
	router.POST("/screenings/refine", tom, handleRefineScreening(uc))
	router.POST("/screenings/search", tom, handleSearchScreening(uc))
	router.POST("/screenings/:screeningId/files", tom,
		handleUploadScreeningMatchFile(uc))
	router.GET("/screenings/:screeningId/files", tom,
		handleListScreeningMatchFiles(uc))
	router.GET("/screenings/:screeningId/files/:fileId", tom,
		handleDownloadScreeningMatchFile(uc))
	router.GET("/screenings/:screeningId/ai-suggestions", tom, handleGetScreeningSuggestions(uc))
	router.POST("/screenings/:screeningId/ai-suggestions", timeoutMiddleware(conf.BatchTimeout),
		handleGenerateScreeningHitSuggestion(uc))
	router.POST("/screenings/:screeningId/ai-suggestions/enqueue", tom,
		handleEnqueueScreeningHitSuggestion(uc))
	router.PATCH("/screenings/matches/:id", tom, handleUpdateScreeningMatchStatus(uc))
	router.POST("/screenings/matches/:id/enrich", tom, handleEnrichScreeningMatch(uc))
	router.POST("/screenings/matches/:id/comments", tom, handleCreateScreeningMatchComment(uc))

	router.POST("/screenings/searches", tom, handleSaveScreeningManualSearch(uc))
	router.GET("/screenings/searches", tom, handleListScreeningManualSearch(uc))
	router.DELETE("/screenings/searches/:id", tom, handleDeleteScreeningSavedSearch(uc))

	router.POST("/screenings/freeform-search", tom, handleFreeformSearch(uc))
	router.GET("/screenings/freeform-search", tom, handleListFreeformSearch(uc))
	router.GET("/screenings/freeform-search/:id", tom, handleGetFreeformSearch(uc))
	router.POST("/screenings/freeform-search/:id/save", tom, handleSaveFreeformSearch(uc))
	router.GET("/screenings/entities/:entityId", tom, handleGetScreeningEntity(uc))

	router.GET("/continuous-screenings/configs", tom, handleListContinuousScreeningConfigs(uc))
	router.POST("/continuous-screenings/configs", tom,
		handleCreateContinuousScreeningConfig(uc))
	router.GET("/continuous-screenings/configs/:stable_id", tom, handleGetContinuousScreeningConfig(uc))
	router.PATCH(
		"/continuous-screenings/configs/:stable_id", tom,
		handleUpdateContinuousScreeningConfig(uc),
	)
	router.GET("/continuous-screenings/objects", tom, handleListContinuousScreeningObjects(uc))
	router.POST("/continuous-screenings/objects", tom,
		handleCreateContinuousScreeningObject(uc))
	router.DELETE("/continuous-screenings/objects", tom,
		handleDeleteContinuousScreeningObject(uc))
	router.PATCH("/continuous-screenings/matches/:id", tom,
		handleUpdateContinuousScreeningMatchStatus(uc))
	router.POST("/continuous-screenings/matches/:id/comments", tom,
		handleCreateContinuousScreeningMatchComment(uc))
	// A batch reviews its matches one by one, each in its own transaction, which can outlast the default timeout.
	router.POST("/continuous-screenings/matches/review", timeoutMiddleware(conf.BatchTimeout),
		handleReviewContinuousScreeningMatches(uc))
	router.GET("/continuous-screenings/dataset-updates", tom,
		handleListContinuousScreeningDatasetUpdates(uc))
	router.GET("/continuous-screenings/update-jobs", tom,
		handleListContinuousScreeningUpdateJobs(uc))
	router.GET("/continuous-screenings/client-data-indexing", tom,
		handleListContinuousScreeningClientDataIndexing(uc))
	router.GET("/continuous-screenings", tom, handleListContinuousScreeningsForOrg(uc))
	router.GET("/continuous-screenings/review-cases", tom, handleListScreeningReviewCases(uc))
	router.PATCH("/continuous-screenings/:id/dismiss", tom,
		handleDismissContinuousScreening(uc))
	// Load more asks the screening provider for up to 500 matches, which can outlast the default timeout.
	router.POST("/continuous-screenings/:id/load-more", timeoutMiddleware(conf.BatchTimeout),
		handleLoadMoreContinuousScreeningMatches(uc))

	router.GET("/scenario-publications", tom, handleListScenarioPublications(uc))
	router.POST("/scenario-publications", tom, handleCreateScenarioPublication(uc))
	router.GET("/scenario-publications/preparation", tom,
		handleGetPublicationPreparationStatus(uc))
	router.POST("/scenario-publications/preparation", tom, handleStartPublicationPreparation(uc))
	router.GET("/scenario-publications/:publication_id", tom, handleGetScenarioPublication(uc))

	router.POST("/scenario-testrun", tom, handleCreateScenarioTestRun(uc))
	router.GET("/scenario-testrun", tom, handleListScenarioTestRun(uc))
	router.GET("/scenario-testruns/:test_run_id/decision_data_by_score",
		timeoutMiddleware(conf.BatchTimeout),
		handleDecisionsDataByOutcomeAndScore(uc))
	router.GET("/scenario-testruns/:test_run_id/data_by_rule_execution",
		timeoutMiddleware(conf.BatchTimeout),
		handleTestRunStatsByRulesExecution(uc))
	router.GET("/scenario-testruns/:test_run_id", tom, handleGetScenarioTestRun(uc))
	router.POST("/scenario-testruns/:test_run_id/cancel", tom, handleCancelScenarioTestRun(uc))

	router.GET("/scheduled-executions", tom, handleListScheduledExecution(uc))
	router.GET("/scheduled-executions/:execution_id", tom, handleGetScheduledExecution(uc))
	router.POST("/scheduled-executions/:execution_id/cancel", tom, handleCancelScheduledExecution(uc))

	router.GET("/analytics", tom, handleListAnalytics(uc))

	router.GET("/apikeys", tom, handleListApiKeys(uc))
	router.POST("/apikeys", tom, handlePostApiKey(uc))
	router.DELETE("/apikeys/:api_key_id", tom, handleRevokeApiKey(uc))
	infra.RouteWithFeatureFlag(router, infra.MCP_FEATURE_FLAG, func(sub gin.IRoutes) {
		sub.GET("/personal-access-tokens", tom, handleListPersonalAccessTokens(uc))
		sub.POST("/personal-access-tokens", tom, handlePostPersonalAccessToken(uc))
		sub.PATCH("/personal-access-tokens/:api_key_id", tom, handlePatchPersonalAccessToken(uc))
		sub.DELETE("/personal-access-tokens/:api_key_id", tom, handleRevokePersonalAccessToken(uc))
	})

	router.GET("/custom-lists", tom, handleGetAllCustomLists(uc))
	router.POST("/custom-lists", tom, handlePostCustomList(uc))
	router.GET("/custom-lists/:list_id", tom, handleGetCustomListWithValues(uc))
	router.PATCH("/custom-lists/:list_id", tom, handlePatchCustomList(uc))
	router.DELETE("/custom-lists/:list_id", tom, handleDeleteCustomList(uc))
	router.GET("/custom-lists/:list_id/values", tom, handleGetCsvCustomListValues(uc))
	router.POST("/custom-lists/:list_id/values", tom, handlePostCustomListValue(uc))
	router.POST("/custom-lists/:list_id/values/batch", tom, handlePostCsvCustomListValues(uc))
	router.DELETE("/custom-lists/:list_id/values/:value_id", tom, handleDeleteCustomListValue(uc))

	router.GET("/users", tom, handleListUsers(uc))
	router.POST("/users", tom, handlePostUser(uc))
	router.GET("/users/:user_id", tom, handleGetUser(uc))
	router.GET("/users/:user_id/grants", tom, handleListUserGrants(uc))
	router.PATCH("/users/:user_id", tom, handlePatchUser(uc))
	router.DELETE("/users/:user_id", tom, handleDeleteUser(uc))
	router.GET("/organizations/:organization_id/users", tom, handleListUsers(uc)) // TODO: deprecated, use GET /users instead (with query param)

	router.GET("/tenants", tom, handleListTenants(uc))
	router.PATCH("/tenants/:tenant_id", tom, handlePatchTenant(uc))
	router.POST("/tenants/:tenant_id/merge", tom, handlePostTenantMerge(uc))
	if conf.TenantOIDCRegistry != nil {
		router.GET("/tenants/:tenant_id/oidc-configuration", tom, handleGetTenantOIDCConfiguration(uc))
		router.PUT("/tenants/:tenant_id/oidc-configuration", tom, handlePutTenantOIDCConfiguration(uc))
		router.DELETE("/tenants/:tenant_id/oidc-configuration", tom, handleDeleteTenantOIDCConfiguration(uc))
		router.GET("/tenants/:tenant_id/domains", tom, handleListTenantDomains(uc))
		router.POST("/tenants/:tenant_id/domains", tom, handlePostTenantDomain(uc))
		router.DELETE("/tenants/:tenant_id/domains/:domain_id", tom, handleDeleteTenantDomain(uc))
	}
	router.PUT("/tenants/:tenant_id/users/:user_id/grants", tom, handlePutOrganizationGrant(uc))
	router.DELETE("/tenants/:tenant_id/users/:user_id/grants", tom, handleDeleteOrganizationGrant(uc))

	router.GET("/organizations", tom, handleGetOrganizations(uc))
	router.POST("/organizations", tom, handlePostOrganization(uc))
	router.GET("/organizations/:organization_id", tom, handleGetOrganization(uc))
	router.PATCH("/organizations/:organization_id", tom, handlePatchOrganization(uc))
	router.DELETE("/organizations/:organization_id", tom, handleDeleteOrganization(uc))
	router.PUT("/organizations/:organization_id/subnets", tom, handleUpdateOrganizationSubnets(uc))
	router.GET("/organizations/:organization_id/indexes", tom, handleListOrganizationIndexes(uc))
	// TODO: deprecated, still used by the back-office. Modify back-office to use the /feature_access endpoint with organization_id query param:
	router.GET("/organizations/:organization_id/feature_access", tom, handleGetOrganizationFeatureAccess(uc))
	router.PATCH("/organizations/:organization_id/feature_access", tom,
		handlePatchOrganizationFeatureAccess(uc))

	router.GET("/cases", tom, handleListCases(uc))
	router.POST("/cases", tom, handlePostCase(uc))
	router.POST("/cases/mass-update", tom, handleCaseMassUpdate(uc))
	router.GET("/cases/:case_id", tom, handleGetCase(uc))
	router.GET("/cases/:case_id/next", tom, handleGetNextCase(uc))
	router.POST("/cases/:case_id/snooze", tom, handleSnoozeCase(uc))
	router.DELETE("/cases/:case_id/snooze", tom, handleUnsnoozeCase(uc))
	router.PATCH("/cases/:case_id", tom, handlePatchCase(uc))
	router.GET("/cases/:case_id/decisions", tom, handleListCaseDecisions(uc, parsedAppUrl))
	router.POST("/cases/:case_id/decisions", tom, handlePostCaseDecisions(uc))
	router.POST("/cases/:case_id/entities", tom, handleUpdateCaseEntities(uc, true))
	router.DELETE("/cases/:case_id/entities", tom, handleUpdateCaseEntities(uc, false))
	router.POST("/cases/:case_id/comments", tom, handlePostCaseComment(uc))
	router.POST("/cases/:case_id/case_tags", tom, handlePostCaseTags(uc))
	router.POST("/cases/:case_id/assignee", tom, handleAssignCase(uc))
	router.DELETE("/cases/:case_id/assignee", tom, handleUnassignCase(uc))
	router.POST("/cases/:case_id/files", tom, limits.RequestSizeLimiter(maxCaseFileSize), handlePostCaseFile(uc))
	router.GET("/cases/files/:case_file_id/download_link", tom, handleDownloadCaseFile(uc))
	router.POST("/cases/review_decision", tom, handleReviewCaseDecisions(uc))
	router.GET("/cases/:case_id/annotations", tom, handleGetAnnotationByCase(uc))
	router.GET("/cases/:case_id/pivot_objects", tom, handleReadCasePivotObjects(uc))
	router.GET("/cases/related/pivot/:pivotValue", tom, handleGetRelatedCasesByPivotValue(uc))
	router.GET("/cases/related/object_type/:objectType/object_id/:objectId", tom,
		handleGetRelatedContinuousScreeningCasesByObjectAttr(uc))
	router.GET("/cases/:case_id/sar", tom, handleListSuspiciousActivityReports(uc))
	router.POST("/cases/:case_id/sar", tom, handleCreateSuspiciousActivityReport(uc))
	router.PATCH("/cases/:case_id/sar/:reportId", tom, handleUpdateSuspiciousActivityReport(uc))
	router.GET("/cases/:case_id/sar/:reportId/download", tom,
		handleDownloadFileToSuspiciousActivityReport(uc))
	router.DELETE("/cases/:case_id/sar/:reportId", tom,
		handleDeleteSuspiciousActivityReport(uc))
	router.POST("/cases/:case_id/escalate", tom, handleEscalateCase(uc))

	router.GET("/cases/:case_id/data_for_investigation", timeoutMiddleware(conf.BatchTimeout), handleGetCaseDataForCopilot(uc))
	router.GET("/cases/:case_id/review", tom, handleGetCaseReview(uc))
	router.GET("/cases/:case_id/reviews", tom, handleListCaseReviews(uc))
	router.GET("/cases/:case_id/review/:review_id", tom, handleGetCaseReviewById(uc))
	router.PUT("/cases/:case_id/review/:review_id/feedback", tom, handlePutCaseReviewFeedback(uc))
	router.POST("/cases/:case_id/review/enqueue", tom, handleEnqueueCaseReview(uc))
	router.POST("/cases/:case_id/enrich_kyc", timeoutMiddleware(conf.BatchTimeout), handleEnrichCasePivotObjects(uc))

	router.GET("/inboxes/:inbox_id", tom, handleGetInboxById(uc))
	router.GET("/inboxes/:inbox_id/metadata", tom, handleGetInboxMetadataById(uc))
	router.PATCH("/inboxes/:inbox_id", tom, handlePatchInbox(uc))
	router.DELETE("/inboxes/:inbox_id", tom, handleDeleteInbox(uc))
	router.GET("/inboxes", tom, handleListInboxes(uc))
	router.GET("/inboxes/metadata", tom, handleListInboxesMetadata(uc))
	router.POST("/inboxes", tom, handlePostInbox(uc))
	router.PATCH("/inboxes", tom, handleBulkUpdateInbox(uc))
	router.GET("/inbox_users", tom, handleListAllInboxUsers(uc))
	router.GET("/inbox_users/:inbox_user_id", tom, handleGetInboxUserById(uc))
	router.PATCH("/inbox_users/:inbox_user_id", tom, handlePatchInboxUser(uc))
	router.DELETE("/inbox_users/:inbox_user_id", tom, handleDeleteInboxUser(uc))
	router.GET("/inboxes/:inbox_id/users", tom, handleListInboxUsers(uc))
	router.POST("/inboxes/:inbox_id/users", tom, handlePostInboxUser(uc))

	router.GET("/tags", tom, handleListTags(uc))
	router.POST("/tags", tom, handlePostTag(uc))
	router.GET("/tags/:tag_id", tom, handleGetTag(uc))
	router.PATCH("/tags/:tag_id", tom, handlePatchTag(uc))
	router.DELETE("/tags/:tag_id", tom, handleDeleteTag(uc))

	router.GET("/data-model", tom, handleGetDataModel(uc))
	router.POST("/data-model/tables", tom, handleCreateTable(uc))
	router.PATCH("/data-model/tables/:tableID", tom, handleUpdateDataModelTable(uc))
	router.POST("/data-model/links", tom, handleCreateLink(uc))
	router.POST("/data-model/tables/:tableID/fields", tom, handleCreateField(uc))
	router.PATCH("/data-model/fields/:fieldID", tom, handleUpdateDataModelField(uc))
	router.DELETE("/data-model", tom, handleDeleteDataModel(uc))
	router.GET("/data-model/openapi/:version", tom, handleGetOpenAPI(uc))
	router.POST("/data-model/pivots", tom, handleCreateDataModelPivot(uc))
	router.GET("/data-model/pivots", tom, handleListDataModelPivots(uc))
	router.POST("/data-model/tables/:tableID/navigation_options", tom, handleCreateNavigationOption(uc))
	router.GET("/data-model/tables/:tableID/options", tom, handleGetDataModelOptions(uc))
	router.POST("/data-model/tables/:tableID/options", tom, handleSetDataModelOptions(uc))
	router.GET("/data-model/tables/:tableID/exported-fields", tom, handleGetFieldExportedFields(uc))
	router.POST("/data-model/tables/:tableID/exported-fields", tom, handleCreateFieldExportedFields(uc))

	// Data model destructive actions
	router.DELETE("/data-model/tables/:tableID", tom, handleDeleteDataModelTable(uc))
	router.DELETE("/data-model/fields/:fieldID", tom, handleDeleteDataModelField(uc))
	router.DELETE("/data-model/links/:linkID", tom, handleDeleteDataModelLink(uc))
	router.DELETE("/data-model/pivots/:pivotID", tom, handleDeleteDataModelPivot(uc))

	router.GET("/licenses", tom, handleListLicenses(uc))
	router.POST("/licenses", tom, handleCreateLicense(uc))
	router.PATCH("/licenses/:license_id", tom, handleUpdateLicense(uc))
	router.GET("/licenses/:license_id", tom, handleGetLicenseById(uc))
	router.GET("/licenses/:license_id/offline", tom, handleListOfflineLicenses(uc))
	router.POST("/licenses/:license_id/offline", tom, handleCreateOfflineLicense(uc))

	router.GET("/feature-flags", tom, handleListFeatureFlags(uc))
	router.GET("/feature-flags/organization", tom, handleListOrganizationFeatureFlags(uc))
	router.PUT("/feature-flags", tom, handleReplaceFeatureFlags(uc))

	router.GET("/webhooks", tom, handleListWebhooks(uc))
	router.POST("/webhooks", tom, handleRegisterWebhook(uc))
	router.GET("/webhooks/:webhook_id", tom, handleGetWebhook(uc))
	router.PATCH("/webhooks/:webhook_id", tom, handleUpdateWebhook(uc))
	router.DELETE("/webhooks/:webhook_id", tom, handleDeleteWebhook(uc))
	router.POST("/webhooks/:webhook_id/secrets", tom, handleCreateWebhookSecret(uc))
	router.DELETE("/webhooks/:webhook_id/secrets/:secret_id", tom, handleRevokeWebhookSecret(uc))

	router.GET("/rule-snoozes/:rule_snooze_id", tom, handleGetSnoozesById(uc))

	router.GET("/workflows/:scenarioId", tom, handleListWorkflowsForScenario(uc))
	router.POST("/workflows/:scenarioId/reorder", tom, handleReorderWorkflowRules(uc))
	router.POST("/workflows/rule", tom, handleCreateWorkflowRule(uc))
	router.GET("/workflows/rule/:ruleId", tom, handleGetWorkflowRule(uc))
	router.PUT("/workflows/rule/:ruleId", tom, handleUpdateWorkflowRule(uc))
	router.DELETE("/workflows/rule/:ruleId", tom, handleDeleteWorkflowRule(uc))
	router.POST("/workflows/rule/:ruleId/condition", tom, handleCreateWorkflowCondition(uc))
	router.PUT("/workflows/rule/:ruleId/condition/:id", tom, handleUpdateWorkflowCondition(uc))
	router.DELETE("/workflows/rule/:ruleId/condition/:id", tom, handleDeleteWorkflowCondition(uc))
	router.POST("/workflows/rule/:ruleId/action", tom, handleCreateWorkflowAction(uc))
	router.PUT("/workflows/rule/:ruleId/action/:id", tom, handleUpdateWorkflowAction(uc))
	router.DELETE("/workflows/rule/:ruleId/action/:id", tom, handleDeleteWorkflowAction(uc))

	router.GET("/settings/me/unavailable", tom, handleGetUnavailability(uc))
	router.POST("/settings/me/unavailable", tom, handleSetUnavailability(uc))
	router.DELETE("/settings/me/unavailable", tom, handleDeleteUnavailability(uc))

	router.GET("/settings/ai", tom, HandleGetAiSettingForOrganization(uc))
	router.PUT("/settings/ai", tom, HandlePutAiSettingForOrganization(uc))

	router.POST(
		"/org-import",
		timeoutMiddleware(conf.BatchTimeout),
		limits.RequestSizeLimiter(maxCaseFileSize),
		handleOrgImport(uc),
	)
	router.POST(
		"/org-import/file",
		timeoutMiddleware(conf.BatchTimeout),
		limits.RequestSizeLimiter(maxCaseFileSize),
		handleOrgImportFromFile(uc),
	)
	router.GET("/org-import/archetypes", tom, handleListArchetypes(uc))
	router.POST("/org-import/archetypes/apply", timeoutMiddleware(conf.BatchTimeout), handleOrgImportFromArchetype(uc))
	router.GET("/org-export", tom, handleOrgExport(uc))

	router.GET("/scoring/settings", tom, handleScoringGetSettings(uc))
	router.POST("/scoring/settings", tom, handleScoringUpdateSettings(uc))
	router.GET("/scoring/rulesets", tom, handleScoringListRulesets(uc))
	router.GET("/scoring/rulesets/:recordType", tom, handleScoringGetRuleset(uc))
	router.POST("/scoring/rulesets/:recordType/validate-ast", tom, handleScoringValidateAst(uc))
	router.GET("/scoring/rulesets/:recordType/versions", tom, handleScoringListRulesetVersions(uc))
	router.POST("/scoring/rulesets/:recordType", tom, handleScoringCreateRulesetVersion(uc))
	router.GET("/scoring/rulesets/:recordType/prepare", tom,
		handleScoringGetRulesetPreparationStatus(uc))
	router.POST("/scoring/rulesets/:recordType/prepare", tom, handleScoringPrepareRuleset(uc))
	router.POST("/scoring/rulesets/:recordType/dry-run", tom, handleScoringStartDryRun(uc))
	router.GET("/scoring/rulesets/:recordType/dry-run", tom, handleScoringGetDryRun(uc))
	router.POST("/scoring/rulesets/:recordType/commit", tom, handleScoringCommitRuleset(uc))
	router.GET("/scoring/risk-levels/:recordType/:recordId", tom, handleScoringGetActiveScore(uc))
	router.GET("/scoring/risk-levels/:recordType/:recordId/history", tom, handleScoringScoreHistory(uc))
	router.POST("/scoring/risk-levels/:recordType/:recordId", tom, handleOverrideRecordScore(uc))
	router.POST("/scoring/risk-levels/:recordType/:recordId/compute", tom, handleScoringComputeScore(uc))
	router.GET("/scoring/distribution/:entityType", tom, handleScoringGetDistribution(uc))

	router.GET("/sar-formats", tom, handleListSarFormats(uc))
	router.GET("/sar-formats/:format_key/schema", tom, handleGetSarFormatSchema(uc))
	router.GET("/sar-format-settings/:family", tom, handleGetSarOrgSettings(uc))
	router.PUT("/sar-format-settings/:family", tom, handlePutSarOrgSettings(uc))
	router.POST("/cases/:case_id/sar-declarations", tom, handleCreateSarDeclaration(uc))
	router.GET("/cases/:case_id/sar-declarations", tom, handleListSarDeclarations(uc))
	router.GET("/sar-declarations/:id", tom, handleGetSarDeclaration(uc))
	router.PATCH("/sar-declarations/:id/fields", tom, handleUpdateSarFields(uc))
	router.POST("/sar-declarations/:id/items", tom, handleAddSarItem(uc))
	router.DELETE("/sar-declarations/:id/items", tom, handleRemoveSarItem(uc))
	router.POST("/sar-declarations/:id/mark-reviewed", tom, handleMarkSarReviewed(uc))
	router.POST("/sar-declarations/:id/exports", tom, handleExportSarDeclaration(uc))
	router.GET("/sar-declarations/:id/exports", tom, handleListSarExports(uc))
	router.GET("/sar-declarations/:id/exports/:export_id/download", tom, handleDownloadSarExport(uc))
	router.GET("/sar-declarations/:id/exports/:export_id/snapshot", tom, handleGetSarExportSnapshot(uc))
	router.POST("/sar-declarations/:id/file", tom, handleFileSar(uc))
	router.POST("/sar-declarations/:id/cancel", tom, handleCancelSar(uc))
	router.POST("/sar-declarations/:id/acknowledgments", tom, limits.RequestSizeLimiter(sarAcknowledgmentMaxBody),
		handleUploadSarAcknowledgment(uc))
	router.GET("/sar-declarations/:id/acknowledgments/:acknowledgment_id/download", tom, handleDownloadSarAcknowledgment(uc))
	router.GET("/sar-declarations/:id/history", tom, handleListSarTransitions(uc))
	router.PUT("/sar-declarations/:id/structured-context", tom, handleUpdateSarStructuredContext(uc))
	router.POST("/sar-declarations/:id/structured-context/analysis/generate", tom, handleGenerateSarAnalysis(uc))
	router.GET("/sar-declarations/:id/candidates", tom, handleListSarCandidates(uc))
	router.GET("/sar-declarations/:id/navigate", tom, handleNavigateSar(uc))
	router.GET("/sar-declarations/:id/selection", tom, handleGetSarSelection(uc))
	router.PATCH("/sar-declarations/:id/selection", tom, handleUpdateSarSelection(uc))
	router.POST("/sar-declarations/:id/generate", tom, handleGenerateSar(uc))
	router.GET("/sar-generation-jobs/:job_id", tom, handleGetSarJob(uc))
	router.POST("/sar-generation-jobs/:job_id/resume", tom, handleResumeSarJob(uc))
	router.POST("/sar-declarations/:id/review-check", tom, handleStartSarReview(uc))
	router.GET("/sar-declarations/:id/questions", tom, handleListSarQuestions(uc))
	router.POST("/sar-questions/:question_id/choose", tom, handleChooseSarQuestionOption(uc))
	router.POST("/sar-questions/:question_id/answer", tom, handleAnswerSarQuestion(uc))
	router.POST("/sar-questions/:question_id/dismiss", tom, handleDismissSarQuestion(uc))

	if conf.AnalyticsProxyApiUrl == "" {
		addCaseAnalyticsRoutes(router, conf, uc)
		addAnalyticsRoutes(router, conf, uc)
	} else {
		addAnalyticsProxyRoutes(router, conf)
	}

	router.GET("/admin/audit-events", tom, handleListAuditEvents(uc))
	router.GET(AuditEventDownloadPath, handleListAuditEvents(uc)) // No timeout middleware on purpose, it prevents streaming.
}

func runStandaloneAnalyticsRoutes(router gin.IRoutes, conf Configuration, uc usecases.Usecases, auth utils.Authentication) {
	allowedNetworksGuard := uc.NewAllowedNetworksUsecase()

	router = router.Use(auth.AuthedBy(utils.FederatedBearerToken, utils.PublicApiKey),
		allowedNetworksGuard.Guard(usecases.AllowedNetworksOther))

	addCaseAnalyticsRoutes(router, conf, uc)
	addAnalyticsRoutes(router, conf, uc)
}

func addCaseAnalyticsRoutes(router gin.IRoutes, conf Configuration, uc usecases.Usecases) {
	tom := timeoutMiddleware(conf.AnalyticsTimeout)

	router.POST("/analytics/cases/:query", tom, handleCaseAnalyticsQuery(uc))
}

func addAnalyticsRoutes(router gin.IRoutes, conf Configuration, uc usecases.Usecases) {
	tom := timeoutMiddleware(conf.AnalyticsTimeout)

	router.POST("/analytics/query/:query", tom, handleAnalyticsQuery(uc))
	router.POST("/analytics/available-filters", tom, handleAnalyticsAvailableFilters(uc))
}

func addAnalyticsProxyRoutes(router gin.IRoutes, conf Configuration) {
	tom := timeoutMiddleware(conf.AnalyticsTimeout)

	router.Match([]string{http.MethodPost}, "/analytics/*path", tom,
		handleAnalyticsProxy(conf.AnalyticsProxyApiUrl))
}
