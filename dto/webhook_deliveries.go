package dto

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
)

// WebhookDeliveryQuery holds the query parameters of the delivery log. Empty parameters are treated as absent;
// absent from/to/limit stay zero and are defaulted by the usecase.
type WebhookDeliveryQuery struct {
	From      time.Time `form:"from"`
	To        time.Time `form:"to"`
	Status    string    `form:"status" binding:"omitempty,oneof=pending success failed"`
	WebhookId string    `form:"webhook_id" binding:"omitempty,uuid"`
	EventType string    `form:"event_type"`
	OffsetId  string    `form:"offset_id" binding:"omitempty,uuid"`
	Limit     int       `form:"limit"`
}

// Filters and OffsetUuid expect a query validated by binding: the uuids are known to parse.
func (q WebhookDeliveryQuery) Filters() models.WebhookDeliveryFilters {
	filters := models.WebhookDeliveryFilters{From: q.From, To: q.To}
	if q.Status != "" {
		status := models.WebhookDeliveryStatus(q.Status)
		filters.Status = &status
	}
	if q.WebhookId != "" {
		id := uuid.MustParse(q.WebhookId)
		filters.WebhookId = &id
	}
	if q.EventType != "" {
		filters.EventType = &q.EventType
	}
	return filters
}

func (q WebhookDeliveryQuery) OffsetUuid() *uuid.UUID {
	if q.OffsetId == "" {
		return nil
	}
	id := uuid.MustParse(q.OffsetId)
	return &id
}

type WebhookDeliveriesPageDto struct {
	Deliveries  []WebhookDeliveryDto `json:"deliveries"`
	HasNextPage bool                 `json:"has_next_page"`
}

type WebhookDeliveryDto struct {
	Id                 uuid.UUID  `json:"id"`
	WebhookId          uuid.UUID  `json:"webhook_id"`
	EventType          *string    `json:"event_type"`
	Url                *string    `json:"url"`
	Status             string     `json:"status"`
	Attempts           int        `json:"attempts"`
	LastResponseStatus *int       `json:"last_response_status"`
	LastError          *string    `json:"last_error"`
	NextRetryAt        *time.Time `json:"next_retry_at"`
	LastAttemptAt      *time.Time `json:"last_attempt_at"`
	CreatedAt          time.Time  `json:"created_at"`
}

type WebhookDeliveryDetailDto struct {
	WebhookDeliveryDto
	WebhookEventId uuid.UUID       `json:"webhook_event_id"`
	UpdatedAt      time.Time       `json:"updated_at"`
	Payload        json.RawMessage `json:"payload"`
}

func AdaptWebhookDelivery(d models.WebhookDelivery) WebhookDeliveryDto {
	return WebhookDeliveryDto{
		Id:                 d.Id,
		WebhookId:          d.WebhookId,
		EventType:          d.EventType,
		Url:                d.Url,
		Status:             string(d.Status),
		Attempts:           d.Attempts,
		LastResponseStatus: d.LastResponseStatus,
		LastError:          d.LastError,
		NextRetryAt:        d.NextRetryAt,
		LastAttemptAt:      d.LastAttemptAt,
		CreatedAt:          d.CreatedAt,
	}
}

func AdaptWebhookDeliveryDetail(d models.WebhookDeliveryDetail) WebhookDeliveryDetailDto {
	return WebhookDeliveryDetailDto{
		WebhookDeliveryDto: AdaptWebhookDelivery(d.Delivery),
		WebhookEventId:     d.Delivery.WebhookEventId,
		UpdatedAt:          d.Delivery.UpdatedAt,
		Payload:            json.RawMessage(d.EventData),
	}
}
