package repositories

import (
	"context"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Webhook CRUD

func (repo *MarbleDbRepository) CreateWebhook(ctx context.Context, exec Executor, webhook models.NewWebhook) error {
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_NEW_WEBHOOKS).
		Columns(
			"id",
			"organization_id",
			"url",
			"event_types",
			"http_timeout_seconds",
			"rate_limit",
			"rate_limit_duration_seconds",
			"enabled",
		).
		Values(
			webhook.Id,
			webhook.OrganizationId,
			webhook.Url,
			webhook.EventTypes,
			webhook.HttpTimeoutSeconds,
			webhook.RateLimit,
			webhook.RateLimitDurationSeconds,
			webhook.Enabled,
		)

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetWebhook(ctx context.Context, exec Executor, id uuid.UUID) (models.NewWebhook, error) {
	query := NewQueryBuilder().
		Select(dbmodels.NewWebhookFields...).
		From(dbmodels.TABLE_NEW_WEBHOOKS).
		Where(squirrel.Eq{"id": id}).
		Where(squirrel.Eq{"deleted_at": nil})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptNewWebhook)
}

// GetWebhookIncludingDeleted returns a webhook even if it was soft-deleted. The delivery log uses it: the deliveries
// of a deleted endpoint stay in the log and can still be filtered on.
func (repo *MarbleDbRepository) GetWebhookIncludingDeleted(ctx context.Context, exec Executor, id uuid.UUID) (models.NewWebhook, error) {
	query := NewQueryBuilder().
		Select(dbmodels.NewWebhookFields...).
		From(dbmodels.TABLE_NEW_WEBHOOKS).
		Where(squirrel.Eq{"id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptNewWebhook)
}

func (repo *MarbleDbRepository) ListWebhooks(ctx context.Context, exec Executor, orgId uuid.UUID) ([]models.NewWebhook, error) {
	query := NewQueryBuilder().
		Select(dbmodels.NewWebhookFields...).
		From(dbmodels.TABLE_NEW_WEBHOOKS).
		Where(squirrel.Eq{"organization_id": orgId}).
		Where(squirrel.Eq{"deleted_at": nil}).
		OrderBy("created_at DESC")

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptNewWebhook)
}

func (repo *MarbleDbRepository) ListWebhooksByEventType(ctx context.Context, exec Executor, orgId uuid.UUID, eventType string) ([]models.NewWebhook, error) {
	// Match webhooks where:
	// - event_types is empty (subscribe to all events), OR
	// - event_types contains the specific event type
	query := NewQueryBuilder().
		Select(dbmodels.NewWebhookFields...).
		From(dbmodels.TABLE_NEW_WEBHOOKS).
		Where(squirrel.Eq{"organization_id": orgId}).
		Where(squirrel.Eq{"enabled": true}).
		Where(squirrel.Eq{"deleted_at": nil}).
		Where(squirrel.Or{
			squirrel.Expr("event_types = '{}'"),
			squirrel.Expr("? = ANY(event_types)", eventType),
		})

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptNewWebhook)
}

func (repo *MarbleDbRepository) UpdateWebhook(ctx context.Context, exec Executor, id uuid.UUID, update models.NewWebhookUpdate) error {
	// Early exit if nothing to update
	if update.EventTypes == nil && update.Url == nil && update.HttpTimeoutSeconds == nil &&
		update.RateLimit == nil && update.RateLimitDurationSeconds == nil && update.Enabled == nil {
		return nil
	}

	builder := NewQueryBuilder().
		Update(dbmodels.TABLE_NEW_WEBHOOKS).
		Set("updated_at", time.Now()).
		Where(squirrel.Eq{"id": id}).
		Where(squirrel.Eq{"deleted_at": nil})

	if update.EventTypes != nil {
		builder = builder.Set("event_types", *update.EventTypes)
	}
	if update.Url != nil {
		builder = builder.Set("url", *update.Url)
	}
	if update.HttpTimeoutSeconds != nil {
		builder = builder.Set("http_timeout_seconds", *update.HttpTimeoutSeconds)
	}
	if update.RateLimit != nil {
		builder = builder.Set("rate_limit", *update.RateLimit)
	}
	if update.RateLimitDurationSeconds != nil {
		builder = builder.Set("rate_limit_duration_seconds", *update.RateLimitDurationSeconds)
	}
	if update.Enabled != nil {
		builder = builder.Set("enabled", *update.Enabled)
	}

	return ExecBuilder(ctx, exec, builder)
}

func (repo *MarbleDbRepository) DeleteWebhook(ctx context.Context, exec Executor, id uuid.UUID) error {
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_NEW_WEBHOOKS).
		Set("deleted_at", time.Now()).
		Set("updated_at", time.Now()).
		Where(squirrel.Eq{"id": id}).
		Where(squirrel.Eq{"deleted_at": nil})

	return ExecBuilder(ctx, exec, query)
}

// Secret management

func (repo *MarbleDbRepository) AddWebhookSecret(ctx context.Context, exec Executor, secret models.NewWebhookSecret) error {
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_WEBHOOK_SECRETS).
		Columns(
			"id",
			"webhook_id",
			"secret_value",
			"expires_at",
		).
		Values(
			secret.Id,
			secret.WebhookId,
			secret.Value,
			secret.ExpiresAt,
		)

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) ListActiveWebhookSecrets(ctx context.Context, exec Executor, webhookId uuid.UUID) ([]models.NewWebhookSecret, error) {
	query := NewQueryBuilder().
		Select(dbmodels.WebhookSecretFields...).
		From(dbmodels.TABLE_WEBHOOK_SECRETS).
		Where(squirrel.Eq{"webhook_id": webhookId}).
		Where(squirrel.Eq{"revoked_at": nil}).
		Where(squirrel.Or{
			squirrel.Eq{"expires_at": nil},
			squirrel.Gt{"expires_at": time.Now()},
		}).
		OrderBy("created_at DESC")

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptNewWebhookSecret)
}

// ListAllWebhookSecrets returns all secrets for a webhook, including revoked ones.
// Used by internal API to show secret history to users.
func (repo *MarbleDbRepository) ListAllWebhookSecrets(ctx context.Context, exec Executor, webhookId uuid.UUID) ([]models.NewWebhookSecret, error) {
	query := NewQueryBuilder().
		Select(dbmodels.WebhookSecretFields...).
		From(dbmodels.TABLE_WEBHOOK_SECRETS).
		Where(squirrel.Eq{"webhook_id": webhookId}).
		OrderBy("created_at DESC")

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptNewWebhookSecret)
}

func (repo *MarbleDbRepository) RevokeWebhookSecret(ctx context.Context, exec Executor, secretId uuid.UUID) error {
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_SECRETS).
		Set("revoked_at", time.Now()).
		Where(squirrel.Eq{"id": secretId}).
		Where(squirrel.Eq{"revoked_at": nil})

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetWebhookSecret(ctx context.Context, exec Executor, secretId uuid.UUID) (models.NewWebhookSecret, error) {
	query := NewQueryBuilder().
		Select(dbmodels.WebhookSecretFields...).
		From(dbmodels.TABLE_WEBHOOK_SECRETS).
		Where(squirrel.Eq{"id": secretId})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptNewWebhookSecret)
}

func (repo *MarbleDbRepository) ExpireWebhookSecrets(ctx context.Context, exec Executor, webhookId uuid.UUID, expiresAt time.Time) error {
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_SECRETS).
		Set("expires_at", expiresAt).
		Where(squirrel.Eq{"webhook_id": webhookId}).
		Where(squirrel.Eq{"revoked_at": nil}).
		Where(squirrel.Eq{"expires_at": nil})

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) CountPermanentWebhookSecrets(ctx context.Context, exec Executor, webhookId uuid.UUID) (int, error) {
	query := NewQueryBuilder().
		Select("COUNT(*)").
		From(dbmodels.TABLE_WEBHOOK_SECRETS).
		Where(squirrel.Eq{"webhook_id": webhookId}).
		Where(squirrel.Eq{"revoked_at": nil}).
		Where(squirrel.Eq{"expires_at": nil})

	sql, args, err := query.ToSql()
	if err != nil {
		return 0, errors.Wrap(err, "error building query")
	}

	var count int
	err = exec.QueryRow(ctx, sql, args...).Scan(&count)
	if err != nil {
		return 0, errors.Wrap(err, "error counting permanent secrets")
	}
	return count, nil
}

// Webhook events (v2)

func (repo *MarbleDbRepository) CreateWebhookEventV2(ctx context.Context, exec Executor, event models.WebhookEventV2) error {
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_WEBHOOK_EVENTS_V2).
		Columns(
			"id",
			"organization_id",
			"event_type",
			"api_version",
			"event_data",
		).
		Values(
			event.Id,
			event.OrganizationId,
			event.EventType,
			event.ApiVersion,
			event.EventData,
		)

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetWebhookEventV2(ctx context.Context, exec Executor, id uuid.UUID) (models.WebhookEventV2, error) {
	query := NewQueryBuilder().
		Select(dbmodels.WebhookEventV2Fields...).
		From(dbmodels.TABLE_WEBHOOK_EVENTS_V2).
		Where(squirrel.Eq{"id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptWebhookEventV2)
}

func (repo *MarbleDbRepository) DeleteWebhookEventV2(ctx context.Context, exec Executor, id uuid.UUID) error {
	query := NewQueryBuilder().
		Delete(dbmodels.TABLE_WEBHOOK_EVENTS_V2).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, query)
}

// Delivery tracking

func (repo *MarbleDbRepository) CreateWebhookDelivery(ctx context.Context, exec Executor, delivery models.WebhookDelivery) error {
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Columns(
			"id",
			"webhook_event_id",
			"webhook_id",
			"status",
			"attempts",
			"organization_id",
			"event_type",
			"url",
			"last_attempt_at",
		).
		Values(
			delivery.Id,
			delivery.WebhookEventId,
			delivery.WebhookId,
			delivery.Status,
			delivery.Attempts,
			delivery.OrganizationId,
			delivery.EventType,
			delivery.Url,
			delivery.LastAttemptAt,
		)

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetWebhookDelivery(ctx context.Context, exec Executor, id uuid.UUID) (models.WebhookDelivery, error) {
	query := NewQueryBuilder().
		Select(dbmodels.WebhookDeliveryFields...).
		From(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Where(squirrel.Eq{"id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptWebhookDelivery)
}

var webhookDeliveryStatusConditions = map[models.WebhookDeliveryStatus]string{
	models.WebhookDeliveryStatusPending: "status = 'pending'",
	models.WebhookDeliveryStatusSuccess: "status = 'success'",
	models.WebhookDeliveryStatusFailed:  "status = 'failed'",
}

// ListWebhookDeliveries returns the deliveries of an organization in [filters.From, filters.To), newest first.
// offsetId is the id of the last delivery of the previous page.
func (repo *MarbleDbRepository) ListWebhookDeliveries(ctx context.Context, exec Executor, orgId uuid.UUID,
	filters models.WebhookDeliveryFilters, offsetId *uuid.UUID, limit int,
) ([]models.WebhookDelivery, error) {
	if limit <= 0 {
		return nil, errors.Wrap(models.BadParameterError, "invalid limit")
	}

	builder := NewQueryBuilder().
		Select(dbmodels.WebhookDeliveryFields...).
		From(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Where(squirrel.Eq{"organization_id": orgId}).
		Where(squirrel.GtOrEq{"created_at": filters.From}).
		OrderBy("created_at DESC", "id DESC").
		Limit(uint64(limit))

	if filters.Status != nil {
		// Emitted as a literal, not a bind parameter: with prepared statements Postgres can pick a generic plan
		// where "status = $n" cannot use the partial index on status IN ('pending','failed').
		// The literal comes from this constant map, never from the caller's value.
		condition, ok := webhookDeliveryStatusConditions[*filters.Status]
		if !ok {
			return nil, errors.Wrap(models.BadParameterError, "invalid status")
		}
		builder = builder.Where(condition)
	}
	if filters.WebhookId != nil {
		builder = builder.Where(squirrel.Eq{"webhook_id": *filters.WebhookId})
	}
	if filters.EventType != nil {
		builder = builder.Where(squirrel.Eq{"event_type": *filters.EventType})
	}

	// The upper bound is either the row comparison on the offset row or the scalar "created_at < To", never both:
	// a scalar bound next to the row comparison prevents Postgres from using the row comparison as the index start key.
	upperBoundIsTo := true
	if offsetId != nil {
		offsetQuery := NewQueryBuilder().
			Select("created_at", "id").
			From(dbmodels.TABLE_WEBHOOK_DELIVERIES).
			Where(squirrel.Eq{"id": *offsetId}).
			Where(squirrel.Eq{"organization_id": orgId})
		offsetRow, err := SqlToOptionalRow(ctx, exec, offsetQuery, func(row pgx.CollectableRow) (webhookDeliveryOffset, error) {
			return pgx.RowToStructByName[webhookDeliveryOffset](row)
		})
		if err != nil {
			return nil, errors.Wrap(err, "error reading the offset delivery")
		}
		if offsetRow == nil {
			return nil, errors.Wrap(models.BadParameterError, "invalid offset_id")
		}
		if offsetRow.CreatedAt.Before(filters.To) {
			builder = builder.Where(squirrel.Expr("(created_at, id) < (?, ?)", offsetRow.CreatedAt, offsetRow.Id))
			upperBoundIsTo = false
		}
	}
	if upperBoundIsTo {
		builder = builder.Where(squirrel.Lt{"created_at": filters.To})
	}

	return SqlToListOfModels(ctx, exec, builder, dbmodels.AdaptWebhookDelivery)
}

type webhookDeliveryOffset struct {
	CreatedAt time.Time `db:"created_at"`
	Id        uuid.UUID `db:"id"`
}

type dbWebhookDeliveryWithEvent struct {
	dbmodels.DBWebhookDelivery
	EventData []byte `db:"event_data"`
}

// GetWebhookDeliveryWithEvent returns a delivery and the payload of its event.
func (repo *MarbleDbRepository) GetWebhookDeliveryWithEvent(ctx context.Context, exec Executor, id uuid.UUID,
) (models.WebhookDeliveryDetail, error) {
	columns := append(columnsNames("d", dbmodels.WebhookDeliveryFields), "e.event_data")

	query := NewQueryBuilder().
		Select(columns...).
		From(dbmodels.TABLE_WEBHOOK_DELIVERIES + " d").
		Join(dbmodels.TABLE_WEBHOOK_EVENTS_V2 + " e ON e.id = d.webhook_event_id").
		Where(squirrel.Eq{"d.id": id})

	return SqlToRow(ctx, exec, query, func(row pgx.CollectableRow) (models.WebhookDeliveryDetail, error) {
		dbRow, err := pgx.RowToStructByName[dbWebhookDeliveryWithEvent](row)
		if err != nil {
			return models.WebhookDeliveryDetail{}, errors.Wrap(err, "error scanning webhook delivery with event")
		}
		delivery, err := dbmodels.AdaptWebhookDelivery(dbRow.DBWebhookDelivery)
		return models.WebhookDeliveryDetail{Delivery: delivery, EventData: dbRow.EventData}, err
	})
}

func (repo *MarbleDbRepository) WebhookDeliveryExists(ctx context.Context, exec Executor, webhookEventId, webhookId uuid.UUID) (bool, error) {
	query := NewQueryBuilder().
		Select("1").
		From(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Where(squirrel.Eq{"webhook_event_id": webhookEventId}).
		Where(squirrel.Eq{"webhook_id": webhookId}).
		Limit(1)

	sql, args, err := query.ToSql()
	if err != nil {
		return false, errors.Wrap(err, "error building query")
	}

	var exists int
	err = exec.QueryRow(ctx, sql, args...).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, errors.Wrap(err, "error checking delivery existence")
	}
	return true, nil
}

func (repo *MarbleDbRepository) UpdateWebhookDeliverySuccess(ctx context.Context, exec Executor, id uuid.UUID,
	responseStatus int, attempts int, url string,
) error {
	now := time.Now()
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Set("status", models.WebhookDeliveryStatusSuccess).
		Set("attempts", attempts).
		Set("url", url).
		Set("last_response_status", responseStatus).
		Set("last_attempt_at", now).
		Set("next_retry_at", nil).
		Set("last_error", nil).
		Set("updated_at", now).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) UpdateWebhookDeliveryFailed(ctx context.Context, exec Executor, id uuid.UUID,
	errMsg string, responseStatus *int, attempts int, url string,
) error {
	now := time.Now()
	builder := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Set("status", models.WebhookDeliveryStatusFailed).
		Set("last_error", errMsg).
		// A nil status (timeout, network error) writes NULL: the previous attempt's status must not stay.
		Set("last_response_status", responseStatus).
		Set("attempts", attempts).
		Set("url", url).
		Set("last_attempt_at", now).
		Set("next_retry_at", nil).
		Set("updated_at", now).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, builder)
}

func (repo *MarbleDbRepository) UpdateWebhookDeliveryAttempt(ctx context.Context, exec Executor, id uuid.UUID,
	errMsg string, responseStatus *int, attempts int, nextRetryAt time.Time, url string,
) error {
	now := time.Now()
	builder := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Set("attempts", attempts).
		Set("url", url).
		Set("last_error", errMsg).
		// A nil status (timeout, network error) writes NULL: the previous attempt's status must not stay.
		Set("last_response_status", responseStatus).
		Set("next_retry_at", nextRetryAt).
		Set("last_attempt_at", now).
		Set("updated_at", now).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, builder)
}

// AbandonWebhookDelivery marks a delivery as failed without any send attempt (e.g. its webhook or event no longer exists).
func (repo *MarbleDbRepository) AbandonWebhookDelivery(ctx context.Context, exec Executor, id uuid.UUID, errMsg string) error {
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Set("status", models.WebhookDeliveryStatusFailed).
		Set("last_error", errMsg).
		Set("next_retry_at", nil).
		Set("updated_at", time.Now()).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, query)
}

// Cleanup methods

// DeleteOldWebhookEventsV2Batch deletes up to `limit` events older than the specified time.
// Deliveries are cascade-deleted via FK constraint.
func (repo *MarbleDbRepository) DeleteOldWebhookEventsV2Batch(ctx context.Context, exec Executor, olderThan time.Time, limit int) (int64, error) {
	subquery := NewQueryBuilder().
		Select("id").
		From(dbmodels.TABLE_WEBHOOK_EVENTS_V2).
		Where(squirrel.Lt{"created_at": olderThan}).
		Limit(uint64(limit))

	query := NewQueryBuilder().
		Delete(dbmodels.TABLE_WEBHOOK_EVENTS_V2).
		Where(squirrel.Expr("id IN (?)", subquery))

	sql, args, err := query.ToSql()
	if err != nil {
		return 0, errors.Wrap(err, "error building query")
	}

	result, err := exec.Exec(ctx, sql, args...)
	if err != nil {
		return 0, errors.Wrap(err, "error deleting old events")
	}
	return result.RowsAffected(), nil
}
