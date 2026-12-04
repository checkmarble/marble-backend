package dto

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/google/uuid"
)

type WebhookDeliveryFiltersQuery struct {
	From      *time.Time `form:"from"`
	To        *time.Time `form:"to"`
	Status    string     `form:"status" binding:"omitempty,oneof=pending success failed"`
	WebhookId string     `form:"webhook_id" binding:"omitempty,uuid"`
	EventType string     `form:"event_type"`
	Limit     int        `form:"limit" binding:"omitempty,gte=1,lte=100"`
	After     string     `form:"after" binding:"omitempty,uuid"`
}

func (q WebhookDeliveryFiltersQuery) ToModel(organizationId uuid.UUID) models.WebhookDeliveryFilters {
	filters := models.WebhookDeliveryFilters{
		OrganizationId: organizationId,
		Limit:          q.Limit,
	}
	if q.From != nil {
		filters.From = *q.From
	}
	if q.To != nil {
		filters.To = *q.To
	}
	if q.Status != "" {
		status := models.WebhookDeliveryStatus(q.Status)
		filters.Status = &status
	}
	if q.WebhookId != "" {
		if id, err := uuid.Parse(q.WebhookId); err == nil {
			filters.WebhookId = &id
		}
	}
	if q.EventType != "" {
		eventType := q.EventType
		filters.EventType = &eventType
	}
	if q.After != "" {
		if id, err := uuid.Parse(q.After); err == nil {
			filters.After = &id
		}
	}
	return filters
}

type WebhookDelivery struct {
	Id                 uuid.UUID  `json:"id"`
	WebhookId          uuid.UUID  `json:"webhook_id"`
	EventId            uuid.UUID  `json:"event_id"`
	EventType          string     `json:"event_type"`
	Status             string     `json:"status"`
	Attempts           int        `json:"attempts"`
	Url                *string    `json:"url"`
	LastError          *string    `json:"last_error"`
	LastResponseStatus *int       `json:"last_response_status"`
	NextRetryAt        *time.Time `json:"next_retry_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	EventCreatedAt     time.Time  `json:"event_created_at"`
}

type WebhookDeliveryDetail struct {
	WebhookDelivery
	ApiVersion string          `json:"api_version"`
	Payload    json.RawMessage `json:"payload"`
}

type PaginatedWebhookDeliveries struct {
	Deliveries  []WebhookDelivery `json:"deliveries"`
	HasNextPage bool              `json:"has_next_page"`
}

func AdaptWebhookDelivery(m models.WebhookDeliveryWithEvent) WebhookDelivery {
	return WebhookDelivery{
		Id:                 m.Delivery.Id,
		WebhookId:          m.Delivery.WebhookId,
		EventId:            m.Delivery.WebhookEventId,
		EventType:          m.Event.EventType,
		Status:             string(m.Delivery.Status),
		Attempts:           m.Delivery.Attempts,
		Url:                m.Delivery.Url,
		LastError:          m.Delivery.LastError,
		LastResponseStatus: m.Delivery.LastResponseStatus,
		NextRetryAt:        m.Delivery.NextRetryAt,
		CreatedAt:          m.Delivery.CreatedAt,
		UpdatedAt:          m.Delivery.UpdatedAt,
		EventCreatedAt:     m.Event.CreatedAt,
	}
}

func AdaptWebhookDeliveryDetail(m models.WebhookDeliveryWithEvent) WebhookDeliveryDetail {
	return WebhookDeliveryDetail{
		WebhookDelivery: AdaptWebhookDelivery(m),
		ApiVersion:      m.Event.ApiVersion,
		Payload:         json.RawMessage(m.Event.EventData),
	}
}

func AdaptPaginatedWebhookDeliveries(m models.PaginatedWebhookDeliveries) PaginatedWebhookDeliveries {
	return PaginatedWebhookDeliveries{
		Deliveries:  pure_utils.Map(m.Deliveries, AdaptWebhookDelivery),
		HasNextPage: m.HasNextPage,
	}
}
