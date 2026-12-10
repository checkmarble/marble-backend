package api

import (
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

// bindWebhookDeliveryQuery binds the query parameters of the delivery log. It does not apply any default.
func bindWebhookDeliveryQuery(c *gin.Context) (dto.WebhookDeliveryQuery, error) {
	var q dto.WebhookDeliveryQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		return q, errors.Wrap(models.BadParameterError, err.Error())
	}
	return q, nil
}

func handleListWebhookDeliveries(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		creds, found := utils.CredentialsFromCtx(ctx)
		if !found {
			presentError(ctx, c, errors.Errorf("no credentials in context"))
			return
		}

		q, err := bindWebhookDeliveryQuery(c)
		if presentError(ctx, c, err) {
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewWebhooksUsecase()

		page, err := usecase.ListDeliveries(ctx, creds.OrganizationId, q.Filters(), q.OffsetUuid(), q.Limit)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.WebhookDeliveriesPageDto{
			Deliveries:  pure_utils.Map(page.Items, dto.AdaptWebhookDelivery),
			HasNextPage: page.HasNextPage,
		})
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

		usecase := usecasesWithCreds(ctx, uc).NewWebhooksUsecase()

		detail, err := usecase.GetDelivery(ctx, creds.OrganizationId, deliveryId)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, dto.AdaptWebhookDeliveryDetail(detail))
	}
}
