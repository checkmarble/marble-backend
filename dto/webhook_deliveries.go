package dto

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
)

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
