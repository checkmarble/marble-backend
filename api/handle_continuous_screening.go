package api

import (
	"io"
	"net/http"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func handleGetContinuousScreeningConfig(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		stableIdString := c.Param("stable_id")
		stableId, err := uuid.Parse(stableIdString)
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		continuousScreeningConfig, err := uc.GetContinuousScreeningConfigByStableId(ctx, stableId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptContinuousScreeningConfigDto(continuousScreeningConfig))
	}
}

func handleListContinuousScreeningConfigs(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		continuousScreeningConfigs, err := uc.GetContinuousScreeningConfigsByOrgId(ctx, organizationId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, pure_utils.Map(continuousScreeningConfigs, dto.AdaptContinuousScreeningConfigDto))
	}
}

func handleCreateContinuousScreeningConfig(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		var input dto.CreateContinuousScreeningConfigDto
		if err := c.ShouldBindJSON(&input); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		if err := input.Validate(); err != nil {
			presentError(ctx, c, err)
			return
		}

		createContinuousScreeningConfigInput := dto.AdaptCreateContinuousScreeningConfigDtoToModel(input)
		createContinuousScreeningConfigInput.OrgId = organizationId

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		continuousScreeningConfig, err := uc.CreateContinuousScreeningConfig(ctx, createContinuousScreeningConfigInput)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusCreated, dto.AdaptContinuousScreeningConfigDto(continuousScreeningConfig))
	}
}

func handleUpdateContinuousScreeningConfig(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		stableIdString := c.Param("stable_id")
		stableId, err := uuid.Parse(stableIdString)
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		var input dto.UpdateContinuousScreeningConfigDto
		if err := c.ShouldBindJSON(&input); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}
		if err := input.Validate(); err != nil {
			presentError(ctx, c, err)
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		continuousScreeningConfig, err := uc.UpdateContinuousScreeningConfig(
			ctx,
			stableId,
			dto.AdaptUpdateContinuousScreeningConfigDtoToModel(input),
		)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptContinuousScreeningConfigDto(continuousScreeningConfig))
	}
}

func handleCreateContinuousScreeningObject(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		var input dto.CreateContinuousScreeningObjectDto
		if err := c.ShouldBindJSON(&input); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		continuousScreening, err := uc.CreateContinuousScreeningObject(
			ctx,
			dto.AdaptCreateContinuousScreeningObjectDto(input),
		)
		if presentError(ctx, c, err) {
			return
		}
		if input.SkipScreen {
			c.Status(http.StatusCreated)
			return
		}
		c.JSON(http.StatusCreated, dto.AdaptContinuousScreeningDto(continuousScreening))
	}
}

var continuousScreeningPaginationDefaults = models.PaginationDefaults{
	Limit:  25,
	SortBy: models.ContinuousScreeningSortingCreatedAt,
	Order:  models.SortingOrderDesc,
}

func handleListContinuousScreeningsForOrg(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		var paginationAndSortingDto dto.PaginationAndSorting
		if err := c.ShouldBind(&paginationAndSortingDto); err != nil {
			c.JSON(http.StatusBadRequest, dto.APIErrorResponse{
				Message: err.Error(),
			})
			return
		}
		paginationAndSorting := models.WithPaginationDefaults(
			dto.AdaptPaginationAndSorting(paginationAndSortingDto),
			continuousScreeningPaginationDefaults,
		)

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		screenings, err := uc.ListContinuousScreeningsForOrg(ctx, organizationId, paginationAndSorting)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(
			http.StatusOK,
			pure_utils.Map(
				screenings,
				dto.AdaptContinuousScreeningDto,
			),
		)
	}
}

func handleListContinuousScreeningDatasetUpdates(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		var paginationAndSortingDto dto.PaginationAndSorting
		if err := c.ShouldBind(&paginationAndSortingDto); err != nil {
			c.JSON(http.StatusBadRequest, dto.APIErrorResponse{Message: err.Error()})
			return
		}
		paginationAndSorting := models.WithPaginationDefaults(
			dto.AdaptPaginationAndSorting(paginationAndSortingDto),
			continuousScreeningPaginationDefaults,
		)

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		updates, err := uc.ListContinuousScreeningDatasetUpdates(ctx, organizationId, paginationAndSorting)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.Paginated[dto.ContinuousScreeningDatasetUpdateDto]{
			Items:       pure_utils.Map(updates.Items, dto.AdaptContinuousScreeningDatasetUpdateDto),
			HasNextPage: updates.HasNextPage,
		})
	}
}

func handleListContinuousScreeningUpdateJobs(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		var paginationAndSortingDto dto.PaginationAndSorting
		if err := c.ShouldBind(&paginationAndSortingDto); err != nil {
			c.JSON(http.StatusBadRequest, dto.APIErrorResponse{Message: err.Error()})
			return
		}
		paginationAndSorting := models.WithPaginationDefaults(
			dto.AdaptPaginationAndSorting(paginationAndSortingDto),
			continuousScreeningPaginationDefaults,
		)

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		jobs, err := uc.ListContinuousScreeningUpdateJobs(ctx, organizationId, paginationAndSorting)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.Paginated[dto.ContinuousScreeningUpdateJobDto]{
			Items:       pure_utils.Map(jobs.Items, dto.AdaptContinuousScreeningUpdateJobDto),
			HasNextPage: jobs.HasNextPage,
		})
	}
}

func handleListContinuousScreeningClientDataIndexing(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		var paginationAndSortingDto dto.PaginationAndSorting
		if err := c.ShouldBind(&paginationAndSortingDto); err != nil {
			c.JSON(http.StatusBadRequest, dto.APIErrorResponse{Message: err.Error()})
			return
		}
		paginationAndSorting := models.WithPaginationDefaults(
			dto.AdaptPaginationAndSorting(paginationAndSortingDto),
			continuousScreeningPaginationDefaults,
		)

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		items, err := uc.ListContinuousScreeningClientDataIndexing(ctx, organizationId, paginationAndSorting)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptContinuousScreeningClientDataIndexingResponseDto(items))
	}
}

func handleUpdateContinuousScreeningMatchStatus(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		matchId := c.Param("id")

		var payload dto.ScreeningMatchUpdateDto
		if err := c.ShouldBindJSON(&payload); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		creds, ok := utils.CredentialsFromCtx(ctx)
		if !ok {
			presentError(ctx, c, models.ErrUnknownUser)
			return
		}
		update, err := dto.AdaptScreeningMatchUpdateInputDto(matchId, creds.ActorIdentity.UserId, payload)
		if presentError(ctx, c, err) {
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		match, err := uc.UpdateContinuousScreeningMatchStatus(ctx, update)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptContinuousScreeningMatchDto(match))
	}
}

// handleReviewContinuousScreeningMatches reviews each match like handleUpdateContinuousScreeningMatchStatus,
// one transaction per match, and reports each outcome instead of failing the whole request.
func handleReviewContinuousScreeningMatches(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		var payload dto.ContinuousScreeningMatchesReviewDto
		if err := c.ShouldBindJSON(&payload); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		creds, ok := utils.CredentialsFromCtx(ctx)
		if !ok {
			presentError(ctx, c, models.ErrUnknownUser)
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		results := make([]dto.ContinuousScreeningMatchReviewResultDto, 0, len(payload.Matches))
		for _, match := range payload.Matches {
			// Past the route deadline or after the client left, nobody reads the results: stop
			// instead of failing every remaining match. The client refreshes match states.
			if ctx.Err() != nil {
				presentError(ctx, c, ctx.Err())
				return
			}
			update, err := dto.AdaptScreeningMatchUpdateInputDto(
				match.MatchId, creds.ActorIdentity.UserId, match.ScreeningMatchUpdateDto)
			if err == nil {
				_, err = usecase.UpdateContinuousScreeningMatchStatus(ctx, update)
			}
			// A deadline during the update would otherwise turn into a per-match 500 in a 200.
			if ctx.Err() != nil {
				presentError(ctx, c, ctx.Err())
				return
			}
			result := dto.ContinuousScreeningMatchReviewResultDto{
				MatchId:    match.MatchId,
				StatusCode: matchReviewStatusCode(err),
			}
			switch {
			case result.StatusCode == http.StatusInternalServerError:
				utils.LogAndReportSentryError(ctx, err)
				result.Message = unexpectedMatchReviewErrorMsg
			case err != nil:
				result.Message = err.Error()
			}
			results = append(results, result)
		}

		c.JSON(http.StatusOK, gin.H{"results": results})
	}
}

// unexpectedMatchReviewErrorMsg replaces the error text of a match review that failed unexpectedly,
// as presentError does for a 500.
const unexpectedMatchReviewErrorMsg = "An unexpected error occurred. Please try again later, or contact support if the problem persists."

// matchReviewStatusCode is the status presentError answers for the errors a match review returns.
func matchReviewStatusCode(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, models.BadParameterError):
		return http.StatusBadRequest
	case errors.Is(err, models.UnprocessableEntityError):
		return http.StatusUnprocessableEntity
	case errors.Is(err, models.ForbiddenError):
		return http.StatusForbidden
	case errors.Is(err, models.NotFoundError):
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}

func handleDeleteContinuousScreeningObject(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		var input dto.DeleteContinuousScreeningObjectDto
		if err := c.ShouldBindJSON(&input); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		err := uc.DeleteContinuousScreeningObject(
			ctx,
			dto.AdaptDeleteContinuousScreeningObjectDto(input),
		)
		if presentError(ctx, c, err) {
			return
		}

		c.Status(http.StatusNoContent)
	}
}

var continuousScreeningObjectsPaginationDefaults = models.PaginationDefaults{
	Limit:  25,
	SortBy: models.SortingFieldCreatedAt,
	Order:  models.SortingOrderDesc,
}

func handleListContinuousScreeningObjects(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		var filtersDto dto.ListContinuousScreeningObjectsFilters
		if err := c.ShouldBind(&filtersDto); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		var paginationAndSortingDto dto.PaginationAndSorting
		if err := c.ShouldBind(&paginationAndSortingDto); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}
		paginationAndSorting := models.WithPaginationDefaults(
			dto.AdaptPaginationAndSorting(paginationAndSortingDto),
			continuousScreeningObjectsPaginationDefaults,
		)

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		objects, err := uc.ListMonitoredObjects(
			ctx,
			dto.AdaptListContinuousScreeningObjectsFiltersDto(filtersDto),
			paginationAndSorting,
		)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(
			http.StatusOK,
			pure_utils.Map(objects, dto.AdaptContinuousScreeningObjectDto),
		)
	}
}

func handleDismissContinuousScreening(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		continuousScreeningId, err := uuid.Parse(c.Param("id"))
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		creds, ok := utils.CredentialsFromCtx(ctx)
		if !ok {
			presentError(ctx, c, models.ErrUnknownUser)
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		csWithMatches, err := uc.DismissContinuousScreening(ctx, continuousScreeningId, &creds.ActorIdentity.UserId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptContinuousScreeningDto(csWithMatches))
	}
}

func handleLoadMoreContinuousScreeningMatches(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		id, err := uuid.Parse(c.Param("id"))
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		creds, ok := utils.CredentialsFromCtx(ctx)
		if !ok {
			presentError(ctx, c, models.ErrUnknownUser)
			return
		}

		uc := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()
		screening, err := uc.LoadMoreContinuousScreeningMatches(ctx, id, &creds.ActorIdentity.UserId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptContinuousScreeningDto(screening))
	}
}

// Manifest and Dataset
func handleGetContinuousScreeningCatalog(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		usecase := uc.NewContinuousScreeningManifestUsecase()
		catalog, err := usecase.GetContinuousScreeningCatalog(ctx)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, catalog)
	}
}

func handleGetContinuousScreeningDeltaList(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		orgIdStr := c.Param("org_id")
		orgId, err := uuid.Parse(orgIdStr)
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		usecase := uc.NewContinuousScreeningManifestUsecase()
		deltas, err := usecase.GetContinuousScreeningDeltaList(ctx, orgId)

		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, deltas)
	}
}

func handleGetContinuousScreeningDelta(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		orgIdStr := c.Param("org_id")
		orgId, err := uuid.Parse(orgIdStr)
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}
		deltaIdStr := c.Param("delta_id")
		deltaId, err := uuid.Parse(deltaIdStr)
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		usecase := uc.NewContinuousScreeningManifestUsecase()
		result, err := usecase.GetContinuousScreeningDelta(ctx, orgId, deltaId)
		if presentError(ctx, c, err) {
			return
		}
		serveContinuousScreeningFileResult(c, result)
	}
}

func handleGetContinuousScreeningFull(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		orgIdStr := c.Param("org_id")
		orgId, err := uuid.Parse(orgIdStr)
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		usecase := uc.NewContinuousScreeningManifestUsecase()
		result, err := usecase.GetContinuousScreeningFull(ctx, orgId)
		if presentError(ctx, c, err) {
			return
		}
		serveContinuousScreeningFileResult(c, result)
	}
}

func serveContinuousScreeningFileResult(c *gin.Context, result models.ContinuousScreeningFileResult) {
	if result.Blob != nil {
		defer result.Blob.ReadCloser.Close()
		c.Header("Content-Type", "application/x-ndjson")
		if _, err := io.Copy(c.Writer, result.Blob.ReadCloser); err != nil {
			_ = c.Error(err)
		}
		return
	}
	c.Redirect(http.StatusFound, result.RedirectURL)
}

func handleCreateContinuousScreeningMatchComment(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		matchId, err := uuid.Parse(c.Param("id"))
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, "invalid match id"))
			return
		}

		var payload dto.ScreeningMatchCommentDto

		if err := c.ShouldBindJSON(&payload); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		comment, err := dto.AdaptScreeningMatchCommentInputDto(matchId.String(), payload)
		if presentError(ctx, c, err) {
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewContinuousScreeningUsecase()

		created, err := usecase.AddMatchComment(ctx, matchId, comment)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusCreated, dto.AdaptScreeningMatchCommentDto(created))
	}
}
