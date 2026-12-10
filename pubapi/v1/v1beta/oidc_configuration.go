package v1beta

import (
	"net/http"

	"github.com/checkmarble/marble-backend/pubapi"
	"github.com/checkmarble/marble-backend/pubapi/types"
	"github.com/checkmarble/marble-backend/pubapi/v1/dto"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/gin-gonic/gin"
)

func HandleGetOidcConfiguration(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		uc := pubapi.UsecasesWithCreds(ctx, uc)

		config, err := uc.NewTenantOIDCUsecase().GetConfiguration(ctx, uc.Credentials.TenantId)
		if err != nil {
			types.NewErrorResponse().WithError(err).Serve(c)
			return
		}

		types.NewResponse(dto.AdaptOidcConfiguration(config)).Serve(c)
	}
}

func HandlePutOidcConfiguration(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		uc := pubapi.UsecasesWithCreds(ctx, uc)

		var body dto.PutOidcConfiguration
		if err := c.ShouldBindJSON(&body); err != nil {
			types.NewErrorResponse().WithError(err).Serve(c)
			return
		}

		ssoEnabled := true
		if body.SsoEnabled != nil {
			ssoEnabled = *body.SsoEnabled
		}

		err := uc.NewTenantOIDCUsecase().SaveConfiguration(ctx, uc.Credentials.TenantId,
			usecases.TenantOIDCConfigurationInput{
				Issuer:       body.Issuer,
				ClientId:     body.ClientId,
				ClientSecret: body.ClientSecret,
				Scopes:       body.Scopes,
				ExtraParams:  body.ExtraParams,
				EmailClaim:   body.EmailClaim,
				SsoEnabled:   ssoEnabled,
			})
		if err != nil {
			types.NewErrorResponse().WithError(err).Serve(c)
			return
		}

		c.Status(http.StatusNoContent)
	}
}

func HandleDeleteOidcConfiguration(uc usecases.Usecases) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		uc := pubapi.UsecasesWithCreds(ctx, uc)

		if err := uc.NewTenantOIDCUsecase().DeleteConfiguration(ctx, uc.Credentials.TenantId); err != nil {
			types.NewErrorResponse().WithError(err).Serve(c)
			return
		}

		c.Status(http.StatusNoContent)
	}
}
