package api

import (
	"net/http"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func handleListWebhookDeliveries(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		creds, found := utils.CredentialsFromCtx(ctx)
		if !found {
			presentError(ctx, c, errors.Errorf("no credentials in context"))
			return
		}

		var query dto.WebhookDeliveryFiltersQuery
		if err := c.ShouldBindQuery(&query); err != nil {
			presentError(ctx, c, errors.Wrap(models.BadParameterError, err.Error()))
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewWebhookDeliveriesUsecase()
		result, err := usecase.ListWebhookDeliveries(ctx, query.ToModel(creds.OrganizationId))
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptPaginatedWebhookDeliveries(result))
	}
}

func handleGetWebhookDelivery(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		creds, found := utils.CredentialsFromCtx(ctx)
		if !found {
			presentError(ctx, c, errors.Errorf("no credentials in context"))
			return
		}

		deliveryId, err := uuid.Parse(c.Param("delivery_id"))
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.NotFoundError, "invalid delivery id"))
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewWebhookDeliveriesUsecase()
		delivery, err := usecase.GetWebhookDelivery(ctx, creds.OrganizationId, deliveryId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, gin.H{"delivery": dto.AdaptWebhookDeliveryDetail(delivery)})
	}
}

func handleReplayWebhookDelivery(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		creds, found := utils.CredentialsFromCtx(ctx)
		if !found {
			presentError(ctx, c, errors.Errorf("no credentials in context"))
			return
		}

		deliveryId, err := uuid.Parse(c.Param("delivery_id"))
		if err != nil {
			presentError(ctx, c, errors.Wrap(models.NotFoundError, "invalid delivery id"))
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewWebhookDeliveriesUsecase()
		delivery, err := usecase.ReplayWebhookDelivery(ctx, creds.OrganizationId, deliveryId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, gin.H{"delivery": dto.AdaptWebhookDelivery(delivery)})
	}
}
