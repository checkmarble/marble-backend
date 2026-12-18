package api

import (
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/usecases/sargen"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/formats"
	"github.com/checkmarble/marble-backend/utils"
)

// HTTP handlers of the SAR declarations. Rulings: the request DTO maps only path+value to core.Fill; every error goes
// through presentSarError: a SarError gets its stable error_code and clean English message (and details.issues when
// the refusal carries issues), any other error is presented by presentError.

const (
	sarNavigateDefaultLimit = 100
	sarNavigateMaxLimit     = 100
)

// sarUuidParam parses a UUID path parameter; an invalid one is a 400.
func sarUuidParam(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		presentSarError(c,
			models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "invalid identifier for %s", name))
		return uuid.Nil, false
	}
	return id, true
}

// sarBindJSON binds the body; any failure is a 400.
func sarBindJSON(c *gin.Context, into any) bool {
	return sarBindResult(c, c.ShouldBindJSON(into))
}

// sarBindOptionalJSON is sarBindJSON for an optional body: an empty body,
// whatever its framing (no Content-Length, chunked), leaves into as it is.
func sarBindOptionalJSON(c *gin.Context, into any) bool {
	err := c.ShouldBindJSON(into)
	if errors.Is(err, io.EOF) {
		return true
	}
	return sarBindResult(c, err)
}

func sarBindResult(c *gin.Context, err error) bool {
	if err == nil {
		return true
	}
	var verr validator.ValidationErrors
	msg := "invalid request body"
	if errors.As(err, &verr) {
		msg += ": invalid or missing field (" + strings.Join(pure_utils.Map(verr, func(fe validator.FieldError) string {
			return fe.Field()
		}), ", ") + ")"
	}
	presentSarError(c, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, msg))
	return false
}

// sarIssuesCarrier is a refused write exposing its structured issues.
type sarIssuesCarrier interface {
	error
	SarIssues() []core.Issue
	SarCode() models.SarErrorCode
}

// presentSarError is presentError for the SAR generation endpoints. A refusal
// carrying issues is a 400 with details.issues (same shape for every endpoint);
// any other SarError is written with its own status (from the sentinel it
// wraps), its stable error_code and its clean English message, never with
// wrapper text of the layers it crossed (transaction, sentinel). Every other
// error, bare sentinels from the layers below included, goes to presentError
// like on the other routes.
func presentSarError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	ctx := c.Request.Context()
	var carrier sarIssuesCarrier
	if errors.Is(err, models.BadParameterError) && errors.As(err, &carrier) {
		utils.LoggerFromContext(ctx).InfoContext(ctx, "SAR generation refusal", "code", carrier.SarCode(), "error", carrier.Error())
		c.JSON(http.StatusBadRequest, dto.APIErrorResponse{
			Message:   carrier.Error(),
			ErrorCode: dto.ErrorCode(carrier.SarCode()),
			Details:   dto.SarIssuesDetails{Issues: pure_utils.Map(carrier.SarIssues(), dto.AdaptSarIssueDto)},
		})
		return true
	}
	var sarErr *models.SarError
	if errors.As(err, &sarErr) {
		if status, ok := sarStatusOf(sarErr); ok {
			sarRefusal(c, status, sarErr.Code, sarErr.Message, err)
			return true
		}
	}
	return presentError(ctx, c, err)
}

func sarStatusOf(e *models.SarError) (int, bool) {
	switch {
	case errors.Is(e, models.BadParameterError):
		return http.StatusBadRequest, true
	case errors.Is(e, models.ForbiddenError):
		return http.StatusForbidden, true
	case errors.Is(e, models.NotFoundError):
		return http.StatusNotFound, true
	case errors.Is(e, models.ConflictError):
		return http.StatusConflict, true
	}
	return 0, false
}

func sarRefusal(c *gin.Context, status int, code models.SarErrorCode, message string, cause error) {
	ctx := c.Request.Context()
	utils.LoggerFromContext(ctx).InfoContext(ctx, "SAR generation refusal", "code", code, "error", cause.Error())
	c.JSON(status, dto.APIErrorResponse{Message: message, ErrorCode: dto.ErrorCode(code)})
}

func sarState(c *gin.Context, code int, st core.DeclarationState, err error) {
	if presentSarError(c, err) {
		return
	}
	c.JSON(code, dto.AdaptSarDeclarationDto(st))
}

func handleListSarFormats(_ usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, pure_utils.Map(formats.List(), dto.AdaptSarFormatDto))
	}
}

func sarFormatParam(c *gin.Context) (core.Format, bool) {
	key, err := core.ParseFormatKey(c.Param("format_key"))
	if err == nil {
		if f, ok := formats.Get(key); ok {
			return f, true
		}
	}
	presentSarError(c, models.NewSarError(models.NotFoundError, models.SarCodeUnknownFormat, "unknown format"))
	return nil, false
}

func handleGetSarFormatSpec(_ usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		if f, ok := sarFormatParam(c); ok {
			c.JSON(http.StatusOK, dto.AdaptSarSpecDto(f))
		}
	}
}

func handleGetSarFormatSchema(_ usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		if f, ok := sarFormatParam(c); ok {
			c.JSON(http.StatusOK, core.BuildSchema(f.Spec()))
		}
	}
}

func handleGetSarOrgSettings(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		s, issues, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().GetOrgSettings(c.Request.Context(), c.Param("family"))
		if presentSarError(c, err) {
			return
		}
		ready, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().SettingsReadiness(c.Request.Context(), c.Param("family"), s.Values)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, dto.AdaptSarOrgSettingsDto(s, issues, ready))
	}
}

func handlePutSarOrgSettings(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		var in dto.SarOrgSettingsInput
		if !sarBindJSON(c, &in) {
			return
		}
		s, issues, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().PutOrgSettings(c.Request.Context(), c.Param("family"), in.Values)
		if presentSarError(c, err) {
			return
		}
		ready, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().SettingsReadiness(c.Request.Context(), c.Param("family"), s.Values)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, dto.AdaptSarOrgSettingsDto(s, issues, ready))
	}
}

func handleCreateSarDeclaration(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		caseId, ok := sarUuidParam(c, "case_id")
		if !ok {
			return
		}
		var in dto.SarCreateDeclarationInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().CreateDeclarationWithComplement(
			c.Request.Context(), caseId, in.FormatKey, in.ComplementOf)
		sarState(c, http.StatusCreated, st, err)
	}
}

func handleListSarDeclarations(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		caseId, ok := sarUuidParam(c, "case_id")
		if !ok {
			return
		}
		ds, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ListDeclarations(c.Request.Context(), caseId)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, pure_utils.Map(ds, dto.AdaptSarDeclarationSummaryDto))
	}
}

func handleGetSarDeclaration(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().GetDeclaration(c.Request.Context(), id)
		sarState(c, http.StatusOK, st, err)
	}
}

func handleUpdateSarFields(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarUpdateFieldsInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().UpdateFields(c.Request.Context(), id, in.Version, dto.AdaptSarFills(in.Fields))
		sarState(c, http.StatusOK, st, err)
	}
}

func handleAddSarItem(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarAddItemInput
		if !sarBindJSON(c, &in) {
			return
		}
		item, st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().AddItem(c.Request.Context(), id, in.Version, core.Path(in.Container))
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusCreated, dto.SarAddItemResponse{Item: string(item), State: dto.AdaptSarDeclarationDto(st)})
	}
}

func handleRemoveSarItem(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarRemoveItemInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().RemoveItem(c.Request.Context(), id, in.Version, core.Path(in.Item))
		sarState(c, http.StatusOK, st, err)
	}
}

func handleMarkSarReviewed(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarMarkReviewedInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().MarkReviewed(c.Request.Context(), id, in.Version, dto.AdaptSarPaths(in.Paths))
		sarState(c, http.StatusOK, st, err)
	}
}

func handleExportSarDeclaration(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarVersionInput
		if !sarBindJSON(c, &in) {
			return
		}
		e, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().Export(c.Request.Context(), id, in.Version)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusCreated, dto.AdaptSarExportDto(e))
	}
}

func handleListSarExports(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		es, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ListExports(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, pure_utils.Map(es, dto.AdaptSarExportDto))
	}
}

func handleDownloadSarExport(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		exportId, ok := sarUuidParam(c, "export_id")
		if !ok {
			return
		}
		blob, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().DownloadExport(c.Request.Context(), id, exportId)
		if presentSarError(c, err) {
			return
		}
		defer blob.ReadCloser.Close()
		// Read the whole file before answering (a few KB to a few MB): a read
		// error is then an error response, never a 200 with a truncated XML.
		content, err := io.ReadAll(blob.ReadCloser)
		if presentSarError(c, errors.Wrap(err, "cannot read the export file")) {
			return
		}
		c.Header("Content-Disposition", `attachment; filename="`+id.String()+"-"+exportId.String()+`.xml"`)
		c.Data(http.StatusOK, "application/xml", content)
	}
}

func handleUpdateSarAnalysis(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarUpdateAnalysisInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().UpdateAnalysis(c.Request.Context(), id, in.Version, in.Analysis, in.ExtraInfo)
		sarState(c, http.StatusOK, st, err)
	}
}

func handleListSarCandidates(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		cs, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ListCandidates(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, pure_utils.Map(cs, dto.AdaptSarCandidateDto))
	}
}

func handleNavigateSar(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		table, objectId, link := c.Query("table"), c.Query("object_id"), c.Query("link")
		if table == "" || objectId == "" || link == "" {
			presentSarError(c,
				models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "table, object_id and link are required"))
			return
		}
		limit := sarNavigateDefaultLimit
		if raw := c.Query("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				presentSarError(c, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "invalid limit"))
				return
			}
			limit = min(n, sarNavigateMaxLimit)
		}
		var cursor *string
		if raw := c.Query("cursor"); raw != "" {
			cursor = &raw
		}
		objs, next, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().Navigate(c.Request.Context(), id,
			core.ObjectRef{Table: table, ObjectID: objectId}, link, cursor, limit)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, dto.AdaptSarNavigateResponse(objs, next))
	}
}

func handleGetSarSelection(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		objs, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().GetSelection(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, pure_utils.Map(objs, dto.AdaptSarSelectedObjectDto))
	}
}

// handleGetSarFieldSuggestions lists the values the data-model mappings read for
// the fields of the declaration's items; the frontend offers them as answers.
func handleGetSarFieldSuggestions(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		out, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().GetFieldSuggestions(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, pure_utils.Map(out, dto.AdaptSarFieldSuggestionDto))
	}
}

func handleUpdateSarSelection(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarUpdateSelectionInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().UpdateSelection(c.Request.Context(), id, in.Version,
			dto.AdaptSarSelectionAdds(in.Add), dto.AdaptSarSelectionRemovals(in.Remove))
		sarState(c, http.StatusOK, st, err)
	}
}

func sarMappings(c *gin.Context, tables []models.SarTableMapping, err error) {
	if presentSarError(c, err) {
		return
	}
	c.JSON(http.StatusOK, dto.AdaptSarMappingsDto(tables))
}

func handleGetSarDataModelMappings(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		tables, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().GetDataModelMappings(c.Request.Context())
		sarMappings(c, tables, err)
	}
}

func handlePutSarDataModelMappings(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body dto.SarMappingsDto
		if !sarBindJSON(c, &body) {
			return
		}
		tables, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().PutDataModelMappings(c.Request.Context(), dto.AdaptSarMappingsInput(body))
		sarMappings(c, tables, err)
	}
}

func handleDeleteSarDataModelMapping(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		tables, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().DeleteDataModelMapping(c.Request.Context(), c.Param("table"))
		sarMappings(c, tables, err)
	}
}

func sarJob(c *gin.Context, j models.SarGenerationJob, err error) {
	if presentSarError(c, err) {
		return
	}
	c.JSON(http.StatusAccepted, dto.AdaptSarJobDto(j, sargen.GenerationMaxAttempts))
}

func handleGenerateSar(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		j, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().StartGeneration(c.Request.Context(), id)
		sarJob(c, j, err)
	}
}

// handleGenerateSarAnalysis starts the job that drafts the Analysis section
// of the structured context. The body ({"overwrite": bool}) is optional.
func handleGenerateSarAnalysis(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarGenerateAnalysisInput
		if !sarBindOptionalJSON(c, &in) {
			return
		}
		j, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().StartAnalysis(
			c.Request.Context(), id, in.Overwrite)
		sarJob(c, j, err)
	}
}

func handleGetSarJob(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "job_id")
		if !ok {
			return
		}
		s, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().GetJob(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, dto.AdaptSarJobStateDto(s))
	}
}

func handleResumeSarJob(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "job_id")
		if !ok {
			return
		}
		j, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ResumeJob(c.Request.Context(), id)
		sarJob(c, j, err)
	}
}

func handleStartSarReview(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		j, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().StartReview(c.Request.Context(), id)
		sarJob(c, j, err)
	}
}

func handleListSarQuestions(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		qs, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ListQuestions(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, pure_utils.Map(qs, dto.AdaptSarQuestionDto))
	}
}

// handleChooseSarQuestionOption applies an option of a question. Version
// contract: choosing an option that writes (including one that adds a list item)
// bumps the declaration version. Choosing the option that declines an addition,
// or an addition whose value the list already holds, closes the question as
// resolved without writing: the response is 200 and keeps the same version, so
// the client must not expect it to grow. The client still sends the version it
// saw: a stale one is a 409, like for any option. Unlike dismiss, which takes
// no version.
func handleChooseSarQuestionOption(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "question_id")
		if !ok {
			return
		}
		var in dto.SarChooseOptionInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ChooseQuestionOption(c.Request.Context(), id, in.Version, *in.OptionIndex)
		sarState(c, http.StatusOK, st, err)
	}
}

// handleAnswerSarQuestion answers a question with a free value, for a field of
// the question (path, optional when the question has a single one). The value is
// written like a manual PATCH: a refused value is a 400 sar_invalid_field with
// details.issues, a stale version a 409. Always bumps the version on success.
func handleAnswerSarQuestion(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "question_id")
		if !ok {
			return
		}
		var in dto.SarAnswerQuestionInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().AnswerQuestion(c.Request.Context(), id, in.Version, in.Value, core.Path(in.Path))
		sarState(c, http.StatusOK, st, err)
	}
}

func handleDismissSarQuestion(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "question_id")
		if !ok {
			return
		}
		err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().DismissQuestion(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func sarTransitionHandler[T any](uc usecases.Usecases, action models.SarDeclarationAction,
	extract func(T) (version int, note string),
) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in T
		if !sarBindJSON(c, &in) {
			return
		}
		version, note := extract(in)
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().Transition(
			c.Request.Context(), id, version, action, note)
		sarState(c, http.StatusOK, st, err)
	}
}

func handleSendSarForReview(uc usecases.Usecases) gin.HandlerFunc {
	return sarTransitionHandler(uc, models.SarActionSendForReview, func(in dto.SarSendForReviewInput) (int, string) {
		return in.Version, in.Note
	})
}

func handleRecallSar(uc usecases.Usecases) gin.HandlerFunc {
	return sarTransitionHandler(uc, models.SarActionRecall, func(in dto.SarVersionInput) (int, string) {
		return in.Version, ""
	})
}

func handleSendSarBack(uc usecases.Usecases) gin.HandlerFunc {
	return sarTransitionHandler(uc, models.SarActionSendBack, func(in dto.SarSendBackInput) (int, string) {
		return in.Version, in.Comment
	})
}

func handleCancelSar(uc usecases.Usecases) gin.HandlerFunc {
	return sarTransitionHandler(uc, models.SarActionCancel, func(in dto.SarCancelInput) (int, string) {
		return in.Version, in.Reason
	})
}

func handleFileSar(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarFileInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().File(c.Request.Context(), id,
			sargen.FileInput{
				Version:          in.Version,
				ExportId:         in.ExportId,
				ReceiptReference: in.ReceiptReference,
				FiledAt:          in.FiledAt,
				AcknowledgmentId: in.AcknowledgmentId,
			})
		sarState(c, http.StatusOK, st, err)
	}
}

// sarAcknowledgmentMaxBody bounds the multipart body of an acknowledgment
// upload (route middleware): the file and room for the multipart framing.
const sarAcknowledgmentMaxBody = models.SarAcknowledgmentMaxBytes + 1024*1024

func handleUploadSarAcknowledgment(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		fh, err := c.FormFile("file")
		if err != nil {
			presentSarError(c, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"an acknowledgment file under %d MB is required", models.SarAcknowledgmentMaxBytes/(1024*1024)))
			return
		}
		f, err := fh.Open()
		if presentSarError(c, errors.Wrap(err, "cannot open the uploaded acknowledgment")) {
			return
		}
		defer f.Close()
		a, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().UploadAcknowledgment(
			c.Request.Context(), id, sargen.AcknowledgmentUpload{
				FileName:    fh.Filename,
				ContentType: fh.Header.Get("Content-Type"),
				Size:        fh.Size,
				Content:     f,
			})
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusCreated, dto.AdaptSarAcknowledgmentDto(a))
	}
}

func handleDownloadSarAcknowledgment(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		ackId, ok := sarUuidParam(c, "acknowledgment_id")
		if !ok {
			return
		}
		a, blob, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().DownloadAcknowledgment(
			c.Request.Context(), id, ackId)
		if presentSarError(c, err) {
			return
		}
		defer blob.ReadCloser.Close()
		// Read the whole file (at most 20 MB) before answering: a read error is
		// then an error response, never a 200 with a truncated file.
		content, err := io.ReadAll(blob.ReadCloser)
		if presentSarError(c, errors.Wrap(err, "cannot read the acknowledgment file")) {
			return
		}
		// Always a download, never rendered: the uploaded content type is not trusted.
		c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.FileName}))
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "application/octet-stream", content)
	}
}

func handleListSarTransitions(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		ts, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ListTransitions(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, pure_utils.Map(ts, dto.AdaptSarTransitionDto))
	}
}

func handleGetSarExportSnapshot(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		exportId, ok := sarUuidParam(c, "export_id")
		if !ok {
			return
		}
		s, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().GetExportSnapshot(c.Request.Context(), id, exportId)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, dto.AdaptSarExportSnapshotDto(s.Export, s.FormatKey, s.Doc))
	}
}

func handleListSarDocuments(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		docs, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().ListDocuments(c.Request.Context(), id)
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, dto.AdaptSarDocumentsResponseDto(docs))
	}
}

func handleUpdateSarDocuments(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarUpdateDocumentsInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, docs, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().UpdateDocuments(
			c.Request.Context(), id, in.Version, dto.AdaptSarDocumentUpdates(in.Updates))
		if presentSarError(c, err) {
			return
		}
		c.JSON(http.StatusOK, dto.SarUpdateDocumentsResponseDto{
			Sar:       dto.AdaptSarDeclarationDto(st),
			Documents: dto.AdaptSarDocumentsResponseDto(docs),
		})
	}
}

func handleUpdateSarStructuredContext(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		var in dto.SarUpdateStructuredContextInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().UpdateStructuredContext(
			c.Request.Context(), id, in.Version, models.SarStructuredContextSectionKey(in.Section), in.Text, in.Accept)
		sarState(c, http.StatusOK, st, err)
	}
}

func handlePutSarConfidenceRating(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := sarUuidParam(c, "id")
		if !ok {
			return
		}
		sectionKey := c.Param("section_key")
		var in dto.SarPutConfidenceRatingInput
		if !sarBindJSON(c, &in) {
			return
		}
		st, err := usecasesWithCreds(c.Request.Context(), uc).NewSarGenerationUsecase().PutConfidenceRating(
			c.Request.Context(), id, sectionKey, models.SarConfidenceLevel(in.Rating), in.Note)
		sarState(c, http.StatusOK, st, err)
	}
}
