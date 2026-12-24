package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
)

func handleListPersonalAccessTokens(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewApiKeyUseCase()
		apiKeys, err := usecase.ListPersonalAccessTokens(ctx, organizationId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, pure_utils.Map(apiKeys, dto.AdaptApiKeyDto))
	}
}

func handlePostPersonalAccessToken(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		organizationId, err := utils.OrganizationIdFromRequest(c.Request)
		if presentError(ctx, c, err) {
			return
		}

		var input dto.CreatePersonalAccessTokenBody
		if presentError(ctx, c, c.ShouldBindJSON(&input)) {
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewApiKeyUseCase()
		apiKey, err := usecase.CreatePersonalAccessToken(ctx, organizationId, input.Description, input.Permissions)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusCreated, dto.AdaptCreatedApiKeyDto(apiKey))
	}
}

func handlePatchPersonalAccessToken(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		var apiKeyUriInput ApiKeyUriInput
		if err := c.ShouldBindUri(&apiKeyUriInput); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		var input dto.UpdatePersonalAccessTokenBody
		if presentError(ctx, c, c.ShouldBindJSON(&input)) {
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewApiKeyUseCase()
		apiKey, err := usecase.UpdatePersonalAccessToken(ctx, apiKeyUriInput.ApiKeyId, input.Permissions)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptApiKeyDto(apiKey))
	}
}

func handleRevokePersonalAccessToken(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		var apiKeyUriInput ApiKeyUriInput
		if err := c.ShouldBindUri(&apiKeyUriInput); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewApiKeyUseCase()
		err := usecase.DeletePersonalAccessToken(ctx, apiKeyUriInput.ApiKeyId)
		if presentError(ctx, c, err) {
			return
		}
		c.Status(http.StatusNoContent)
	}
}
