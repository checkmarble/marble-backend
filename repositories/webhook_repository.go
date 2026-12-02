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
			"url",
		).
		Values(
			delivery.Id,
			delivery.WebhookEventId,
			delivery.WebhookId,
			delivery.Status,
			delivery.Attempts,
			delivery.Url,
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

// UpdateWebhookDeliveryResult persists the outcome of a delivery attempt exactly as given (nil values are stored as NULL).
func (repo *MarbleDbRepository) UpdateWebhookDeliveryResult(ctx context.Context, exec Executor, id uuid.UUID, result models.WebhookDeliveryResult) error {
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Set("status", result.Status).
		Set("attempts", result.Attempts).
		Set("url", result.Url).
		Set("last_error", result.LastError).
		Set("last_response_status", result.LastResponseStatus).
		Set("next_retry_at", result.NextRetryAt).
		Set("updated_at", squirrel.Expr("NOW()")).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, query)
}

func webhookDeliveriesJoinedQuery(columns ...string) squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select(columns...).
		From(dbmodels.TABLE_WEBHOOK_EVENTS_V2 + " e").
		Join(dbmodels.TABLE_WEBHOOK_DELIVERIES + " d ON d.webhook_event_id = e.id")
}

// ListWebhookDeliveries lists the deliveries of an organization, newest event first, without the event payloads.
// The caller is expected to ask for limit+1 rows to detect a next page.
func (repo *MarbleDbRepository) ListWebhookDeliveries(ctx context.Context, exec Executor, filters models.WebhookDeliveryFilters) ([]models.WebhookDeliveryWithEvent, error) {
	query := webhookDeliveriesJoinedQuery(dbmodels.WebhookDeliveryWithEventFields...).
		Where(squirrel.Eq{"e.organization_id": filters.OrganizationId}).
		Where(squirrel.GtOrEq{"e.created_at": filters.From}).
		Where(squirrel.Lt{"e.created_at": filters.To}).
		OrderBy("e.created_at DESC", "d.id DESC").
		Limit(uint64(filters.Limit))

	if filters.Status != nil {
		query = query.Where(squirrel.Eq{"d.status": string(*filters.Status)})
	}
	if filters.WebhookId != nil {
		query = query.Where(squirrel.Eq{"d.webhook_id": *filters.WebhookId})
	}
	if filters.EventType != nil {
		query = query.Where(squirrel.Eq{"e.event_type": *filters.EventType})
	}

	if filters.After != nil {
		cursorQuery := webhookDeliveriesJoinedQuery("e.created_at").
			Where(squirrel.Eq{"d.id": *filters.After}).
			Where(squirrel.Eq{"e.organization_id": filters.OrganizationId})
		sql, args, err := cursorQuery.ToSql()
		if err != nil {
			return nil, errors.Wrap(err, "error building cursor query")
		}
		var cursorEventCreatedAt time.Time
		if err := exec.QueryRow(ctx, sql, args...).Scan(&cursorEventCreatedAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, errors.Wrap(models.BadParameterError, "invalid cursor")
			}
			return nil, errors.Wrap(err, "error reading delivery cursor")
		}
		query = query.Where("(e.created_at, d.id) < (?, ?)", cursorEventCreatedAt, *filters.After)
	}

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptWebhookDeliveryWithEvent)
}

// GetWebhookDeliveryWithEvent returns a delivery with its event, payload included.
// It does not check the organization: the caller must compare Event.OrganizationId.
func (repo *MarbleDbRepository) GetWebhookDeliveryWithEvent(ctx context.Context, exec Executor, id uuid.UUID) (models.WebhookDeliveryWithEvent, error) {
	columns := append([]string{}, dbmodels.WebhookDeliveryWithEventFields...)
	columns[len(columns)-1] = "e.event_data" // replaces the NULL placeholder: this query returns the payload
	query := webhookDeliveriesJoinedQuery(columns...).Where(squirrel.Eq{"d.id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptWebhookDeliveryWithEvent)
}

// ResetWebhookDeliveryForReplay puts a non-pending delivery back to pending so the worker picks it up again.
// It returns false when the delivery does not exist or is already pending.
func (repo *MarbleDbRepository) ResetWebhookDeliveryForReplay(ctx context.Context, exec Executor, id uuid.UUID) (bool, error) {
	sql, args, err := NewQueryBuilder().
		Update(dbmodels.TABLE_WEBHOOK_DELIVERIES).
		Set("status", string(models.WebhookDeliveryStatusPending)).
		Set("next_retry_at", nil).
		Set("updated_at", squirrel.Expr("NOW()")).
		Where(squirrel.Eq{"id": id}).
		Where(squirrel.NotEq{"status": string(models.WebhookDeliveryStatusPending)}).
		ToSql()
	if err != nil {
		return false, errors.Wrap(err, "error building query")
	}

	tag, err := exec.Exec(ctx, sql, args...)
	if err != nil {
		return false, errors.Wrap(err, "error resetting webhook delivery")
	}
	return tag.RowsAffected() > 0, nil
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
