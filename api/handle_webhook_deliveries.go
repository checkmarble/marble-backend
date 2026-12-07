package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// parseWebhookDeliveryQuery parses the query parameters of the delivery log. It does not apply any default:
// absent from/to/limit stay zero and are defaulted by the usecase.
func parseWebhookDeliveryQuery(c *gin.Context) (models.WebhookDeliveryFilters, *uuid.UUID, int, error) {
	var filters models.WebhookDeliveryFilters

	timeParams := []struct {
		name   string
		target *time.Time
	}{{"from", &filters.From}, {"to", &filters.To}}
	for _, p := range timeParams {
		if raw := c.Query(p.name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return filters, nil, 0, errors.Wrapf(models.BadParameterError,
					"invalid %s: expected an RFC3339 timestamp", p.name)
			}
			*p.target = t
		}
	}

	if raw := c.Query("status"); raw != "" {
		status := models.WebhookDeliveryStatus(raw)
		switch status {
		case models.WebhookDeliveryStatusPending, models.WebhookDeliveryStatusSuccess, models.WebhookDeliveryStatusFailed:
			filters.Status = &status
		default:
			return filters, nil, 0, errors.Wrap(models.BadParameterError,
				"invalid status: expected one of pending, success, failed")
		}
	}

	if raw := c.Query("webhook_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return filters, nil, 0, errors.Wrap(models.BadParameterError, "invalid webhook_id: expected a uuid")
		}
		filters.WebhookId = &id
	}

	if raw := c.Query("event_type"); raw != "" {
		filters.EventType = &raw
	}

	var offsetId *uuid.UUID
	if raw := c.Query("offset_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return filters, nil, 0, errors.Wrap(models.BadParameterError, "invalid offset_id: expected a uuid")
		}
		offsetId = &id
	}

	limit := 0
	if raw := c.Query("limit"); raw != "" {
		l, err := strconv.Atoi(raw)
		if err != nil {
			return filters, nil, 0, errors.Wrap(models.BadParameterError, "invalid limit: expected an integer")
		}
		limit = l
	}

	return filters, offsetId, limit, nil
}

func handleListWebhookDeliveries(uc usecases.Usecases) func(c *gin.Context) {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		creds, found := utils.CredentialsFromCtx(ctx)
		if !found {
			presentError(ctx, c, errors.Errorf("no credentials in context"))
			return
		}

		filters, offsetId, limit, err := parseWebhookDeliveryQuery(c)
		if presentError(ctx, c, err) {
			return
		}

		usecase := usecasesWithCreds(ctx, uc).NewWebhooksUsecase()

		page, err := usecase.ListDeliveries(ctx, creds.OrganizationId, filters, offsetId, limit)
		if presentError(ctx, c, err) {
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"deliveries":    pure_utils.Map(page.Items, dto.AdaptWebhookDelivery),
			"has_next_page": page.HasNextPage,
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
