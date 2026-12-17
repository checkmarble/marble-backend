package v1

import (
	"github.com/checkmarble/marble-backend/api/middleware"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pubapi"
	"github.com/checkmarble/marble-backend/pubapi/types"
	"github.com/checkmarble/marble-backend/pubapi/v1/v1beta"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/gin-gonic/gin"
)

func Routes(conf pubapi.Config, version string, unauthed *gin.RouterGroup, authMiddleware gin.HandlerFunc, uc usecases.Usecases) {
	unauthed.GET("/-/version", handleVersion(version))

	authed := unauthed.Group("/", authMiddleware, middleware.PrometheusMiddleware)

	{
		root := authed.Group("/", pubapi.TimeoutMiddleware(conf.DefaultTimeout))
		decision := authed.Group("/", pubapi.TimeoutMiddleware(conf.DecisionTimeout))

		root.POST("/ingest/:objectType", HandleIngestObject(uc, false))
		root.PATCH("/ingest/:objectType", HandleIngestObject(uc, false))
		root.POST("/ingest/:objectType/batch", HandleIngestObject(uc, true))
		root.PATCH("/ingest/:objectType/batch", HandleIngestObject(uc, true))

		root.GET("/decisions", HandleListDecisions(uc))
		root.GET("/decisions/:decisionId", HandleGetDecision(uc))
		root.POST("/decisions/:decisionId/snooze", HandleSnoozeRule(uc))
		root.GET("/decisions/:decisionId/screenings", HandleListScreenings(uc))
		root.POST("/decisions/:decisionId/case", HandleAddDecisionToCase(uc))

		decision.POST("/decisions", HandleCreateDecision(uc))
		decision.POST("/decisions/all", HandleCreateAllDecisions(uc))

		root.GET("/cases", HandleListCases(uc))
		root.GET("/cases/:caseId", HandleGetCase(uc))
		root.POST("/cases", HandleCreateCase(uc))
		root.PATCH("/cases/:caseId", HandleUpdateCase(uc))
		root.POST("/cases/:caseId/close", HandleSetCaseStatus(uc, models.CaseClosed))
		root.POST("/cases/:caseId/reopen", HandleSetCaseStatus(uc, models.CaseInvestigating))
		root.POST("/cases/:caseId/escalate", HandleEscalateCase(uc))
		root.GET("/cases/:caseId/comments", HandleListCaseComments(uc))
		root.POST("/cases/:caseId/comments", HandleCreateComment(uc))
		root.GET("/cases/:caseId/files", HandleListCaseFiles(uc))
		root.POST("/cases/:caseId/files", HandleCreateCaseFile(uc))
		root.GET("/cases/:caseId/files/:fileId/download", HandleDownloadCaseFile(uc))

		root.GET("/tags", HandleListTags(uc))
		root.POST("/cases/:caseId/tags", HandleAddCaseTags(uc))
		root.DELETE("/cases/:caseId/tags/:tagId", HandleRemoveCaseTag(uc))

		root.GET("/batch-executions", HandleListBatchExecutions(uc))

		root.POST("/screening/:screeningId/refine", HandleRefineScreening(uc, true))
		root.POST("/screening/:screeningId/search", HandleRefineScreening(uc, false))
		root.POST("/screening/search", HandleScreeningFreeformSearch(uc))

		root.GET("/screening/entities/:entityId", HandleGetScreeningEntity(uc))
		root.POST("/screening/matches/:matchId", HandleUpdateScreeningMatchStatus(uc))

		root.POST("/screening/whitelists/search", HandleSearchWhitelist(uc))
		root.POST("/screening/whitelists", HandleAddWhitelist(uc))
		root.DELETE("/screening/whitelists", HandleDeleteWhitelist(uc))

		root.POST("/continuous-screenings/objects",
			HandleCreateContinuousScreeningObject(uc))
		root.DELETE("/continuous-screenings/objects",
			HandleDeleteContinuousScreeningObject(uc))

		root.GET("/records/:recordType/:recordId/annotations",
			v1beta.HandleGetRecordAnnotations(uc))
		root.POST("/records/:recordType/:recordId/annotations",
			v1beta.HandleAttachRecordAnnotation(uc))
		root.POST("/records/:recordType/:recordId/annotations/files",
			v1beta.HandleCreateEntityFileAnnotation(uc))
		root.GET("/records/annotations/:id/files/:partId/download",
			v1beta.HandleGetEntityFileAnnotation(uc))
		root.DELETE("/records/annotations", v1beta.HandleDeleteEntityAnnotations(uc))
	}
}

func BetaRoutes(conf pubapi.Config, unauthed *gin.RouterGroup, authMiddleware gin.HandlerFunc, uc usecases.Usecases) {
	authed := unauthed.Group("/", authMiddleware, middleware.PrometheusMiddleware)

	{
		root := authed.Group("/", pubapi.TimeoutMiddleware(conf.DefaultTimeout))
		decision := authed.Group("/", pubapi.TimeoutMiddleware(conf.DecisionTimeout))

		// v1beta only

		root.POST("/decisions/async", HandleCreateAsyncDecisions(uc))
		root.GET("/decisions/async/:executionId", HandleGetAsyncDecisionExecution(uc))

		root.GET("/cases/:caseId/ai_reviews", HandleListAiCaseReviews(uc))
		root.POST("/cases/:caseId/ai_reviews", HandleEnqueueAiCaseReview(uc))
		root.GET("/cases/:caseId/ai_reviews/:aiReviewId", HandleGetAiCaseReviewById(uc))

		root.PUT("/ingest/:objectType/uploads", v1beta.HandleUploadCsv(uc))
		root.GET("/ingest/:objectType/uploads", v1beta.HandleBatchIngestionLog(uc))

		root.GET("/risk-levels/:objectType/:objectId", v1beta.HandleGetObjectRiskLevel(uc))
		root.POST("/risk-levels/:objectType/:objectId", v1beta.HandleOverrideObjectRiskLevel(uc))

		oidc := root.Group("/oidc-configuration", requireTenantOIDC(conf))
		oidc.GET("", v1beta.HandleGetOidcConfiguration(uc))
		oidc.PUT("", v1beta.HandlePutOidcConfiguration(uc))
		oidc.DELETE("", v1beta.HandleDeleteOidcConfiguration(uc))

		// Graduated

		root.POST("/ingest/:objectType", HandleIngestObject(uc, false))
		root.PATCH("/ingest/:objectType", HandleIngestObject(uc, false))
		root.POST("/ingest/:objectType/batch", HandleIngestObject(uc, true))
		root.PATCH("/ingest/:objectType/batch", HandleIngestObject(uc, true))

		root.GET("/decisions", HandleListDecisions(uc))
		root.GET("/decisions/:decisionId", HandleGetDecision(uc))
		root.POST("/decisions/:decisionId/snooze", HandleSnoozeRule(uc))
		root.GET("/decisions/:decisionId/screenings", HandleListScreenings(uc))
		root.POST("/decisions/:decisionId/case", HandleAddDecisionToCase(uc))

		decision.POST("/decisions", HandleCreateDecision(uc))
		decision.POST("/decisions/all", HandleCreateAllDecisions(uc))

		root.GET("/cases", HandleListCases(uc))
		root.GET("/cases/:caseId", HandleGetCase(uc))
		root.POST("/cases", HandleCreateCase(uc))
		root.PATCH("/cases/:caseId", HandleUpdateCase(uc))
		root.POST("/cases/:caseId/close", HandleSetCaseStatus(uc, models.CaseClosed))
		root.POST("/cases/:caseId/reopen", HandleSetCaseStatus(uc, models.CaseInvestigating))
		root.POST("/cases/:caseId/escalate", HandleEscalateCase(uc))
		root.GET("/cases/:caseId/comments", HandleListCaseComments(uc))
		root.POST("/cases/:caseId/comments", HandleCreateComment(uc))
		root.GET("/cases/:caseId/files", HandleListCaseFiles(uc))
		root.POST("/cases/:caseId/files", HandleCreateCaseFile(uc))
		root.GET("/cases/:caseId/files/:fileId/download", HandleDownloadCaseFile(uc))

		root.GET("/tags", HandleListTags(uc))
		root.POST("/cases/:caseId/tags", HandleAddCaseTags(uc))
		root.DELETE("/cases/:caseId/tags/:tagId", HandleRemoveCaseTag(uc))

		root.GET("/batch-executions", HandleListBatchExecutions(uc))

		root.POST("/screening/:screeningId/refine", HandleRefineScreening(uc, true))
		root.POST("/screening/:screeningId/search", HandleRefineScreening(uc, false))
		root.POST("/screening/search", HandleScreeningFreeformSearch(uc))

		root.GET("/screening/entities/:entityId", HandleGetScreeningEntity(uc))
		root.POST("/screening/matches/:matchId", HandleUpdateScreeningMatchStatus(uc))

		root.POST("/screening/whitelists/search", HandleSearchWhitelist(uc))
		root.POST("/screening/whitelists", HandleAddWhitelist(uc))
		root.DELETE("/screening/whitelists", HandleDeleteWhitelist(uc))

		root.POST("/continuous-screenings/objects",
			HandleCreateContinuousScreeningObject(uc))
		root.DELETE("/continuous-screenings/objects",
			HandleDeleteContinuousScreeningObject(uc))

		root.GET("/records/:recordType/:recordId/annotations",
			v1beta.HandleGetRecordAnnotations(uc))
		root.POST("/records/:recordType/:recordId/annotations",
			v1beta.HandleAttachRecordAnnotation(uc))
		root.POST("/records/:recordType/:recordId/annotations/files",
			v1beta.HandleCreateEntityFileAnnotation(uc))
		root.GET("/records/annotations/:id/files/:partId/download",
			v1beta.HandleGetEntityFileAnnotation(uc))
		root.DELETE("/records/annotations", v1beta.HandleDeleteEntityAnnotations(uc))
	}
}

func requireTenantOIDC(conf pubapi.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !conf.TenantOIDCEnabled {
			types.NewErrorResponse().WithError(types.ErrNotConfigured).Serve(c)
			c.Abort()
		}
	}
}

func handleVersion(version string) gin.HandlerFunc {
	return func(c *gin.Context) {
		types.NewResponse(gin.H{"version": version}).Serve(c)
	}
}
